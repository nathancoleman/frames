#!/bin/sh
# Replace the vendor boot splash ("LOVE IS SHARING") on a PF1007L with the Frames splash, or
# put the vendor's back.
#
#   deploy/splash.sh            draw the splash (tools/splash.swift) and install it
#   deploy/splash.sh --restore  put the vendor splash back from the backup
#
# A PF1007L shows three splashes while booting, all replaced here:
#   /bootloader/bootlogo.bmp       U-Boot's logo (the bootloader partition, FAT, mounted by Android)
#   /system/media/initlogo.rle     raw BGRA logo, same picture
#   /system/media/bootanimation.zip the Android boot animation, until boot.sh stops the framework
# The first install keeps the originals in /data/frames/backup/splash. Needs one adb device, root.

set -eu
HERE=$(cd "$(dirname "$0")" && pwd)
AGENT=$(cd "$HERE/.." && pwd)
ADB="${ADB:-adb}"
TMP=/data/local/tmp
RESTORE=0
[ "${1:-}" = "--restore" ] && RESTORE=1

die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }
[ "$("$ADB" devices | awk 'NR > 1 && $2 == "device"' | wc -l | tr -d ' ')" = 1 ] || die "need exactly one adb device"
"$ADB" shell getprop ro.hardware | tr -d '\r' | grep -qx sun8i || die "not a PF1007L (ro.hardware isn't sun8i)"
[ "$("$ADB" shell id -u | tr -d '\r')" = 0 ] || die "adb shell isn't root"

# Device steps run as a pushed script: the frame has no awk, and its sed can hang.
root() {
    "$ADB" push "$1" "$TMP/frames-splash.sh" > /dev/null
    "$ADB" shell "sh $TMP/frames-splash.sh; s=\$?; rm -f $TMP/frames-splash.sh; exit \$s" | tr -d '\r'
}

work=$(mktemp -d "${TMPDIR:-/tmp}/frames-splash.XXXXXX")
trap 'rm -rf "$work"' EXIT

if [ $RESTORE = 0 ]; then
    swift "$AGENT/tools/splash.swift" "$work"
    mkdir -p "$work/anim/part0"
    cp "$work/splash.png" "$work/anim/part0/000.png"
    printf '1280 800 1\np 0 0 part0\n' > "$work/anim/desc.txt"
    # bootanimation.zip must be stored, not deflated.
    (cd "$work/anim" && zip -q -0 -X -r ../bootanimation.zip desc.txt part0)
    for f in bootlogo.bmp initlogo.rle bootanimation.zip; do "$ADB" push "$work/$f" "$TMP/new-$f" > /dev/null; done
fi

cat > "$work/step.sh" <<EOF
set -e
B=/data/frames/backup/splash
mkdir -p \$B
[ -f \$B/bootlogo.bmp ] || cp /bootloader/bootlogo.bmp \$B/bootlogo.bmp
[ -f \$B/initlogo.rle ] || cp /system/media/initlogo.rle \$B/initlogo.rle
[ -f \$B/bootanimation.zip ] || cp /system/media/bootanimation.zip \$B/bootanimation.zip
if [ $RESTORE = 1 ]; then S=\$B; P=; else S=$TMP; P=new-; fi
cp \$S/\${P}bootlogo.bmp /bootloader/bootlogo.bmp
mount -o rw,remount /system
cp \$S/\${P}initlogo.rle /system/media/initlogo.rle
cp \$S/\${P}bootanimation.zip /system/media/bootanimation.zip
chmod 0644 /system/media/initlogo.rle /system/media/bootanimation.zip
sync
mount -o ro,remount /system || true
rm -f $TMP/new-bootlogo.bmp $TMP/new-initlogo.rle $TMP/new-bootanimation.zip
ls -l /bootloader/bootlogo.bmp /system/media/initlogo.rle /system/media/bootanimation.zip
EOF
root "$work/step.sh"
[ $RESTORE = 1 ] && echo "Vendor splash restored." || echo "Frames splash installed. Reboot the frame to see it."
