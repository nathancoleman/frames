// Package agent ties the frame together: Wi-Fi provisioning, the server connection, the
// slideshow, touch and the screen. One goroutine (Run's loop) owns all screen state; the
// network work happens in helper goroutines that report back over channels.
package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nathancoleman/frames/agent/internal/api"
	"github.com/nathancoleman/frames/agent/internal/display"
	"github.com/nathancoleman/frames/agent/internal/events"
	"github.com/nathancoleman/frames/agent/internal/geom"
	"github.com/nathancoleman/frames/agent/internal/motion"
	"github.com/nathancoleman/frames/agent/internal/provision"
	"github.com/nathancoleman/frames/agent/internal/render"
	"github.com/nathancoleman/frames/agent/internal/setupapi"
	"github.com/nathancoleman/frames/agent/internal/slideshow"
	"github.com/nathancoleman/frames/agent/internal/store"
	"github.com/nathancoleman/frames/agent/internal/touch"
)

type Config struct {
	Identity store.Identity
	Store    *store.Store
	Cache    *store.Cache
	Display  display.Display
	// Contacts are finger presses in display coordinates (evdev or the dev preview).
	Contacts <-chan touch.Contact
	// Motion is nil when the frame has no accelerometer.
	Motion motion.Sensor
	Prov   *provision.Machine
	API    *api.Client
	Events *events.Queue

	Model, Version string
	Loc            *time.Location
	Shuffle        bool
	// PortraitRotation turns content for portrait on a landscape display (90 or 270).
	PortraitRotation geom.Rotation
	Crossfade        bool
	// SetupAddr is where the setup API listens while in setup (":8080").
	SetupAddr string
	// PortalAddr is where the no-app setup page listens while in setup (":80", where phones'
	// captive-network checks land).
	PortalAddr  string
	HotspotSSID string
	HotspotPass string
	// SyncTime sets the clock before talking TLS; nil skips it.
	SyncTime func(context.Context) error
	// HoldFor is the press that opens the Wi-Fi reset screen (10 s).
	HoldFor time.Duration
	// TV is a device that is already online with its network run by the OS (Android TV, with
	// a managed provision.Machine): the unclaimed screen shows the no-hotspot QR code, and
	// there is no Wi-Fi reset screen.
	TV   bool
	Logf func(string, ...any)
}

type stateMsg struct {
	hello *bool // set for a hello reply
	state *api.State
}

type photoMsg struct {
	key string
	id  string
	err error
}

type dlReq struct {
	ids  []string
	fits []string // "fill" or "contain", per id
	w, h int
}

type Agent struct {
	cfg Config

	stateCh chan stateMsg
	photoCh chan photoMsg
	dlCh    chan dlReq
	doneCh  chan string
	gestCh  chan touch.Event

	// loop-owned state
	prov       provision.Status
	pollCancel context.CancelFunc
	setupSrv   *http.Server
	portalSrv  *http.Server
	claimed    *bool
	state      *api.State
	lastAwake  *bool
	show       *slideshow.Slideshow
	resetUntil time.Time
	standing   string // last way of standing reported to the server ("landscape"/"portrait")
	// The touch controls: up until controlsUntil, with a short toast after an action, and the
	// fit chosen there for a photo until the server's state agrees.
	controlsUntil time.Time
	toast         string
	toastUntil    time.Time
	fitOverride   map[string]string
	quiet         atomic.Bool // asleep or the small hours: a good time to restart for an update
	executed      map[string]bool
	shownPhoto    string
	curImg        *image.RGBA // logical image on screen, for crossfades
	slow          bool
	power         bool
	lastRot       geom.Rotation
	failedPhotos  map[string]time.Time

	mu     sync.Mutex
	screen string
}

func New(cfg Config) *Agent {
	if cfg.HoldFor == 0 {
		cfg.HoldFor = 10 * time.Second
	}
	if cfg.PortraitRotation == 0 {
		cfg.PortraitRotation = 90
	}
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	return &Agent{
		cfg:          cfg,
		stateCh:      make(chan stateMsg, 8),
		photoCh:      make(chan photoMsg, 16),
		dlCh:         make(chan dlReq, 1),
		doneCh:       make(chan string, 16),
		gestCh:       make(chan touch.Event, 8),
		show:         slideshow.New(cfg.Shuffle, cfg.Loc, time.Now().UnixNano()),
		executed:     map[string]bool{},
		power:        true,
		failedPhotos: map[string]time.Time{},
	}
}

func (a *Agent) logf(f string, args ...any) { a.cfg.Logf(f, args...) }

// Screen names what is on screen now, e.g. "setup", "unclaimed", "photo:p1", for tests and logs.
func (a *Agent) Screen() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.screen
}

