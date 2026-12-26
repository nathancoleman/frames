# frame-agent

The program that runs on the photo frames. It replaces the Android UI entirely. It runs as a root
service with the Android framework stopped (zygote, surfaceflinger and the vendor apps never run),
and it:

- draws to the Linux framebuffer,
- reads the touchscreen from evdev,
- runs Wi-Fi itself: wpa_supplicant for the home network, and hostapd plus a built-in DHCP and
  DNS server for the setup hotspot,
- talks to the Frames server (section 2 of [`../docs/api.md`](../docs/api.md)) and serves the
  setup API on the hotspot (section 3).

It's one static Go binary (`CGO_ENABLED=0`, armv7) with no Android dependencies. The same binary
should run on a minimal mainline Linux later (`--fb /dev/fb0`, `--wpa-supplicant /usr/sbin/...`).

## Architecture

```
cmd/frame-agent        flags; picks the Linux or --dev backends and wires everything
internal/agent         the main loop: screens, slideshow, touch zones, commands, events, photo downloads
internal/provision     Wi-Fi state machine (STARTING/SETUP/CONNECTING/ONLINE), ported from Provisioning.java
internal/slideshow     interval, shuffle, night window, manual override, commands (from Slideshow.java)
internal/setupapi      section 3: /setup/v1/* with X-Claim-Key (constant-time compare)
internal/api           section 2 client; trusts only the embedded ISRG roots (certs/)
internal/display       Display interface: Linux fbdev (ioctls, 16/24/32 bpp, any RGB order, rotation,
                       FBIOBLANK + backlight), the --dev browser preview, and Memory for tests
internal/touch         evdev decoding (32/64-bit input_event, MT protocols A and B, single touch),
                       axis scaling with EVIOCGABS, rotation, tap/hold recognition
internal/motion        accelerometer (IIO sysfs or evdev): "moved" and which way is down
internal/wifi          WiFi interface, the Linux backend (wpa_supplicant + hostapd processes) and a fake
internal/wifi/wpactrl  wpa_supplicant control socket protocol and SCAN_RESULTS/STATUS parsers
internal/wifi/dhcp     DHCP server for the hotspot and DHCP client for the home network
internal/wifi/dnsd     answers every A query with 192.168.43.1 on the hotspot
internal/store         identity.json, wifi.json (0600), state.json, the LRU photo cache
internal/events        event queue: memory + disk while offline, capped at 200, sent in batches
internal/render        screens in pure Go: Go fonts, QR codes (rsc.io/qr), photo scaling, crossfade
internal/sntp          SNTP client (median of three servers) and settimeofday
internal/netx          DNS from the DHCP lease (Android has no resolver once the framework is stopped)
certs/                 ISRG Root X1 and X2 PEMs, embedded
deploy/                install.sh / uninstall.sh over adb, boot and firewall scripts, vendor-packages.txt
```

The `Display`, touch source, `motion.Sensor` and `wifi.WiFi` each have a Linux backend and a dev or
fake backend. One goroutine (the agent loop) owns all screen state. Long polling, event flushing,
downloads and provisioning report to it over channels.

### Behaviour

- **Boot:** load or create `identity.json` (frameId, secret, claimKey from crypto/rand). With a
  saved network, join it. Otherwise go to setup.
- **Setup:**
  1. Scan first, because the radio can't scan in AP mode.
  2. Start hotspot `Frame-XXXX` with a new random 8-character passphrase each boot.
  3. Show a Wi-Fi QR code for the hotspot (`WIFI:T:WPA;S:…;P:…;;`). Serve the setup API on 8080
     and, on 80, the setup page that phones with no app open from it (docs/api.md section 3).
  4. When the phone first makes a request, show "Phone connected. Choose Wi-Fi on your phone."
  5. After `POST /setup/v1/wifi`, show "Joining <ssid>…", drop the hotspot 1.5 s later and join.
  6. If the join fails, go back to the hotspot and show the error under the QR code. The error says
     whether the password was wrong, the network wasn't found (2.4 GHz only), or there was no
     internet.
