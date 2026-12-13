// Package netx resolves and dials for the agent. On a frame with the Android framework stopped
// there is no resolver service and no /etc/resolv.conf, so DNS servers come from the DHCP lease
// (or --dns).
package netx

import (
	"context"
	"net"
	"os"
	"sync"
	"time"
)

var (
	mu       sync.RWMutex
	servers  []string // host:53
	fallback []string
)

// SetDNS sets the servers from the current lease.
func SetDNS(ips []net.IP) {
	mu.Lock()
	defer mu.Unlock()
	servers = servers[:0]
	for _, ip := range ips {
		servers = append(servers, net.JoinHostPort(ip.String(), "53"))
	}
}

// SetFallback sets servers used when the lease gave none.
func SetFallback(addrs []string) {
	mu.Lock()
	defer mu.Unlock()
	fallback = nil
	for _, a := range addrs {
		if a == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(a); err != nil {
			a = net.JoinHostPort(a, "53")
		}
		fallback = append(fallback, a)
	}
}

func current() []string {
	mu.RLock()
	defer mu.RUnlock()
	if len(servers) > 0 {
		return append([]string(nil), servers...)
	}
	return append([]string(nil), fallback...)
}

var hasResolvConf = func() bool {
	_, err := os.Stat("/etc/resolv.conf")
	return err == nil
}()

// Resolver uses our servers when we have them, else the system's.
func Resolver() *net.Resolver {
	list := current()
	if len(list) == 0 && hasResolvConf {
		return net.DefaultResolver
	}
	if len(list) == 0 {
		list = []string{"1.1.1.1:53"}
	}
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		var err error
		for _, s := range list {
			var c net.Conn
			if c, err = d.DialContext(ctx, network, s); err == nil {
				return c, nil
			}
		}
		return nil, err
	}}
}

// Dial dials with Resolver.
func Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second, Resolver: Resolver()}
	return d.DialContext(ctx, network, addr)
}
