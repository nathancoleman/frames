package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nathancoleman/frames/server/internal/photos"
	"github.com/nathancoleman/frames/server/internal/store"
)

// notifier wakes long polls when a frame's rev changes.
type notifier struct {
	mu    sync.Mutex
	chans map[string]chan struct{}
}

func newNotifier() *notifier { return &notifier{chans: map[string]chan struct{}{}} }

// wait returns a channel that closes at the frame's next change. Get it
// before reading the rev, so a change in between isn't missed.
func (n *notifier) wait(frameID string) <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	ch, ok := n.chans[frameID]
	if !ok {
		ch = make(chan struct{})
		n.chans[frameID] = ch
	}
	return ch
}

func (n *notifier) notify(frameIDs []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, id := range frameIDs {
		if ch, ok := n.chans[id]; ok {
			close(ch)
			delete(n.chans, id)
		}
	}
}

func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FrameID         string       `json:"frameId"`
		Secret          string       `json:"secret"`
		ClaimKeyHash    string       `json:"claimKeyHash"`
		Model           string       `json:"model"`
		Screen          store.Screen `json:"screen"`
		Version         string       `json:"version"`
		HasMotionSensor bool         `json:"hasMotionSensor"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	switch {
	case !idPattern.MatchString(body.FrameID):
		writeError(w, http.StatusBadRequest, "frameId must be 1 to 64 letters, digits, - or _")
		return
	case len(body.Secret) < 32 || len(body.Secret) > 256:
		writeError(w, http.StatusBadRequest, "secret must be 32 to 256 characters")
		return
	case len(body.ClaimKeyHash) != 64 || !hexPattern.MatchString(body.ClaimKeyHash):
		writeError(w, http.StatusBadRequest, "claimKeyHash must be a SHA-256 in hex")
		return
	case len(body.Model) > 100 || len(body.Version) > 100 ||
		body.Screen.Width < 0 || body.Screen.Height < 0 || body.Screen.Width > 16384 || body.Screen.Height > 16384:
		writeError(w, http.StatusBadRequest, "model, version or screen is out of range")
		return
	}

	claimed, err := s.store.Hello(r.Context(), store.Hello{
		ID: body.FrameID, SecretHash: hashHex(body.Secret), ClaimKeyHash: strings.ToLower(body.ClaimKeyHash),
		Model: body.Model, Screen: body.Screen, Version: body.Version, HasMotionSensor: body.HasMotionSensor,
	})
	if errors.Is(err, store.ErrUnauthorized) {
		writeError(w, http.StatusUnauthorized, "this frame id is registered with a different secret")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"claimed": claimed})
}

// state answers as soon as the frame's rev is above ?rev, or after the poll
// timeout with the current state.
func (s *Server) state(w http.ResponseWriter, r *http.Request, frameID string) {
	ctx := r.Context()
	since := int64(-1)
	if v := r.URL.Query().Get("rev"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "rev must be a number")
			return
		}
		since = n
	}

	if err := s.store.Heartbeat(ctx, frameID); err != nil {
		fail(w, err)
		return
	}

	timeout := time.NewTimer(s.cfg.PollTimeout)
	defer timeout.Stop()
poll:
	for {
		changed := s.waiters.wait(frameID)
		rev, err := s.store.FrameRev(ctx, frameID)
		if err != nil {
			fail(w, err)
			return
		}
		if rev > since {
			break
		}

		select {
		case <-changed:
		case <-timeout.C:
			break poll
		case <-ctx.Done():
			return
		}
	}

	st, err := s.store.FrameState(ctx, frameID)
	if err != nil {
		fail(w, err)
		return
	}
	if st.Claimed {
		token, code, err := s.store.GuestToken(ctx, frameID)
		if err != nil {
			fail(w, err)
			return
		}
		if token != "" {
			st.GuestURL = publicURL(r) + "/g/" + token
			st.GuestCode, st.SiteURL = code, publicURL(r)
		}
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) commandDone(w http.ResponseWriter, r *http.Request, frameID string) {
	if err := s.store.CommandDone(r.Context(), frameID, r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// framePhoto serves any photo in the frame's household: the original's
// large size, or with w and h, exactly that size.
func (s *Server) framePhoto(w http.ResponseWriter, r *http.Request, frameID string) {
	p, err := s.store.FramePhoto(r.Context(), frameID, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}

	q := r.URL.Query()
	if q.Get("w") == "" && q.Get("h") == "" {
		path, err := s.photos.Sized(p.ID, photos.LargeEdge)
		s.serveJPEG(w, r, path, err)
		return
	}

	width, err1 := strconv.Atoi(q.Get("w"))
	height, err2 := strconv.Atoi(q.Get("h"))
	if err1 != nil || err2 != nil || width < photos.MinSide || height < photos.MinSide ||
		width > photos.MaxSide || height > photos.MaxSide {
		writeError(w, http.StatusBadRequest, "w and h must both be 16 to 2048")
		return
	}
	fit := q.Get("fit")
	if fit == "" {
		fit = photos.Fill
	}
	if fit != photos.Fill && fit != photos.Contain {
		writeError(w, http.StatusBadRequest, "fit must be fill or contain")
		return
	}

	path, err := s.photos.Fitted(p.ID, width, height, fit)
	s.serveJPEG(w, r, path, err)
}

const maxEventsPerPost = 100

func (s *Server) frameEvents(w http.ResponseWriter, r *http.Request, frameID string) {
	var body struct {
		Events []struct {
			Kind    string `json:"kind"`
			At      string `json:"at"`
			Detail  string `json:"detail"`
			PhotoID string `json:"photoId"`
		} `json:"events"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	if len(body.Events) > maxEventsPerPost {
		writeError(w, http.StatusBadRequest, "send at most 100 events at a time")
		return
	}

	now := s.cfg.Now().UTC()
	var events []store.Event
	for _, e := range body.Events {
		if !kindRegexp.MatchString(e.Kind) || len(e.Detail) > 200 || len(e.PhotoID) > 64 {
			writeError(w, http.StatusBadRequest, "each event needs a kind, a short detail and photoId")
			return
		}
		// The server records online and offline itself.
		if e.Kind == "online" || e.Kind == "offline" {
			continue
		}
		at, err := time.Parse(time.RFC3339, e.At)
		if err != nil || at.After(now.Add(time.Minute)) {
			at = now
		}
		events = append(events, store.Event{Kind: e.Kind, At: at.UTC(), Detail: e.Detail, PhotoID: e.PhotoID})
	}

	if err := s.store.AddEvents(r.Context(), frameID, events); err != nil {
		fail(w, err)
		return
	}

	for _, e := range events {
		if e.Kind == "touched" || e.Kind == "moved" {
			s.pushEvent(r.Context(), frameID, e.Kind, e.Detail)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
