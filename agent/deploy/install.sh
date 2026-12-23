#!/bin/sh
# Install frame-agent on a rooted Android 6 frame over adb, and lock the frame down.
#
#   deploy/install.sh --board biuframe|pf1007l [--server URL] [--lan-adb] [--accel-axes MAP]
#                     [--dry-run] [--remove-su]
#
# What it does, in order (each step says what it changes):
#   1. checks: one adb device, root works, the board matches --board, the binary exists
#   2. copies build/frame-agent-linux-armv7 and the device scripts to /data/frames, and writes
#      /data/frames/frame-agent.conf (board flags, the server's IPs for the firewall)
#   3. disables, hides and moves out of /system the vendor packages in vendor-packages.txt
#      (moved, not deleted: they go to /data/frames/backup/system-apps)
#   4. adds one line to install-recovery.sh so boot.sh runs at every boot (backup kept as .bak)
#   5. starts boot.sh now: firewall, `stop` (zygote, surfaceflinger, netd), frame-agent
#   6. confirms frame-agent is running and drawing
#   7. only with --remove-su, and only after 6 passed: moves su and daemonsu out of /system
#
# Nothing here has run on hardware yet. Use --dry-run first: it prints every command and the
# root scripts instead of running them. Read docs/bring-up.md and the agent README's bring-up
# checklist before the first run, and keep a PF1007L off Wi-Fi until step 3 has run.
#
# Root: on the BIUFRAME, adbd runs as shell and SuperSU's `su -c` gives root. On the PF1007L,
# adb shell is already root. Each root step is pushed as a script and run with `sh`, so there
# is no nested quoting.

set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
AGENT=$(cd "$HERE/.." && pwd)
BIN="$AGENT/build/frame-agent-linux-armv7"
DEV_DIR=/data/frames
TMP_DIR=/data/local/tmp

BOARD=""
SERVER="https://frames.nathancoleman.dev"
DRY=0
REMOVE_SU=0
LAN_ADB=0
ACCEL_AXES=""
ADB="${ADB:-adb}"

usage() {
    sed -n '2,5p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
}

while [ $# -gt 0 ]; do
    case "$1" in
        --board) BOARD="$2"; shift 2 ;;
        --server) SERVER="$2"; shift 2 ;;
        --dry-run) DRY=1; shift ;;
        --remove-su) REMOVE_SU=1; shift ;;
        --lan-adb) LAN_ADB=1; shift ;;
        --accel-axes) ACCEL_AXES="$2"; shift 2 ;;
        -h|--help) usage ;;
        *) echo "unknown argument: $1" >&2; usage ;;
    esac
done

say() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

# run runs a host command, or prints it with --dry-run.
run() {
    if [ $DRY = 1 ]; then
        printf '[dry-run] %s\n' "$*"
    else
        "$@"
    fi
}

# Per-board settings. The flags are best guesses from the reference notes; bring-up confirms
# them (see README). FLAGS end up in frame-agent.conf, where they're easy to change on the device.
case "$BOARD" in
    biuframe)
        # Panel is 800x1280 portrait mounted landscape. Touch on the stock firmware maps as
        # x = 1279 - py, y = px, which is --rotate 270 here.
        EXPECT='rk312|rk3126|rockchip'
        FLAGS="--rotate 270 --fb /dev/graphics/fb0 --iface wlan0 --wifi-uid 1010"
        MODULE_GLOB='ssv6*.ko ssv*.ko'
        ;;
    pf1007l)
        # Panel is 800x1280 portrait shown at 1280x800; the boot logo is rotated 90. Unverified.
        EXPECT='sun8i|astar|a33|pf1007'
        # The accelerometer isn't mounted the same way on every unit: Frame1 needs -y,-x, Frame2
        # x,-y. Check each new frame upright in landscape and portrait (AGENTS.md).
        FLAGS="--rotate 90 --fb /dev/graphics/fb0 --iface wlan0 --wifi-uid 1010 --accel-axes ${ACCEL_AXES:--y,-x}"
        MODULE_GLOB='aic8800_fdrv.ko'
        ;;
    "") die "--board is required (biuframe or pf1007l). Identify the board in Settings > About first." ;;
    *) die "unknown board $BOARD" ;;
