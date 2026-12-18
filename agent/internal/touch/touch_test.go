package touch

import (
	"bytes"
	"testing"
	"time"
)

var t0 = time.Unix(1700000000, 0)

func ev(ms int, typ, code uint16, v int32) InputEvent {
	return InputEvent{Time: t0.Add(time.Duration(ms) * time.Millisecond), Type: typ, Code: code, Value: v}
}

func TestParseEvents32And64(t *testing.T) {
	in := []InputEvent{ev(5, EvAbs, AbsMTPositionX, 640), ev(5, EvSyn, SynReport, 0), ev(7, EvAbs, AbsY, -3)}
	for _, size := range []int{16, 24} {
		var b bytes.Buffer
		for _, e := range in {
			b.Write(EncodeEvent(e, size))
		}
		out, err := ParseEvents(b.Bytes(), size)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != 3 {
			t.Fatalf("size %d: %d events", size, len(out))
		}
		for i := range in {
			if out[i].Type != in[i].Type || out[i].Code != in[i].Code || out[i].Value != in[i].Value || !out[i].Time.Equal(in[i].Time) {
				t.Fatalf("size %d event %d: %+v want %+v", size, i, out[i], in[i])
			}
		}
	}
	if EventSize(4) != 16 || EventSize(8) != 24 {
		t.Fatal("event sizes")
	}
	if _, err := ParseEvents(make([]byte, 20), 16); err == nil {
		t.Fatal("want error for partial event")
	}
}

// A 32-bit ARM fixture as raw bytes: EV_ABS ABS_MT_POSITION_X 0x123 at t=1.000002.
func TestParseFixtureBytes(t *testing.T) {
	raw := []byte{1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0x35, 0, 0x23, 0x01, 0, 0}
	out, err := ParseEvents(raw, 16)
	if err != nil {
		t.Fatal(err)
	}
	e := out[0]
	if e.Type != EvAbs || e.Code != AbsMTPositionX || e.Value != 0x123 || e.Time.Unix() != 1 || e.Time.Nanosecond() != 2000 {
		t.Fatalf("%+v", e)
	}
}

func feed(d *Decoder, evs ...InputEvent) []RawContact {
	var out []RawContact
	for _, e := range evs {
		if c, ok := d.Feed(e); ok {
			out = append(out, c)
		}
	}
	return out
}

func TestDecoderProtocolA(t *testing.T) {
	d := NewDecoder()
	got := feed(d,
		ev(0, EvAbs, AbsMTTouchMajor, 5), ev(0, EvAbs, AbsMTPositionX, 100), ev(0, EvAbs, AbsMTPositionY, 200), ev(0, EvSyn, SynMTReport, 0), ev(0, EvSyn, SynReport, 0),
		ev(10, EvAbs, AbsMTTouchMajor, 5), ev(10, EvAbs, AbsMTPositionX, 102), ev(10, EvAbs, AbsMTPositionY, 201), ev(10, EvSyn, SynMTReport, 0), ev(10, EvSyn, SynReport, 0),
		// release: an empty frame
		ev(20, EvSyn, SynMTReport, 0), ev(20, EvSyn, SynReport, 0),
	)
	if len(got) != 3 || !got[0].Down || got[0].X != 100 || got[1].X != 102 || got[2].Down {
		t.Fatalf("%+v", got)
	}
}

func TestDecoderProtocolB(t *testing.T) {
	d := NewDecoder()
	got := feed(d,
		ev(0, EvAbs, AbsMTSlot, 0), ev(0, EvAbs, AbsMTTrackingID, 7), ev(0, EvAbs, AbsMTPositionX, 300), ev(0, EvAbs, AbsMTPositionY, 400), ev(0, EvKey, BtnTouch, 1), ev(0, EvSyn, SynReport, 0),
		ev(5, EvAbs, AbsMTPositionX, 301), ev(5, EvSyn, SynReport, 0),
		ev(9, EvAbs, AbsMTTrackingID, -1), ev(9, EvKey, BtnTouch, 0), ev(9, EvSyn, SynReport, 0),
	)
	if len(got) != 3 || !got[0].Down || got[0].X != 300 || got[0].Y != 400 || got[1].X != 301 || got[2].Down {
		t.Fatalf("%+v", got)
	}
}

