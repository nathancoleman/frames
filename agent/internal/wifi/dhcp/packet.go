// Package dhcp is a minimal DHCPv4 server for the setup hotspot and a minimal client for the
// home network, since the Android framework (and its dhcpcd) isn't running.
package dhcp

import (
	"encoding/binary"
	"errors"
	"net"
	"time"
)

// Message types (option 53).
const (
	Discover = 1
	Offer    = 2
	Request  = 3
	Decline  = 4
	Ack      = 5
	Nak      = 6
	Release  = 7
	Inform   = 8
)

// Options.
const (
	OptSubnetMask  = 1
	OptRouter      = 3
	OptDNS         = 6
	OptRequestedIP = 50
	OptLeaseTime   = 51
	OptMessageType = 53
	OptServerID    = 54
	OptParamList   = 55
	OptClientID    = 61
	OptHostname    = 12
	OptEnd         = 255
	OptPad         = 0
	bootRequest    = 1
	bootReply      = 2
	magic          = 0x63825363
	headerLen      = 236
	flagBroadcast  = 0x8000
)

// Packet is a parsed BOOTP/DHCP message.
type Packet struct {
	Op      byte
	XID     uint32
	Flags   uint16
	CIAddr  net.IP
	YIAddr  net.IP
	SIAddr  net.IP
	GIAddr  net.IP
	CHAddr  net.HardwareAddr
	Options map[byte][]byte
	// order keeps options in insertion order for stable encoding.
	order []byte
}

func (p *Packet) Type() byte {
	if v := p.Options[OptMessageType]; len(v) == 1 {
		return v[0]
	}
	return 0
}

func (p *Packet) SetOption(code byte, v []byte) {
	if p.Options == nil {
		p.Options = map[byte][]byte{}
	}
	if _, ok := p.Options[code]; !ok {
		p.order = append(p.order, code)
	}
	p.Options[code] = v
}

func (p *Packet) IPOption(code byte) net.IP {
	if v := p.Options[code]; len(v) >= 4 {
		return net.IP(v[:4]).To4()
	}
	return nil
}

func (p *Packet) IPsOption(code byte) []net.IP {
	v := p.Options[code]
	var out []net.IP
	for i := 0; i+4 <= len(v); i += 4 {
		out = append(out, net.IP(append([]byte(nil), v[i:i+4]...)))
	}
	return out
}

func (p *Packet) DurationOption(code byte) time.Duration {
	if v := p.Options[code]; len(v) == 4 {
		return time.Duration(binary.BigEndian.Uint32(v)) * time.Second
	}
	return 0
}

func ip4(ip net.IP) []byte {
	if v := ip.To4(); v != nil {
		return v
	}
	return make([]byte, 4)
}

func Parse(b []byte) (*Packet, error) {
	if len(b) < headerLen+4 {
		return nil, errors.New("dhcp: short packet")
	}
	if binary.BigEndian.Uint32(b[headerLen:]) != magic {
		return nil, errors.New("dhcp: no magic cookie")
	}
	hlen := int(b[2])
	if hlen > 16 {
		return nil, errors.New("dhcp: bad hlen")
	}
	p := &Packet{
		Op:     b[0],
		XID:    binary.BigEndian.Uint32(b[4:]),
		Flags:  binary.BigEndian.Uint16(b[10:]),
		CIAddr: net.IP(append([]byte(nil), b[12:16]...)),
		YIAddr: net.IP(append([]byte(nil), b[16:20]...)),
		SIAddr: net.IP(append([]byte(nil), b[20:24]...)),
		GIAddr: net.IP(append([]byte(nil), b[24:28]...)),
		CHAddr: net.HardwareAddr(append([]byte(nil), b[28:28+hlen]...)),
	}
	opts := b[headerLen+4:]
	for i := 0; i < len(opts); {
		code := opts[i]
		if code == OptPad {
			i++
			continue
		}
		if code == OptEnd {
			break
		}
		if i+1 >= len(opts) {
			return nil, errors.New("dhcp: truncated option")
		}
		n := int(opts[i+1])
		if i+2+n > len(opts) {
			return nil, errors.New("dhcp: truncated option")
		}
		p.SetOption(code, append([]byte(nil), opts[i+2:i+2+n]...))
		i += 2 + n
	}
	return p, nil
}

func (p *Packet) Marshal() []byte {
	b := make([]byte, headerLen+4, 576)
	b[0] = p.Op
	b[1] = 1 // ethernet
	b[2] = byte(len(p.CHAddr))
	binary.BigEndian.PutUint32(b[4:], p.XID)
	binary.BigEndian.PutUint16(b[10:], p.Flags)
	copy(b[12:], ip4(p.CIAddr))
	copy(b[16:], ip4(p.YIAddr))
	copy(b[20:], ip4(p.SIAddr))
	copy(b[24:], ip4(p.GIAddr))
	copy(b[28:44], p.CHAddr)
	binary.BigEndian.PutUint32(b[headerLen:], magic)
	for _, code := range p.order {
		v := p.Options[code]
		b = append(b, code, byte(len(v)))
		b = append(b, v...)
	}
	b = append(b, OptEnd)
	for len(b) < 300 { // some clients ignore replies shorter than a BOOTP packet
		b = append(b, 0)
	}
	return b
}

func u32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}