esac

# ---- helpers that talk to the device ----

ROOT_MODE=""   # "direct" (adb shell is root) or "su" (su -c)

dev() { # dev <command string>: a read-only shell command as the adb user
    "$ADB" shell "$1" | tr -d '\r'
}

# root_script NAME: reads a shell script on stdin and runs it as root on the device.
root_script() {
    name="$1"
    local_file=$(mktemp "${TMPDIR:-/tmp}/frames-$name.XXXXXX")
    {
        echo 'set -e'
        cat
    } > "$local_file"
    if [ $DRY = 1 ]; then
        printf '[dry-run] root script %s:\n' "$name"
        sed 's/^/    | /' "$local_file"
        rm -f "$local_file"
        return 0
    fi
    "$ADB" push "$local_file" "$TMP_DIR/frames-$name.sh" > /dev/null
    rm -f "$local_file"
    if [ "$ROOT_MODE" = direct ]; then
        "$ADB" shell "sh $TMP_DIR/frames-$name.sh; echo EXIT=\$?; rm -f $TMP_DIR/frames-$name.sh" | tr -d '\r' > "$local_file.out"
    else
        "$ADB" shell "su -c 'sh $TMP_DIR/frames-$name.sh'; echo EXIT=\$?; rm -f $TMP_DIR/frames-$name.sh" | tr -d '\r' > "$local_file.out"
    fi
    sed '/^EXIT=/d; s/^/    /' "$local_file.out"
    status=$(sed -n 's/^EXIT=//p' "$local_file.out" | tail -1)
    rm -f "$local_file.out"
    [ "$status" = 0 ] || die "root step '$name' failed (exit $status); stopping here"
}

# ---- 1. checks ----

say "1. Checks"
[ -f "$BIN" ] || die "$BIN is missing; run 'make arm' in $AGENT"
file "$BIN" 2>/dev/null | grep -q 'ARM.*statically linked' || die "$BIN isn't a static ARM binary"
command -v "$ADB" > /dev/null || die "adb not found"

if [ $DRY = 1 ]; then
    ROOT_MODE=su
    echo "[dry-run] skipping device checks; assuming su -c for root"
else
    n=$("$ADB" devices | awk 'NR > 1 && $2 == "device"' | wc -l | tr -d ' ')
    [ "$n" = 1 ] || die "need exactly one adb device, found $n"
    ident="$(dev 'getprop ro.product.model; getprop ro.product.board; getprop ro.board.platform; getprop ro.hardware; getprop ro.build.display.id')"
    echo "$ident" | sed 's/^/    /'
    echo "$ident" | grep -Eiq "$EXPECT" || die "this doesn't look like a $BOARD (expected /$EXPECT/). Stop and identify the board."
    if [ "$(dev 'id -u')" = 0 ]; then
        ROOT_MODE=direct
    elif dev "su -c 'id -u'" | grep -qx 0; then
        ROOT_MODE=su
    else
        die "no root over adb (neither adb shell nor su -c is uid 0)"
    fi
    echo "    root via: $ROOT_MODE"
fi

# The server's addresses for the firewall's 443 rule. If they change, run this again (or edit
# SERVER_IPS in /data/frames/frame-agent.conf).
host=$(echo "$SERVER" | sed -E 's#^[a-z]+://##; s#[:/].*##')
SERVER_IPS=$(python3 -c "import socket,sys; print(' '.join(sorted({a[4][0] for a in socket.getaddrinfo(sys.argv[1], 443, socket.AF_INET)})))" "$host" 2>/dev/null || true)
if [ -z "$SERVER_IPS" ]; then
    [ $DRY = 1 ] || die "couldn't resolve $host; the firewall needs its addresses"
    SERVER_IPS="203.0.113.1"
    echo "    [dry-run] $host doesn't resolve; using $SERVER_IPS as a placeholder"
fi
echo "    $host -> $SERVER_IPS"

# ---- 2. copy files ----

say "2. Copy frame-agent and scripts to $DEV_DIR"
run "$ADB" push "$BIN" "$TMP_DIR/frame-agent"
run "$ADB" push "$HERE/device/boot.sh" "$TMP_DIR/frames-boot.sh"
run "$ADB" push "$HERE/device/firewall.sh" "$TMP_DIR/frames-firewall.sh"

