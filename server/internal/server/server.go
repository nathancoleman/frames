// Package server is the HTTP API for the iOS app (/api) and the frames
// (/frame/v1). See docs/api.md in the frames repository.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/nathancoleman/frames/server/internal/apns"
	"github.com/nathancoleman/frames/server/internal/apple"
	"github.com/nathancoleman/frames/server/internal/photos"
	"github.com/nathancoleman/frames/server/internal/store"
)

const (
	maxJSON = 64 << 10
	// maxSyncJSON is larger because a shared album can list thousands of
	// asset ids.
	maxSyncJSON = 1 << 20

	DefaultPollTimeout = 45 * time.Second
	OfflineAfter       = 5 * time.Minute
	OfflineCheckEvery  = 30 * time.Second
	PushInterval       = time.Minute
	ClaimAttempts      = 5
	ClaimWindow        = time.Hour
)

// TokenVerifier checks Sign in with Apple identity tokens.
type TokenVerifier interface {
	Verify(ctx context.Context, token string) (apple.Claims, error)
}

type Config struct {
	// Dev turns on POST /api/auth/dev, which signs in without Apple.
	Dev bool
	// AllowedSubs are the Apple account ids that may sign in.
	AllowedSubs []string
	Verifier    TokenVerifier
	// Pusher defaults to logging pushes.
	Pusher apns.Pusher
	// Now defaults to time.Now. The store uses it too.
	Now func() time.Time
	// PollTimeout defaults to 45 seconds.
	PollTimeout time.Duration
	// ReleasesDir holds the frame agent builds frames update to (latest.json and the binaries).
	ReleasesDir string
}

type Server struct {
	store   *store.Store
	photos  *photos.Store
	cfg     Config
	allowed map[string]bool
	handler http.Handler

	waiters    *notifier
	claimFails *limiter
	// guestUploads counts guest photos per frame in the last hour; codeTries wrong codes per address.
	guestUploads *limiter
	codeTries    *limiter
	pushMu       sync.Mutex
	lastPush     map[string]time.Time
	pushes       sync.WaitGroup
}

func New(st *store.Store, ph *photos.Store, cfg Config) *Server {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.PollTimeout == 0 {
		cfg.PollTimeout = DefaultPollTimeout
	}
	if cfg.Pusher == nil {
		cfg.Pusher = apns.LogPusher{}
	}

	s := &Server{
		store: st, photos: ph, cfg: cfg,
		allowed:      map[string]bool{},
		waiters:      newNotifier(),
		claimFails:   &limiter{fails: map[string][]time.Time{}},
		guestUploads: &limiter{fails: map[string][]time.Time{}},
		codeTries:    &limiter{fails: map[string][]time.Time{}},
		lastPush:     map[string]time.Time{},
	}
	for _, sub := range cfg.AllowedSubs {
		if sub != "" {
			s.allowed[sub] = true
		}
	}
	st.SetClock(cfg.Now)
	st.OnChange(s.waiters.notify)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /up", s.up)

	mux.HandleFunc("POST /api/auth/apple", s.signInWithApple)
	if cfg.Dev {
		mux.HandleFunc("POST /api/auth/dev", s.signInDev)
	}
	mux.HandleFunc("POST /api/auth/signout", s.user(s.signOut))
	mux.HandleFunc("GET /api/me", s.user(s.me))
	mux.HandleFunc("PATCH /api/me", s.user(s.updateMe))
	mux.HandleFunc("POST /api/devices", s.user(s.saveDevice))
	mux.HandleFunc("DELETE /api/devices/{token}", s.user(s.deleteDevice))

	mux.HandleFunc("GET /api/frames", s.user(s.listFrames))
	mux.HandleFunc("POST /api/frames/claim", s.user(s.claimFrame))
	mux.HandleFunc("PUT /api/frames/order", s.user(s.orderFrames))
	mux.HandleFunc("GET /api/frames/{id}", s.user(s.getFrame))
	mux.HandleFunc("PATCH /api/frames/{id}", s.user(s.updateFrame))
	mux.HandleFunc("DELETE /api/frames/{id}", s.user(s.deleteFrame))
	mux.HandleFunc("POST /api/frames/{id}/commands", s.user(s.sendCommand))
	mux.HandleFunc("GET /api/frames/{id}/events", s.user(s.listEvents))
	mux.HandleFunc("DELETE /api/frames/{id}/hidden", s.user(s.unhidePhotos))
	mux.HandleFunc("POST /api/frames/{id}/hidden", s.user(s.hidePhoto))

	mux.HandleFunc("GET /api/albums", s.user(s.listAlbums))
	mux.HandleFunc("POST /api/albums", s.user(s.createAlbum))
	mux.HandleFunc("PUT /api/albums/order", s.user(s.orderAlbums))
	mux.HandleFunc("PATCH /api/albums/{id}", s.user(s.updateAlbum))
	mux.HandleFunc("PUT /api/albums/{id}/photos/order", s.user(s.orderPhotos))
	mux.HandleFunc("DELETE /api/albums/{id}", s.user(s.deleteAlbum))
	mux.HandleFunc("GET /api/albums/{id}/photos", s.user(s.listPhotos))
	mux.HandleFunc("POST /api/albums/{id}/photos", s.user(s.uploadPhoto))
	mux.HandleFunc("POST /api/albums/{id}/sync", s.user(s.syncAlbum))
	mux.HandleFunc("GET /api/photos/{id}", s.user(s.getPhoto))
	mux.HandleFunc("PATCH /api/photos/{id}", s.user(s.updatePhoto))
	mux.HandleFunc("DELETE /api/photos/{id}", s.user(s.deletePhoto))

	mux.HandleFunc("POST /frame/v1/hello", s.hello)
	mux.HandleFunc("GET /frame/v1/state", s.frame(s.state))
	mux.HandleFunc("POST /frame/v1/commands/{id}/done", s.frame(s.commandDone))
	mux.HandleFunc("GET /frame/v1/photos/{id}", s.frame(s.framePhoto))
	mux.HandleFunc("POST /frame/v1/events", s.frame(s.frameEvents))
	mux.HandleFunc("PATCH /frame/v1/settings", s.frame(s.frameSettings))
	mux.HandleFunc("GET /frame/v1/update", s.frame(s.frameUpdate))
	mux.HandleFunc("GET /frame/v1/update/agent", s.frame(s.frameUpdateBinary))
	mux.HandleFunc("POST /frame/v1/photos/{id}/hide", s.frame(s.frameHide))
	mux.HandleFunc("PATCH /frame/v1/photos/{id}", s.frame(s.framePhotoFit))

	// The page a frame's QR code opens, for anyone at the frame to add a photo.
	mux.HandleFunc("GET /g/{token}", s.guestPageView)
	mux.HandleFunc("POST /g/{token}/photos", s.guestUpload)

	// The site's front page: type the code from a frame to add a photo to it.
	mux.HandleFunc("GET /{$}", s.homePage)
	mux.HandleFunc("GET /code", s.enterCode)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})

	s.handler = logRequests(mux)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// Run checks for offline frames every 30 seconds until ctx ends.
