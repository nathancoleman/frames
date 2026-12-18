package wifi

import (
	"bufio"
	"context"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nathancoleman/frames/agent/internal/wifi/dhcp"
	"github.com/nathancoleman/frames/agent/internal/wifi/dnsd"
	"github.com/nathancoleman/frames/agent/internal/wifi/wpactrl"
)

// HotspotIP is the frame's address on its setup hotspot (the address the iOS app expects).
var HotspotIP = net.IPv4(192, 168, 43, 1).To4()

// LinuxConfig holds the paths and names for the real radio.
type LinuxConfig struct {
	Iface         string // client interface, wlan0
	APIface       string // hotspot interface; defaults to Iface
	Driver        string // wpa_supplicant/hostapd driver, nl80211
	WpaSupplicant string // /system/bin/wpa_supplicant
	Hostapd       string // /system/bin/hostapd
	IPBin         string // /system/bin/ip
	Insmod        string // /system/bin/insmod
	Module        string // optional .ko to load first
	ModuleArgs    string
	ConfDir       string // our wpa_supplicant.conf and hostapd.conf (0600)
	RunDir        string // control sockets
	WifiUID       int    // if >0, chown the config + run dirs to this uid:gid. Android's system
	// wpa_supplicant/hostapd drop to the "wifi" user (1010) right after start and then can't read
	// root-owned 0600 configs ("Permission denied", exit 255). Mainline runs as root: leave 0.
	Country       string
	Channel       int
	Hostname      string
	JoinTimeout   time.Duration
	// OnLease is called with each new lease (to set DNS servers).
	OnLease func(dhcp.LeaseInfo)
	Logf    func(string, ...any)
}

type mode int

const (
	modeOff mode = iota
	modeClient
	modeAP
)

// Linux drives wpa_supplicant and hostapd directly.
type Linux struct {
	cfg LinuxConfig

	mu       sync.Mutex
	mode     mode
	wpa      *proc
	ctrl     *wpactrl.Conn
	hostapd  *proc
	apCancel context.CancelFunc
	keepStop context.CancelFunc
	lease    *dhcp.LeaseInfo
	leaseAt  time.Time
	bssid    string
	state    string
	scan     []Network
}

func NewLinux(cfg LinuxConfig) *Linux {
	if cfg.APIface == "" {
		cfg.APIface = cfg.Iface
	}
	if cfg.JoinTimeout == 0 {
		cfg.JoinTimeout = 45 * time.Second
	}
	if cfg.Channel == 0 {
		cfg.Channel = 6
	}
	return &Linux{cfg: cfg}
}

func (l *Linux) logf(f string, a ...any) { l.cfg.Logf("wifi: "+f, a...) }

func (l *Linux) wpaConf() string     { return filepath.Join(l.cfg.ConfDir, "wpa_supplicant.conf") }
func (l *Linux) wpaCtrlDir() string  { return filepath.Join(l.cfg.RunDir, "wpa_supplicant") }
func (l *Linux) hostapdConf() string { return filepath.Join(l.cfg.ConfDir, "hostapd.conf") }

// killStale stops wpa_supplicant/hostapd processes left by an earlier run of the agent (they
// outlive it when it's restarted, keep wlan0, and make the new ones exit at start). It only
// touches processes whose command line names our own config files.
func (l *Linux) killStale() {
	mine := []string{l.wpaConf(), l.hostapdConf()}
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid := e.Name()
		if pid == "" || pid[0] < '0' || pid[0] > '9' {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		if err != nil {
			continue
		}
		cmd := strings.ReplaceAll(string(b), "\x00", " ")
		for _, m := range mine {
			if strings.Contains(cmd, m) {
				var n int
				fmt.Sscan(pid, &n)
				if n > 0 && n != os.Getpid() {
					if p, err := os.FindProcess(n); err == nil {
						_ = p.Kill()
						l.logf("stopped leftover %s (pid %d)", strings.Fields(cmd)[0], n)
					}
				}
				break
			}
		}
	}
}

