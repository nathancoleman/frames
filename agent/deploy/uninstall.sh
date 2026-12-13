#!/bin/sh
# Undo install.sh on a frame over adb.
#
#   deploy/uninstall.sh --board biuframe|pf1007l [--purge] [--dry-run]
#
#   1. stops frame-agent and boot.sh, and drops the firewall chains
#   2. restores install-recovery.sh from its .bak
#   3. puts the vendor apps back in /system and re-enables/unhides them
#   4. restores su/daemonsu if install.sh --remove-su moved them (needs root to still work)
#   5. --purge: deletes /data/frames (identity, saved Wi-Fi, photos). Without it they stay, so
#      a reinstall keeps the same frame ID.
#   6. starts the Android framework again (or reboot)
#
# On the BIUFRAME this needs su; if install.sh --remove-su ran there, it can't work (see the
# message install.sh printed). Untested until hardware arrives: run with --dry-run first.

set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
DEV_DIR=/data/frames
TMP_DIR=/data/local/tmp
BOARD=""
PURGE=0
DRY=0
ADB="${ADB:-adb}"

while [ $# -gt 0 ]; do
    case "$1" in
        --board) BOARD="$2"; shift 2 ;;
        --purge) PURGE=1; shift ;;
        --dry-run) DRY=1; shift ;;
        -h|--help) sed -n '2,4p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
        *) echo "unknown argument: $1" >&2; exit 2 ;;
    esac
done
case "$BOARD" in biuframe|pf1007l) ;; *) echo "--board biuframe|pf1007l is required" >&2; exit 2 ;; esac

say() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

ROOT_MODE=su
if [ $DRY = 0 ]; then
    n=$("$ADB" devices | awk 'NR > 1 && $2 == "device"' | wc -l | tr -d ' ')
    [ "$n" = 1 ] || die "need exactly one adb device, found $n"
    if [ "$("$ADB" shell 'id -u' | tr -d '\r')" = 0 ]; then
        ROOT_MODE=direct
    elif ! "$ADB" shell "su -c 'id -u'" | tr -d '\r' | grep -qx 0; then
        die "no root over adb; nothing can be undone this way"
    fi
fi

# root_script NAME: runs stdin as a root shell script on the device (see install.sh).
root_script() {
    name="$1"
    f=$(mktemp "${TMPDIR:-/tmp}/frames-$name.XXXXXX")
    cat > "$f"
    if [ $DRY = 1 ]; then
        printf '[dry-run] root script %s:\n' "$name"
        sed 's/^/    | /' "$f"
        rm -f "$f"
        return 0
    fi
    "$ADB" push "$f" "$TMP_DIR/frames-$name.sh" > /dev/null
    rm -f "$f"
    if [ "$ROOT_MODE" = direct ]; then
        "$ADB" shell "sh $TMP_DIR/frames-$name.sh; rm -f $TMP_DIR/frames-$name.sh" | tr -d '\r' | sed 's/^/    /'
    else
        "$ADB" shell "su -c 'sh $TMP_DIR/frames-$name.sh'; rm -f $TMP_DIR/frames-$name.sh" | tr -d '\r' | sed 's/^/    /'
    fi
}

say "1. Stop frame-agent and remove the firewall"
root_script stop <<'EOF'
# boot.sh restarts the agent, so stop it first. It runs as the flash_recovery service.
stop flash_recovery 2>/dev/null || true
for p in $(pidof frame-agent) ; do kill "$p"; done
sleep 1
for p in $(pidof frame-agent) ; do kill -9 "$p"; done
for t in iptables ip6tables; do
    for pair in "frames_out OUTPUT" "frames_in INPUT" "frames_fwd FORWARD" "frames_out6 OUTPUT" "frames_in6 INPUT"; do
        set -- $pair
        while $t -D $2 -j $1 2>/dev/null; do :; done
        $t -F $1 2>/dev/null || true
        $t -X $1 2>/dev/null || true
    done
done
echo stopped
EOF

say "2. Restore install-recovery.sh"
root_script hook <<'EOF'
for f in /system/bin/install-recovery.sh /system/etc/install-recovery.sh; do
    [ -f "$f.bak" ] || continue
    mount -o rw,remount /system
    mount -o rw,remount /system && cp -a "$f.bak" "$f" && rm -f "$f.bak"
    echo "restored $f"
done
sync
EOF

say "3. Vendor apps back"
pkgs=$(awk -v b="$BOARD" '$1 == b { print $2 }' "$HERE/vendor-packages.txt")
root_script vendor <<EOF
B=$DEV_DIR/backup/system-apps
if [ -d \$B/system ]; then
    for d in \$B/system/app/* \$B/system/priv-app/*; do
        [ -e "\$d" ] || continue
        dest=\${d#\$B}
        mount -o rw,remount /system && cp -a "\$d" "\$(dirname "\$dest")/" && echo "restored \$dest"
    done
    sync
fi
for p in $pkgs; do
    pm unhide \$p 2>/dev/null || true
    pm enable \$p 2>/dev/null || true
done
echo "packages re-enabled once the framework is running (step 6 runs pm again)"
EOF

say "4. su"
root_script su <<'EOF'
if [ -d /data/frames/backup/su ]; then
    for f in /data/frames/backup/su/*; do
        [ -e "$f" ] || continue
        mount -o rw,remount /system && cp -a "$f" /system/xbin/ && echo "restored /system/xbin/$(basename "$f")"
    done
fi
EOF

if [ $PURGE = 1 ]; then
    say "5. Delete /data/frames"
    root_script purge <<'EOF'
rm -rf /data/frames
echo deleted
EOF
else
    say "5. Keeping /data/frames (identity, saved Wi-Fi, photos); --purge deletes it"
fi

say "6. Start Android again"
root_script start <<EOF
mount -o ro,remount /system 2>/dev/null || true
start
sleep 20
for p in $pkgs; do
    pm unhide \$p 2>/dev/null || true
    pm enable \$p 2>/dev/null || true
done
EOF
say "Done. Reboot the frame to be sure it comes up stock: adb reboot (on a PF1007L, unplug it instead; adb reboot hangs there)."
