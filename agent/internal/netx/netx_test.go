package netx

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/nathancoleman/frames/agent/internal/wifi/dnsd"
)

// On Android there is no /etc/resolv.conf. With no lease, the --dns servers answer: here a
// local responder that says 192.0.2.7 for every name.
func TestFallbackWithoutResolvConf(t *testing.T) {
	saved := hasResolvConf
	hasResolvConf = false
	defer func() { hasResolvConf = saved; SetDNS(nil); SetFallback(nil) }()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go dnsd.Serve(ctx, pc, net.ParseIP("192.0.2.7"))

	SetDNS(nil)
	SetFallback([]string{pc.LocalAddr().String()})
	if Resolver() == net.DefaultResolver {
		t.Fatal("used the system resolver")
	}
	lctx, lcancel := context.WithTimeout(ctx, 5*time.Second)
	defer lcancel()
	ips, err := Resolver().LookupIPAddr(lctx, "frames.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(ips) == 0 || !ips[0].IP.Equal(net.ParseIP("192.0.2.7")) {
		t.Fatalf("got %v", ips)
	}
}

// Nothing configured and no resolv.conf: 1.1.1.1 rather than the (missing) system config.
func TestNoServersNoResolvConf(t *testing.T) {
	saved := hasResolvConf
	hasResolvConf = false
	defer func() { hasResolvConf = saved }()
	SetDNS(nil)
	SetFallback(nil)
	if Resolver() == net.DefaultResolver {
		t.Fatal("used the system resolver without resolv.conf")
	}
}
