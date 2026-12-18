// Package wpactrl speaks wpa_supplicant's control interface: datagrams over a unix socket,
// one command per request, plus parsers for the replies the agent uses.
package wpactrl

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Conn is one control connection. Commands are serialised.
type Conn struct {
	mu    sync.Mutex
	c     *net.UnixConn
	local string
}

var seq atomic.Int64

// Dial connects to the control socket at path (e.g. /data/frames/run/wpa/wlan0). The reply
// needs a bound local socket, created in localDir.
func Dial(path, localDir string) (*Conn, error) { return DialAs(path, localDir, 0) }

// DialAs is Dial for a wpa_supplicant/hostapd that runs as uid (Android's "wifi", 1010): it
// replies by sending to our local socket, so the folder and the socket must be reachable and
// writable by that user, or every reply is dropped and requests time out. uid 0 changes nothing.
func DialAs(path, localDir string, uid int) (*Conn, error) {
	if err := os.MkdirAll(localDir, 0o700); err != nil {
		return nil, err
	}
	if uid > 0 {
		_ = os.Chown(localDir, uid, uid)
	}
	local := filepath.Join(localDir, fmt.Sprintf("agent-%d-%d", os.Getpid(), seq.Add(1)))
	os.Remove(local)
	c, err := net.DialUnix("unixgram", &net.UnixAddr{Name: local, Net: "unixgram"}, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	if uid > 0 {
		_ = os.Chown(local, uid, uid)
	}
	return &Conn{c: c, local: local}, nil
}

func (c *Conn) Close() error {
	err := c.c.Close()
	os.Remove(c.local)
	return err
}

// Request sends a command and returns the reply, skipping unsolicited "<N>..." event lines.
func (c *Conn) Request(cmd string, timeout time.Duration) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.c.Write([]byte(cmd)); err != nil {
		return "", err
	}
	buf := make([]byte, 64*1024)
	deadline := time.Now().Add(timeout)
	for {
		c.c.SetReadDeadline(deadline)
		n, err := c.c.Read(buf)
		if err != nil {
			return "", fmt.Errorf("%s: %w", strings.Fields(cmd + " ?")[0], err)
		}
		s := string(buf[:n])
		if strings.HasPrefix(s, "<") && IsEvent(s) {
			continue
		}
		return s, nil
	}
}

// OK runs a command that replies "OK".
func (c *Conn) OK(cmd string) error {
	r, err := c.Request(cmd, 10*time.Second)
	if err != nil {
		return err
	}
	if strings.TrimSpace(r) != "OK" {
		return fmt.Errorf("%s: %s", strings.Fields(cmd)[0], strings.TrimSpace(r))
	}
	return nil
}

// Attach turns this connection into an event monitor.
func (c *Conn) Attach() error { return c.OK("ATTACH") }

// ReadEvent waits for the next unsolicited event, without its "<N>" priority prefix.
func (c *Conn) ReadEvent(timeout time.Duration) (string, error) {
	buf := make([]byte, 8192)
	c.c.SetReadDeadline(time.Now().Add(timeout))
	n, err := c.c.Read(buf)
	if err != nil {
		return "", err
	}
	s := string(buf[:n])
	if i := strings.Index(s, ">"); strings.HasPrefix(s, "<") && i > 0 {
		s = s[i+1:]
	}
	return s, nil
}

// IsEvent reports whether a message is an unsolicited event like "<3>CTRL-EVENT-...".
func IsEvent(s string) bool {
	i := strings.Index(s, ">")
	if i < 2 {
		return false
	}
	_, err := strconv.Atoi(s[1:i])
	return err == nil
}

// ScanResult is one line of SCAN_RESULTS.
type ScanResult struct {
	BSSID     string
	Frequency int
	Signal    int // dBm
	Flags     string
	SSID      string
}

