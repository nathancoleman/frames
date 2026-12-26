#!/system/bin/sh
# Frames firewall: the frame may only reach DNS, NTP and the Frames server on 443, plus
# loopback and its own setup hotspot. Everything else, in or out, is refused. IPv6 is off
# except loopback. Safe to run repeatedly: it rebuilds its own chains.
#
# SERVER_IPS comes from frame-agent.conf (install.sh resolves the server when installing).

DIR=/data/frames
SERVER_IPS=""
[ -r $DIR/frame-agent.conf ] && . $DIR/frame-agent.conf
HOTSPOT=192.168.43.0/24

chain() { # chain <iptables> <name> <builtin>: create or flush, and hook it first in builtin
    $1 -N $2 2>/dev/null || $1 -F $2
    while $1 -D $3 -j $2 2>/dev/null; do :; done
    $1 -I $3 1 -j $2
}

# -w: wait for the xtables lock instead of failing while Android's netd still holds it at boot.
ipt() { iptables -w "$@"; }
ip6() { ip6tables -w "$@"; }

IPT=ipt
chain $IPT frames_out OUTPUT
$IPT -A frames_out -o lo -j ACCEPT
$IPT -A frames_out -m state --state ESTABLISHED,RELATED -j ACCEPT
$IPT -A frames_out -d $HOTSPOT -j ACCEPT                   # replies to the phone during setup
$IPT -A frames_out -p udp --sport 67 --dport 68 -j ACCEPT  # our DHCP server's broadcasts
$IPT -A frames_out -p udp --sport 68 --dport 67 -j ACCEPT  # our DHCP client
$IPT -A frames_out -p udp --dport 53 -j ACCEPT             # DNS
$IPT -A frames_out -p tcp --dport 53 -j ACCEPT
$IPT -A frames_out -p udp --dport 123 -j ACCEPT            # NTP
for ip in $SERVER_IPS; do
    $IPT -A frames_out -p tcp -d "$ip" --dport 443 -j ACCEPT
done
$IPT -A frames_out -j REJECT

chain $IPT frames_in INPUT
$IPT -A frames_in -i lo -j ACCEPT
$IPT -A frames_in -m state --state ESTABLISHED,RELATED -j ACCEPT
$IPT -A frames_in -p udp --sport 67 --dport 68 -j ACCEPT   # DHCP offers to our client
$IPT -A frames_in -s $HOTSPOT -p tcp --dport 8080 -j ACCEPT  # setup API
$IPT -A frames_in -s $HOTSPOT -p tcp --dport 80 -j ACCEPT    # setup page (phones with no app)
$IPT -A frames_in -p udp --dport 67 -j ACCEPT              # phones asking our DHCP server (from 0.0.0.0)
$IPT -A frames_in -s $HOTSPOT -p udp --dport 53 -j ACCEPT  # our DNS responder
# Opt-in (LAN_ADB=1 in frame-agent.conf): allow adb on 5555 from private ranges only, so you can
# manage your own frames over Wi-Fi. Private sources aren't routable from the internet, so this
# never exposes adb to the WAN. Left off by default for frames you might distribute.
if [ "${LAN_ADB:-0}" = 1 ]; then
    for net in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16; do
        $IPT -A frames_in -p tcp --dport 5555 -s "$net" -j ACCEPT
    done
fi
$IPT -A frames_in -j DROP

# Nothing is forwarded: the hotspot is not a route to anywhere.
chain $IPT frames_fwd FORWARD
$IPT -A frames_fwd -j DROP

IP6=ip6
for spec in "frames_out6 OUTPUT -o" "frames_in6 INPUT -i"; do
    set -- $spec
    chain $IP6 $1 $2
    $IP6 -A $1 $3 lo -j ACCEPT
    $IP6 -A $1 -j DROP
done
echo "firewall: server ${SERVER_IPS:-none}"
