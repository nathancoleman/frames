package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nathancoleman/frames/server/internal/apns"
	"github.com/nathancoleman/frames/server/internal/apple"
	"github.com/nathancoleman/frames/server/internal/apple/appletest"
	"github.com/nathancoleman/frames/server/internal/photos"
	"github.com/nathancoleman/frames/server/internal/store"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type sent struct {
	Device apns.Device
	apns.Notification
}

type fakePusher struct {
	mu   sync.Mutex
	sent []sent
	bad  map[string]bool
}

func (p *fakePusher) Push(_ context.Context, d apns.Device, n apns.Notification) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bad[d.Token] {
		return apns.ErrBadDevice
	}
	p.sent = append(p.sent, sent{d, n})
	return nil
}

func (p *fakePusher) take() []sent {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.sent
	p.sent = nil
	return out
}

type harness struct {
	t      *testing.T
	srv    *Server
	http   *httptest.Server
	store  *store.Store
	clock  *clock
	pusher *fakePusher
	issuer *appletest.Issuer
}

type option func(*Config)

func newHarness(t *testing.T, opts ...option) *harness {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(t.Context(), filepath.Join(dir, "frames.db"))
	require.NoError(t, err)
	t.Cleanup(func() { st.Close() })
	ph, err := photos.New(filepath.Join(dir, "photos"))
	require.NoError(t, err)

	issuer := appletest.NewIssuer(t)
	verifier := apple.NewVerifier("com.nathancoleman.frames")
	verifier.JWKSURL = issuer.URL

	c := &clock{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	pusher := &fakePusher{bad: map[string]bool{}}
	cfg := Config{
		Dev:         true,
		AllowedSubs: []string{"nathan-sub", "katherine-sub"},
		Verifier:    verifier,
		Pusher:      pusher,
		Now:         c.Now,
		PollTimeout: 5 * time.Second,
		ReleasesDir: filepath.Join(dir, "releases"),
	}
	for _, o := range opts {
		o(&cfg)
	}

	srv := New(st, ph, cfg)
	h := &harness{t: t, srv: srv, store: st, clock: c, pusher: pusher, issuer: issuer}
	h.http = httptest.NewServer(srv)
	t.Cleanup(h.http.Close)
	t.Cleanup(srv.WaitForPushes)
	return h
}

type resp struct {
	status int
	body   []byte
	header http.Header
}

func (r resp) decode(t *testing.T, v any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(r.body, v), string(r.body))
}

func (r resp) errorMessage() string {
	var e struct{ Error string }
	json.Unmarshal(r.body, &e)
	return e.Error
}

// do sends a request. body is JSON unless it's []byte; headers come in
// name, value pairs.
func (h *harness) do(method, path, auth string, body any, headers ...string) resp {
	h.t.Helper()
	var reader io.Reader
	contentType := ""
	switch b := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(b)
		contentType = "image/jpeg"
	case string:
		reader = bytes.NewReader([]byte(b))
		contentType = "application/json"
	default:
		data, err := json.Marshal(b)
		require.NoError(h.t, err)
		reader = bytes.NewReader(data)
		contentType = "application/json"
	}

	req, err := http.NewRequest(method, h.http.URL+path, reader)
	require.NoError(h.t, err)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}

	res, err := h.http.Client().Do(req)
	require.NoError(h.t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	require.NoError(h.t, err)
	return resp{status: res.StatusCode, body: data, header: res.Header}
}

type signedIn struct {
	auth      string
	user      store.User
	household store.Household
}

// signIn uses the dev route.
func (h *harness) signIn(sub, name string) signedIn {
	h.t.Helper()
	r := h.do("POST", "/api/auth/dev", "", map[string]string{"sub": sub, "name": name})
	require.Equal(h.t, http.StatusOK, r.status, string(r.body))
	var out signInResponse
	r.decode(h.t, &out)
	return signedIn{auth: "Bearer " + out.Token, user: out.User, household: out.Household}
}

// stranger signs in someone in a second household.
func (h *harness) stranger() signedIn {
	h.t.Helper()
	s := h.signIn("stranger", "Stranger")
	other, err := h.store.NewHousehold(h.t.Context(), "Elsewhere")
	require.NoError(h.t, err)
	require.NoError(h.t, h.store.MoveUser(h.t.Context(), s.user.ID, other.ID))
	s.household = other
	return s
}

type testFrame struct {
	id, secret, claimKey string
}

func (f testFrame) auth() string { return "Frame " + f.id + "." + f.secret }

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func newTestFrame() testFrame {
	return testFrame{id: "frame-" + randomHex(4), secret: randomHex(32), claimKey: "CLAIM" + randomHex(8)}
}

func (h *harness) hello(f testFrame, motion bool) resp {
	h.t.Helper()
	sum := sha256.Sum256([]byte(f.claimKey))
	return h.do("POST", "/frame/v1/hello", "", map[string]any{
		"frameId": f.id, "secret": f.secret, "claimKeyHash": hex.EncodeToString(sum[:]),
		"model": "Test 10", "screen": map[string]int{"width": 1280, "height": 800},
		"version": "1.0", "hasMotionSensor": motion,
	})
}

// claimedFrame says hello and claims the frame for u.
func (h *harness) claimedFrame(u signedIn, name string) testFrame {
	h.t.Helper()
	f := newTestFrame()
	require.Equal(h.t, http.StatusOK, h.hello(f, false).status)
	r := h.do("POST", "/api/frames/claim", u.auth, map[string]string{
		"frameId": f.id, "claimKey": f.claimKey, "name": name, "orientation": "landscape"})
	require.Equal(h.t, http.StatusCreated, r.status, string(r.body))
	return f
}

func (h *harness) album(u signedIn, name, kind, sourceID string) store.Album {
	h.t.Helper()
	r := h.do("POST", "/api/albums", u.auth, map[string]string{"name": name, "kind": kind, "sourceId": sourceID})
	require.Equal(h.t, http.StatusCreated, r.status, string(r.body))
	var a store.Album
	r.decode(h.t, &a)
	return a
}

func (h *harness) upload(u signedIn, albumID string, data []byte, headers ...string) (store.Photo, int) {
	h.t.Helper()
	r := h.do("POST", "/api/albums/"+albumID+"/photos", u.auth, data, headers...)
	require.Contains(h.t, []int{http.StatusOK, http.StatusCreated}, r.status, string(r.body))
	var p store.Photo
	r.decode(h.t, &p)
	return p, r.status
}

func (h *harness) state(f testFrame, rev int64) store.FrameState {
	h.t.Helper()
	r := h.do("GET", "/frame/v1/state?rev="+itoa(rev), f.auth(), nil)
	require.Equal(h.t, http.StatusOK, r.status, string(r.body))
	var st store.FrameState
	r.decode(h.t, &st)
	return st
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

var jpegSeed byte

// testJPEG makes a distinct JPEG each call.
func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	jpegSeed++
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x) ^ jpegSeed, uint8(y), jpegSeed, 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, nil))
	return buf.Bytes()
}
