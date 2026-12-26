// Command frame-agent is the program that runs on a photo frame: it draws to the
// framebuffer, reads the touchscreen, runs Wi-Fi and the setup hotspot itself, and shows the
// household's photos from the Frames server. --dev runs it on a Mac with a browser preview;
// --tv runs it inside the Android TV app (tv/), which shows the preview's /kiosk page.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Android keeps zone data where Go doesn't look

	"github.com/nathancoleman/frames/agent/internal/agent"
	"github.com/nathancoleman/frames/agent/internal/api"
	"github.com/nathancoleman/frames/agent/internal/clock"
	"github.com/nathancoleman/frames/agent/internal/display"
	"github.com/nathancoleman/frames/agent/internal/events"
	"github.com/nathancoleman/frames/agent/internal/geom"
	"github.com/nathancoleman/frames/agent/internal/motion"
	"github.com/nathancoleman/frames/agent/internal/netx"
	"github.com/nathancoleman/frames/agent/internal/provision"
	"github.com/nathancoleman/frames/agent/internal/render"
	"github.com/nathancoleman/frames/agent/internal/sntp"
	"github.com/nathancoleman/frames/agent/internal/store"
	"github.com/nathancoleman/frames/agent/internal/sysinfo"
	"github.com/nathancoleman/frames/agent/internal/touch"
	"github.com/nathancoleman/frames/agent/internal/wifi"
	"github.com/nathancoleman/frames/agent/internal/wifi/dhcp"
)

var version = "dev"

