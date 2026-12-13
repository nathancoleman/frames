# Bring-up checklist for when the frames arrive

Rooting and backups follow [wesbos/photo-frame-dashboard](https://github.com/wesbos/photo-frame-dashboard);
read its "Rules we learned the hard way" first. Do one frame fully before the second.

1. **Identify the board** (Settings → About) before anything goes online.
   - **BIUFRAME / Synergy 10X1, Rockchip RK3126**: ADB prompt on screen, `su` built in.
     Follow its `biuframe-setup-guide.md` through the backup and disabling the vendor apps.
     Skip its WebView/Firefox steps; this app doesn't use a browser.
   - **PF1007L / AiMOR, Allwinner A33**: **keep it off Wi-Fi.** The stock AiMOR app takes root
     shell commands from the vendor's server. Follow `pf1007l-start-here.md`.
   - Anything else: stop and look it up in that repo's `docs/devices.md`.
2. **Back up the firmware** (that repo's scripts) and keep it in the ignored `backups/` folder.
3. **Install:** `frame/android/install.sh`. Hold the screen 2 s → menu → **Android settings**
   must open, by hand on the panel, before you disable the vendor launcher (rule 9 there).
4. **Hotspot check, the main unknown.** With no saved Wi-Fi the screen should say "Set up this
   frame" and a phone should see `Frame-XXXX`. If not, read `adb logcat -s Frames Frames.Wifi`.
   - `setWifiApEnabled` refused: check `appops get com.nathancoleman.frames WRITE_SETTINGS`.
   - Driver has no AP mode (`ssv6x5x` on the RK3126 is unconfirmed): add Wi-Fi entry on the
     frame's screen instead. The hotspot step is the only part that depends on it.
   - Hotspot address isn't `192.168.43.1`: `adb shell ip addr`; change
     `FrameClient.hotspotBaseURL`.
5. **Full setup from the iPhone app**, including a wrong password (expect the error on both
   screens) and a 5 GHz-only network (not listed).
6. **Soak:** 200+ photos, a day of slideshow, reboot, and a router restart. Expected: after
   3 min offline the frame shows setup mode, then every 5 min it retries the saved network for
   30 s (skipped while a phone is using it) and goes back online by itself once the router is up.
7. **Sleep:** the app dims to minimum brightness. To switch the backlight off for real, find
   `/sys/class/backlight/*/brightness` and use root.
