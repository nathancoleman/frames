// Package sntp sets the clock from NTP. The frames may have no RTC battery and boot in 1970,
// which breaks TLS, so the agent asks three pool servers and takes the median offset.
package sntp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sort"
	"time"
)

const ntpEpochOffset = 2208988800 // seconds from 1900 to 1970

func toNTP(t time.Time) uint64 {
	secs := uint64(t.Unix() + ntpEpochOffset)
	frac := uint64(t.Nanosecond()) << 32 / 1e9
	return secs<<32 | frac
}

func fromNTP(v uint64) time.Time {
	secs := int64(v>>32) - ntpEpochOffset
	nanos := int64((v & 0xffffffff) * 1e9 >> 32)
	return time.Unix(secs, nanos)
}

// Request builds a client packet stamped with t (the transmit timestamp the server echoes).
func Request(t time.Time) []byte {
	b := make([]byte, 48)
	b[0] = 0x23 // LI 0, version 4, mode 3 (client)
	binary.BigEndian.PutUint64(b[40:], toNTP(t))
	return b
}

// Offset computes the clock offset from a server reply received at t4 to a request sent at t1.
func Offset(reply []byte, t1, t4 time.Time) (time.Duration, error) {
	if len(reply) < 48 {
		return 0, errors.New("short NTP reply")
	}
	if mode := reply[0] & 7; mode != 4 {
		return 0, fmt.Errorf("NTP mode %d", mode)
	}
	if stratum := reply[1]; stratum == 0 || stratum > 15 {
		return 0, fmt.Errorf("NTP stratum %d (kiss of death or unsynchronised)", stratum)
	}
	if binary.BigEndian.Uint64(reply[24:]) != toNTP(t1) {
		return 0, errors.New("NTP reply doesn't match the request")
	}
	t2 := fromNTP(binary.BigEndian.Uint64(reply[32:]))
	t3 := fromNTP(binary.BigEndian.Uint64(reply[40:]))
	// ((t2 - t1) + (t3 - t4)) / 2
	return (t2.Sub(t1) + t3.Sub(t4)) / 2, nil
}

// Query asks one server.
func Query(ctx context.Context, dial func(ctx context.Context, network, addr string) (net.Conn, error), server string) (time.Duration, error) {
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(server, "123")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := dial(ctx, "udp", server)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	dl, _ := ctx.Deadline()
	c.SetDeadline(dl)
	t1 := time.Now()
	if _, err := c.Write(Request(t1)); err != nil {
		return 0, err
	}
	buf := make([]byte, 128)
	n, err := c.Read(buf)
	t4 := time.Now()
	if err != nil {
		return 0, err
	}
	return Offset(buf[:n], t1, t4)
}

// Median returns the median offset over the servers that answered; it needs at least one.
func Median(ctx context.Context, dial func(ctx context.Context, network, addr string) (net.Conn, error), servers []string) (time.Duration, int, error) {
	type res struct {
		d   time.Duration
		err error
	}
	ch := make(chan res, len(servers))
	for _, s := range servers {
		go func(s string) {
			d, err := Query(ctx, dial, s)
			if err != nil {
				err = fmt.Errorf("%s: %w", s, err)
			}
			ch <- res{d, err}
		}(s)
	}
	var offs []time.Duration
	var errs []error
	for range servers {
		r := <-ch
		if r.err != nil {
			errs = append(errs, r.err)
			continue
		}
		offs = append(offs, r.d)
	}
	if len(offs) == 0 {
		return 0, 0, errors.Join(errs...)
	}
	sort.Slice(offs, func(i, j int) bool { return offs[i] < offs[j] })
	return offs[len(offs)/2], len(offs), nil
}
