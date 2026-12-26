package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nathancoleman/frames/agent/internal/api"
	"github.com/nathancoleman/frames/agent/internal/clock"
	"github.com/nathancoleman/frames/agent/internal/display"
	"github.com/nathancoleman/frames/agent/internal/events"
	"github.com/nathancoleman/frames/agent/internal/provision"
	"github.com/nathancoleman/frames/agent/internal/render"
	"github.com/nathancoleman/frames/agent/internal/store"
	"github.com/nathancoleman/frames/agent/internal/touch"
	"github.com/nathancoleman/frames/agent/internal/wifi"
)

// fakeServer implements section 2 of docs/api.md.
type fakeServer struct {
	t      *testing.T
	frame  string
	secret string

	mu       sync.Mutex
	changed  chan struct{}
	state    api.State
	hellos   int
	events   []events.Event
	done     []string
	photoReq []string
	// wantW×wantH is the screen hello must report (1280×800 unless set).
	wantW, wantH int
	lastHello    api.Hello
}

var photoColors = map[string]color.RGBA{
	"p1": {200, 30, 30, 255},
	"p2": {30, 200, 30, 255},
	"p3": {30, 30, 200, 255},
}

func newFakeServer(t *testing.T, frame, secret string) *fakeServer {
	return &fakeServer{t: t, frame: frame, secret: secret, changed: make(chan struct{}), state: api.State{Rev: 1}}
}

// update changes the state and bumps rev, waking long polls.
func (s *fakeServer) update(f func(*api.State)) {
	s.mu.Lock()
	f(&s.state)
	s.state.Rev++
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

func (s *fakeServer) snapshot() (evs []events.Event, done []string, photos []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]events.Event(nil), s.events...), append([]string(nil), s.done...), append([]string(nil), s.photoReq...)
}

func (s *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/frame/v1/hello" {
		var h api.Hello
		json.NewDecoder(r.Body).Decode(&h)
		ww, wh := 1280, 800
		if s.wantW > 0 {
			ww, wh = s.wantW, s.wantH
		}
		if h.FrameID != s.frame || h.Secret != s.secret || len(h.ClaimKeyHash) != 64 || h.Screen.Width != ww || h.Screen.Height != wh || h.Version != "test" {
			s.t.Errorf("bad hello %+v", h)
		}
		s.mu.Lock()
		s.hellos++
		s.lastHello = h
		claimed := s.state.Claimed
		s.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]bool{"claimed": claimed})
		return
	}
	if r.Header.Get("Authorization") != "Frame "+s.frame+"."+s.secret {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"who are you"}`))
		return
	}
	switch {
	case r.URL.Path == "/frame/v1/state":
		rev, _ := strconv.ParseInt(r.URL.Query().Get("rev"), 10, 64)
		s.mu.Lock()
		ch := s.changed
		cur := s.state.Rev
		s.mu.Unlock()
		if cur <= rev {
			select {
			case <-ch:
			case <-time.After(500 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		s.mu.Lock()
		st := s.state
		s.mu.Unlock()
		json.NewEncoder(w).Encode(st)
	case strings.HasPrefix(r.URL.Path, "/frame/v1/commands/") && strings.HasSuffix(r.URL.Path, "/done"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/frame/v1/commands/"), "/done")
		s.mu.Lock()
		s.done = append(s.done, id)
		var left []api.Command
		for _, c := range s.state.Commands {
			if c.ID != id {
				left = append(left, c)
			}
		}
		s.state.Commands = left
		s.mu.Unlock()
		w.WriteHeader(204)
	case strings.HasPrefix(r.URL.Path, "/frame/v1/photos/"):
		id := strings.TrimPrefix(r.URL.Path, "/frame/v1/photos/")
		q := r.URL.Query()
		wd, _ := strconv.Atoi(q.Get("w"))
		ht, _ := strconv.Atoi(q.Get("h"))
		s.mu.Lock()
		s.photoReq = append(s.photoReq, fmt.Sprintf("%s %dx%d %s", id, wd, ht, q.Get("fit")))
		s.mu.Unlock()
		col, ok := photoColors[id]
		if !ok || wd <= 0 || ht <= 0 || wd > 2048 || ht > 2048 {
			w.WriteHeader(404)
			return
		}
		img := image.NewRGBA(image.Rect(0, 0, wd, ht))
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = col.R, col.G, col.B, 255
		}
		var buf bytes.Buffer
		jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(buf.Bytes())
	case r.URL.Path == "/frame/v1/events" && r.Method == "POST":
		var body struct {
			Events []events.Event `json:"events"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		s.events = append(s.events, body.Events...)
		s.mu.Unlock()
		w.WriteHeader(204)
	default:
		w.WriteHeader(404)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func centreColor(d *display.Memory) color.RGBA {
	img, _ := d.Last()
	if img == nil {
		return color.RGBA{}
	}
	b := img.Bounds()
	r, g, bl, a := img.At(b.Dx()/2, b.Dy()/2).RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8), uint8(a >> 8)}
}

