package motion

import (
	"testing"
	"time"
)

func TestDetector(t *testing.T) {
	m, _ := ParseAxisMap("x,y")
	d := NewDetector(m)
	now := time.Unix(0, 0)
	still := Sample{0, 1000, 0}
	for i := 0; i < 20; i++ {
		if d.Add(still, now) {
			t.Fatal("moved while still")
		}
		now = now.Add(200 * time.Millisecond)
	}
	if r, ok := d.Down(); !ok || r != 0 {
		t.Fatalf("down %v %v", r, ok)
	}
	// A single spike isn't sustained.
	d.Add(Sample{800, 0, 0}, now)
	now = now.Add(200 * time.Millisecond)
	for i := 0; i < 5; i++ {
		if d.Add(still, now) {
			t.Fatal("spike counted")
		}
		now = now.Add(200 * time.Millisecond)
	}
	// Turned on its side: sustained.
	moved := false
	for i := 0; i < 10; i++ {
		if d.Add(Sample{1000, 0, 0}, now) {
			moved = true
		}
		now = now.Add(200 * time.Millisecond)
	}
	if !moved {
		t.Fatal("no move")
	}
	if r, _ := d.Down(); r != 270 {
		t.Fatalf("down %v, want 270", r)
	}
	if _, err := ParseAxisMap("q,y"); err == nil {
		t.Fatal("bad map accepted")
	}
	m, _ = ParseAxisMap("-y,x")
	if x, y := m.apply(Sample{1, 2, 3}); x != -2 || y != 1 {
		t.Fatal(x, y)
	}
}
