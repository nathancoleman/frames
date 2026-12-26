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

// candidates is every server worth asking, the lease's first: a router whose DNS doesn't
// answer is common, and phones hide it by resolving without the router.
func candidates() []string {
	mu.RLock()
	defer mu.RUnlock()
	list := append([]string(nil), servers...)
	for _, f := range fallback {
		if !contains(list, f) {
			list = append(list, f)
		}
	}
	return list
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

var hasResolvConf = func() bool {
	_, err := os.Stat("/etc/resolv.conf")
	return err == nil
}()

// perServer is how long one DNS server gets before the next is asked.
var perServer = 4 * time.Second

// Resolver asks the first of our servers, else the system's. Prefer LookupIP, which moves on
// to the next server when one doesn't answer.
func Resolver() *net.Resolver {
	list := candidates()
	if len(list) == 0 && hasResolvConf {
		return net.DefaultResolver
	}
	if len(list) == 0 {
		list = []string{"1.1.1.1:53"}
	}
	return one(list[0])
}

// one resolves with a single server. (Trying servers in turn inside Dial doesn't work: a UDP
// "dial" always succeeds, so only the first would ever be asked.)
func one(server string) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, server)
	}}
}

// LookupIP resolves host, asking each server in turn until one answers.
func LookupIP(ctx context.Context, network, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	list := candidates()
	if len(list) == 0 && hasResolvConf {
		return net.DefaultResolver.LookupIP(ctx, network, host)
	}
	if len(list) == 0 {
		list = []string{"1.1.1.1:53"}
	}
	var err error
	for _, s := range list {
		c, cancel := context.WithTimeout(ctx, perServer)
		var ips []net.IP
		ips, err = one(s).LookupIP(c, network, host)
		cancel()
		if err == nil && len(ips) > 0 {
			return ips, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

// Dial resolves with LookupIP, then dials each address until one connects.
func Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	family := "ip"
	switch network {
	case "tcp4", "udp4":
		family = "ip4"
	case "tcp6", "udp6":
		family = "ip6"
	}
	ips, err := LookupIP(ctx, family, host)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	for _, ip := range ips {
		var c net.Conn
		if c, err = d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
			return c, nil
		}
	}
	return nil, err
}