func (s *Server) Run(ctx context.Context) {
	t := time.NewTicker(OfflineCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.pushes.Wait()
			return
		case <-t.C:
			if err := s.CheckOffline(ctx); err != nil && ctx.Err() == nil {
				log.Printf("offline check: %v", err)
			}
		}
	}
}

// WaitForPushes waits until pushes already started have been sent.
func (s *Server) WaitForPushes() { s.pushes.Wait() }

func (s *Server) up(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, "ok\n")
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// logRequests logs the matched route, never the real path, query or headers:
// paths hold device tokens and photo ids, and headers hold secrets.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		sw.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(sw, r)

		quiet := r.Pattern == "GET /up" || (r.Pattern == "GET /frame/v1/state" && sw.status == http.StatusOK)
		if !quiet {
			pattern := r.Pattern
			if pattern == "" || pattern == "/" {
				pattern = r.Method + " (no route)"
			}
			log.Printf("%q %d %s", pattern, sw.status, time.Since(start).Round(time.Millisecond))
		}
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write JSON: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// fail answers with the status a store error means.
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "conflict")
	case errors.Is(err, store.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, store.ErrNoMotionSensor), errors.Is(err, store.ErrUnknownAlbum),
		errors.Is(err, store.ErrUnknownPhoto), errors.Is(err, store.ErrNotShared),
		errors.Is(err, store.ErrBadOrder), errors.Is(err, store.ErrCoverNotInAlbum):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, context.Canceled):
		// The client went away.
	default:
		log.Printf("error: %v", err)
		writeError(w, http.StatusInternalServerError, "something went wrong")
	}
}

// readJSON decodes a JSON body of at most limit bytes. It answers and returns
// false on failure.
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "body is too large")
		} else {
			writeError(w, http.StatusBadRequest, "body isn't valid JSON for this request")
		}
		return false
	}
	return true
}

var (
	idPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	hhmm       = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	hexPattern = regexp.MustCompile(`^[0-9a-fA-F]+$`)
	kindRegexp = regexp.MustCompile(`^[a-z_]{1,32}$`)
)

// limiter counts failures per key within a window.
type limiter struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

func (l *limiter) recent(key string, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.fails[key][:0]
	for _, t := range l.fails[key] {
		if now.Sub(t) < ClaimWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.fails, key)
	} else {
		l.fails[key] = kept
	}
	return len(kept)
}

func (l *limiter) add(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails[key] = append(l.fails[key], now)
}
