#!/usr/bin/env bash
# Installs the frame app over adb and grants what it needs. Run after the device guide in
# photo-frame-dashboard has given you ADB (and ideally root) and the vendor apps are disabled.
#   frame/android/install.sh [-s <serial>]
set -euo pipefail
cd "$(dirname "$0")"
ADB=(adb "$@")
PKG=com.nathancoleman.frames
[ -f build/frames.apk ] || ./build.sh
"${ADB[@]}" install -r build/frames.apk
# Wi-Fi scan results need location on Android 6+.
"${ADB[@]}" shell pm grant $PKG android.permission.ACCESS_COARSE_LOCATION
# The setup hotspot (setWifiApEnabled) checks WRITE_SETTINGS on Android 6.
"${ADB[@]}" shell appops set $PKG WRITE_SETTINGS allow
# Keep the frame app out of battery optimisation.
"${ADB[@]}" shell dumpsys deviceidle whitelist +$PKG >/dev/null || true
"${ADB[@]}" shell am start -n $PKG/.MainActivity
echo "Installed. Press Home on the frame (or reboot) and choose Frames, Always, to make it the home screen."
