#!/system/bin/sh
# Frames boot script. install.sh adds one line to install-recovery.sh:
#     exec /system/bin/sh /data/frames/boot.sh
# init runs install-recovery.sh as root early in every boot (service flash_recovery). init kills
# the service's whole process group when its main process exits, so this script never exits:
# it ends in the supervisor loop below.
#
# Order:
#   1. firewall, before anything can reach the network
#   2. wait for zygote to start, then `stop` the Android framework (zygote, surfaceflinger,
#      netd): the vendor apps and the old Android UI never run
#   3. run frame-agent, restarting it if it exits
# Escape hatch: create /data/frames/disable (as root, e.g. from adb) and reboot; the framework
# then starts normally and the agent stays off.

DIR=/data/frames
LOG=$DIR/boot.log
CONF=$DIR/frame-agent.conf
AGENT_FLAGS=""
[ -r $CONF ] && . $CONF

log() { echo "$(date '+%Y-%m-%d %H:%M:%S') boot: $*" >> $LOG; }

# Keep the boot log short.
[ -f $LOG ] && [ "$(wc -c < $LOG)" -gt 262144 ] && mv $LOG $LOG.1
log "start"

sh $DIR/firewall.sh >> $LOG 2>&1 || log "firewall failed"

if [ -e $DIR/disable ]; then
    log "$DIR/disable exists: leaving Android alone"
    exec sleep 2147483647
fi

# zygote starts a little after this hook; stopping it before then has no effect.
i=0
while [ "$(getprop init.svc.zygote)" != "running" ] && [ $i -lt 120 ]; do
    sleep 1
    i=$((i + 1))
done
log "zygote is $(getprop init.svc.zygote) after ${i}s; stopping the framework"
stop
# The moment SurfaceFlinger is gone the display layer scans its freed buffer (noise), so take
# the screen back with the boot splash before anything else.
i=0
while [ "$(getprop init.svc.surfaceflinger)" = "running" ] && [ $i -lt 30 ]; do
    sleep 0.1
    i=$((i + 1))
done
# shellcheck disable=SC2086
$DIR/frame-agent $AGENT_FLAGS --splash >> $LOG 2>&1 || log "splash failed"
sleep 2

# Android's Wi-Fi daemons survive a bare `stop` and keep wlan0, so the agent's own
# wpa_supplicant exits 255. Stop them and free the interface. pidof is unreliable on some
# frames (it can list every pid) and some have no awk, so read ps output in the shell.
stop wpa_supplicant 2>/dev/null
stop p2p_supplicant 2>/dev/null
ps 2>/dev/null | while read -r _ pid rest; do
    case "$rest" in
        *wpa_supplicant*|*p2p_supplicant*|*wificond*|*dhcpcd*) kill -9 "$pid" 2>/dev/null ;;
    esac
done
sleep 1

n=0
fails=0
while true; do
    # netd may have rewritten the tables before it stopped; put ours back each time.
    sh $DIR/firewall.sh >> $LOG 2>&1
    if [ -f $DIR/agent.log ] && [ "$(wc -c < $DIR/agent.log)" -gt 2097152 ]; then
        mv $DIR/agent.log $DIR/agent.log.1
    fi
    log "starting frame-agent (run $n)"
    started=$(date +%s)
    # shellcheck disable=SC2086
    $DIR/frame-agent $AGENT_FLAGS >> $DIR/agent.log 2>&1
    code=$?
    ran=$(( $(date +%s) - started ))
    log "frame-agent exited with $code after ${ran}s"
    # A self-update exits 0 and keeps the old build as frame-agent.prev. If the new one fails
    # three times within a minute of starting, go back to the old one.
    if [ $code -ne 0 ] && [ $ran -lt 60 ]; then fails=$((fails + 1)); else fails=0; fi
    if [ $fails -ge 3 ] && [ -f $DIR/frame-agent.prev ]; then
        log "frame-agent keeps failing; going back to the previous build"
        mv $DIR/frame-agent $DIR/frame-agent.bad && mv $DIR/frame-agent.prev $DIR/frame-agent
        fails=0
    fi
    n=$((n + 1))
    # Back off if it keeps crashing.
    if [ $n -gt 5 ]; then sleep 60; else sleep 5; fi
done