- **Saved-network retry:** in setup with a saved network, every 5 minutes the agent drops the
  hotspot for up to 30 s to retry it. It skips the retry if a phone used the setup API in the last
  3 minutes.
- **Online:**
  1. Run SNTP, then `hello`.
  2. Long-poll `state` with `rev`, with exponential backoff and jitter on errors.
  3. Unclaimed: show "Online. Finish on your iPhone." with a QR code holding id and key.
  4. Claimed: run the slideshow. Photos download at the current logical size (`fit=fill`), with
     the next 3 prefetched, into an LRU cache of rendered JPEGs (default 400 MB).
- **Captions:** each playlist item's `caption` and `location` are drawn over the photo in white,
  at `captionPosition` relative to the screen as hung, with 4% margins and a soft dark gradient
  behind them.
  - The caption uses Go Medium at about 34 px on 1280×800, scaled by the short edge. It wraps to
    at most 3 lines, 60% of the screen wide, with an ellipsis past that.
  - The location sits underneath at about 22 px, after a vector map pin.
  - `showCaptions` and `showLocation` hide each one.
  - The cache holds the photo without text. Text is drawn at show time, so a caption edit
    redraws without a download, and captions crossfade with the photo.
- **Offline:** a claimed frame keeps showing cached photos while offline. That includes a router
  outage long enough to drop it into setup mode: the hotspot is up, but the photos stay on screen
  unless a phone connects. Hold 10 s to see the setup code.
- **State fields:** `intervalSeconds`, `nightOff` (local time, may cross midnight), `orientation`
  (`auto` uses the accelerometer if there is one, else landscape), and `awake`, which acts like
  a sleep/wake command when it changes.
- **Commands:** next, previous, show, sleep and wake each run once, then the agent POSTs `done`.
  A manual sleep or wake lasts until the next night-window boundary.
- **Touch:**
  - Left third: previous. Right third: next. Middle: a plain tap.
  - Any touch while asleep wakes the frame.
  - Each touch sends a `touched` event with detail `previous`/`next`/`tap`/`wake`.
  - Holding 10 s anywhere opens "Reset Wi-Fi?". Tap the left half to cancel or the right half to
    reset. Reset forgets the network and goes back to setup.
- **Events:** `touched`, `showing` (photoId), `slept`, `woke`, `moved`.
- **Removed from the household:** if the server says `claimed:false` after the frame was claimed,
  the agent wipes the photo cache and shows the claim screen.
- **TLS:** the only roots are ISRG Root X1/X2 (`certs/`), or `--ca-file`. Plain http is allowed
  only for `--server http://localhost…` or `http://127.0.0.1…`.
- **Time:** SNTP to three pool servers before TLS, median offset, again every 12 h (Linux only;
  `--ntp=false` turns it off). The Mac's clock is never touched.

## Run it in development

```sh
cd agent
go run ./cmd/frame-agent --dev --server http://localhost:8090
open http://localhost:8098
```

The preview page shows the screen and updates over SSE:

- A click is a tap. Holding the mouse button 10 s opens the Wi-Fi reset screen.
- "Pick up the frame" sends `moved`.

Wi-Fi is fake. On first run the frame is in setup mode, and the setup API is on
`127.0.0.1:8080`. Act as the phone:

```sh
KEY=$(python3 -c "import json;print(json.load(open('devdata/identity.json'))['claimKey'])")
curl -H "X-Claim-Key: $KEY" localhost:8080/setup/v1/networks
curl -H "X-Claim-Key: $KEY" -d '{"ssid":"fail","password":"whatever1"}' localhost:8080/setup/v1/wifi        # wrong password
curl -H "X-Claim-Key: $KEY" -d '{"ssid":"Coleman Home","password":"whatever1"}' localhost:8080/setup/v1/wifi
```

Then claim the frame from the app, or against the dev server: `FRAMES_DEV=1 FRAMES_ADDR=127.0.0.1:8090`
in `../server`, `POST /api/auth/dev`, `POST /api/frames/claim` with the frameId and claimKey from
`devdata/identity.json`. Delete `devdata/` to start over as a new frame.

## Build and test

```sh
make            # build/frame-agent-linux-armv7 (static) and build/frame-agent-dev
make test       # go vet (mac + linux/arm), go test ./..., and the armv7 cross-build
```

