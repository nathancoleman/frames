package touch

import (
	"testing"
	"time"
)

// A tap on the PF1007L's gslX680: protocol A frames that carry a tracking ID, and a lift that
// is a frame with touch major 0 and no position (never a tracking ID of -1).
func TestGSLTapLifts(t *testing.T) {
	d := NewDecoder()
	at := time.Unix(0, 0)
	frame := func(evs ...InputEvent) (RawContact, bool) {
		var c RawContact
		var changed bool
		for _, e := range evs {
			e.Time = at
			if cc, ok := d.Feed(e); ok || e.Type == EvSyn && e.Code == SynReport {
				c, changed = cc, ok
			}
		}
		at = at.Add(20 * time.Millisecond)
		return c, changed
	}
	down := []InputEvent{
		{Type: EvAbs, Code: AbsMTTrackingID, Value: 1}, {Type: EvAbs, Code: AbsMTTouchMajor, Value: 10},
		{Type: EvAbs, Code: AbsMTPositionX, Value: 993}, {Type: EvAbs, Code: AbsMTPositionY, Value: 13},
		{Type: EvAbs, Code: 0x32, Value: 1}, {Type: EvSyn, Code: SynMTReport}, {Type: EvSyn, Code: SynReport},
	}
	up := []InputEvent{
		{Type: EvAbs, Code: AbsMTTouchMajor, Value: 0}, {Type: EvAbs, Code: 0x32, Value: 0},
		{Type: EvSyn, Code: SynMTReport}, {Type: EvSyn, Code: SynReport},
	}
	if c, ok := frame(down...); !ok || !c.Down || c.X != 993 || c.Y != 13 {
		t.Fatalf("down: %+v %v", c, ok)
	}
	frame(down...) // the panel repeats the frame while the finger stays
	if c, ok := frame(up...); !ok || c.Down {
		t.Fatalf("lift not seen: %+v %v", c, ok)
	}
	if c, ok := frame(down...); !ok || !c.Down {
		t.Fatalf("second tap: %+v %v", c, ok)
	}
}

func TestSlowTapIsATap(t *testing.T) {
	g := NewGestures()
	t0 := time.Unix(0, 0)
	g.Feed(Contact{Down: true, X: 10, Y: 10, Time: t0})
	if e, ok := g.Feed(Contact{Down: false, X: 10, Y: 10, Time: t0.Add(750 * time.Millisecond)}); !ok || e.Kind != Tap {
		t.Fatalf("a 0.75 s tap: %+v %v", e, ok)
	}
}
