package sntp

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

// fakeServer answers like an NTP server whose clock is skew ahead of ours.
func fakeServer(t *testing.T, skew time.Duration) string {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 48)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil || n < 48 {
				return
			}
			r := make([]byte, 48)
			r[0] = 0x24 // v4 server
			r[1] = 2
			copy(r[24:32], buf[40:48])
			now := time.Now().Add(skew)
			binary.BigEndian.PutUint64(r[32:], toNTP(now))
			binary.BigEndian.PutUint64(r[40:], toNTP(now))
			pc.WriteTo(r, addr)
		}
	}()
	return pc.LocalAddr().String()
}

func TestMedian(t *testing.T) {
	servers := []string{fakeServer(t, 10*time.Second), fakeServer(t, 11*time.Second), fakeServer(t, time.Hour)}
	var d net.Dialer
	off, n, err := Median(context.Background(), d.DialContext, servers)
	if err != nil || n != 3 {
		t.Fatal(err, n)
	}
	if off < 10900*time.Millisecond || off > 11100*time.Millisecond {
		t.Fatalf("median %v", off)
	}
}

func TestRoundTrip(t *testing.T) {
	now := time.Unix(1765600000, 123456789)
	if got := fromNTP(toNTP(now)); got.Sub(now).Abs() > time.Microsecond {
		t.Fatal(got, now)
	}
	if _, err := Offset(make([]byte, 48), now, now); err == nil {
		t.Fatal("mode 0 accepted")
	}
}