## Flags

| Flag | Default | |
| --- | --- | --- |
| `--dev` | off | browser preview, fake Wi-Fi, no clock setting |
| `--tv` | off | inside the Android TV app (`../tv`): preview display on loopback only (the app shows `/kiosk`), network run by Android (no Wi-Fi, hotspot or setup API), no clock setting, no Wi-Fi reset; unclaimed screen shows `frames://setup?id=…&key=…`; writes `<data>/agent.pid` |
| `--model` | device's | model in hello; the TV app passes `Android TV (<manufacturer> <model>)` |
| `--server` | `https://frames.nathancoleman.dev` | http only for localhost |
| `--data` | `/data/frames` (Linux), `./devdata` | identity, wifi, state, events, cache |
| `--ca-file` | | PEM roots instead of the embedded ISRG roots |
| `--cache-mb` | 400 | photo cache cap |
| `--rotate` | 0 | turn the picture clockwise onto the panel (BIUFRAME: 270) |
| `--portrait-rotate` | 90 | which way portrait content is turned on a landscape display |
| `--fb` | `/dev/graphics/fb0` | `/dev/fb0` on mainline |
| `--touch-device` | search | evdev node of the touchscreen |
| `--touch-rotate` | `--rotate` | if touch needs a different rotation |
| `--touch-swap-xy`, `--touch-invert-x`, `--touch-invert-y` | off | for panels whose touch axes don't follow the framebuffer |
| `--no-motion` | off | ignore the accelerometer |
| `--accel-axes` | `x,y` | accelerometer axes as display right,down, e.g. `-y,x` |
| `--iface`, `--ap-iface` | `wlan0`, same | client and hotspot interfaces |
| `--wpa-supplicant`, `--hostapd`, `--ip-bin`, `--insmod` | `/system/bin/...` | binaries |
| `--wifi-module`, `--wifi-module-args` | | driver to insmod at start (the framework did this before) |
| `--wifi-driver` | `nl80211` | |
| `--wifi-conf-dir`, `--run-dir` | `<data>/wifi`, `<data>/run` | our own wpa_supplicant.conf/hostapd.conf (0600) and control sockets |
| `--country`, `--channel` | `US`, 6 | hotspot |
| `--setup-addr` | `:8080` (dev `127.0.0.1:8080`) | setup API, only up during setup |
| `--ntp`, `--ntp-servers` | on, `0/1/2.pool.ntp.org` | |
| `--dns` | `1.1.1.1,8.8.8.8` | if the DHCP lease has no DNS |
| `--tz` | `$TZ`, `persist.sys.timezone` | for the night window (zone data is embedded) |
| `--shuffle`, `--crossfade` | on | crossfade turns itself off if one frame write takes > 40 ms |
| `--preview-addr`, `--dev-size` | `localhost:8098` (`--tv`: `127.0.0.1:8098`), `1280x800` | `--dev`/`--tv` only. `/` is the preview page, `/kiosk` the screen alone (full-bleed on black, preloads each frame and skips stale ones) |

## Install on a frame

`deploy/install.sh --board biuframe|pf1007l [--server URL] [--dry-run] [--remove-su]` works over adb.
Run it with `--dry-run` first: that prints every command and every root script.

1. Copies the binary, `boot.sh` and `firewall.sh` to `/data/frames`, and writes
   `frame-agent.conf` with the board flags and the server's IPs.
2. Disables vendor packages (and hides the persistent ones) from `deploy/vendor-packages.txt`,
   then moves them out of `/system` to `/data/frames/backup`. They're moved, not deleted.
3. Adds `exec /system/bin/sh /data/frames/boot.sh` to `install-recovery.sh`, keeping a `.bak`.
   Init runs that file as root at every boot (service `flash_recovery`), which the reference
   repo confirmed on both boards.
4. Starts the service. `boot.sh` sets up the firewall, waits for zygote, runs `stop`, then
   supervises `frame-agent`.