// chownWifi hands a path to the "wifi" user so the privilege-dropping wpa_supplicant/hostapd
// can read it. No-op when WifiUID is 0 (mainline, everything runs as root).
func (l *Linux) chownWifi(path string) {
	if l.cfg.WifiUID > 0 {
		_ = os.Chown(path, l.cfg.WifiUID, l.cfg.WifiUID)
	}
}

func (l *Linux) ip(args ...string) error {
	out, err := exec.Command(l.cfg.IPBin, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Start loads the driver and starts client mode.
func (l *Linux) Start() error {
	l.killStale()
	for _, d := range []string{l.cfg.ConfDir, l.cfg.RunDir, l.wpaCtrlDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		l.chownWifi(d)
	}
	// Hand any config left from an earlier run (or an upgrade) to the wifi user too; writeWpaConf
	// skips a file that already exists, so it wouldn't be re-chowned otherwise.
	for _, f := range []string{l.wpaConf(), l.hostapdConf()} {
		if _, err := os.Stat(f); err == nil {
			l.chownWifi(f)
		}
	}
	if l.cfg.Module != "" {
		args := append([]string{l.cfg.Module}, strings.Fields(l.cfg.ModuleArgs)...)
		if out, err := exec.Command(l.cfg.Insmod, args...).CombinedOutput(); err != nil && !strings.Contains(string(out), "exists") {
			l.logf("insmod %s: %v %s", l.cfg.Module, err, strings.TrimSpace(string(out)))
		}
	}
	for i := 0; i < 50; i++ { // the interface appears a moment after the module loads
		if _, err := net.InterfaceByName(l.cfg.Iface); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Android's policy routing ends in "unreachable"; make sure the main table is consulted.
	if out, err := exec.Command(l.cfg.IPBin, "rule", "show").Output(); err == nil && !strings.Contains(string(out), "100:") {
		_ = l.ip("rule", "add", "pref", "100", "lookup", "main")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.startClientLocked()
}

func (l *Linux) writeWpaConfIfMissing() error {
	if _, err := os.Stat(l.wpaConf()); err == nil {
		return nil
	}
	return l.writeWpaConf("")
}

func (l *Linux) writeWpaConf(networks string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "ctrl_interface=%s\nupdate_config=1\nap_scan=1\n", l.wpaCtrlDir())
	if l.cfg.Country != "" {
		fmt.Fprintf(&b, "country=%s\n", l.cfg.Country)
	}
	b.WriteString(networks)
	if err := os.WriteFile(l.wpaConf(), []byte(b.String()), 0o600); err != nil {
		return err
	}
	l.chownWifi(l.wpaConf())
	return nil
}

func (l *Linux) startClientLocked() error {
	if l.mode == modeClient {
		return nil
	}
	if err := l.writeWpaConfIfMissing(); err != nil {
		return err
	}
	_ = l.ip("link", "set", l.cfg.Iface, "up")
	sock := filepath.Join(l.wpaCtrlDir(), l.cfg.Iface)
	os.Remove(sock)
	p, err := startProc(l.cfg.Logf, "wpa_supplicant", l.cfg.WpaSupplicant, "-i", l.cfg.Iface, "-D", l.cfg.Driver, "-c", l.wpaConf())
	if err != nil {
		return err
	}
	var ctrl *wpactrl.Conn
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(sock); err == nil {
			if ctrl, err = wpactrl.DialAs(sock, filepath.Join(l.cfg.RunDir, "client"), l.cfg.WifiUID); err == nil {
				break
			}
		}
		if p.exited() {
			return errors.New("wpa_supplicant exited at start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if ctrl == nil {
		p.stop()
		return errors.New("wpa_supplicant control socket never appeared")
	}
	l.wpa, l.ctrl, l.mode = p, ctrl, modeClient
	ctx, cancel := context.WithCancel(context.Background())
	l.keepStop = cancel
	go l.keeper(ctx)
	return nil
}

func (l *Linux) stopClientLocked() {
	if l.mode != modeClient {
		return
	}
	if l.keepStop != nil {
		l.keepStop()
	}
	if l.ctrl != nil {
		l.ctrl.Request("TERMINATE", 2*time.Second)
		l.ctrl.Close()
		l.ctrl = nil
	}
	if l.wpa != nil {
		l.wpa.stop()
		l.wpa = nil
	}
	_ = l.ip("addr", "flush", "dev", l.cfg.Iface)
	l.lease, l.state, l.bssid, l.mode = nil, "", "", modeOff
}

// keeper watches the association and runs DHCP whenever the frame (re)associates, and renews
// at half the lease.
func (l *Linux) keeper(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		l.mu.Lock()
		ctrl := l.ctrl
		l.mu.Unlock()
		if ctrl == nil {
			return
		}
		r, err := ctrl.Request("STATUS", 5*time.Second)
		if err != nil {
			continue
		}
		st := wpactrl.ParseStatus(r)
		l.mu.Lock()
		l.state = st["wpa_state"]
		need := false
		if l.state == "COMPLETED" {
			need = l.lease == nil || st["bssid"] != l.bssid || time.Since(l.leaseAt) > l.lease.Duration/2
		}
		var prev net.IP
		if l.lease != nil {
			prev = l.lease.IP
		}
		bssid := st["bssid"]
		l.mu.Unlock()
		if !need {
			continue
		}
		lease, err := l.dhcp(ctx, prev)
		if err != nil {
			l.logf("dhcp: %v", err)
			continue
		}
		l.mu.Lock()
		if l.mode == modeClient {
			l.lease, l.leaseAt, l.bssid = &lease, time.Now(), bssid
		}
		l.mu.Unlock()
	}
}

func (l *Linux) dhcp(ctx context.Context, prev net.IP) (dhcp.LeaseInfo, error) {
	ifi, err := net.InterfaceByName(l.cfg.Iface)
	if err != nil {
		return dhcp.LeaseInfo{}, err
	}
	conn, err := dhcp.ListenUDP(l.cfg.Iface, nil, 68)
	if err != nil {
		return dhcp.LeaseInfo{}, err
	}
	defer conn.Close()
	c := &dhcp.Client{MAC: ifi.HardwareAddr, Conn: conn, Hostname: l.cfg.Hostname}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	lease, err := c.Obtain(cctx, prev)
	if err != nil {
		return lease, err
	}
	if prev == nil || !prev.Equal(lease.IP) {
		_ = l.ip("addr", "flush", "dev", l.cfg.Iface)
		if err := l.ip("addr", "add", fmt.Sprintf("%s/%d", lease.IP, lease.PrefixLen()), "dev", l.cfg.Iface); err != nil {
			return lease, err
		}
	}
	if lease.Router != nil {
		if err := l.ip("route", "replace", "default", "via", lease.Router.String(), "dev", l.cfg.Iface); err != nil {
			l.logf("%v", err)
		}
	}
	l.logf("lease %s/%d router %v dns %v for %s", lease.IP, lease.PrefixLen(), lease.Router, lease.DNS, lease.Duration)
	if l.cfg.OnLease != nil {
		l.cfg.OnLease(lease)
	}
	return lease, nil
}

func (l *Linux) Connected() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mode == modeClient && l.state == "COMPLETED" && l.lease != nil
}

func (l *Linux) Scan() ([]Network, error) {
	l.mu.Lock()
	if l.mode == modeAP {
		defer l.mu.Unlock()
		return l.scan, errors.New("can't scan while the hotspot is up")
	}
	if err := l.startClientLocked(); err != nil {
		l.mu.Unlock()
		return nil, err
	}
	ctrl := l.ctrl
	l.mu.Unlock()

	mon, err := wpactrl.DialAs(filepath.Join(l.wpaCtrlDir(), l.cfg.Iface), filepath.Join(l.cfg.RunDir, "client"), l.cfg.WifiUID)
	if err == nil {
		defer mon.Close()
		err = mon.Attach()
	}
	if r, _ := ctrl.Request("SCAN", 5*time.Second); strings.TrimSpace(r) != "OK" && !strings.Contains(r, "BUSY") {
		l.logf("SCAN: %s", strings.TrimSpace(r))
	}
	deadline := time.Now().Add(10 * time.Second)
	for err == nil && time.Now().Before(deadline) {
		ev, rerr := mon.ReadEvent(time.Until(deadline))
		if rerr != nil {
			break
		}
		if wpactrl.ClassifyEvent(ev) == wpactrl.EvScanResults {
			break
		}
	}
	if err != nil {
		time.Sleep(5 * time.Second)
	}
	r, err := ctrl.Request("SCAN_RESULTS", 5*time.Second)
	if err != nil {
		return nil, err
	}
	var out []Network
	for _, n := range wpactrl.Networks(wpactrl.ParseScanResults(r)) {
		out = append(out, Network{SSID: n.SSID, Signal: n.Signal, Secure: n.Secure})
	}
	l.mu.Lock()
	l.scan = out
	l.mu.Unlock()
	return out, nil
}

// quoteHex encodes an SSID as wpa_supplicant's unquoted hex form, which needs no escaping.
func quoteHex(s string) string { return hex.EncodeToString([]byte(s)) }

// isHexPSK reports whether s is a 64-character hex string, i.e. an already-derived WPA PSK
// rather than a plaintext passphrase.
func isHexPSK(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (l *Linux) Join(ctx context.Context, ssid, password string) error {
	l.mu.Lock()
	if l.mode == modeAP {
		l.stopAPLocked()
	}
	if err := l.startClientLocked(); err != nil {
		l.mu.Unlock()
		return err
	}
	ctrl := l.ctrl
	l.lease, l.bssid = nil, ""
	l.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, l.cfg.JoinTimeout)
	defer cancel()
	mon, err := wpactrl.DialAs(filepath.Join(l.wpaCtrlDir(), l.cfg.Iface), filepath.Join(l.cfg.RunDir, "client"), l.cfg.WifiUID)
	if err != nil {
		return err
	}
	defer mon.Close()
	if err := mon.Attach(); err != nil {
		return err
	}
	if err := ctrl.OK("REMOVE_NETWORK all"); err != nil {
		return err
	}
	r, err := ctrl.Request("ADD_NETWORK", 5*time.Second)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(r)
	set := []string{"ssid " + quoteHex(ssid), "scan_ssid 1"}
	if password == "" {
		set = append(set, "key_mgmt NONE")
	} else if isHexPSK(password) {
		// A 64-hex pre-derived PSK (e.g. seeded from an existing wpa_supplicant.conf): use as-is.
		set = append(set, "key_mgmt WPA-PSK", "psk "+password)
	} else {
		psk, err := pbkdf2.Key(sha1.New, password, []byte(ssid), 4096, 32)
		if err != nil {
			return err
		}
		set = append(set, "key_mgmt WPA-PSK", "psk "+hex.EncodeToString(psk))
	}
	for _, s := range set {
		if err := ctrl.OK("SET_NETWORK " + id + " " + s); err != nil {
			return err
		}
	}
	if err := ctrl.OK("SELECT_NETWORK " + id); err != nil {
		return err
	}
	fail := func(e error) error {
		ctrl.OK("REMOVE_NETWORK all")
		ctrl.OK("SAVE_CONFIG")
		return e
	}
	notFound := 0
	connected := false
	for !connected {
		dl, _ := ctx.Deadline()
		ev, err := mon.ReadEvent(time.Until(dl))
		if err != nil {
			if ctx.Err() == nil {
				continue
			}
			// Timed out: was it even there?
			if res, err := ctrl.Request("SCAN_RESULTS", 5*time.Second); err == nil {
				found := false
				for _, n := range wpactrl.ParseScanResults(res) {
					found = found || n.SSID == ssid && n.Frequency < 2500
				}
				if !found {
					return fail(ErrNotFound)
				}
			}
			return fail(fmt.Errorf("timed out joining %s", ssid))
		}
		switch wpactrl.ClassifyEvent(ev) {
		case wpactrl.EvConnected:
			connected = true
		case wpactrl.EvWrongKey:
			return fail(ErrWrongPassword)
		case wpactrl.EvNotFound:
			if notFound++; notFound >= 3 {
				return fail(ErrNotFound)
			}
		}
	}
	if err := ctrl.OK("SAVE_CONFIG"); err != nil {
		l.logf("SAVE_CONFIG: %v", err)
	}
	// The keeper runs DHCP; wait for it.
	for {
		if l.Connected() {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: no address from the router", ErrNoInternet)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (l *Linux) Forget() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.mode == modeClient && l.ctrl != nil {
		l.ctrl.OK("REMOVE_NETWORK all")
		l.ctrl.OK("SAVE_CONFIG")
		return nil
	}
	return l.writeWpaConf("")
}

func (l *Linux) StartHotspot(ssid, pass string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.mode == modeAP {
		return nil
	}
	l.stopClientLocked()
	conf := fmt.Sprintf(`interface=%s
driver=%s
ctrl_interface=%s
ssid=%s
utf8_ssid=1
hw_mode=g
channel=%d
wmm_enabled=1
auth_algs=1
ignore_broadcast_ssid=0
wpa=2
wpa_key_mgmt=WPA-PSK
rsn_pairwise=CCMP
wpa_passphrase=%s
`, l.cfg.APIface, l.cfg.Driver, filepath.Join(l.cfg.RunDir, "hostapd"), ssid, l.cfg.Channel, pass)
	if l.cfg.Country != "" {
		conf += "country_code=" + l.cfg.Country + "\nieee80211d=1\n"
	}
	if err := os.WriteFile(l.hostapdConf(), []byte(conf), 0o600); err != nil {
		return err
	}
	l.chownWifi(l.hostapdConf())
	_ = l.ip("addr", "flush", "dev", l.cfg.APIface)
	_ = l.ip("link", "set", l.cfg.APIface, "up")
	p, err := startProc(l.cfg.Logf, "hostapd", l.cfg.Hostapd, l.hostapdConf())
	if err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	if p.exited() {
		return errors.New("hostapd exited; the driver may not support AP mode")
	}
	if err := l.ip("addr", "add", HotspotIP.String()+"/24", "dev", l.cfg.APIface); err != nil {
		p.stop()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	dconn, err := dhcp.ListenUDP(l.cfg.APIface, nil, 67)
	if err != nil {
		cancel()
		p.stop()
		return fmt.Errorf("dhcp server: %w", err)
	}
	go dhcp.NewServer(HotspotIP).Serve(ctx, dconn, l.cfg.Logf)
	if nconn, err := dhcp.ListenUDP(l.cfg.APIface, HotspotIP, 53); err == nil {
		go dnsd.Serve(ctx, nconn, HotspotIP)
	} else {
		l.logf("dns: %v", err)
	}
	l.hostapd, l.apCancel, l.mode = p, cancel, modeAP
	l.logf("hotspot %s up on %s", ssid, l.cfg.APIface)
	return nil
}

func (l *Linux) stopAPLocked() {
	if l.mode != modeAP {
		return
	}
	l.apCancel()
	l.hostapd.stop()
	l.hostapd = nil
	_ = l.ip("addr", "flush", "dev", l.cfg.APIface)
	l.mode = modeOff
}

func (l *Linux) StopHotspot() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.mode != modeAP {
		return
	}
	l.stopAPLocked()
	if err := l.startClientLocked(); err != nil {
		l.logf("client mode: %v", err)
	}
}

// proc is a supervised child process whose output goes to the log.
type proc struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func startProc(logf func(string, ...any), name, bin string, args ...string) (*proc, error) {
	cmd := exec.Command(bin, args...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	p := &proc{cmd: cmd, done: make(chan struct{})}
	go func() {
		s := bufio.NewScanner(pr)
		for s.Scan() {
			logf("%s: %s", name, s.Text())
		}
	}()
	go func() {
		err := cmd.Wait()
		logf("%s exited: %v", name, err)
		pw.Close()
		close(p.done)
	}()
	return p, nil
}

func (p *proc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *proc) stop() {
	if p.exited() {
		return
	}
	p.cmd.Process.Signal(os.Interrupt)
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		p.cmd.Process.Kill()
		<-p.done
	}
}