# Find the Wi-Fi driver module; with the framework stopped, the agent loads it itself.
MODULE=""
if [ $DRY = 0 ]; then
    for g in $MODULE_GLOB; do
        MODULE=$(dev "ls /system/lib/modules/$g /system/vendor/modules/$g /vendor/lib/modules/$g 2>/dev/null" | head -1)
        [ -n "$MODULE" ] && break
    done
fi
if [ -n "$MODULE" ]; then
    echo "    Wi-Fi module: $MODULE"
    FLAGS="$FLAGS --wifi-module $MODULE"
else
    echo "    Wi-Fi module not found under /system ($MODULE_GLOB); the agent assumes it's loaded at boot"
fi

conf=$(mktemp "${TMPDIR:-/tmp}/frames-conf.XXXXXX")
cat > "$conf" <<EOF
# frame-agent settings, read by boot.sh and firewall.sh. Written by install.sh for $BOARD.
AGENT_FLAGS="$FLAGS --server $SERVER --data $DEV_DIR"
SERVER_IPS="$SERVER_IPS"
LAN_ADB="$LAN_ADB"
EOF
sed 's/^/    | /' "$conf"
run "$ADB" push "$conf" "$TMP_DIR/frames-agent.conf"
rm -f "$conf"

root_script copy <<EOF
mkdir -p $DEV_DIR/backup/system-apps
# 0711, not 0700: the Wi-Fi config lives under here and the privilege-dropping wpa_supplicant/
# hostapd (wifi user) must traverse in to reach it. Traverse only, not listing; the files inside
# stay 0600/0700 root-owned.
chmod 0711 $DEV_DIR
cp $TMP_DIR/frame-agent $DEV_DIR/frame-agent.new
chmod 0700 $DEV_DIR/frame-agent.new
mv $DEV_DIR/frame-agent.new $DEV_DIR/frame-agent
cp $TMP_DIR/frames-boot.sh $DEV_DIR/boot.sh
cp $TMP_DIR/frames-firewall.sh $DEV_DIR/firewall.sh
cp $TMP_DIR/frames-agent.conf $DEV_DIR/frame-agent.conf
chmod 0700 $DEV_DIR/boot.sh $DEV_DIR/firewall.sh
chmod 0600 $DEV_DIR/frame-agent.conf
rm -f $TMP_DIR/frame-agent $TMP_DIR/frames-boot.sh $TMP_DIR/frames-firewall.sh $TMP_DIR/frames-agent.conf
$DEV_DIR/frame-agent --version
EOF

# ---- 3. vendor packages ----

say "3. Disable, hide and move out the vendor packages"
if [ "$BOARD" = pf1007l ]; then
    # Keep a way in that doesn't depend on any app (rule 9 in the reference repo).
    root_script usb-adb <<'EOF'
setprop persist.sys.usb.config mass_storage,adb
EOF
fi
pkgs=$(awk -v b="$BOARD" '$1 == b { print $2 (($3 == "hide") ? ":hide" : "") }' "$HERE/vendor-packages.txt")
script=""
for p in $pkgs; do
    pkg=${p%:hide}
    # pm disable needs the framework running, which it still is at this point.
    script="$script