5. Checks that `frame-agent` is running and has opened the framebuffer.
6. With `--remove-su` only, and only after step 5 passes, moves su and daemonsu out of
   `/system`. On the BIUFRAME that also ends root over adb, so `uninstall.sh` can no longer work
   there. The installer says so before it does it.

The firewall allows only these:
- Out: DNS, NTP, TCP 443 to the server's IPs as resolved at install time, DHCP, loopback and the
  hotspot subnet.
- In: the setup API, DHCP and DNS from the hotspot subnet.

IPv6 is dropped. If the server's IPs change, run `install.sh` again or edit `SERVER_IPS` in
`/data/frames/frame-agent.conf`.

To get the stock Android back without uninstalling, create `/data/frames/disable` as root and
reboot. `boot.sh` then leaves the framework alone. `deploy/uninstall.sh --board … [--purge]`
undoes the whole install.

## Bring-up checklist (per board)

Read `../docs/bring-up.md` and the reference repo's "Rules we learned the hard way" first. Do one
frame completely before starting the second.

**Both boards**

1. **Identify the board in Settings → About before anything else.** `install.sh` checks the
   `getprop` strings and refuses a mismatch.
2. Back up the firmware (reference repo scripts) into the ignored `backups/`.
3. Gather facts with the framework still running, then paste the output into the board's notes:
   ```sh
   adb shell 'cat /sys/class/graphics/fb0/virtual_size /sys/class/graphics/fb0/bits_per_pixel /sys/class/graphics/fb0/stride
              for d in /sys/class/input/event*; do echo $d $(cat $d/device/name); done
              ls /sys/bus/iio/devices/ /sys/class/backlight/
              lsmod; ls /system/bin/hostapd /system/bin/wpa_supplicant /system/bin/ip'
   ```
4. Try the agent by hand before installing anything. The `--data` directory keeps this run
   separate:
   ```sh
   adb push build/frame-agent-linux-armv7 /data/local/tmp/fa
   adb shell su -c 'stop; /data/local/tmp/fa --rotate 270 --data /data/local/tmp/fd'
   ```
   Check each of these:
   - The setup screen is upright.
   - Taps land where you touch. Try the touch zones on a photo.
   - The log line `framebuffer … bpp … R/G/B` matches step 3.
   Fix `--rotate` / `--touch-*` until all three are right, then run `start` to get Android back.
