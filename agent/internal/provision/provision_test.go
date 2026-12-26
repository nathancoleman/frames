package provision

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nathancoleman/frames/agent/internal/clock"
	"github.com/nathancoleman/frames/agent/internal/store"
	"github.com/nathancoleman/frames/agent/internal/wifi"
)

type rig struct {
	m    *Machine
	w    *wifi.Fake
	clk  *clock.Fake
	st   *store.Store
	inet error
}

func newRig(t *testing.T, saved *store.WiFiCreds) *rig {
	st, _ := store.Open(t.TempDir())
	if saved != nil {
		st.SaveWiFi(*saved)
	}
	r := &rig{w: wifi.NewFake(), clk: clock.NewFake(time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)), st: st}
	cfg := DefaultConfig()
	cfg.HotspotSSID, cfg.HotspotPass = "Frame-TEST", "abcd2345"
	r.m = New(cfg, r.w, st, r.clk, func(context.Context) error { return r.inet }, t.Logf)
	return r
}

func (r *rig) mode() Mode { return r.m.Status().Mode }

func (r *rig) joins() int {
	n := 0
	for _, l := range r.w.Log {
		if strings.HasPrefix(l, "join ") {
			n++
		}
	}
	return n
}

func TestFreshBootSetupThenJoin(t *testing.T) {
	r := newRig(t, nil)
	r.m.Start()
	r.clk.Advance(0)
	if r.mode() != Setup || !r.w.Hotspot() {
		t.Fatalf("mode %s hotspot %v", r.mode(), r.w.Hotspot())
	}
	// Scanned before the hotspot came up, and the scan is cached for the phone.
	if r.w.Log[0] != "scan" || r.w.Log[1] != "hotspot on Frame-TEST" {
		t.Fatalf("log %v", r.w.Log)
	}
	if n := r.m.Networks(); len(n) != 4 || n[0].SSID != "Coleman Home" {
		t.Fatalf("networks %v", n)
	}
	if r.m.Status().PhoneConnected {
		t.Fatal("phone connected before any request")
	}
	r.m.NotePhoneActivity()
	if !r.m.Status().PhoneConnected {
		t.Fatal("phone not noticed")
	}

	// Bad requests.
	var re *RequestError
	if err := r.m.Submit("", "x"); !errors.As(err, &re) || re.Status != 400 {
		t.Fatal(err)
	}
	if err := r.m.Submit("Home", "short"); !errors.As(err, &re) || re.Status != 400 {
		t.Fatal(err)
	}

	if err := r.m.Submit("Coleman Home", "correct horse"); err != nil {
		t.Fatal(err)
	}
	st := r.m.Status()
	if st.Mode != Connecting || st.PendingSSID != "Coleman Home" {
		t.Fatalf("%+v", st)
	}
	if err := r.m.Submit("Coleman Home", "correct horse"); !errors.As(err, &re) || re.Status != 409 {
		t.Fatal("second submit:", err)
	}
	// The hotspot stays up for the handoff delay so the phone gets its 202.
	r.clk.Advance(time.Second)
	if !r.w.Hotspot() {
		t.Fatal("hotspot dropped before the handoff")
	}
	r.clk.Advance(time.Second)
	if r.mode() != Online || r.w.Hotspot() {
		t.Fatalf("mode %s", r.mode())
	}
	if c := r.st.LoadWiFi(); c == nil || c.SSID != "Coleman Home" || c.Password != "correct horse" {
		t.Fatalf("saved %+v", c)
	}
}

func TestJoinFailureBackToSetup(t *testing.T) {
	cases := map[string]struct {
		ssid string
		inet error
		want string
	}{
		"wrong password": {"fail", nil, "Wrong password for fail."},
		"not found":      {"Nowhere", nil, "Couldn't find Nowhere"},
		"no internet":    {"Coleman Home", errors.New("dial tcp: i/o timeout"), "couldn't reach the internet"},
		"no address":     {"Coleman Home", wifi.ErrNoAddress, "didn't give the frame an address"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nil)
			r.inet = c.inet
			r.m.Start()
			r.clk.Advance(0)
			if err := r.m.Submit(c.ssid, "password1"); err != nil {
				t.Fatal(err)
			}
			r.clk.Advance(2 * time.Second)
			st := r.m.Status()
			if st.Mode != Setup || !strings.Contains(st.LastError, c.want) || !r.w.Hotspot() {
				t.Fatalf("%+v hotspot %v", st, r.w.Hotspot())
			}
			if r.st.LoadWiFi() != nil {
				t.Fatal("failed network saved")
			}
		})
	}
}