func near(a, b color.RGBA) bool {
	d := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return d(a.R, b.R) < 12 && d(a.G, b.G) < 12 && d(a.B, b.B) < 12
}

// photoOf returns the photo id in a screen signature like "photo:p1|caption@0".
func photoOf(sig string) string {
	sig = strings.TrimPrefix(sig, "photo:")
	if i := strings.IndexAny(sig, "|@"); i >= 0 {
		sig = sig[:i]
	}
	return sig
}

// whiteIn counts near-white pixels (caption text) in r of the last frame.
func whiteIn(d *display.Memory, r image.Rectangle) int {
	img, _ := d.Last()
	if img == nil {
		return 0
	}
	n := 0
	r = r.Intersect(img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			if cr > 0xf000 && cg > 0xf000 && cb > 0xf000 {
				n++
			}
		}
	}
	return n
}

func hasEvent(evs []events.Event, kind, detail, photo string) bool {
	for _, e := range evs {
		if e.Kind == kind && (detail == "" || e.Detail == detail) && (photo == "" || e.PhotoID == photo) {
			return true
		}
	}
	return false
}

func TestIntegration(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(dir)
	id, _, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	st.SaveWiFi(store.WiFiCreds{SSID: "Coleman Home", Password: "password1"})
	cache, _ := store.OpenCache(filepath.Join(dir, "cache"), 50<<20)

	fs := newFakeServer(t, id.FrameID, id.Secret)
	srv := httptest.NewServer(fs)
	defer srv.Close()
	client, err := api.New(srv.URL, id.FrameID, id.Secret, "")
	if err != nil {
		t.Fatal(err)
	}

	disp := display.NewMemory(1280, 800)
	contacts := make(chan touch.Contact, 8)
	prov := provision.New(provision.DefaultConfig(), wifi.NewFake(), st, clock.Real{}, nil, t.Logf)
	a := New(Config{
		Identity: id, Store: st, Cache: cache, Display: disp, Contacts: contacts,
		Prov: prov, API: client, Events: events.Open(filepath.Join(dir, "events.json"), 200),
		Model: "test", Version: "test", HotspotSSID: id.HotspotSSID(), HotspotPass: "abcd2345",
		Logf: t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)

	// hello → unclaimed screen.
	waitFor(t, "unclaimed screen", func() bool { return strings.HasPrefix(a.Screen(), "unclaimed") })

	// Claimed with a playlist → the first photo, downloaded at the display size.
	fs.update(func(s *api.State) {
		s.Claimed, s.Name, s.Orientation, s.IntervalSeconds = true, "Kitchen", "landscape", 3600
		s.Playlist = []api.Item{{PhotoID: "p1", AlbumID: "a"}, {PhotoID: "p2", AlbumID: "a"}, {PhotoID: "p3", AlbumID: "a"}}
	})
	waitFor(t, "a photo", func() bool { return strings.HasPrefix(a.Screen(), "photo:") })
	first := photoOf(a.Screen())
	if !near(centreColor(disp), photoColors[first]) {
		t.Fatalf("display shows %v, want %s's %v", centreColor(disp), first, photoColors[first])
	}
	_, _, photos := fs.snapshot()
	if len(photos) == 0 || !strings.HasSuffix(photos[0], " 1280x800 fill") {
		t.Fatalf("photo requests %v", photos)
	}
	waitFor(t, "prefetch", func() bool { _, _, p := fs.snapshot(); return len(p) >= 3 })
	waitFor(t, "showing event", func() bool { e, _, _ := fs.snapshot(); return hasEvent(e, "showing", "", first) })

	// A tap brings up the controls without moving; Next on them → next photo and touched(next).
	shown := func() string { return photoOf(a.Screen()) }
	tapAt := func(x, y int) {
		contacts <- touch.Contact{Down: true, X: x, Y: y, Time: time.Now()}
		contacts <- touch.Contact{Down: false, X: x, Y: y, Time: time.Now().Add(80 * time.Millisecond)}
	}
	tapAt(640, 400)
	waitFor(t, "controls", func() bool { return strings.Contains(a.Screen(), "|controls:") })
	waitFor(t, "touched tap", func() bool { e, _, _ := fs.snapshot(); return hasEvent(e, "touched", "tap", "") })
	if shown() != first {
		t.Fatal("opening the controls moved the slideshow")
	}
	nextBtn, _ := render.ControlRect(1280, 800, render.ControlsState{}, "next")
	c := nextBtn.Min.Add(nextBtn.Size().Div(2))
	tapAt(c.X, c.Y)
	waitFor(t, "touched next", func() bool { e, _, _ := fs.snapshot(); return hasEvent(e, "touched", "next", "") })
	waitFor(t, "next photo", func() bool { return shown() != first && strings.HasPrefix(a.Screen(), "photo:") })
	second := shown()
	// A tap on empty space puts the controls away and shows the photo plainly.
	tapAt(640, 160)
	waitFor(t, "controls away", func() bool { return !strings.Contains(a.Screen(), "|controls:") })
	if shown() != second {
		t.Fatal("closing the controls moved the slideshow")
	}
	if !near(centreColor(disp), photoColors[second]) {
		t.Fatalf("after next: %v, want %v", centreColor(disp), photoColors[second])
	}

	// Command next from the app → acts, then done is posted.
	fs.update(func(s *api.State) { s.Commands = []api.Command{{ID: "c1", Action: "next"}} })
	waitFor(t, "done c1", func() bool { _, d, _ := fs.snapshot(); return len(d) == 1 && d[0] == "c1" })
	waitFor(t, "third photo", func() bool { return shown() != second && strings.HasPrefix(a.Screen(), "photo:") })

	// Sleep command → backlight off and a slept event; a touch wakes it.
	fs.update(func(s *api.State) { s.Commands = []api.Command{{ID: "c2", Action: "sleep"}} })
	waitFor(t, "asleep", func() bool { return strings.HasPrefix(a.Screen(), "asleep") && !disp.On() })
	contacts <- touch.Contact{Down: true, X: 10, Y: 10, Time: time.Now()}
	contacts <- touch.Contact{Down: false, X: 10, Y: 10, Time: time.Now().Add(50 * time.Millisecond)}
	waitFor(t, "woke", func() bool { return disp.On() && strings.HasPrefix(a.Screen(), "photo:") })
	waitFor(t, "wake events", func() bool {
		e, _, _ := fs.snapshot()
		return hasEvent(e, "slept", "", "") && hasEvent(e, "woke", "", "") && hasEvent(e, "touched", "wake", "")
	})

	// Captions: drawn over the cached photo at show time, so an edit redraws without a new
	// download; the toggles hide them.
	cur := shown()
	_, _, before := fs.snapshot()
	str := func(v string) *string { return &v }
	fs.update(func(s *api.State) {
		for i := range s.Playlist {
			if s.Playlist[i].PhotoID == cur {
				s.Playlist[i].Caption, s.Playlist[i].Location, s.Playlist[i].CaptionPosition = str("Grandma's 90th birthday"), str("Pismo Beach, California"), "topLeft"
			}
		}
	})
	waitFor(t, "caption drawn", func() bool {
		return strings.Contains(a.Screen(), "|") && whiteIn(disp, image.Rect(0, 0, 640, 200)) > 100
	})
	if photoOf(a.Screen()) != cur || whiteIn(disp, image.Rect(0, 400, 1280, 800)) != 0 {
		t.Fatalf("caption on the wrong photo or side: %s", a.Screen())
	}
	if !near(centreColor(disp), photoColors[cur]) {
		t.Fatal("caption covered the photo")
	}
	fs.update(func(s *api.State) { f := false; s.ShowCaptions, s.ShowLocation = &f, &f })
	waitFor(t, "captions hidden", func() bool {
		return !strings.Contains(a.Screen(), "|") && whiteIn(disp, image.Rect(0, 0, 1280, 800)) == 0
	})
	if _, _, after := fs.snapshot(); len(after) != len(before) {
		t.Fatalf("caption edits downloaded photos again: %v", after[len(before):])
	}

	// Removed from the household → cache wiped, claim screen again.
	if cache.Len() == 0 {
		t.Fatal("cache empty before removal")
	}
	fs.update(func(s *api.State) { s.Claimed, s.Playlist, s.Commands = false, nil, nil })
	waitFor(t, "claim screen", func() bool { return strings.HasPrefix(a.Screen(), "unclaimed") })
	if cache.Len() != 0 {
		t.Fatalf("cache has %d photos after removal", cache.Len())
	}
}

// Holding 10 s anywhere shows the reset screen; Reset forgets the Wi-Fi and goes to setup.
func TestHoldToReset(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(dir)
	id, _, _ := st.LoadIdentity()
	st.SaveWiFi(store.WiFiCreds{SSID: "Coleman Home", Password: "password1"})
	cache, _ := store.OpenCache(filepath.Join(dir, "cache"), 1<<20)
	fs := newFakeServer(t, id.FrameID, id.Secret)
	srv := httptest.NewServer(fs)
	defer srv.Close()
	client, _ := api.New(srv.URL, id.FrameID, id.Secret, "")
	disp := display.NewMemory(1280, 800)
	contacts := make(chan touch.Contact, 8)
	w := wifi.NewFake()
	prov := provision.New(provision.DefaultConfig(), w, st, clock.Real{}, nil, t.Logf)
	a := New(Config{
		Identity: id, Store: st, Cache: cache, Display: disp, Contacts: contacts,
		Prov: prov, API: client, Events: events.Open(filepath.Join(dir, "events.json"), 200),
		Model: "test", Version: "test", HotspotSSID: id.HotspotSSID(), HotspotPass: "abcd2345",
		HoldFor: 300 * time.Millisecond, Logf: t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)
	waitFor(t, "unclaimed", func() bool { return strings.HasPrefix(a.Screen(), "unclaimed") })

	hold := func() {
		contacts <- touch.Contact{Down: true, X: 640, Y: 400, Time: time.Now()}
		waitFor(t, "reset screen", func() bool { return strings.HasPrefix(a.Screen(), "reset") })
		contacts <- touch.Contact{Down: false, X: 640, Y: 400, Time: time.Now()}
	}
	tap := func(x int) {
		contacts <- touch.Contact{Down: true, X: x, Y: 600, Time: time.Now()}
		contacts <- touch.Contact{Down: false, X: x, Y: 600, Time: time.Now().Add(50 * time.Millisecond)}
	}
	// Cancel (left half) goes back.
	hold()
	tap(200)
	waitFor(t, "cancelled", func() bool { return strings.HasPrefix(a.Screen(), "unclaimed") })
	if st.LoadWiFi() == nil {
		t.Fatal("cancel forgot the Wi-Fi")
	}
	// Reset (right half) forgets and shows setup with the hotspot up.
	hold()
	tap(1000)
	waitFor(t, "setup", func() bool { return strings.HasPrefix(a.Screen(), "setup") })
	if st.LoadWiFi() != nil || !w.Hotspot() {
		t.Fatal("reset didn't forget the Wi-Fi or start the hotspot")
	}
}

// Touch zones: left third previous, right third next, middle tap.
func TestControlsPortrait(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(dir)
	id, _, _ := st.LoadIdentity()
	cache, _ := store.OpenCache(filepath.Join(dir, "cache"), 1<<20)
	q := events.Open(filepath.Join(dir, "events.json"), 200)
	a := New(Config{Identity: id, Store: st, Cache: cache, Display: display.NewMemory(1280, 800), Prov: provision.New(provision.DefaultConfig(), wifi.NewFake(), st, clock.Real{}, nil, t.Logf), Events: q, Logf: t.Logf})
	claimed := true
	a.claimed = &claimed
	a.prov = provision.Status{Mode: provision.Online}
	a.state = &api.State{Claimed: true, Orientation: "portrait"}
	a.show.Shuffle = false
	a.show.SetPlaylist([]string{"a", "b", "c"}, time.Now())
	// Portrait on a landscape panel: buttons are found in the logical (portrait) layout and
	// tapped at the matching panel point.
	r := a.rotation()
	lw, lh := a.logicalSize(r)
	tap := func(action string) {
		t.Helper()
		rect, ok := render.ControlRect(lw, lh, a.controlsState(lw, lh, time.Now()), action)
		if !ok {
			t.Fatalf("no %s control", action)
		}
		c := rect.Min.Add(rect.Size().Div(2))
		px, py := r.ToPanel(c.X, c.Y, lw, lh)
		a.onGesture(touch.Event{Kind: touch.Tap, X: px, Y: py})
	}
	a.onGesture(touch.Event{Kind: touch.Tap, X: 640, Y: 400}) // opens the controls
	if a.controlsUntil.IsZero() || a.show.Current() != "a" {
		t.Fatalf("controls %v, photo %s", a.controlsUntil, a.show.Current())
	}
	tap("previous")
	if a.show.Current() != "c" {
		t.Fatalf("got %s, want previous (c)", a.show.Current())
	}
	tap("next")
	if a.show.Current() != "a" {
		t.Fatalf("got %s, want next (a)", a.show.Current())
	}
	tap("pause")
	if !a.show.Paused() {
		t.Fatal("pause didn't hold the slideshow")
	}
	tap("every:300")
	if a.show.Interval != 5*time.Minute {
		t.Fatalf("interval %s", a.show.Interval)
	}
	evs := q.Snapshot()
	var got []string
	for _, e := range evs {
		got = append(got, e.Detail)
	}
	if strings.Join(got, ",") != "tap,previous,next,,pause,every:300" { // "" is the paused event
		t.Fatalf("events %v", got)
	}
}

// TV mode (Android TV): online at once without Wi-Fi, no setup API, the no-hotspot QR on the
// unclaimed screen, no Wi-Fi reset, and the same slideshow at the TV's size.
func TestTVMode(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(dir)
	id, _, _ := st.LoadIdentity()
	cache, _ := store.OpenCache(filepath.Join(dir, "cache"), 50<<20)
	fs := newFakeServer(t, id.FrameID, id.Secret)
	fs.wantW, fs.wantH = 1920, 1080
	srv := httptest.NewServer(fs)
	defer srv.Close()
	client, _ := api.New(srv.URL, id.FrameID, id.Secret, "")
	disp := display.NewMemory(1920, 1080)
	contacts := make(chan touch.Contact, 8)
	pcfg := provision.DefaultConfig()
	pcfg.Managed = true
	// eagerClock runs Start's AfterFunc(0) before Start returns, so the machine is online
	// before Run first looks: the agent must still notice and say hello.
	prov := provision.New(pcfg, nil, st, eagerClock{}, nil, t.Logf)
	a := New(Config{
		Identity: id, Store: st, Cache: cache, Display: disp, Contacts: contacts,
		Prov: prov, API: client, Events: events.Open(filepath.Join(dir, "events.json"), 200),
		Model: "Android TV (TCL Smart TV Pro)", Version: "test", TV: true,
		HoldFor: 200 * time.Millisecond, Logf: t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)

	waitFor(t, "unclaimed screen", func() bool { return strings.HasPrefix(a.Screen(), "unclaimed") })
	fs.mu.Lock()
	h := fs.lastHello
	fs.mu.Unlock()
	if h.Model != "Android TV (TCL Smart TV Pro)" || h.HasMotionSensor {
		t.Fatalf("hello %+v", h)
	}
	want := "frames://setup?id=" + id.FrameID + "&key=" + id.ClaimKey
	if got := a.setupQR(false); got != want {
		t.Fatalf("QR %q, want %q", got, want)
	}
	if a.setupSrv != nil {
		t.Fatal("setup API is up")
	}
	// A 10 s hold does nothing on a TV.
	contacts <- touch.Contact{Down: true, X: 960, Y: 540, Time: time.Now()}
	time.Sleep(600 * time.Millisecond)
	contacts <- touch.Contact{Down: false, X: 960, Y: 540, Time: time.Now()}
	time.Sleep(100 * time.Millisecond)
	if !strings.HasPrefix(a.Screen(), "unclaimed") {
		t.Fatalf("hold showed %s", a.Screen())
	}

	fs.update(func(s *api.State) {
		s.Claimed, s.Name, s.Orientation, s.IntervalSeconds = true, "Living room", "landscape", 3600
		s.Playlist = []api.Item{{PhotoID: "p1", AlbumID: "a"}, {PhotoID: "p2", AlbumID: "a"}}
	})
	waitFor(t, "a photo", func() bool { return strings.HasPrefix(a.Screen(), "photo:") })
	if _, _, photos := fs.snapshot(); !strings.HasSuffix(photos[0], " 1920x1080 fill") {
		t.Fatalf("photo requests %v", photos)
	}
	first := photoOf(a.Screen())
	// Right third (what DPAD_RIGHT sends) → next.
	contacts <- touch.Contact{Down: true, X: 1600, Y: 540, Time: time.Now()}
	contacts <- touch.Contact{Down: false, X: 1600, Y: 540, Time: time.Now().Add(50 * time.Millisecond)}
	waitFor(t, "touched next", func() bool { e, _, _ := fs.snapshot(); return hasEvent(e, "touched", "next", "") })
	waitFor(t, "next photo", func() bool { return photoOf(a.Screen()) != first && strings.HasPrefix(a.Screen(), "photo:") })

	// Removed → the TV claim screen again.
	fs.update(func(s *api.State) { s.Claimed, s.Playlist = false, nil })
	waitFor(t, "claim screen", func() bool { return strings.HasPrefix(a.Screen(), "unclaimed") })
}

// eagerClock is the real clock, except that a zero-delay AfterFunc runs before it returns.
type eagerClock struct{ clock.Real }

type doneTimer struct{}

func (doneTimer) Stop() bool { return false }

func (c eagerClock) AfterFunc(d time.Duration, f func()) clock.Timer {
	if d <= 0 {
		f()
		return doneTimer{}
	}
	return c.Real.AfterFunc(d, f)
}

func TestWiFiCode(t *testing.T) {
	cases := map[[2]string]string{
		{"Frame-OAUT", "abcd2345"}: "WIFI:T:WPA;S:Frame-OAUT;P:abcd2345;;",
		{`a;b,c:d"e\f`, "p;w"}:     `WIFI:T:WPA;S:a\;b\,c\:d\"e\\f;P:p\;w;;`,
	}
	for in, want := range cases {
		if got := WiFiCode(in[0], in[1]); got != want {
			t.Errorf("WiFiCode(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}