if pm path $pkg > /dev/null 2>&1; then
    apk=\$(pm path $pkg | sed -n 's/^package://p' | head -1)
    pm disable $pkg || true"
    [ "$p" != "$pkg" ] && script="$script
    pm hide $pkg || true"
    script="$script
    echo \"$pkg disabled (\$apk)\"
    case \"\$apk\" in
        /system/*)
            d=\$(dirname \"\$apk\")
            [ \"\$d\" = /system/app ] || [ \"\$d\" = /system/priv-app ] && d=\$apk
            mkdir -p $DEV_DIR/backup/system-apps\$(dirname \"\$d\")
            # daemonsu remounts /system read-only behind our back, so remount right before each write.
            mount -o rw,remount /system && cp -a \"\$d\" $DEV_DIR/backup/system-apps\$(dirname \"\$d\")/ && rm -rf \"\$d\"
            echo \"    moved \$d to $DEV_DIR/backup/system-apps\$d\"
            ;;
    esac
else
    echo \"$pkg not installed\"
fi"
done
root_script vendor <<EOF
$script
# Package Manager writes package-restrictions.xml asynchronously; wait for it before any reboot.
sleep 5
sync
mount -o ro,remount /system || true
EOF

# ---- 4. boot hook ----

say "4. Boot hook in install-recovery.sh"
root_script hook <<'EOF'
HOOK=""
for f in /system/bin/install-recovery.sh /system/etc/install-recovery.sh; do
    [ -f "$f" ] && HOOK=$f && break
done
[ -n "$HOOK" ] || { echo "no install-recovery.sh; look at init.rc's flash_recovery service"; exit 1; }
grep -n flash_recovery -A2 /init*.rc 2>/dev/null | head -5 || true
LINE='exec /system/bin/sh /data/frames/boot.sh'
if grep -qxF "$LINE" "$HOOK"; then
    echo "$HOOK already runs boot.sh"
    exit 0
fi
# Another exec (e.g. the reference repo's PF1007L boot fixes) would never reach our line.
if grep -q '^[[:space:]]*exec ' "$HOOK"; then
    echo "$HOOK already ends in an exec:"; grep -n '^[[:space:]]*exec ' "$HOOK"
    echo "Remove that first (its uninstall), or merge by hand."; exit 1
fi
mount -o rw,remount /system
[ -f "$HOOK.bak" ] || cp -a "$HOOK" "$HOOK.bak"
mount -o rw,remount /system && echo "$LINE" >> "$HOOK"
mount -o rw,remount /system && chmod 0755 "$HOOK"
sync
mount -o ro,remount /system || true
echo "added to $HOOK:"; tail -3 "$HOOK"
EOF

# ---- 5. start ----

say "5. Start now (the screen goes black, then shows the frame)"
root_script start <<'EOF'
rm -f /data/frames/disable
# Start it the way boot will: init's flash_recovery service runs install-recovery.sh, which
# now execs boot.sh. This also proves the hook works. boot.sh stops the framework itself.
start flash_recovery
EOF

# ---- 6. confirm ----

say "6. Is it running?"
ok=0
if [ $DRY = 1 ]; then
    echo "[dry-run] would wait for frame-agent and its framebuffer line in agent.log"
    ok=1
else
    i=0
    while [ $i -lt 30 ]; do
        sleep 2
        out=$(dev "su -c 'pidof frame-agent; tail -n 20 /data/frames/agent.log' 2>/dev/null || (pidof frame-agent; tail -n 20 /data/frames/agent.log)")
        if echo "$out" | head -1 | grep -Eq '^[0-9]+' && echo "$out" | grep -q 'framebuffer'; then
            ok=1
            echo "$out" | sed 's/^/    /'
            break
        fi
        i=$((i + 1))
    done
fi
[ $ok = 1 ] || die "frame-agent isn't running; read /data/frames/agent.log and boot.log. Nothing else was changed."

# ---- 7. su ----

if [ $REMOVE_SU = 1 ]; then
    say "7. Removing su and daemonsu"
    cat <<'EOF'
    frame-agent is running from the boot hook, so root is no longer needed for the frame to work.
    After this step:
      - BIUFRAME: adb shell is the shell user with no way back to root. uninstall.sh will no
        longer work; undoing anything needs the firmware backup and the reference repo's
        recovery route.
      - PF1007L: adb shell stays root (adbd runs as root), so uninstall.sh still works.
    The binaries are kept in /data/frames/backup/su (root-only).
EOF
    root_script su <<'EOF'
stop daemonsu 2>/dev/null || true
mkdir -p /data/frames/backup/su
for f in /system/xbin/su /system/xbin/daemonsu /system/bin/su /sbin/su; do
    [ -e "$f" ] || continue
    mount -o rw,remount /system 2>/dev/null || true
    cp -a "$f" /data/frames/backup/su/ && rm -f "$f" && echo "removed $f"
done
chmod -R go-rwx /data/frames/backup/su
sync
mount -o ro,remount /system || true
EOF
else
    say "7. Leaving su in place (pass --remove-su to remove it once you're happy)"
fi

say "Done. Logs: adb shell su -c 'tail -f /data/frames/agent.log'"