func TestSavedNetworkRetry(t *testing.T) {
	r := newRig(t, &store.WiFiCreds{SSID: "Coleman Home", Password: "password1"})
	routerUp := false
	r.w.JoinErr = func(ssid, _ string) error {
		if !routerUp {
			return wifi.ErrNotFound
		}
		return nil
	}
	r.m.Start()
	r.clk.Advance(0)
	st := r.m.Status()
	if st.Mode != Setup || !strings.Contains(st.LastError, "Couldn't find Coleman Home") || !r.w.Hotspot() {
		t.Fatalf("%+v", st)
	}
	if r.joins() != 1 {
		t.Fatal("joins", r.joins())
	}

	// 5 min: retry, router still down, back to setup with the error kept.
	r.clk.Advance(5 * time.Minute)
	if r.joins() != 2 || r.mode() != Setup || !r.w.Hotspot() || r.m.Status().LastError == "" {
		t.Fatalf("joins %d mode %s", r.joins(), r.mode())
	}

	// A phone shows up at 9 min: the 10-min retry is skipped (active within 3 min).
	r.clk.Advance(4 * time.Minute)
	r.m.NotePhoneActivity()
	r.clk.Advance(time.Minute)
	if r.joins() != 2 || !r.w.Hotspot() {
		t.Fatalf("retried while the phone was active: joins %d", r.joins())
	}

	// Router comes back; the next retry (15 min, phone idle 6 min) goes online.
	routerUp = true
	r.clk.Advance(5 * time.Minute)
	if r.joins() != 3 || r.mode() != Online || r.w.Hotspot() {
		t.Fatalf("joins %d mode %s", r.joins(), r.mode())
	}
}

func TestOfflineGrace(t *testing.T) {
	r := newRig(t, &store.WiFiCreds{SSID: "Coleman Home", Password: "password1"})
	r.m.Start()
	r.clk.Advance(0)
	if r.mode() != Online {
		t.Fatal(r.mode())
	}
	r.w.SetConnected(false)
	r.clk.Advance(2 * time.Minute)
	if r.mode() != Online {
		t.Fatal("left online too early")
	}
	// A blip that recovers resets the timer.
	r.w.SetConnected(true)
	r.clk.Advance(20 * time.Second)
	r.w.SetConnected(false)
	r.clk.Advance(2*time.Minute + 30*time.Second)
	if r.mode() != Online {
		t.Fatal("blip not forgiven")
	}
	r.clk.Advance(time.Minute)
	st := r.m.Status()
	if st.Mode != Setup || st.LastError != "Lost the Wi-Fi connection." || !r.w.Hotspot() {
		t.Fatalf("%+v", st)
	}
}

func TestForceSetup(t *testing.T) {
	r := newRig(t, &store.WiFiCreds{SSID: "Coleman Home", Password: "password1"})
	r.m.Start()
	r.clk.Advance(0)
	r.m.ForceSetup()
	r.clk.Advance(0)
	if r.mode() != Setup || r.st.LoadWiFi() != nil || !r.w.Hotspot() {
		t.Fatalf("mode %s", r.mode())
	}
	// No saved network: no retries.
	j := r.joins()
	r.clk.Advance(30 * time.Minute)
	if r.joins() != j {
		t.Fatal("retried a forgotten network")
	}
}

func TestHotspotFailure(t *testing.T) {
	r := newRig(t, nil)
	r.w.HotspotErr = errors.New("hostapd exited")
	r.m.Start()
	r.clk.Advance(0)
	if st := r.m.Status(); st.Mode != Setup || !strings.Contains(st.LastError, "hotspot didn't start") {
		t.Fatalf("%+v", st)
	}
}

// Managed (Android TV): straight to ONLINE without touching Wi-Fi, and it stays there.
func TestManagedGoesOnlineAndStays(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	w := wifi.NewFake()
	w.SetConnected(false) // Connected is never consulted
	clk := clock.NewFake(time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC))
	cfg := DefaultConfig()
	cfg.Managed = true
	m := New(cfg, w, st, clk, func(context.Context) error { return errors.New("never called") }, t.Logf)
	m.Start()
	clk.Advance(0)
	if m.Status().Mode != Online {
		t.Fatalf("mode %s, want online", m.Status().Mode)
	}
	clk.Advance(time.Hour)
	if m.Status().Mode != Online {
		t.Fatalf("mode %s after an hour, want online", m.Status().Mode)
	}
	m.ForceSetup()
	clk.Advance(time.Minute)
	var re *RequestError
	if err := m.Submit("Coleman Home", "password1"); !errors.As(err, &re) || re.Status != 409 {
		t.Fatalf("submit: %v", err)
	}
	if m.Status().Mode != Online || len(w.Log) != 0 {
		t.Fatalf("mode %s, wifi log %v", m.Status().Mode, w.Log)
	}
}

// A managed machine needs no WiFi backend at all.
func TestManagedWithoutWiFi(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	clk := clock.NewFake(time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC))
	cfg := DefaultConfig()
	cfg.Managed = true
	m := New(cfg, nil, st, clk, nil, t.Logf)
	m.Start()
	clk.Advance(0)
	m.ForceSetup()
	clk.Advance(time.Hour)
	if m.Status().Mode != Online {
		t.Fatalf("mode %s", m.Status().Mode)
	}
}