// Run runs the frame until ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	// The last state from the server, so a claimed frame shows photos before it's online.
	var saved api.State
	if err := a.cfg.Store.ReadJSON("state.json", &saved); err == nil {
		saved.Commands = nil
		a.applyState(&saved, false)
	}
	if a.cfg.Contacts != nil {
		g := touch.NewGestures()
		g.HoldFor = a.cfg.HoldFor
		go runGestures(ctx, g, a.cfg.Contacts, a.gestCh)
	}
	go a.downloader(ctx)
	// Take the status before Start: a machine that goes online at once (managed, on a TV)
	// could otherwise change mode before we look, and the change would never reach
	// onProvChange.
	a.prov = a.cfg.Prov.Status()
	a.cfg.Prov.Start()

	var moved <-chan struct{}
	if a.cfg.Motion != nil {
		moved = a.cfg.Motion.Moved()
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	a.render()
	for {
		select {
		case <-ctx.Done():
			a.stopPoller()
			a.stopSetupServer()
			a.cfg.Events.Save()
			return ctx.Err()
		case <-a.cfg.Prov.Changes():
			a.onProvChange(ctx)
		case m := <-a.stateCh:
			a.onState(m)
		case p := <-a.photoCh:
			a.onPhoto(p)
		case g := <-a.gestCh:
			a.onGesture(g)
		case <-moved:
			if a.isClaimed() {
				a.cfg.Events.Add(events.New("moved", "", "", time.Now()))
			}
		case id := <-a.doneCh:
			delete(a.executed, id) // posting done failed; let the next state retry it
		case now := <-tick.C:
			a.onTick(now)
			a.onProvChange(ctx)
		}
		a.render()
	}
}

func runGestures(ctx context.Context, g *touch.Gestures, in <-chan touch.Contact, out chan<- touch.Event) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	emit := func(e touch.Event, ok bool) {
		if ok {
			select {
			case out <- e:
			case <-ctx.Done():
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case c, ok := <-in:
			if !ok {
				return
			}
			if c.Time.IsZero() {
				c.Time = time.Now()
			}
			emit(g.Feed(c))
		case now := <-t.C:
			emit(g.Tick(now))
		}
	}
}

func (a *Agent) isClaimed() bool { return a.claimed != nil && *a.claimed }

// ---- provisioning and the server connection ----

func (a *Agent) onProvChange(ctx context.Context) {
	prev := a.prov.Mode
	a.prov = a.cfg.Prov.Status()
	if a.prov.Mode == prev {
		return
	}
	a.logf("mode %s -> %s %s", prev, a.prov.Mode, a.prov.LastError)
	switch a.prov.Mode {
	case provision.Online:
		a.stopSetupServer()
		a.startPoller(ctx)
	case provision.Setup, provision.Connecting:
		a.stopPoller()
		a.startSetupServer()
	default:
		a.stopPoller()
	}
}

func (a *Agent) startSetupServer() {
	if a.setupSrv != nil || a.cfg.SetupAddr == "" {
		return
	}
	w, h := a.cfg.Display.Size()
	info := func() setupapi.Info {
		return setupapi.Info{FrameID: a.cfg.Identity.FrameID, Model: a.cfg.Model, Screen: setupapi.Screen{Width: w, Height: h}}
	}
	ln, err := net.Listen("tcp", a.cfg.SetupAddr)
	if err != nil {
		a.logf("setup API: %v", err)
		return
	}
	a.setupSrv = &http.Server{Handler: setupapi.Handler(a.cfg.Identity.ClaimKey, info, a.cfg.Prov), ReadHeaderTimeout: 10 * time.Second}
	go a.setupSrv.Serve(ln)
	a.logf("setup API on %s", ln.Addr())

	if a.cfg.PortalAddr == "" {
		return
	}
	pln, err := net.Listen("tcp", a.cfg.PortalAddr)
	if err != nil {
		a.logf("setup page: %v", err)
		return
	}
	a.portalSrv = &http.Server{Handler: setupapi.Portal(a.cfg.Identity.ClaimKey, info, a.cfg.Prov), ReadHeaderTimeout: 10 * time.Second}
	go a.portalSrv.Serve(pln)
	a.logf("setup page on %s", pln.Addr())
}

func (a *Agent) stopSetupServer() {
	if a.setupSrv != nil {
		a.setupSrv.Close()
		a.setupSrv = nil
	}
	if a.portalSrv != nil {
		a.portalSrv.Close()
		a.portalSrv = nil
	}
}

func (a *Agent) stopPoller() {
	if a.pollCancel != nil {
		a.pollCancel()
		a.pollCancel = nil
	}
}

