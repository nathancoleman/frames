// Package provision is the Wi-Fi setup state machine, ported from the Java frame's
// Provisioning.java:
//
//	boot ── saved network joins ─────────────────────────▶ ONLINE
//	  │  └─ saved network fails ────────────────────────▶ SETUP with lastError
//	  └─ nothing saved ─────────────────────────────────▶ SETUP (hotspot on, QR on screen)
//	SETUP ── phone POSTs credentials ─▶ CONNECTING ── joined ─▶ ONLINE
//	                                       └── failed ─▶ SETUP with lastError
//	SETUP with a saved network: every 5 min, unless a phone was active in the last 3 min,
//	  drop the hotspot for up to 30 s and retry it.
//	ONLINE ── Wi-Fi down for 3 min ─▶ SETUP
//
// The radio can't scan or join while it is a hotspot, so networks are scanned before the
// hotspot starts, and the hotspot is dropped to join.
package provision

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nathancoleman/frames/agent/internal/clock"
	"github.com/nathancoleman/frames/agent/internal/store"
	"github.com/nathancoleman/frames/agent/internal/wifi"
)

type Mode string

const (
	Starting   Mode = "starting"
	Setup      Mode = "setup"
	Connecting Mode = "connecting"
	Online     Mode = "online"
)

// Creds is where the saved network lives.
type Creds interface {
	LoadWiFi() *store.WiFiCreds
	SaveWiFi(store.WiFiCreds) error
	ForgetWiFi() error
}

type Config struct {
	HotspotSSID    string
	HotspotPass    string
	JoinTimeout    time.Duration // a join asked for by the phone
	Handoff        time.Duration // reply to the phone, then drop the hotspot
	SavedRetry     time.Duration // how often SETUP retries the saved network
	SavedRetryWait time.Duration // how long a retry may take
	PhoneActive    time.Duration // skip retries if the phone was active this recently
	OfflineGrace   time.Duration // ONLINE → SETUP after this long without Wi-Fi
	Poll           time.Duration // how often ONLINE checks the link
	// Managed is for a device whose network the OS runs (Android TV): the machine goes
	// straight to ONLINE and stays there. It never scans, joins, starts the hotspot or forgets.
	Managed bool
}

func DefaultConfig() Config {
	return Config{
		JoinTimeout:    60 * time.Second,
		Handoff:        1500 * time.Millisecond,
		SavedRetry:     5 * time.Minute,
		SavedRetryWait: 30 * time.Second,
		PhoneActive:    3 * time.Minute,
		OfflineGrace:   3 * time.Minute,
		Poll:           10 * time.Second,
	}
}

// RequestError is a 4xx for the setup API.
type RequestError struct {
	Status int
	Msg    string
}

func (e *RequestError) Error() string { return e.Msg }

// Status is a snapshot for the screen and the setup API.
type Status struct {
	Mode        Mode
	LastError   string
	PendingSSID string
	// PhoneConnected: a phone has used the setup API since setup started, recently.
	PhoneConnected bool
}

type Machine struct {
	cfg   Config
	wifi  wifi.WiFi
	creds Creds
	clock clock.Clock
	// CheckInternet runs after a join; an error means the network has no way to the server.
	checkInternet func(context.Context) error
	logf          func(string, ...any)

	mu           sync.Mutex
	mode         Mode
	lastError    string
	pending      string
	networks     []wifi.Network
	lastPhone    time.Time
	phoneSince   bool
	gen          int // bumped on each mode change; stale timers do nothing
	offlineSince time.Time
	retryTimer   clock.Timer
	pollTimer    clock.Timer
	changes      chan struct{}
}

func New(cfg Config, w wifi.WiFi, creds Creds, clk clock.Clock, checkInternet func(context.Context) error, logf func(string, ...any)) *Machine {
	if checkInternet == nil {
		checkInternet = func(context.Context) error { return nil }
	}
	return &Machine{cfg: cfg, wifi: w, creds: creds, clock: clk, checkInternet: checkInternet, logf: logf, mode: Starting, changes: make(chan struct{}, 1)}
}

// Changes fires (coalesced) whenever Status may have changed.
func (m *Machine) Changes() <-chan struct{} { return m.changes }

func (m *Machine) notify() {
	select {
	case m.changes <- struct{}{}:
	default:
	}
}

func (m *Machine) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Status{
		Mode: m.mode, LastError: m.lastError, PendingSSID: m.pending,
		PhoneConnected: m.mode == Setup && m.phoneSince && m.clock.Now().Sub(m.lastPhone) < m.cfg.PhoneActive,
	}
}