// ParseScanResults parses SCAN_RESULTS:
//
//	bssid / frequency / signal level / flags / ssid
//	aa:bb:cc:dd:ee:ff	2437	-48	[WPA2-PSK-CCMP][ESS]	Home
func ParseScanResults(s string) []ScanResult {
	var out []ScanResult
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "bssid /") {
			continue
		}
		f := strings.SplitN(line, "\t", 5)
		if len(f) < 4 {
			continue
		}
		freq, err1 := strconv.Atoi(f[1])
		sig, err2 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil {
			continue
		}
		r := ScanResult{BSSID: f[0], Frequency: freq, Signal: sig, Flags: f[3]}
		if len(f) == 5 {
			r.SSID = Unescape(f[4])
		}
		out = append(out, r)
	}
	return out
}

// Unescape decodes wpa_supplicant's printf-style SSID escaping (\\, \", \e, \n, \r, \t, \xNN).
func Unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'e':
			b.WriteByte(0x1b)
		case 'x':
			if i+2 < len(s) {
				if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
					b.WriteByte(byte(v))
					i += 2
					continue
				}
			}
			b.WriteByte('x')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// Bars converts dBm to 0–4 bars.
func Bars(dbm int) int {
	switch {
	case dbm >= -55:
		return 4
	case dbm >= -66:
		return 3
	case dbm >= -77:
		return 2
	case dbm >= -88:
		return 1
	}
	return 0
}

// Secure reports whether the flags show any encryption.
func Secure(flags string) bool {
	for _, k := range []string{"WPA", "RSN", "WEP", "SAE", "PSK", "EAP"} {
		if strings.Contains(flags, k) {
			return true
		}
	}
	return false
}

// Network is a deduplicated 2.4 GHz network.
type Network struct {
	SSID   string
	Signal int
	Secure bool
	DBm    int
}

// Networks keeps 2.4 GHz results, one per SSID (strongest), hidden SSIDs dropped, strongest
// first.
func Networks(results []ScanResult) []Network {
	best := map[string]ScanResult{}
	for _, r := range results {
		if r.Frequency < 2400 || r.Frequency > 2500 || strings.Trim(r.SSID, "\x00") == "" {
			continue
		}
		if b, ok := best[r.SSID]; !ok || r.Signal > b.Signal {
			best[r.SSID] = r
		}
	}
	out := make([]Network, 0, len(best))
	for _, r := range best {
		out = append(out, Network{SSID: r.SSID, Signal: Bars(r.Signal), Secure: Secure(r.Flags), DBm: r.Signal})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DBm != out[j].DBm {
			return out[i].DBm > out[j].DBm
		}
		return out[i].SSID < out[j].SSID
	})
	return out
}

// ParseStatus parses STATUS's key=value lines.
func ParseStatus(s string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), "=")
		if ok {
			m[k] = v
		}
	}
	return m
}

// EventKind classifies the events Join watches for.
type EventKind int

const (
	EvOther EventKind = iota
	EvConnected
	EvDisconnected
	EvWrongKey
	EvNotFound
	EvScanResults
)

// ClassifyEvent recognises the events that decide a join.
func ClassifyEvent(ev string) EventKind {
	switch {
	case strings.HasPrefix(ev, "CTRL-EVENT-CONNECTED"):
		return EvConnected
	case strings.HasPrefix(ev, "CTRL-EVENT-SSID-TEMP-DISABLED") && strings.Contains(ev, "reason=WRONG_KEY"),
		strings.Contains(ev, "pre-shared key may be incorrect"),
		strings.HasPrefix(ev, "CTRL-EVENT-AUTH-REJECT"):
		return EvWrongKey
	case strings.HasPrefix(ev, "CTRL-EVENT-NETWORK-NOT-FOUND"):
		return EvNotFound
	case strings.HasPrefix(ev, "CTRL-EVENT-DISCONNECTED"):
		return EvDisconnected
	case strings.HasPrefix(ev, "CTRL-EVENT-SCAN-RESULTS"):
		return EvScanResults
	}
	return EvOther
}