func main() {
	isLinux := runtime.GOOS == "linux"
	defData := "/data/frames"
	if !isLinux {
		defData = "./devdata"
	}
	var (
		dev         = flag.Bool("dev", false, "development backends: browser preview display and touch, fake Wi-Fi, no clock setting")
		tv          = flag.Bool("tv", false, "Android TV app: preview display on 127.0.0.1 (shown by the app's WebView at /kiosk), network run by Android, no Wi-Fi, setup API or clock setting")
		modelFlag   = flag.String("model", "", "model reported in hello (default: the device's; the TV app passes \"Android TV (<manufacturer> <model>)\")")
		server      = flag.String("server", "https://frames.nathancoleman.dev", "Frames server (plain http only for localhost)")
		dataDir     = flag.String("data", defData, "data directory: identity, saved Wi-Fi, state, events, photo cache")
		caFile      = flag.String("ca-file", "", "PEM roots to trust instead of the embedded ISRG Root X1/X2 (development)")
		cacheMB     = flag.Int("cache-mb", 400, "photo cache size in MB")
		rotate      = flag.Int("rotate", 0, "rotate the picture clockwise onto the panel: 0, 90, 180 or 270 (BIUFRAME: 270)")
		portraitRot = flag.Int("portrait-rotate", 90, "how portrait content is turned on a landscape display: 90 or 270")
		fbPath      = flag.String("fb", "/dev/graphics/fb0", "framebuffer device (/dev/fb0 on mainline Linux)")
		touchDev    = flag.String("touch-device", "", "evdev touchscreen (default: search /dev/input/event*)")
		touchRot    = flag.Int("touch-rotate", -1, "touch rotation if it differs from --rotate")
		touchSwap   = flag.Bool("touch-swap-xy", false, "swap the touch axes before scaling")
		touchInvX   = flag.Bool("touch-invert-x", false, "invert the touch x axis")
		touchInvY   = flag.Bool("touch-invert-y", false, "invert the touch y axis")
		noMotion    = flag.Bool("no-motion", false, "ignore the accelerometer")
		accelAxes   = flag.String("accel-axes", "x,y", "accelerometer axes as display right,down; e.g. -y,x")
		iface       = flag.String("iface", "wlan0", "Wi-Fi client interface")
		apIface     = flag.String("ap-iface", "", "hotspot interface (default: --iface)")
		wpaBin      = flag.String("wpa-supplicant", "/system/bin/wpa_supplicant", "wpa_supplicant binary")
		hostapdBin  = flag.String("hostapd", "/system/bin/hostapd", "hostapd binary")
		ipBin       = flag.String("ip-bin", "/system/bin/ip", "ip binary")
		insmodBin   = flag.String("insmod", "/system/bin/insmod", "insmod binary")
		wifiModule  = flag.String("wifi-module", "", "Wi-Fi driver .ko to load at start (the framework normally does it)")
		wifiModArgs = flag.String("wifi-module-args", "", "arguments for --wifi-module")
		wifiDriver  = flag.String("wifi-driver", "nl80211", "wpa_supplicant/hostapd driver")
		wifiConf    = flag.String("wifi-conf-dir", "", "wpa_supplicant/hostapd config dir (default: <data>/wifi)")
		wifiUID     = flag.Int("wifi-uid", 0, "chown the Wi-Fi config and run dirs to this uid:gid so a privilege-dropping wpa_supplicant/hostapd can read them (Android: 1010; 0 = leave as root)")
		runDir      = flag.String("run-dir", "", "control sockets (default: <data>/run)")
		country     = flag.String("country", "US", "Wi-Fi regulatory country")
		channel     = flag.Int("channel", 6, "hotspot channel (2.4 GHz)")
		setupAddr   = flag.String("setup-addr", "", "setup API address (default :8080; 127.0.0.1:8080 with --dev)")
		portalAddr  = flag.String("portal-addr", "", "no-app setup page address (default :80; 127.0.0.1:8081 with --dev)")
		ntp         = flag.Bool("ntp", true, "set the clock by SNTP before talking to the server (Linux only)")
		ntpServers  = flag.String("ntp-servers", "0.pool.ntp.org,1.pool.ntp.org,2.pool.ntp.org", "SNTP servers; the median offset wins")
		dnsFallback = flag.String("dns", "1.1.1.1,8.8.8.8", "DNS servers if the DHCP lease gives none")
		tz          = flag.String("tz", "", "time zone for the night window (default: $TZ, persist.sys.timezone, system)")
		shuffle     = flag.Bool("shuffle", true, "shuffle the playlist")
		crossfade   = flag.Bool("crossfade", true, "crossfade between photos if the display is fast enough")
		previewAddr = flag.String("preview-addr", "", "--dev/--tv preview page (default localhost:8098; --tv: 127.0.0.1:8098, loopback only)")
		devSize     = flag.String("dev-size", "1280x800", "--dev/--tv screen size")
		showVersion = flag.Bool("version", false, "print the version and exit")
		splashOnly  = flag.Bool("splash", false, "take the display, draw the boot splash and exit (boot.sh runs this the moment the framework stops)")
	)
	flag.Parse()
	if *showVersion {
		fmt.Println(version, "build", build)
		return
	}
	if *dev && *tv {
		must(fmt.Errorf("--dev and --tv don't go together"))
	}
	if *previewAddr == "" {
		*previewAddr = "localhost:8098"
		if *tv {
			*previewAddr = "127.0.0.1:8098"
		}
	}
	if *tv {
		must(loopbackOnly(*previewAddr))
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	logf := log.Printf
	logf("frame-agent %s (%s/%s)", version, runtime.GOOS, runtime.GOARCH)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rot, err := geom.ParseRotation(*rotate)
	must(err)
	pRot, err := geom.ParseRotation(*portraitRot)
	must(err)
	st, err := store.Open(*dataDir)
	must(err)
	id, created, err := st.LoadIdentity()
	must(err)
	if created {
		logf("new identity: frame %s", id.FrameID)
	}
	cache, err := store.OpenCache(filepath.Join(*dataDir, "cache"), int64(*cacheMB)<<20)
	must(err)
	loc, locName := sysinfo.Location(*tz)
	logf("frame %s, time zone %s", id.FrameID, locName)

	client, err := api.New(*server, id.FrameID, id.Secret, *caFile)
	must(err)
	serverURL, _ := url.Parse(*server)
	netx.SetFallback(strings.Split(*dnsFallback, ","))

	var (
		disp     display.Display
		contacts <-chan touch.Contact
		sensor   motion.Sensor
		radio    wifi.WiFi
		model    string
		syncTime func(context.Context) error
	)
	if *tv {
		// Android runs the network; the app shows the preview's /kiosk page full screen and
		// turns remote keys into /touch presses. No motion sensor, no setup API, no SNTP.
		w, h, err := parseSize(*devSize)
		must(err)
		prev := display.NewPreview(w, h)
		ch := make(chan touch.Contact, 16)
		prev.OnPointer = func(x, y int, down bool) {
			select {
			case ch <- touch.Contact{Down: down, X: x, Y: y, Time: time.Now()}:
			default:
			}
		}
		must(prev.Listen(*previewAddr))
		logf("kiosk: http://%s/kiosk (%dx%d)", prev.Addr(), w, h)
		disp, contacts = prev, ch
		model = tvModel(*modelFlag, sysinfo.Getprop)
		*setupAddr = ""
		must(writePID(filepath.Join(*dataDir, "agent.pid")))
	} else if *dev {
		w, h, err := parseSize(*devSize)
		must(err)
		prev := display.NewPreview(w, h)
		ch := make(chan touch.Contact, 16)
		prev.OnPointer = func(x, y int, down bool) {
			select {
			case ch <- touch.Contact{Down: down, X: x, Y: y, Time: time.Now()}:
			default:
			}
		}
		fake := motion.NewFake()
		prev.OnMove = fake.Move
		must(prev.Listen(*previewAddr))
		logf("preview: http://%s", *previewAddr)
		disp, contacts, sensor = prev, ch, fake
		radio = wifi.NewFake()
		model = "dev frame (" + sysinfo.Model() + ")"
		if *setupAddr == "" {
			*setupAddr = "127.0.0.1:8080"
		}
		if *portalAddr == "" {
			*portalAddr = "127.0.0.1:8081"
		}
	} else {
		model = sysinfo.Model()
		fb, err := display.OpenFramebuffer(*fbPath, rot, logf)
		must(err)
		if *splashOnly {
			// Draw at once to cover the freed buffer, then turn it upright if the accelerometer
			// says the frame is standing another way.
			w, h := fb.Size()
			must(fb.Show(render.Splash(w, h)))
			must(fb.SetPower(true))
			if axes, err := motion.ParseAxisMap(*accelAxes); err == nil && !*noMotion {
				sctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				if sensor, err := motion.Open(sctx, axes, logf); err == nil {
					for sctx.Err() == nil {
						if r, ok := sensor.Down(); ok {
							if r != 0 {
								lw, lh := r.LogicalSize(w, h)
								must(fb.Show(geom.Rotate(render.Splash(lw, lh), r)))
							}
							break
						}
						time.Sleep(50 * time.Millisecond)
					}
				}
				cancel()
			}
			fb.Close()
			return
		}
		disp = fb
		pw, ph := fb.PanelSize()
		tr := rot
		if *touchRot >= 0 {
			tr, err = geom.ParseRotation(*touchRot)
			must(err)
		}
		m := touch.Mapper{PanelW: pw, PanelH: ph, Rotation: tr, SwapXY: *touchSwap, InvertX: *touchInvX, InvertY: *touchInvY}
		if c, err := touch.OpenTouch(ctx, *touchDev, m, logf); err != nil {
			logf("touch: %v (continuing without touch)", err)
		} else {
			contacts = c
		}
		if !*noMotion {
			axes, err := motion.ParseAxisMap(*accelAxes)
			must(err)
			if s, err := motion.Open(ctx, axes, logf); err != nil {
				logf("motion: %v", err)
			} else {
				sensor = s
			}
		}
		if *wifiConf == "" {
			*wifiConf = filepath.Join(*dataDir, "wifi")
		}
		if *runDir == "" {
			*runDir = filepath.Join(*dataDir, "run")
		}
		// The data dir is otherwise root-only (0700); open the execute bit so the privilege-
		// dropping wpa_supplicant/hostapd (running as the wifi user) can traverse into it to reach
		// their config under <data>/wifi and <data>/run. 0711 allows traverse, not listing, and
		// the sensitive files inside stay 0600/0700 root-owned.
		if *wifiUID > 0 {
			if err := os.Chmod(*dataDir, 0o711); err != nil {
				logf("wifi: chmod %s 0711: %v", *dataDir, err)
			}
		}
		lw := wifi.NewLinux(wifi.LinuxConfig{
			Iface: *iface, APIface: *apIface, Driver: *wifiDriver,
			WpaSupplicant: *wpaBin, Hostapd: *hostapdBin, IPBin: *ipBin, Insmod: *insmodBin,
			Module: *wifiModule, ModuleArgs: *wifiModArgs,
			ConfDir: *wifiConf, RunDir: *runDir, WifiUID: *wifiUID, Country: *country, Channel: *channel,
			Hostname: id.HotspotSSID(),
			OnLease:  func(l dhcp.LeaseInfo) { netx.SetDNS(l.DNS) },
			Logf:     logf,
		})
		if err := lw.Start(); err != nil {
			logf("wifi: %v", err)
		}
		radio = lw
		if *setupAddr == "" {
			*setupAddr = ":8080"
		}
		if *portalAddr == "" {
			*portalAddr = ":80"
		}
		if isLinux && !*tv {
			openPortal(logf)
		}
		if *ntp && isLinux {
			servers := strings.Split(*ntpServers, ",")
			syncTime = func(ctx context.Context) error {
				off, n, err := sntp.Median(ctx, netx.Dial, servers)
				if err != nil {
					return err
				}
				logf("time: offset %s from %d servers", off.Round(time.Millisecond), n)
				if off.Abs() < time.Second {
					return nil
				}
				return sntp.SetClock(off)
			}
		}
	}

	checkInternet := func(ctx context.Context) error {
		if *dev || api.IsLocalDev(serverURL) {
			return nil
		}
		port := serverURL.Port()
		if port == "" {
			port = "443"
		}
		if isLinux && !*tv {
			// A server that moved is otherwise blocked by the firewall's pinned addresses.
			if err := followServer(ctx, serverURL.Hostname(), *dataDir, logf); err != nil {
				logf("firewall: %v", err)
			}
		}
		c, err := netx.Dial(ctx, "tcp", net.JoinHostPort(serverURL.Hostname(), port))
		if err != nil {
			return err
		}
		return c.Close()
	}

	if *modelFlag != "" {
		model = *modelFlag
	}
	hotspotPass := store.HotspotPassphrase()
	pcfg := provision.DefaultConfig()
	pcfg.HotspotSSID, pcfg.HotspotPass = id.HotspotSSID(), hotspotPass
	pcfg.Managed = *tv
	prov := provision.New(pcfg, radio, st, clock.Real{}, checkInternet, logf)

	a := agent.New(agent.Config{
		Identity: id, Store: st, Cache: cache, Display: disp, Contacts: contacts, Motion: sensor,
		Prov: prov, API: client, Events: events.Open(filepath.Join(*dataDir, "events.json"), 200),
		Model: model, Version: version, Loc: loc, Shuffle: *shuffle, PortraitRotation: pRot,
		Crossfade: *crossfade, SetupAddr: *setupAddr, PortalAddr: *portalAddr, HotspotSSID: id.HotspotSSID(), HotspotPass: hotspotPass,
		SyncTime: syncTime, TV: *tv, Logf: logf,
	})
	if isLinux && !*dev && !*tv {
		go selfUpdate(ctx, client, a.Quiet, stop, logf)
		go followServerEvery(ctx, serverURL.Hostname(), *dataDir, 30*time.Minute, logf)
	}
	if err := a.Run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
	disp.Close()
}

func parseSize(s string) (int, int, error) {
	var w, h int
	if _, err := fmt.Sscanf(s, "%dx%d", &w, &h); err != nil || w < 16 || h < 16 || w > 2048 || h > 2048 {
		return 0, 0, fmt.Errorf("--dev-size %q: want WxH, each 16–2048", s)
	}
	return w, h, nil
}

// loopbackOnly refuses a --tv preview address other apps on the network could reach: the
// preview takes touches.
func loopbackOnly(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--preview-addr %q: %v", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("--preview-addr %q: --tv serves the preview on loopback only", addr)
}

// tvModel is the hello model on Android TV: the app's --model, else built from the system
// properties.
func tvModel(flagValue string, getprop func(string) string) string {
	if flagValue != "" {
		return flagValue
	}
	m := strings.TrimSpace(getprop("ro.product.manufacturer") + " " + getprop("ro.product.model"))
	if m == "" {
		return "Android TV"
	}
	return "Android TV (" + m + ")"
}

// writePID records this process so the TV app can stop a copy that outlived it.
func writePID(path string) error {
	return os.WriteFile(path, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600)
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
