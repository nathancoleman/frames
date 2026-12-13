package wpactrl

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseScanResults(t *testing.T) {
	b, err := os.ReadFile("testdata/scan_results.txt")
	if err != nil {
		t.Fatal(err)
	}
	rs := ParseScanResults(string(b))
	if len(rs) != 7 {
		t.Fatalf("%d results", len(rs))
	}
	if rs[4].SSID != `Café "Lux"` {
		t.Fatalf("unescape: %q", rs[4].SSID)
	}
	nets := Networks(rs)
	want := []Network{
		{SSID: "Coleman Home", Signal: 4, Secure: true, DBm: -48},
		{SSID: `Café "Lux"`, Signal: 3, Secure: true, DBm: -60},
		{SSID: "CoffeeShop", Signal: 1, Secure: false, DBm: -80},
		{SSID: "Far", Signal: 0, Secure: true, DBm: -90},
	}
	if len(nets) != len(want) {
		t.Fatalf("got %+v", nets)
	}
	for i := range want {
		if nets[i] != want[i] {
			t.Errorf("%d: %+v want %+v", i, nets[i], want[i])
		}
	}
}

func TestParseStatus(t *testing.T) {
	b, _ := os.ReadFile("testdata/status.txt")
	st := ParseStatus(string(b))
	if st["wpa_state"] != "COMPLETED" || st["ssid"] != "Coleman Home" || st["ip_address"] != "192.168.1.23" || st["key_mgmt"] != "WPA2-PSK" {
		t.Fatalf("%v", st)
	}
}

func TestClassifyEvent(t *testing.T) {
	cases := map[string]EventKind{
		"CTRL-EVENT-CONNECTED - Connection to aa:bb:cc:00:00:01 completed [id=0 id_str=]":             EvConnected,
		`CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid="Home" auth_failures=1 duration=10 reason=WRONG_KEY`: EvWrongKey,
		"WPA: 4-Way Handshake failed - pre-shared key may be incorrect":                               EvWrongKey,
		"CTRL-EVENT-NETWORK-NOT-FOUND":                             EvNotFound,
		"CTRL-EVENT-DISCONNECTED bssid=aa:bb:cc:00:00:01 reason=3": EvDisconnected,
		"CTRL-EVENT-SCAN-RESULTS ":                                 EvScanResults,
		"CTRL-EVENT-BSS-ADDED 0 aa:bb":                             EvOther,
	}
	for ev, want := range cases {
		if got := ClassifyEvent(ev); got != want {
			t.Errorf("%q: %v want %v", ev, got, want)
		}
	}
	if !IsEvent("<3>CTRL-EVENT-CONNECTED") || IsEvent("OK") || IsEvent("<x>") {
		t.Fatal("IsEvent")
	}
}

// A tiny fake wpa_supplicant on a unixgram socket checks the request/reply framing.
func TestConnRequest(t *testing.T) {
	dir, err := os.MkdirTemp("", "wpa")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "wlan0")
	srv, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := srv.ReadFromUnix(buf)
			if err != nil {
				return
			}
			switch string(buf[:n]) {
			case "PING":
				srv.WriteToUnix([]byte("<3>CTRL-EVENT-BSS-ADDED 0 aa"), addr) // an event first
				srv.WriteToUnix([]byte("PONG\n"), addr)
			case "SAVE_CONFIG":
				srv.WriteToUnix([]byte("FAIL\n"), addr)
			}
		}
	}()
	c, err := Dial(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r, err := c.Request("PING", time.Second)
	if err != nil || r != "PONG\n" {
		t.Fatalf("%q %v", r, err)
	}
	if err := c.OK("SAVE_CONFIG"); err == nil {
		t.Fatal("FAIL not reported")
	}
}
