package dhcp

import (
	"context"
	"encoding/hex"
	"net"
	"strings"
	"testing"
	"time"
)

// An iPhone-style DHCPDISCOVER, written out byte by byte: BOOTREQUEST, xid 0x3903f326,
// broadcast flag clear, chaddr 3c:22:fb:11:22:33, options 53=1, 55=[1,3,6,15,119,252],
// 57=1500, 61=01:3c:22:fb:11:22:33, 51=7776000, 12="iPhone", end.
var discoverHex = strings.Join([]string{
	"01010600", "3903f326", "0000", "0000",
	"00000000", "00000000", "00000000", "00000000",
	"3c22fb112233" + strings.Repeat("00", 10),
	strings.Repeat("00", 64), strings.Repeat("00", 128),
	"63825363",
	"350101",
	"3706010306 0f77fc",
	"39020 5dc",
	"3d07013c22fb112233",
	"330400 76a700",
	"0c06 6950686f6e65",
	"ff",
}, "")

func fixture(t *testing.T, h string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(h, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDiscoverRequest(t *testing.T) {
	now := time.Unix(1700000000, 0)
	s := NewServer(net.IPv4(192, 168, 43, 1))
	s.Now = func() time.Time { return now }

	d, err := Parse(fixture(t, discoverHex))
	if err != nil {
		t.Fatal(err)
	}
	if d.Type() != Discover || d.XID != 0x3903f326 || d.CHAddr.String() != "3c:22:fb:11:22:33" || string(d.Options[OptHostname]) != "iPhone" {
		t.Fatalf("parsed %+v", d)
	}
	offer := s.Handle(d)
	if offer == nil || offer.Type() != Offer {
		t.Fatalf("offer %+v", offer)
	}
	if !offer.YIAddr.Equal(net.IPv4(192, 168, 43, 10)) {
		t.Fatalf("offered %v", offer.YIAddr)
	}
	// Round-trip the offer through the wire format and check the options a phone needs.
	o, err := Parse(offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	if !o.IPOption(OptRouter).Equal(net.IPv4(192, 168, 43, 1)) || !o.IPOption(OptDNS).Equal(net.IPv4(192, 168, 43, 1)) ||
		!o.IPOption(OptServerID).Equal(net.IPv4(192, 168, 43, 1)) || net.IP(o.Options[OptSubnetMask]).String() != "255.255.255.0" ||
		o.DurationOption(OptLeaseTime) != time.Hour || o.XID != d.XID || o.Op != bootReply {
		t.Fatalf("offer options %+v", o.Options)
	}

	// The REQUEST: same xid, 53=3, 50=offered ip, 54=server.
	reqHex := strings.Replace(discoverHex, "350101", "350103"+"3204c0a82b0a"+"3604c0a82b01", 1)
	r, err := Parse(fixture(t, reqHex))
	if err != nil {
		t.Fatal(err)
	}
	ack := s.Handle(r)
	if ack == nil || ack.Type() != Ack || !ack.YIAddr.Equal(net.IPv4(192, 168, 43, 10)) {
		t.Fatalf("ack %+v", ack)
	}

	// Another phone gets the next address, and can't take the first one.
	other := *d
	other.CHAddr = net.HardwareAddr{0x3c, 0x22, 0xfb, 0, 0, 1}
	if o2 := s.Handle(&other); !o2.YIAddr.Equal(net.IPv4(192, 168, 43, 11)) {
		t.Fatalf("second offer %v", o2.YIAddr)
	}
	steal := *r
	steal.CHAddr = other.CHAddr
	if n := s.Handle(&steal); n.Type() != Nak {
		t.Fatalf("stolen address got %d", n.Type())
	}
	// A request for another server is ignored.
	elsewhere := *r
	elsewhere.Options = map[byte][]byte{}
	elsewhere.order = nil
	elsewhere.SetOption(OptMessageType, []byte{Request})
	elsewhere.SetOption(OptServerID, net.IPv4(10, 0, 0, 1).To4())
	if s.Handle(&elsewhere) != nil {
		t.Fatal("answered a request for another server")
	}
}

// pipeConn sends client packets to the server's Handle and queues its replies.
type pipeConn struct {
	srv     *Server
	replies chan []byte
}

func (p *pipeConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	req, err := Parse(b)
	if err != nil {
		return 0, err
	}
	if r := p.srv.Handle(req); r != nil {
		p.replies <- r.Marshal()
	}
	return len(b), nil
}

func (p *pipeConn) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case r := <-p.replies:
		return copy(b, r), nil, nil
	case <-time.After(time.Second):
		return 0, nil, timeoutErr{}
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func (p *pipeConn) Close() error                     { return nil }
func (p *pipeConn) LocalAddr() net.Addr              { return nil }
func (p *pipeConn) SetDeadline(time.Time) error      { return nil }
func (p *pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (p *pipeConn) SetWriteDeadline(time.Time) error { return nil }

func TestClientAgainstServer(t *testing.T) {
	s := NewServer(net.IPv4(192, 168, 43, 1))
	c := &Client{MAC: net.HardwareAddr{0x88, 0, 0x33, 0x77, 1, 2}, Conn: &pipeConn{srv: s, replies: make(chan []byte, 4)}, Hostname: "frame"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	l, err := c.Obtain(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !l.IP.Equal(net.IPv4(192, 168, 43, 10)) || !l.Router.Equal(net.IPv4(192, 168, 43, 1)) || len(l.DNS) != 1 || l.PrefixLen() != 24 || l.Duration != time.Hour {
		t.Fatalf("%+v", l)
	}
}
