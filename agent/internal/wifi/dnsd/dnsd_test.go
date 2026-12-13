package dnsd

import (
	"context"
	"net"
	"testing"
	"time"
)

func query(name string, qtype uint16) []byte {
	q := []byte{0x12, 0x34, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0}
	start := 0
	for i := 0; i <= len(name); i++ {
		if i == len(name) || name[i] == '.' {
			q = append(q, byte(i-start))
			q = append(q, name[start:i]...)
			start = i + 1
		}
	}
	return append(q, 0, byte(qtype>>8), byte(qtype), 0, 1)
}

func TestAnswer(t *testing.T) {
	ip := net.IPv4(192, 168, 43, 1)
	r, err := Answer(query("captive.apple.com", 1), ip)
	if err != nil {
		t.Fatal(err)
	}
	if r[0] != 0x12 || r[1] != 0x34 || r[2]&0x80 == 0 || r[7] != 1 {
		t.Fatalf("header %x", r[:12])
	}
	if got := net.IP(r[len(r)-4:]); !got.Equal(ip) {
		t.Fatalf("answer %v", got)
	}
	r, _ = Answer(query("example.com", 28), ip) // AAAA
	if r[7] != 0 || r[3]&0xf != 0 {
		t.Fatalf("AAAA should be empty NOERROR: %x", r[:12])
	}
}

func TestServeResolver(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Serve(ctx, conn, net.IPv4(192, 168, 43, 1))
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		return net.Dial("udp", conn.LocalAddr().String())
	}}
	tctx, c2 := context.WithTimeout(ctx, 3*time.Second)
	defer c2()
	addrs, err := r.LookupIP(tctx, "ip4", "anything.example")
	if err != nil || len(addrs) != 1 || !addrs[0].Equal(net.IPv4(192, 168, 43, 1)) {
		t.Fatalf("%v %v", addrs, err)
	}
}
