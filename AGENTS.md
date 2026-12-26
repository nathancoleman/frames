# Notes for coding agents

Read `README.md` first for what the parts are and how to run them. This file holds the rules and
the hardware lessons that the code alone won't tell you.

## Working rules

- `docs/api.md` is the contract between the iOS app, the server and the agent. Change it first,
  then the parts that implement it.
- Frames can stand on tables or hang on walls. Never write "on the wall" or "hung" in UI or docs.
- Tests: see the README's Tests section (`server`, `agent`, and the iOS `Frames` scheme; run
  `xcodegen` after adding iOS files).
- Frames update themselves: commit, then `agent/deploy/release.sh` builds, signs with
  `~/.config/frames/update-key` and puts the build on the server. Frames check about every 6 hours
  and install when asleep or between 3 and 4 AM; `boot.sh` goes back to `frame-agent.prev` if a
  new build keeps failing. The key's public half is `agent/internal/update/key.go`: never replace
  it casually, because frames only trust builds signed with its private half. A frame running a
  build from before the updater must be installed by hand once.
- Deploy the server with `server/bin/deploy`. Install the agent on a frame with
  `agent/deploy/install.sh --board <board> [--lan-adb]`, and run it with `--dry-run` first.

## Frame device scripts (`agent/deploy/device/`)

These run under the frame's minimal Android shell:

- **No `awk`** on the PF1007L, **`pidof` lists every pid**, and **`sed` can hang**. Find processes by
  reading `ps` output in a `while read` loop.
- The firewall only lets a frame reach the server's IPs on 443. `install.sh` writes them into
  `frame-agent.conf`, and since build 42 the agent re-resolves the server every 30 minutes and
  rewrites `SERVER_IPS` and reruns `firewall.sh` when they change. Older builds can't follow a
  server move: fix them over adb.
- `iptables` must use `-w`: Android's `netd` holds the xtables lock at boot.
- Killing `frame-agent` by hand used to strand Wi-Fi. The agent now stops leftover
  `wpa_supplicant`/`hostapd` at start, but rebooting is still the safe way to restart it.

## PF1007L (Allwinner A33, Android 6.0.1, AIC8800 Wi-Fi)

Learned bringing up the first unit. Each is handled in code; don't undo them without testing on
hardware.

- **Display noise:** SurfaceFlinger points disp2 layer 0 at its own buffer through `/dev/disp`.
  Once `boot.sh` stops the framework, that buffer is freed but the layer keeps scanning it. The
  agent repoints the layer to fb0's `smem_start` at startup
  (`internal/display/sunxi_linux.go`: `DISP_LAYER_GET_INFO`/`SET_INFO` 0x43/0x42, address at byte
  28). `cat /sys/class/disp/disp/attr/sys` shows the live layer address.
- **Backlight:** there's no `/sys/class/backlight`. It's `/sys/class/disp/disp/attr/lcdbl` (0–255),
  and Android may leave it near zero.
- **Wi-Fi permissions:** the system `wpa_supplicant`/`hostapd` drop to uid 1010 (`wifi`). Hence
  `--wifi-uid 1010`, a `0711` data dir, and config files and reply sockets owned by `wifi`.
  Without these they fail with exit 255, or SCAN/ATTACH time out.
- **Hotspot setup works** (once the Wi-Fi permissions above are right): the phone app sets Wi-Fi
  over the frame's hotspot, including after the on-screen reset (hold 10 s, tap the right half).
  Over adb you can also seed `/data/frames/wifi.json` (`{"ssid","password"}`; the password may be
  plaintext or a 64-hex PSK) and reboot.
- **Accelerometer:** the sensor isn't mounted the same way on every unit. Frame1 needs
  `--accel-axes -y,-x` (the installer's default), Frame2 `x,-y`. Check each new frame upright in
  landscape and in portrait; pass `--accel-axes` to `install.sh`, or edit `AGENT_FLAGS` in
  `/data/frames/frame-agent.conf` (from the Mac: the frame's `sed` mangles it) and reboot.
  Upright in landscape, gravity should map to +y.
- **Clock:** after a cold boot the clock reads 1970 until SNTP sets it. `SyncTime` runs before the
  first TLS call.
- **Finding it:** the IP and MAC change every boot (OUI `88:00:33`). Scan the LAN for an open
  port 5555. Only one adb host can talk to it at a time; the other must `adb kill-server`.
- **USB:** the port is USB-C for both power and data, with no CC resistors. Use an A-to-C cable
  into a port that supplies 2 A. It didn't enumerate on a Mac through a bus-powered hub.
- **Boot splash:** the vendor "LOVE IS SHARING" splash appears in three places:
  `/bootloader/bootlogo.bmp` (U-Boot; the FAT bootloader partition, which Android mounts
  read-write), `/system/media/initlogo.rle` (raw BGRA) and `/system/media/bootanimation.zip`. The
  portrait files are the landscape picture turned 90° clockwise. `agent/deploy/splash.sh`
  installs the Frames splash drawn by `agent/tools/splash.swift` and keeps the originals in
  `/data/frames/backup/splash`; `--restore` puts them back. Leave the other files on that
  partition alone (`magic.bin`, `device_uid.txt`, `vuid*`).
- **Light sensor:** `lightsensor` on `/dev/input/event3` (ABS_MISC, 0–63) reports every 0.5 s,
  alternating each reading with a dummy 0 to force an event. Never `insmod`/`rmmod`
  `ltr_501als.ko`: it's for another sensor (`ls_fetch_sysconfig_para err`), and unloading it
  crashed the kernel.
- **The front pinhole:** it isn't a working sensor or mic. The board config lists a light sensor
  (`ls_para`: LTR-501/JSA1212 at 0x23 on twi1) with `ls_used = 0`, and the kernel never probes
  it. `lightsensor` is a placeholder input. Frame2 recorded nothing through any of the codec's
  mic inputs (`cmd/frames-mic`, which lists and sets mixer controls and records over ALSA
  ioctls), so there's no mic behind it either.

- **Vendor software:** the stock app `com.efercro.os.aimor` takes remote root commands from
  `imsconnect.efercro.com:7806`. Keep a stock unit off your Wi-Fi until `install.sh` has disabled
  the vendor packages.