func (a *Agent) startPoller(ctx context.Context) {
	a.stopPoller()
	pctx, cancel := context.WithCancel(ctx)
	a.pollCancel = cancel
	w, h := a.cfg.Display.Size()
	hello := api.Hello{
		FrameID: a.cfg.Identity.FrameID, Secret: a.cfg.Identity.Secret, ClaimKeyHash: a.cfg.Identity.ClaimKeyHash(),
		Model: a.cfg.Model, Screen: api.Screen{Width: w, Height: h}, Version: a.cfg.Version, HasMotionSensor: a.cfg.Motion != nil,
	}
	go a.poll(pctx, hello)
	go a.flushEvents(pctx)
}

// backoff is exponential with jitter, 1 s to 5 min.
type backoff struct{ n int }

func (b *backoff) next() time.Duration {
	d := time.Second << min(b.n, 9)
	if d > 5*time.Minute {
		d = 5 * time.Minute
	}
	b.n++
	return d/2 + time.Duration(rand.Int63n(int64(d)))
}

func (b *backoff) reset() { b.n = 0 }

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (a *Agent) poll(ctx context.Context, hello api.Hello) {
	if a.cfg.SyncTime != nil {
		if err := a.cfg.SyncTime(ctx); err != nil {
			a.logf("time: %v", err)
		}
		go func() {
			for sleepCtx(ctx, 12*time.Hour) {
				if err := a.cfg.SyncTime(ctx); err != nil {
					a.logf("time: %v", err)
				}
			}
		}()
	}
	var bo backoff
	for {
		var claimed bool
		for {
			var err error
			claimed, err = a.cfg.API.Hello(ctx, hello)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return
			}
			d := bo.next()
			a.logf("hello: %v (retry in %s)", err, d.Round(time.Second))
			if !sleepCtx(ctx, d) {
				return
			}
		}
		bo.reset()
		select {
		case a.stateCh <- stateMsg{hello: &claimed}:
		case <-ctx.Done():
			return
		}
		var rev int64
		for {
			st, err := a.cfg.API.State(ctx, rev)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				d := bo.next()
				a.logf("state: %v (retry in %s)", err, d.Round(time.Second))
				if !sleepCtx(ctx, d) {
					return
				}
				if api.IsStatus(err, 401) || api.IsStatus(err, 404) {
					break // say hello again
				}
				continue
			}
			bo.reset()
			rev = st.Rev
			select {
			case a.stateCh <- stateMsg{state: &st}:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (a *Agent) flushEvents(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	var bo backoff
	for {
		if a.cfg.Events.Len() > 0 {
			err := a.cfg.Events.Flush(func(evs []events.Event) error { return a.cfg.API.Events(ctx, evs) })
			if err != nil && ctx.Err() == nil {
				d := bo.next()
				a.logf("events: %v (retry in %s)", err, d.Round(time.Second))
				if !sleepCtx(ctx, d) {
					return
				}
				continue
			}
			bo.reset()
		}
		select {
		case <-ctx.Done():
			return
		case <-a.cfg.Events.Notify():
		case <-t.C:
		}
	}
}

func (a *Agent) onState(m stateMsg) {
	if m.hello != nil {
		a.setClaimed(*m.hello)
		return
	}
	a.applyState(m.state, true)
	a.applyBrightness()
}

// brightnessSetter is a display whose backlight can be dimmed.
type brightnessSetter interface{ SetBrightness(pct int) error }

// brightness is the frame's brightness setting, 10-100.
func (a *Agent) brightness() int {
	if a.state == nil || a.state.Brightness == 0 {
		return 100
	}
	return a.state.Brightness
}

func (a *Agent) applyBrightness() {
	if d, ok := a.cfg.Display.(brightnessSetter); ok {
		if err := d.SetBrightness(a.brightness()); err != nil {
			a.logf("brightness: %v", err)
		}
	}
}

func (a *Agent) setClaimed(c bool) {
	if a.isClaimed() && !c {
		// Removed from the household: forget the photos and show the claim screen.
		a.logf("frame was removed; wiping the photo cache")
		a.cfg.Cache.Wipe()
		a.cfg.Store.Remove("state.json")
		a.state = nil
		a.show.SetPlaylist(nil, time.Now())
		a.curImg, a.shownPhoto = nil, ""
	}
	a.claimed = &c
}

func (a *Agent) applyState(st *api.State, live bool) {
	now := time.Now()
	a.setClaimed(st.Claimed)
	if !st.Claimed {
		return
	}
	prev := a.state
	a.state = st
	if st.IntervalSeconds > 0 {
		a.show.SetInterval(time.Duration(st.IntervalSeconds)*time.Second, now)
	}
	a.show.Night = nil
	if st.NightOff != nil {
		if w, err := slideshow.ParseWindow(st.NightOff.Start, st.NightOff.End); err == nil {
			a.show.Night = w
		} else {
			a.logf("nightOff: %v", err)
		}
	}
	ids := make([]string, 0, len(st.Playlist))
	for _, it := range st.Playlist {
		if _, err := store.CacheKey(it.PhotoID, 1, 1); err == nil {
			ids = append(ids, it.PhotoID)
		}
	}
	a.show.SetPlaylist(ids, now)
	if !live {
		return
	}
	// The awake flag acts like a sleep/wake command when it changes.
	if st.Awake != nil && (a.lastAwake == nil || *a.lastAwake != *st.Awake) && prev != nil {
		if *st.Awake {
			a.wake("")
		} else {
			a.sleep()
		}
	}
	a.lastAwake = st.Awake
	for _, c := range st.Commands {
		a.runCommand(c)
	}
	saved := *st
	saved.Commands = nil
	if err := a.cfg.Store.WriteJSON("state.json", saved, 0o600); err != nil {
		a.logf("saving state: %v", err)
	}
}

func (a *Agent) runCommand(c api.Command) {
	if a.executed[c.ID] {
		return
	}
	a.executed[c.ID] = true
	now := time.Now()
	wasAwake, wasPaused := a.show.Awake(), a.show.Paused()
	if err := a.show.Command(c.Action, c.PhotoID, now); err != nil {
		a.logf("command %s %s: %v", c.Action, c.PhotoID, err)
	} else {
		a.logf("command %s %s", c.Action, c.PhotoID)
	}
	a.awakeChanged(wasAwake)
	a.pausedChanged(wasPaused)
	id := c.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.cfg.API.Done(ctx, id); err != nil {
			a.logf("done %s: %v", id, err)
			a.doneCh <- id
		}
	}()
}

// ---- slideshow, sleep and touch ----

func (a *Agent) awakeChanged(was bool) {
	if a.show.Awake() == was {
		return
	}
	kind := "slept"
	if a.show.Awake() {
		kind = "woke"
	}
	a.cfg.Events.Add(events.New(kind, "", "", time.Now()))
}

// pausedChanged tells the server the slideshow was paused or resumed, so the app shows it.
func (a *Agent) pausedChanged(was bool) {
	if a.show.Paused() == was {
		return
	}
	kind := "resumed"
	if a.show.Paused() {
		kind = "paused"
	}
	a.cfg.Events.Add(events.New(kind, "", "", time.Now()))
}

func (a *Agent) sleep() {
	was := a.show.Awake()
	a.show.Sleep(time.Now())
	a.awakeChanged(was)
}

func (a *Agent) wake(touchDetail string) {
	was := a.show.Awake()
	a.show.Wake(time.Now())
	if touchDetail != "" {
		a.cfg.Events.Add(events.New("touched", touchDetail, "", time.Now()))
	}
	a.awakeChanged(was)
}

func (a *Agent) onTick(now time.Time) {
	if !a.resetUntil.IsZero() && now.After(a.resetUntil) {
		a.resetUntil = time.Time{}
	}
	if !a.controlsUntil.IsZero() && (now.After(a.controlsUntil) || !a.slideshowActive() || !a.show.Awake()) {
		a.controlsUntil = time.Time{}
	}
	if a.isClaimed() {
		was := a.show.Awake()
		a.show.Tick(now)
		a.awakeChanged(was)
	}
	a.quiet.Store(!a.isClaimed() || !a.show.Awake() || now.Hour() == 3)
}

// rotation is how the content is turned on the display.
func (a *Agent) rotation() geom.Rotation {
	w, h := a.cfg.Display.Size()
	displayPortrait := h > w
	orient := "landscape"
	if a.state != nil && a.state.Orientation != "" {
		orient = a.state.Orientation
	}
	if orient == "auto" {
		if a.cfg.Motion != nil {
			if r, ok := a.cfg.Motion.Down(); ok {
				return r
			}
		}
		orient = "landscape"
	}
	if (orient == "portrait") != displayPortrait {
		return a.cfg.PortraitRotation
	}
	return 0
}

func (a *Agent) logicalSize(r geom.Rotation) (int, int) {
	w, h := a.cfg.Display.Size()
	return r.LogicalSize(w, h)
}

// photoScreenUp reports whether touches act on the slideshow.
func (a *Agent) slideshowActive() bool {
	if !a.isClaimed() {
		return false
	}
	switch a.prov.Mode {
	case provision.Online, provision.Starting:
		return true
	case provision.Setup:
		// A claimed frame that lost its router keeps showing cached photos; the hotspot is
		// still up for a phone, and holding 10 s shows the setup code.
		return a.prov.LastError != "" && !a.prov.PhoneConnected && a.cfg.Store.LoadWiFi() != nil && a.cfg.Cache.Len() > 0
	}
	return false
}

func (a *Agent) onGesture(g touch.Event) {
	r := a.rotation()
	lw, lh := a.logicalSize(r)
	x, y := r.FromPanel(g.X, g.Y, lw, lh)
	if g.Kind == touch.Hold && a.cfg.TV {
		return // no Wi-Fi to reset
	}
	if g.Kind == touch.Hold {
		a.logf("hold: Wi-Fi reset screen")
		a.resetUntil = time.Now().Add(30 * time.Second)
		return
	}
	if !a.resetUntil.IsZero() {
		a.resetUntil = time.Time{}
		if x >= lw/2 {
			a.logf("Wi-Fi reset from the screen")
			a.cfg.Prov.ForceSetup()
		}
		return
	}
	if !a.slideshowActive() {
		return
	}
	if !a.show.Awake() {
		a.wake("wake")
		return
	}
	now := time.Now()
	if a.cfg.TV { // remote keys arrive as taps left, centre or right: no buttons to aim at
		detail := "tap"
		switch {
		case x < lw/3:
			detail = "previous"
			a.show.Command("previous", "", now)
		case x >= lw-lw/3:
			detail = "next"
			a.show.Command("next", "", now)
		}
		a.cfg.Events.Add(events.New("touched", detail, "", now))
		return
	}
	// A tap brings up the controls; a tap on one of them acts, anywhere else puts them away.
	if a.controlsUntil.IsZero() {
		a.controlsUntil = now.Add(a.controlsOpenFor())
		a.cfg.Events.Add(events.New("touched", "tap", "", now))
		return
	}
	ctl, ok := render.ControlsAt(lw, lh, a.controlsState(lw, lh, now), x, y)
	if !ok {
		a.controlsUntil = time.Time{}
		return
	}
	a.controlsUntil = now.Add(a.controlsOpenFor())
	a.onControl(ctl.Action, now)
}

// Quiet reports whether nobody is likely to be watching (asleep, or between 3 and 4 AM), so an
// update can restart the agent. It's safe to call from any goroutine.
func (a *Agent) Quiet() bool { return a.quiet.Load() }

// ControlsOpenFor is how long the touch controls stay up after the last touch; twice that in
// Easy to see, for people who take longer to find a button.
const ControlsOpenFor = 15 * time.Second

func (a *Agent) controlsOpenFor() time.Duration {
	if a.easyToSee() {
		return 2 * ControlsOpenFor
	}
	return ControlsOpenFor
}

// easyToSee is the frame's Easy to see setting: bigger captions, fewer and bigger controls.
func (a *Agent) easyToSee() bool { return a.state != nil && a.state.EasyToSee }

// onControl does what a button on the touch controls says.
func (a *Agent) onControl(action string, now time.Time) {
	id := a.show.Current()
	touched := func(detail string) { a.cfg.Events.Add(events.New("touched", detail, id, now)) }
	switch {
	case action == "previous" || action == "next":
		a.show.Command(action, "", now)
		touched(action)
	case action == "pause" || action == "play":
		was := a.show.Paused()
		a.show.SetPaused(action == "pause", now)
		a.pausedChanged(was)
		a.say(map[string]string{"pause": "Staying on this photo", "play": "Back to the slideshow"}[action], now)
		touched(action)
	case action == "sleep":
		a.controlsUntil = time.Time{}
		was := a.show.Paused()
		a.show.SetPaused(false, now)
		a.pausedChanged(was)
		touched("sleep")
		a.sleep()
	case action == "hide":
		if id == "" {
			return
		}
		a.background("hide photo", func(ctx context.Context) error { return a.cfg.API.HidePhoto(ctx, id) })
		a.show.Command("next", "", now)
		a.say("Hidden from this frame", now)
		touched("hide")
	case strings.HasPrefix(action, "fit:"):
		fit := strings.TrimPrefix(action, "fit:")
		if id == "" {
			return
		}
		if a.fitOverride == nil {
			a.fitOverride = map[string]string{}
		}
		a.fitOverride[id] = fit
		a.background("photo fit", func(ctx context.Context) error { return a.cfg.API.SetPhotoFit(ctx, id, fit) })
		touched(action)
	case action == "brightness": // step down through 100, 70, 40, 20 and back to the top
		next := 100
		for _, l := range render.BrightnessSteps {
			if l < a.brightness() {
				next = l
				break
			}
		}
		if a.state != nil {
			a.state.Brightness = next
		}
		a.applyBrightness()
		a.background("brightness", func(ctx context.Context) error { return a.cfg.API.SetBrightness(ctx, next) })
		touched(action)
	case strings.HasPrefix(action, "every:"):
		secs, err := strconv.Atoi(strings.TrimPrefix(action, "every:"))
		if err != nil {
			return
		}
		a.show.SetInterval(time.Duration(secs)*time.Second, now)
		a.background("interval", func(ctx context.Context) error { return a.cfg.API.SetInterval(ctx, secs) })
		for _, iv := range render.Intervals {
			if iv.Seconds == secs {
				a.say("Next photo every "+iv.Label, now)
			}
		}
		touched(action)
	}
}

// say shows a short confirmation on the controls.
func (a *Agent) say(text string, now time.Time) {
	a.toast, a.toastUntil = text, now.Add(3*time.Second)
}

// background runs a server call without holding up the screen; failures are only logged.
func (a *Agent) background(what string, call func(context.Context) error) {
	if a.cfg.API == nil {
		return // no server (tests)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := call(ctx); err != nil {
			a.logf("%s: %v", what, err)
		}
	}()
}

