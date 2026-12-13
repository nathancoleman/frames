package dhcp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

// LeaseInfo is what the client got.
type LeaseInfo struct {
	IP       net.IP
	Mask     net.IPMask
	Router   net.IP
	DNS      []net.IP
	Server   net.IP
	Duration time.Duration
}

func (l LeaseInfo) PrefixLen() int {
	ones, _ := l.Mask.Size()
	if ones == 0 {
		return 24
	}
	return ones
}

// Client runs DISCOVER/OFFER/REQUEST/ACK over a socket bound to the interface.
type Client struct {
	MAC  net.HardwareAddr
	Conn net.PacketConn
	// Hostname is sent as option 12 so the router's client list shows the frame.
	Hostname string
}

func newXID() uint32 {
	var b [4]byte
	rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

func (c *Client) request(typ byte, xid uint32) *Packet {
	p := &Packet{Op: bootRequest, XID: xid, Flags: flagBroadcast, CHAddr: c.MAC}
	p.SetOption(OptMessageType, []byte{typ})
	p.SetOption(OptClientID, append([]byte{1}, c.MAC...))
	if c.Hostname != "" {
		p.SetOption(OptHostname, []byte(c.Hostname))
	}
	p.SetOption(OptParamList, []byte{OptSubnetMask, OptRouter, OptDNS, OptLeaseTime, OptServerID})
	return p
}

func (c *Client) exchange(ctx context.Context, req *Packet, want byte) (*Packet, error) {
	dst := &net.UDPAddr{IP: net.IPv4bcast, Port: 67}
	buf := make([]byte, 1500)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := c.Conn.WriteTo(req.Marshal(), dst); err != nil {
			return nil, err
		}
		wait := time.Duration(2<<min(attempt, 3)) * time.Second
		deadline := time.Now().Add(wait)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		c.Conn.SetReadDeadline(deadline)
		for {
			n, _, err := c.Conn.ReadFrom(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					break
				}
				return nil, err
			}
			p, err := Parse(buf[:n])
			if err != nil || p.Op != bootReply || p.XID != req.XID {
				continue
			}
			if p.Type() == Nak {
				return nil, errors.New("dhcp: NAK")
			}
			if p.Type() == want {
				return p, nil
			}
		}
	}
}

// Obtain gets a lease, asking for prev if set.
func (c *Client) Obtain(ctx context.Context, prev net.IP) (LeaseInfo, error) {
	xid := newXID()
	d := c.request(Discover, xid)
	if prev != nil {
		d.SetOption(OptRequestedIP, prev.To4())
	}
	offer, err := c.exchange(ctx, d, Offer)
	if err != nil {
		return LeaseInfo{}, fmt.Errorf("no DHCP offer: %w", err)
	}
	r := c.request(Request, xid)
	r.SetOption(OptRequestedIP, offer.YIAddr.To4())
	if sid := offer.IPOption(OptServerID); sid != nil {
		r.SetOption(OptServerID, sid)
	}
	ack, err := c.exchange(ctx, r, Ack)
	if err != nil {
		return LeaseInfo{}, fmt.Errorf("no DHCP ack: %w", err)
	}
	l := LeaseInfo{IP: ack.YIAddr.To4(), Router: ack.IPOption(OptRouter), DNS: ack.IPsOption(OptDNS), Server: ack.IPOption(OptServerID), Duration: ack.DurationOption(OptLeaseTime)}
	if m := ack.Options[OptSubnetMask]; len(m) == 4 {
		l.Mask = net.IPMask(m)
	} else {
		l.Mask = net.CIDRMask(24, 32)
	}
	if l.Duration == 0 {
		l.Duration = time.Hour
	}
	return l, nil
}
