// Package wifi joins networks and runs the setup hotspot. The Linux backend drives
// wpa_supplicant and hostapd itself (the Android framework is stopped); Fake is for dev and
// tests.
package wifi

import (
	"context"
	"errors"
	"sort"
	"sync"
)

// Network is a scan result as the setup API returns it.
type Network struct {
	SSID   string `json:"ssid"`
	Signal int    `json:"signal"` // 0–4 bars
	Secure bool   `json:"secure"`
}

var (
	ErrWrongPassword = errors.New("wrong password")
	ErrNotFound      = errors.New("network not found")
	ErrNoInternet    = errors.New("joined, but no internet")
	ErrNoAddress     = errors.New("joined, but the router gave no address")
)

type WiFi interface {
	// Scan returns 2.4 GHz networks, one per SSID, strongest first. It may fail while the
	// hotspot is up.
	Scan() ([]Network, error)
	// Join saves the network as the only one and connects, returning once the frame has an
	// address or the attempt failed (ErrWrongPassword, ErrNotFound, ErrNoAddress, ErrNoInternet, other).
	Join(ctx context.Context, ssid, password string) error
	StartHotspot(ssid, passphrase string) error
	// StopHotspot puts the radio back in client mode, where it rejoins the saved network.
	StopHotspot()
	Connected() bool
	// Forget removes saved networks.
	Forget() error
}

// SortDedupe keeps the strongest entry per SSID, drops hidden ones, and sorts strongest first
// (then by name).
func SortDedupe(in []Network) []Network {
	best := map[string]Network{}
	for _, n := range in {
		if n.SSID == "" {
			continue
		}
		if b, ok := best[n.SSID]; !ok || n.Signal > b.Signal {
			best[n.SSID] = n
		}
	}
	out := make([]Network, 0, len(best))
	for _, n := range best {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Signal != out[j].Signal {
			return out[i].Signal > out[j].Signal
		}
		return out[i].SSID < out[j].SSID
	})
	return out
}

// Fake is an in-memory WiFi: SSID "fail" fails like a wrong password, unknown SSIDs aren't
// found.
type Fake struct {
	mu        sync.Mutex
	Networks  []Network
	connected bool
	hotspot   bool
	saved     string
	// JoinErr, if set, decides the outcome of Join.
	JoinErr func(ssid, password string) error
	// HotspotErr is returned by StartHotspot.
	HotspotErr error
	Log        []string
}

func NewFake() *Fake {
	return &Fake{Networks: []Network{
		{SSID: "Coleman Home", Signal: 4, Secure: true},
		{SSID: "Neighbor 2.4G", Signal: 2, Secure: true},
		{SSID: "CoffeeShop", Signal: 1, Secure: false},
		{SSID: "fail", Signal: 3, Secure: true},
	}}
}

func (f *Fake) logf(s string) { f.Log = append(f.Log, s) }

func (f *Fake) Scan() ([]Network, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logf("scan")
	return SortDedupe(f.Networks), nil
}

func (f *Fake) Join(ctx context.Context, ssid, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logf("join " + ssid)
	f.hotspot = false
	var err error
	if f.JoinErr != nil {
		err = f.JoinErr(ssid, password)
	} else if ssid == "fail" {
		err = ErrWrongPassword
	} else {
		err = ErrNotFound
		for _, n := range f.Networks {
			if n.SSID == ssid {
				err = nil
			}
		}
	}
	f.connected = err == nil
	if err == nil {
		f.saved = ssid
	}
	return err
}

func (f *Fake) StartHotspot(ssid, pass string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logf("hotspot on " + ssid)
	if f.HotspotErr != nil {
		return f.HotspotErr
	}
	f.hotspot, f.connected = true, false
	return nil
}

func (f *Fake) StopHotspot() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hotspot {
		f.logf("hotspot off")
	}
	f.hotspot = false
}

func (f *Fake) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

// SetConnected simulates the router going away or coming back.
func (f *Fake) SetConnected(c bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = c
}

func (f *Fake) Hotspot() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hotspot
}

func (f *Fake) Forget() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logf("forget")
	f.saved = ""
	return nil
}