func TestDecoderSingleTouch(t *testing.T) {
	d := NewDecoder()
	got := feed(d,
		ev(0, EvAbs, AbsX, 10), ev(0, EvAbs, AbsY, 20), ev(0, EvKey, BtnTouch, 1), ev(0, EvSyn, SynReport, 0),
		ev(9, EvKey, BtnTouch, 0), ev(9, EvSyn, SynReport, 0),
	)
	if len(got) != 2 || !got[0].Down || got[0].X != 10 || got[1].Down {
		t.Fatalf("%+v", got)
	}
}

func TestMapperRotation(t *testing.T) {
	// BIUFRAME-like: raw 0..1279 × 0..799 over an 800×1280 portrait panel shown at 270°.
	m := Mapper{X: AbsRange{0, 1279}, Y: AbsRange{0, 799}, PanelW: 800, PanelH: 1280, Rotation: 270}
	x, y := m.Map(0, 0)
	if x != 1279 || y != 0 {
		t.Fatalf("origin -> %d,%d", x, y)
	}
	x, y = m.Map(1279, 799)
	if x != 0 || y != 799 {
		t.Fatalf("far corner -> %d,%d", x, y)
	}
	// Unrotated, straight scale.
	m = Mapper{X: AbsRange{0, 4095}, Y: AbsRange{0, 4095}, PanelW: 1280, PanelH: 800}
	if x, y := m.Map(4095, 0); x != 1279 || y != 0 {
		t.Fatalf("%d,%d", x, y)
	}
	m.InvertY, m.SwapXY = true, true
	if x, y := m.Map(0, 4095); x != 1279 || y != 799 {
		t.Fatalf("swap/invert %d,%d", x, y)
	}
}

func TestClassify(t *testing.T) {
	bits := func(codes ...int) []byte {
		b := make([]byte, 96)
		for _, c := range codes {
			b[c/8] |= 1 << (c % 8)
		}
		return b
	}
	if Classify(bits(AbsMTPositionX, AbsMTPositionY), bits()) != Touchscreen {
		t.Fatal("mt")
	}
	if Classify(bits(AbsX, AbsY), bits(BtnTouch)) != Touchscreen {
		t.Fatal("st")
	}
	if Classify(bits(AbsX, AbsY, AbsZ), bits()) != Accelerometer {
		t.Fatal("accel")
	}
	if Classify(bits(), bits(116)) != Other {
		t.Fatal("keys")
	}
}

func c(down bool, x, y, ms int) Contact {
	return Contact{Down: down, X: x, Y: y, Time: t0.Add(time.Duration(ms) * time.Millisecond)}
}

func TestTap(t *testing.T) {
	g := NewGestures()
	g.Feed(c(true, 100, 100, 0))
	g.Feed(c(true, 110, 105, 100))
	e, ok := g.Feed(c(false, 0, 0, 300))
	if !ok || e.Kind != Tap || e.X != 100 || e.Y != 100 {
		t.Fatalf("%v %+v", ok, e)
	}
}

func TestNotATap(t *testing.T) {
	g := NewGestures()
	g.Feed(c(true, 100, 100, 0))
	if _, ok := g.Feed(c(false, 0, 0, 1200)); ok {
		t.Fatal("slow press counted as tap")
	}
	g.Feed(c(true, 100, 100, 2000))
	g.Feed(c(true, 140, 100, 2100))
	if _, ok := g.Feed(c(false, 0, 0, 2200)); ok {
		t.Fatal("swipe counted as tap")
	}
}

func TestHold(t *testing.T) {
	g := NewGestures()
	g.Feed(c(true, 5, 6, 0))
	if _, ok := g.Tick(t0.Add(9 * time.Second)); ok {
		t.Fatal("early hold")
	}
	e, ok := g.Tick(t0.Add(10 * time.Second))
	if !ok || e.Kind != Hold || e.X != 5 {
		t.Fatalf("%v %+v", ok, e)
	}
	if _, ok := g.Tick(t0.Add(11 * time.Second)); ok {
		t.Fatal("hold fired twice")
	}
	if _, ok := g.Feed(c(false, 0, 0, 12000)); ok {
		t.Fatal("tap after hold")
	}
}
