package dhcp

import (
	"context"
	"net"
	"sync"
	"time"
)

// Server hands out leases on a /24 with itself as router and DNS.
type Server struct {
	ServerIP net.IP // 192.168.43.1
	Mask     net.IPMask
	First    int // first host number, 10
	Last     int // last host number, 250
	Lease    time.Duration
	Now      func() time.Time

	mu     sync.Mutex
	leases map[string]lease // by MAC
}

type lease struct {
	ip      net.IP
	expires time.Time
	bound   bool
}

func NewServer(serverIP net.IP) *Server {
	return &Server{ServerIP: serverIP.To4(), Mask: net.CIDRMask(24, 32), First: 10, Last: 250, Lease: time.Hour, Now: time.Now, leases: map[string]lease{}}
}

func (s *Server) hostIP(n int) net.IP {
	ip := make(net.IP, 4)
	copy(ip, s.ServerIP.Mask(s.Mask))
	ip[3] = byte(n)
	return ip
}

func (s *Server) inPool(ip net.IP) bool {
	ip = ip.To4()
	if ip == nil || !ip.Mask(s.Mask).Equal(s.ServerIP.Mask(s.Mask)) {
		return false
	}
	return int(ip[3]) >= s.First && int(ip[3]) <= s.Last
}

// takenBy returns the MAC holding ip, if any unexpired lease does.
func (s *Server) takenBy(ip net.IP, now time.Time) string {
	for mac, l := range s.leases {
		if l.ip.Equal(ip) && now.Before(l.expires) {
			return mac
		}
	}
	return ""
}

func (s *Server) allocate(mac string, want net.IP, now time.Time) net.IP {
	if l, ok := s.leases[mac]; ok {
		if owner := s.takenBy(l.ip, now); owner == "" || owner == mac {
			return l.ip
		}
	}
	if want != nil && s.inPool(want) {
		if owner := s.takenBy(want, now); owner == "" || owner == mac {
			return want
		}
	}
	for n := s.First; n <= s.Last; n++ {
		ip := s.hostIP(n)
		if s.takenBy(ip, now) == "" {
			return ip
		}
	}
	return nil
}

func (s *Server) reply(req *Packet, typ byte, yiaddr net.IP) *Packet {
	r := &Packet{Op: bootReply, XID: req.XID, Flags: req.Flags, CIAddr: net.IPv4zero, YIAddr: yiaddr, SIAddr: s.ServerIP, GIAddr: req.GIAddr, CHAddr: req.CHAddr}
	r.SetOption(OptMessageType, []byte{typ})
	r.SetOption(OptServerID, s.ServerIP)
	if typ != Nak {
		r.SetOption(OptLeaseTime, u32(uint32(s.Lease/time.Second)))
		r.SetOption(OptSubnetMask, []byte(s.Mask))
		r.SetOption(OptRouter, s.ServerIP)
		r.SetOption(OptDNS, s.ServerIP)
	}
	return r
}

// Handle answers one request; nil means no reply.
func (s *Server) Handle(req *Packet) *Packet {
	if req.Op != bootRequest || len(req.CHAddr) != 6 {
		return nil
	}
	now := s.Now()
	mac := req.CHAddr.String()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.Type() {
	case Discover:
		ip := s.allocate(mac, req.IPOption(OptRequestedIP), now)
		if ip == nil {
			return nil
		}
		// Hold the offer briefly so two clients don't get the same address.
		s.leases[mac] = lease{ip: ip, expires: now.Add(30 * time.Second)}
		return s.reply(req, Offer, ip)
	case Request:
		if sid := req.IPOption(OptServerID); sid != nil && !sid.Equal(s.ServerIP) {
			delete(s.leases, mac) // the client chose another server
			return nil
		}
		want := req.IPOption(OptRequestedIP)
		if want == nil && req.CIAddr != nil && !req.CIAddr.Equal(net.IPv4zero) {
			want = req.CIAddr.To4()
		}
		if want == nil || !s.inPool(want) {
			return s.reply(req, Nak, net.IPv4zero)
		}
		if owner := s.takenBy(want, now); owner != "" && owner != mac {
			return s.reply(req, Nak, net.IPv4zero)
		}
		s.leases[mac] = lease{ip: want, expires: now.Add(s.Lease), bound: true}
		return s.reply(req, Ack, want)
	case Release, Decline:
		delete(s.leases, mac)
	}
	return nil
}

// Serve answers on conn (bound to :67 on the hotspot interface) until ctx ends. Replies are
// broadcast, since clients have no address yet.
func (s *Server) Serve(ctx context.Context, conn net.PacketConn, logf func(string, ...any)) {
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	buf := make([]byte, 1500)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() == nil {
				logf("dhcp server: %v", err)
			}
			return
		}
		req, err := Parse(buf[:n])
		if err != nil {
			continue
		}
		resp := s.Handle(req)
		if resp == nil {
			continue
		}
		if resp.Type() == Ack {
			logf("dhcp: %s -> %s", req.CHAddr, resp.YIAddr)
		}
		dst := &net.UDPAddr{IP: net.IPv4bcast, Port: 68}
		if req.GIAddr != nil && !req.GIAddr.Equal(net.IPv4zero) {
			dst = &net.UDPAddr{IP: req.GIAddr, Port: 67}
		}
		conn.WriteTo(resp.Marshal(), dst)
	}
}