// Networks is the scan from before the hotspot started.
func (m *Machine) Networks() []wifi.Network {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]wifi.Network(nil), m.networks...)
}

// NotePhoneActivity is called on every setup API request.
func (m *Machine) NotePhoneActivity() {
	m.mu.Lock()
	first := !m.phoneSince
	m.lastPhone, m.phoneSince = m.clock.Now(), true
	m.mu.Unlock()
	if first {
		m.notify()
	}
}

// Start decides between joining the saved network and setup.
func (m *Machine) Start() {
	if m.cfg.Managed {
		gen := m.currentGen()
		m.clock.AfterFunc(0, func() { m.goOnline(gen) })
		return
	}
	saved := m.creds.LoadWiFi()
	if saved == nil {
		m.clock.AfterFunc(0, func() { m.enterSetup("", m.currentGen()) })
		return
	}
	m.logf("joining saved network %q", saved.SSID)
	gen := m.currentGen()
	m.clock.AfterFunc(0, func() {
		ctx, cancel := context.WithTimeout(context.Background(), m.cfg.JoinTimeout)
		defer cancel()
		err := m.join(ctx, *saved)
		if err != nil {
			m.enterSetup(describe(saved.SSID, err), gen)
			return
		}
		m.goOnline(gen)
	})
}

func (m *Machine) currentGen() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gen
}

// join joins and checks the internet.
func (m *Machine) join(ctx context.Context, c store.WiFiCreds) error {
	if err := m.wifi.Join(ctx, c.SSID, c.Password); err != nil {
		return err
	}
	if err := m.checkInternet(ctx); err != nil {
		m.logf("joined %q but the server is unreachable: %v", c.SSID, err)
		return fmt.Errorf("%w: %w", wifi.ErrNoInternet, err)
	}
	return nil
}

// describe turns a join error into the sentence the frame and the app show.
func describe(ssid string, err error) string {
	switch {
	case errors.Is(err, wifi.ErrWrongPassword):
		return fmt.Sprintf("Wrong password for %s.", ssid)
	case errors.Is(err, wifi.ErrNotFound):
		return fmt.Sprintf("Couldn't find %s. The frame only sees 2.4 GHz networks.", ssid)
	case errors.Is(err, wifi.ErrNoAddress):
		return fmt.Sprintf("Joined %s, but the router didn't give the frame an address. Try it closer to the router.", ssid)
	case errors.Is(err, wifi.ErrNoInternet):
		return fmt.Sprintf("Joined %s, but couldn't reach the internet.", ssid)
	}
	return fmt.Sprintf("Couldn't join %s.", ssid)
}

// setMode changes mode and returns the new generation.
func (m *Machine) setModeLocked(mode Mode, lastError string) int {
	m.mode, m.lastError = mode, lastError
	if mode != Connecting {
		m.pending = ""
	}
	m.gen++
	if m.retryTimer != nil {
		m.retryTimer.Stop()
		m.retryTimer = nil
	}
	if m.pollTimer != nil {
		m.pollTimer.Stop()
		m.pollTimer = nil
	}
	return m.gen
}

