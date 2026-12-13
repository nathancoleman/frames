// Command frame-agent is the program that runs on a photo frame: it draws to the
// framebuffer, reads the touchscreen, runs Wi-Fi and the setup hotspot itself, and shows the
// household's photos from the Frames server. --dev runs it on a Mac with a browser preview.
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
		runDir      = flag.String("run-dir", "", "control sockets (default: <data>/run)")
		country     = flag.String("country", "US", "Wi-Fi regulatory country")
		channel     = flag.Int("channel", 6, "hotspot channel (2.4 GHz)")
		setupAddr   = flag.String("setup-addr", "", "setup API address (default :8080; 127.0.0.1:8080 with --dev)")
		ntp         = flag.Bool("ntp", true, "set the clock by SNTP before talking to the server (Linux only)")
		ntpServers  = flag.String("ntp-servers", "0.pool.ntp.org,1.pool.ntp.org,2.pool.ntp.org", "SNTP servers; the median offset wins")
		dnsFallback = flag.String("dns", "1.1.1.1,8.8.8.8", "DNS servers if the DHCP lease gives none")
		tz          = flag.String("tz", "", "time zone for the night window (default: $TZ, persist.sys.timezone, system)")
		shuffle     = flag.Bool("shuffle", true, "shuffle the playlist")
		crossfade   = flag.Bool("crossfade", true, "crossfade between photos if the display is fast enough")
		previewAddr = flag.String("preview-addr", "localhost:8098", "--dev preview page")
		devSize     = flag.String("dev-size", "1280x800", "--dev screen size")
		showVersion = flag.Bool("version", false, "print the version and exit")
	)
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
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
		model    = sysinfo.Model()
		syncTime func(context.Context) error
	)
	if *dev {
		var w, h int
		if _, err := fmt.Sscanf(*devSize, "%dx%d", &w, &h); err != nil {
			must(fmt.Errorf("--dev-size: %v", err))
		}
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
		model = "dev frame (" + model + ")"
		if *setupAddr == "" {
			*setupAddr = "127.0.0.1:8080"
		}
	} else {
		fb, err := display.OpenFramebuffer(*fbPath, rot, logf)
		must(err)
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
		lw := wifi.NewLinux(wifi.LinuxConfig{
			Iface: *iface, APIface: *apIface, Driver: *wifiDriver,
			WpaSupplicant: *wpaBin, Hostapd: *hostapdBin, IPBin: *ipBin, Insmod: *insmodBin,
			Module: *wifiModule, ModuleArgs: *wifiModArgs,
			ConfDir: *wifiConf, RunDir: *runDir, Country: *country, Channel: *channel,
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
		c, err := netx.Dial(ctx, "tcp", net.JoinHostPort(serverURL.Hostname(), port))
		if err != nil {
			return err
		}
		return c.Close()
	}

	hotspotPass := store.HotspotPassphrase()
	pcfg := provision.DefaultConfig()
	pcfg.HotspotSSID, pcfg.HotspotPass = id.HotspotSSID(), hotspotPass
	prov := provision.New(pcfg, radio, st, clock.Real{}, checkInternet, logf)

	a := agent.New(agent.Config{
		Identity: id, Store: st, Cache: cache, Display: disp, Contacts: contacts, Motion: sensor,
		Prov: prov, API: client, Events: events.Open(filepath.Join(*dataDir, "events.json"), 200),
		Model: model, Version: version, Loc: loc, Shuffle: *shuffle, PortraitRotation: pRot,
		Crossfade: *crossfade, SetupAddr: *setupAddr, HotspotSSID: id.HotspotSSID(), HotspotPass: hotspotPass,
		SyncTime: syncTime, Logf: logf,
	})
	if err := a.Run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
	disp.Close()
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