5. **Hotspot check, the main unknown.** A phone should see `Frame-XXXX`, get a 192.168.43.x
   address, and reach `http://192.168.43.1:8080/setup/v1/info`. If hostapd exits ("driver may not
   support AP mode"), the driver has no AP mode on this board. Look for an AP firmware or module
   parameter (`--wifi-module-args`, `--ap-iface`).
6. Run the full setup from the iPhone, including a wrong password (expect the error on the frame
   and in the app) and a 5 GHz-only network (not listed).
7. `deploy/install.sh --board … --dry-run`, read it, then run it for real. Reboot (on a PF1007L,
   unplug it instead, because `adb reboot` hangs). Confirm the frame comes back on its own.
8. Soak test:
   - Load 200+ photos and leave it for a day.
   - Reboot.
   - Restart the router. After 3 min the frame goes to setup mode with photos still showing, then
     rejoins on the next 5-minute retry.
   - Unplug the frame overnight, then check the clock (SNTP) and the night window.
9. Sleep: check that the backlight really goes off (FBIOBLANK plus `/sys/class/backlight`).

**RK3126 BIUFRAME (Synergy 10X1)**

- **Display:** 800×1280 panel mounted landscape. The reference touch mapping implies
  `--rotate 270`. Confirm it by eye.
- **Touch:** Hynitron cst2xxse on `/dev/input/event0`.
- **Accelerometer:** SC7A20 `gsensor` evdev device (not IIO). It may need its sysfs `enable`,
  which the agent tries. Work out `--accel-axes` by turning the frame.
- **Root:** su is SuperSU (`su -c`). daemonsu remounts `/system` read-only about 12 times a
  minute, so the scripts remount right before every write.
- **Wi-Fi:** the module is `ssv6x5x`. `install.sh` looks for `ssv*.ko` under `/system` and passes
  it as `--wifi-module`.
- **Lockout risk:** adbd runs as shell, so `--remove-su` closes the root path for good. Keep su
  until you've lived with the frame for a while.

**Allwinner A33 PF1007L (AiMOR)**

- **Keep it off Wi-Fi until `install.sh` has disabled `com.efercro.os.aimor`.** The stock app
  runs root shell commands sent from `imsconnect.efercro.com:7806`.
- Use a USB-A to USB-C cable; C-to-C gives no data. Give it 2 A or more.
- **Root:** adb shell is already root. `install.sh` also sets
  `persist.sys.usb.config mass_storage,adb`, so ADB never depends on an app.
- **Wi-Fi:** despite the `8723cs` product name, the reference repo found an **AIC8800**
  (`/system/vendor/modules/aic8800_fdrv.ko`). It powering up during boot froze the screen on
  most boots. The agent loads it after `stop`, which may avoid that; check it. The MAC is random
  on every driver load. The frame can't join WPA3 or WPA2/WPA3 mixed networks.
- **Display:** fb geometry isn't recorded. The boot logo is 800×1280 BGRA rotated 90, so
  `install.sh` starts with `--rotate 90`; it may need 270.
- **Touch:** Silead `gslX680`.
- **Accelerometer:** SC7A20 at i2c 1-0019 (IIO or evdev unknown).
- **No RTC battery:** the clock reads 1969 after a power cut. SNTP fixes it before TLS.

## What is untested until hardware arrives

Everything below has unit tests with fixtures or fakes, but hasn't run against the real thing:

- **Framebuffer:**
  - the real geometry and bitfields
  - whether writing the visible page (`yoffset`) plus `FBIOPAN_DISPLAY` shows up on both drivers
    with surfaceflinger stopped
  - whether FBIOBLANK and the backlight files switch the panel off
- **Rotation:** the actual `--rotate` value for each board, and the touch axes.
- **Accelerometer:** device discovery, axis signs, and whether the gsensor reports without
  Android's sensor HAL.
- **Wi-Fi, all of it:**
  - running our own wpa_supplicant with our own config (Android's build may want different
    `ctrl_interface` syntax)
  - which join events these supplicant builds emit (`WRONG_KEY`, `NETWORK-NOT-FOUND`)
  - hostapd and AP mode on ssv6x5x and AIC8800
  - the DHCP client over a device-bound UDP socket before the interface has an address
  - DHCP/DNS serving to an iPhone
  - Android's policy routing (the agent adds `ip rule … lookup main`)
- **Boot and lockdown:**
  - `stop` with no arguments: which services it stops on these builds, and that nothing
    restarts zygote
  - the `install-recovery.sh` hook under that `stop`
  - `pm disable`/`hide`, then moving APKs out of `/system`
  - iptables matches (`-m state`) on these kernels
  - `--remove-su`
- **Performance:** crossfade speed on armv7, which decides whether crossfades stay on.

## Tests

`go test ./...` covers:

- framebuffer packing (RGB565, RGB888, BGRA/RGBX 32-bit, line padding) and all four rotations
- evdev parsing (16- and 24-byte events) and the three touch protocols
- tap and hold detection
- wpa_ctrl framing and the SCAN_RESULTS/STATUS parsers (fixtures in `internal/wifi/wpactrl/testdata`)
- DHCP DISCOVER/REQUEST from a byte-level fixture, and the client against the server
- the DNS responder
- the provisioning state machine with a fake clock and fake Wi-Fi: saved-network retry, the
  phone-active skip, failure back to setup with lastError, the offline grace and reset
- caption layout for all six positions in portrait and landscape, with wrapping and truncation
- the slideshow: interval, shuffle, a night window across midnight, manual override, commands
- touch zones in portrait and the 10 s hold to reset
- event queue persistence and cap, and the cache LRU
- setup API auth
- the pinned TLS roots (their SHA-256 fingerprints)
- SNTP
- an end-to-end test against an httptest server for section 2. It goes: hello, unclaimed screen,
  claimed with a playlist, photo downloaded and on the display, tap, `touched` posted,
  `next` command, `done` posted, sleep and wake, a caption drawn and then hidden by the toggles
  without a new download, `claimed:false`, claim screen.