func (m *Machine) enterSetup(lastError string, gen int) {
	m.mu.Lock()
	if gen != m.gen {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	if lastError != "" {
		m.logf("setup: %s", lastError)
	}
	// Scan first: most radios can't scan in AP mode.
	nets, err := m.wifi.Scan()
	if err != nil {
		m.logf("scan: %v", err)
	}
	herr := m.wifi.StartHotspot(m.cfg.HotspotSSID, m.cfg.HotspotPass)
	m.mu.Lock()
	if gen != m.gen {
		m.mu.Unlock()
		return
	}
	if len(nets) > 0 || m.networks == nil {
		m.networks = nets
	}
	if herr != nil {
		m.logf("hotspot: %v", herr)
		if lastError != "" {
			lastError += " "
		}
		lastError += "The setup hotspot didn't start."
	}
	m.phoneSince = false
	g := m.setModeLocked(Setup, lastError)
	m.scheduleRetryLocked(g)
	m.mu.Unlock()
	m.notify()
}

func (m *Machine) scheduleRetryLocked(gen int) {
	if m.creds.LoadWiFi() == nil {
		return
	}
	m.retryTimer = m.clock.AfterFunc(m.cfg.SavedRetry, func() { m.retrySaved(gen) })
}

func (m *Machine) retrySaved(gen int) {
	m.mu.Lock()
	if gen != m.gen || m.mode != Setup {
		m.mu.Unlock()
		return
	}
	if m.phoneSince && m.clock.Now().Sub(m.lastPhone) < m.cfg.PhoneActive {
		m.scheduleRetryLocked(gen)
		m.mu.Unlock()
		return
	}
	lastError := m.lastError
	m.mu.Unlock()
	saved := m.creds.LoadWiFi()
	if saved == nil {
		return
	}
	m.logf("retrying saved network %q", saved.SSID)
	m.wifi.StopHotspot()
	ctx, cancel := context.WithTimeout(context.Background(), m.cfg.SavedRetryWait)
	err := m.join(ctx, *saved)
	cancel()
	if err == nil {
		m.goOnline(gen)
		return
	}
	m.logf("retry: %v", err)
	m.mu.Lock()
	m.gen++ // let enterSetup run for this attempt
	g := m.gen
	m.mu.Unlock()
	m.enterSetup(lastError, g)
}

func (m *Machine) goOnline(gen int) {
	m.mu.Lock()
	if gen != m.gen {
		m.mu.Unlock()
		return
	}
	g := m.setModeLocked(Online, "")
	m.offlineSince = time.Time{}
	if !m.cfg.Managed {
		m.pollTimer = m.clock.AfterFunc(m.cfg.Poll, func() { m.poll(g) })
	}
	m.mu.Unlock()
	m.logf("online")
	m.notify()
}

func (m *Machine) poll(gen int) {
	connected := m.wifi.Connected()
	m.mu.Lock()
	if gen != m.gen || m.mode != Online {
		m.mu.Unlock()
		return
	}
	now := m.clock.Now()
	if connected {
		m.offlineSince = time.Time{}
	} else if m.offlineSince.IsZero() {
		m.offlineSince = now
		m.logf("Wi-Fi link down")
	} else if now.Sub(m.offlineSince) >= m.cfg.OfflineGrace {
		m.gen++
		g := m.gen
		m.mu.Unlock()
		m.enterSetup("Lost the Wi-Fi connection.", g)
		return
	}
	m.pollTimer = m.clock.AfterFunc(m.cfg.Poll, func() { m.poll(gen) })
	m.mu.Unlock()
}

// Submit takes credentials from the phone. It answers at once; the hotspot drops after the
// handoff delay so the reply gets out.
func (m *Machine) Submit(ssid, password string) error {
	if m.cfg.Managed {
		return &RequestError{409, "this device's network is managed by its OS"}
	}
	if ssid == "" || len(ssid) > 32 || !utf8.ValidString(ssid) {
		return &RequestError{400, "ssid must be 1–32 bytes"}
	}
	if password != "" && (len(password) < 8 || len(password) > 63) {
		return &RequestError{400, "Wi-Fi passwords are 8–63 characters"}
	}
	m.mu.Lock()
	switch m.mode {
	case Connecting:
		p := m.pending
		m.mu.Unlock()
		return &RequestError{409, "already joining " + p}
	case Setup:
	default:
		m.mu.Unlock()
		return &RequestError{409, "not in setup mode"}
	}
	g := m.setModeLocked(Connecting, "")
	m.pending = ssid
	m.mu.Unlock()
	m.notify()
	creds := store.WiFiCreds{SSID: ssid, Password: password}
	m.clock.AfterFunc(m.cfg.Handoff, func() {
		m.wifi.StopHotspot()
		m.logf("joining %q", ssid)
		ctx, cancel := context.WithTimeout(context.Background(), m.cfg.JoinTimeout)
		err := m.join(ctx, creds)
		cancel()
		if err != nil {
			m.logf("join %q: %v", ssid, err)
			m.enterSetup(describe(ssid, err), g)
			return
		}
		if err := m.creds.SaveWiFi(creds); err != nil {
			m.logf("saving Wi-Fi: %v", err)
		}
		m.goOnline(g)
	})
	return nil
}

// ForceSetup forgets the saved network and goes back to setup (the on-screen reset).
func (m *Machine) ForceSetup() {
	if m.cfg.Managed {
		m.logf("network is managed by the OS; ignoring the Wi-Fi reset")
		return
	}
	m.creds.ForgetWiFi()
	if err := m.wifi.Forget(); err != nil {
		m.logf("forget: %v", err)
	}
	m.mu.Lock()
	m.gen++
	g := m.gen
	m.mu.Unlock()
	m.clock.AfterFunc(0, func() { m.enterSetup("", g) })
}
