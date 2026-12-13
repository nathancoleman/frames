// Package dnsd answers every DNS A query with one address. It runs on the setup hotspot so a
// phone that asks for any name gets the frame, and nothing leaves the frame.
package dnsd

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
)

const (
	typeA    = 1
	classIN  = 1
	flagQR   = 0x8000
	flagAA   = 0x0400
	flagRD   = 0x0100
	rcodeErr = 1 // FORMERR
	rcodeNI  = 4 // NOTIMP
)

// Answer builds the reply to query q: A records for ip, empty NOERROR for other types.
func Answer(q []byte, ip net.IP) ([]byte, error) {
	if len(q) < 12 {
		return nil, errors.New("dns: short")
	}
	flags := binary.BigEndian.Uint16(q[2:])
	if flags&flagQR != 0 {
		return nil, errors.New("dns: not a query")
	}
	qd := binary.BigEndian.Uint16(q[4:])
	resp := make([]byte, 12, 512)
	copy(resp, q[:2])
	opcode := (flags >> 11) & 0xf
	rflags := uint16(flagQR|flagAA) | flags&flagRD | opcode<<11
	if opcode != 0 || qd != 1 {
		binary.BigEndian.PutUint16(resp[2:], rflags|rcodeNI)
		return resp, nil
	}
	// Walk the question name.
	i := 12
	for {
		if i >= len(q) {
			binary.BigEndian.PutUint16(resp[2:], rflags|rcodeErr)
			return resp, nil
		}
		n := int(q[i])
		if n == 0 {
			i++
			break
		}
		if n&0xc0 != 0 {
			binary.BigEndian.PutUint16(resp[2:], rflags|rcodeErr)
			return resp, nil
		}
		i += 1 + n
	}
	if i+4 > len(q) {
		binary.BigEndian.PutUint16(resp[2:], rflags|rcodeErr)
		return resp, nil
	}
	qtype := binary.BigEndian.Uint16(q[i:])
	qclass := binary.BigEndian.Uint16(q[i+2:])
	question := q[12 : i+4]
	binary.BigEndian.PutUint16(resp[2:], rflags)
	binary.BigEndian.PutUint16(resp[4:], 1)
	resp = append(resp, question...)
	if qtype == typeA && qclass == classIN && ip.To4() != nil {
		binary.BigEndian.PutUint16(resp[6:], 1)
		resp = append(resp, 0xc0, 12) // pointer to the question name
		resp = binary.BigEndian.AppendUint16(resp, typeA)
		resp = binary.BigEndian.AppendUint16(resp, classIN)
		resp = binary.BigEndian.AppendUint32(resp, 60)
		resp = binary.BigEndian.AppendUint16(resp, 4)
		resp = append(resp, ip.To4()...)
	}
	return resp, nil
}

// Serve answers on conn until ctx ends.
func Serve(ctx context.Context, conn net.PacketConn, ip net.IP) {
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	buf := make([]byte, 1500)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		if r, err := Answer(buf[:n], ip); err == nil {
			conn.WriteTo(r, addr)
		}
	}
}