// controlsState is what the touch controls show right now.
func (a *Agent) controlsState(w, h int, now time.Time) render.ControlsState {
	cs := render.ControlsState{Paused: a.show.Paused(), IntervalSeconds: int(a.show.Interval / time.Second), Fit: "cover", Large: a.easyToSee(), Brightness: a.brightness()}
	if id := a.show.Current(); id != "" {
		if _, fit := a.photoKey(id, w, h); fit == "contain" {
			cs.Fit = "whole"
		}
	}
	if a.state != nil {
		cs.GuestURL, cs.GuestCode = a.state.GuestURL, a.state.GuestCode
		cs.SiteHost = strings.TrimPrefix(strings.TrimPrefix(a.state.SiteURL, "https://"), "http://")
	}
	if now.Before(a.toastUntil) {
		cs.Toast = a.toast
	}
	return cs
}

// ---- photos ----

func (a *Agent) downloader(ctx context.Context) {
	for {
		var req dlReq
		select {
		case <-ctx.Done():
			return
		case req = <-a.dlCh:
		}
		for i, id := range req.ids {
			key, err := store.PhotoKey(id, req.w, req.h, req.fits[i])
			if err != nil || a.cfg.Cache.Has(key) {
				continue
			}
			b, err := a.cfg.API.Photo(ctx, id, req.w, req.h, req.fits[i])
			if err == nil {
				err = a.cfg.Cache.Put(key, b)
			}
			select {
			case a.photoCh <- photoMsg{key: key, id: id, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				break // probably offline; the loop asks again later
			}
		}
	}
}

// photoKey is the cache key for a photo on a w×h screen, and how it's fetched: cropped to fill
// the screen, or whole when its shape is too different (a landscape photo on a frame standing
// portrait, say).
func (a *Agent) photoKey(id string, w, h int) (key, fit string) {
	it, _ := a.state.Item(id)
	if o, ok := a.fitOverride[id]; ok {
		if it.Fit == o {
			delete(a.fitOverride, id) // the server has it now
		} else {
			it.Fit = o
		}
	}
	switch it.Fit {
	case "cover":
		fit = "fill"
	case "whole":
		fit = "contain"
	default:
		fit = render.FitFor(it.Width, it.Height, w, h)
	}
	key, _ = store.PhotoKey(id, w, h, fit)
	return key, fit
}

func (a *Agent) requestPhotos(ids []string, w, h int) {
	req := dlReq{ids: ids, w: w, h: h}
	for _, id := range ids {
		_, fit := a.photoKey(id, w, h)
		req.fits = append(req.fits, fit)
	}
	select {
	case a.dlCh <- req:
	default:
		select { // replace the pending request with the newer one
		case <-a.dlCh:
		default:
		}
		select {
		case a.dlCh <- req:
		default:
		}
	}
}

func (a *Agent) onPhoto(p photoMsg) {
	if p.err == nil {
		delete(a.failedPhotos, p.id)
		return
	}
	a.logf("photo %s: %v", p.id, p.err)
	a.failedPhotos[p.id] = time.Now()
	if p.id != a.show.Current() {
		return
	}
	// Offline and not cached: skip ahead to the next photo we have.
	r := a.rotation()
	w, h := a.logicalSize(r)
	for _, id := range a.show.Order() {
		if key, _ := a.photoKey(id, w, h); a.cfg.Cache.Has(key) {
			a.show.JumpTo(id, time.Now())
			return
		}
	}
}

// ---- drawing ----

func (a *Agent) setScreen(s string) {
	a.mu.Lock()
	changed := a.screen != s
	a.screen = s
	a.mu.Unlock()
	if changed {
		a.logf("screen: %s", s)
	}
}

// setupQR is the code on the setup screen. With the hotspot up it's a standard Wi-Fi code: any
// phone's camera joins the hotspot and the setup page opens (setupapi.Portal), and the Frames
// app scans it too, then reads the frame's id and claim key from the page. Online but unclaimed,
// it's frames://setup?id=…&key=… for the app to claim the frame directly.
func (a *Agent) setupQR(withHotspot bool) string {
	if withHotspot {
		return WiFiCode(a.cfg.HotspotSSID, a.cfg.HotspotPass)
	}
	return "frames://setup?id=" + url.QueryEscape(a.cfg.Identity.FrameID) + "&key=" + url.QueryEscape(a.cfg.Identity.ClaimKey)
}

// WiFiCode is the WIFI: QR payload phones' cameras join networks from.
func WiFiCode(ssid, pass string) string {
	esc := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`)
	return "WIFI:T:WPA;S:" + esc.Replace(ssid) + ";P:" + esc.Replace(pass) + ";;"
}

// reportStanding tells the server, through a "turned" event, which way the photos are showing
// whenever that changes, so the app can draw the frame the way it's standing.
func (a *Agent) reportStanding(lw, lh int) {
	if !a.isClaimed() {
		return
	}
	now := "landscape"
	if lh > lw {
		now = "portrait"
	}
	if now != a.standing {
		a.standing = now
		a.cfg.Events.Add(events.New("turned", now, "", time.Now()))
	}
}

// render draws whatever the current state calls for, if it differs from what's showing.
func (a *Agent) render() {
	r := a.rotation()
	lw, lh := a.logicalSize(r)
	a.reportStanding(lw, lh)
	setupR := geom.Rotation(0)
	if a.cfg.Motion != nil {
		if mr, ok := a.cfg.Motion.Down(); ok {
			setupR = mr
		}
	}
	sw, sh := a.logicalSize(setupR)
	wantPower := true
	var sig string
	var draw func() *image.RGBA
	rot := r
	switch {
	case !a.resetUntil.IsZero():
		sig, draw = "reset", func() *image.RGBA { return render.Reset(lw, lh) }
	case a.slideshowActive():
		sig, draw, wantPower = a.slideshowScreen(lw, lh)
		if !a.controlsUntil.IsZero() && draw != nil && (strings.HasPrefix(sig, "photo:") || sig == "empty") {
			cs := a.controlsState(lw, lh, time.Now())
			base := draw
			sig += fmt.Sprintf("|controls:%v:%d:%s:%s:%s:%s:%v:%d", cs.Paused, cs.IntervalSeconds, cs.Fit, cs.GuestURL, cs.GuestCode, cs.Toast, cs.Large, cs.Brightness)
			draw = func() *image.RGBA { return render.Controls(base(), cs) }
		}
	case a.prov.Mode == provision.Setup && a.prov.PhoneConnected:
		rot = setupR
		sig, draw = "phone", func() *image.RGBA {
			return render.Message(sw, sh, "Phone connected. Choose Wi-Fi on your phone.", "", true)
		}
	case a.prov.Mode == provision.Setup:
		rot = setupR
		s := render.SetupScreen{QR: a.setupQR(true), Title: "Set up this frame", Body: "Scan this code with your phone's camera to connect the frame to Wi-Fi.", Foot: a.cfg.HotspotSSID, Error: a.prov.LastError}
		sig, draw = "setup:"+a.prov.LastError, func() *image.RGBA { return render.Setup(sw, sh, s) }
	case a.prov.Mode == provision.Connecting:
		rot = setupR
		msg := "Joining " + a.prov.PendingSSID + "…"
		sig, draw = "joining", func() *image.RGBA { return render.Message(sw, sh, msg, "", true) }
	case a.prov.Mode == provision.Starting || a.claimed == nil:
		rot = setupR
		sig, draw = "connecting", func() *image.RGBA { return render.Message(sw, sh, "Connecting…", "", true) }
	case a.cfg.TV: // online, not claimed
		rot = setupR
		qr, foot := a.setupQR(false), "Frame "+a.cfg.Identity.FrameID
		sig, draw = "unclaimed", func() *image.RGBA {
			return render.ClaimTV(sw, sh, qr, "Scan with the Frames app to add this TV", foot)
		}
	default: // online, not claimed
		rot = setupR
		s := render.SetupScreen{QR: a.setupQR(false), Title: "Online. Finish on your iPhone.", Body: "Name this frame in the Frames app. To add it again later, scan this code.", Foot: a.cfg.HotspotSSID}
		sig, draw = "unclaimed", func() *image.RGBA { return render.Setup(sw, sh, s) }
	}
	if draw == nil {
		return // keep what's showing (the last photo while the next downloads)
	}
	sig = fmt.Sprintf("%s@%d", sig, rot)
	a.mu.Lock()
	same := a.screen == sig
	a.mu.Unlock()
	if same && a.power == wantPower {
		return
	}
	if !same {
		img := draw()
		a.show_(img, rot, sig)
		a.setScreen(sig)
	}
	if a.power != wantPower {
		if err := a.cfg.Display.SetPower(wantPower); err != nil {
			a.logf("display power: %v", err)
		}
		a.power = wantPower
	}
}

// slideshowScreen picks the photo, empty or asleep screen and asks for downloads.
func (a *Agent) slideshowScreen(w, h int) (string, func() *image.RGBA, bool) {
	if a.state == nil {
		return "connecting", func() *image.RGBA { return render.Message(w, h, "Connecting…", "", true) }, true
	}
	if !a.show.Awake() {
		return "asleep", func() *image.RGBA { return render.Asleep(w, h) }, false
	}
	id := a.show.Current()
	if id == "" {
		return "empty", func() *image.RGBA { return render.Empty(w, h) }, true
	}
	want := append([]string{id}, a.show.Upcoming(3)...)
	missing := false
	for _, pid := range want {
		if key, _ := a.photoKey(pid, w, h); !a.cfg.Cache.Has(key) {
			if t, failed := a.failedPhotos[pid]; !failed || time.Since(t) > 30*time.Second {
				missing = true
			}
		}
	}
	if missing && a.prov.Mode == provision.Online {
		a.requestPhotos(want, w, h)
	}
	key, fit := a.photoKey(id, w, h)
	loading := func() *image.RGBA { return render.Message(w, h, "Loading photos…", "", false) }
	if !a.cfg.Cache.Has(key) {
		if a.curImg != nil && a.shownPhoto != "" && strings.HasPrefix(a.screenNow(), "photo:") {
			return "", nil, true // keep the last photo up while this one downloads
		}
		return "loading", loading, true
	}
	// The cache holds the photo without text; the caption is drawn at show time, so a caption
	// edit (new rev) redraws without downloading again. The signature includes the caption so
	// that an edit changes the screen.
	text, loc, pos := a.state.CaptionFor(id)
	capt := render.Caption{Text: text, Location: loc, Position: pos, Large: a.easyToSee()}
	sig := "photo:" + id
	if !capt.Empty() {
		sig += fmt.Sprintf("|%x", sha256.Sum256([]byte(text+"\x00"+loc+"\x00"+pos+fmt.Sprint(capt.Large))))[:17]
	}
	return sig, func() *image.RGBA {
		b, ok := a.cfg.Cache.Get(key)
		if !ok {
			return loading()
		}
		img, err := render.DecodePhoto(b, w, h, fit)
		if err != nil {
			a.logf("photo %s: %v", id, err)
			return loading()
		}
		if a.shownPhoto != id {
			a.shownPhoto = id
			a.cfg.Events.Add(events.New("showing", "", id, time.Now()))
		}
		render.DrawCaption(img, capt)
		return img
	}, true
}

func (a *Agent) screenNow() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.screen
}

// show_ puts a logical image on the display, crossfading between photos when the display is
// fast enough.
func (a *Agent) show_(img *image.RGBA, rot geom.Rotation, sig string) {
	if img == nil {
		return
	}
	prev := a.curImg
	fade := a.cfg.Crossfade && !a.slow && prev != nil && prev.Rect == img.Rect && rot == a.lastRot &&
		strings.HasPrefix(sig, "photo:") && strings.HasPrefix(a.screenNow(), "photo:")
	if fade {
		tmp := image.NewRGBA(img.Rect)
		for i := 1; i < 8; i++ {
			render.Blend(tmp, prev, img, float64(i)/8)
			if !a.write(tmp, rot) {
				break
			}
		}
	}
	a.write(img, rot)
	a.curImg, a.lastRot = img, rot
}

// write sends one frame to the display and reports whether it was fast (< 40 ms).
func (a *Agent) write(img *image.RGBA, rot geom.Rotation) bool {
	start := time.Now()
	out := img
	if rot != 0 {
		out = geom.Rotate(img, rot)
	}
	if err := a.cfg.Display.Show(out); err != nil {
		a.logf("display: %v", err)
	}
	if d := time.Since(start); d > 40*time.Millisecond && !a.slow {
		a.slow = true
		a.logf("display write took %s; crossfades off", d.Round(time.Millisecond))
	}
	return !a.slow
}
