// Package touch turns a touchscreen into taps and holds in display coordinates.
//
// evdev.go is the platform-independent part: decoding struct input_event, following both
// multitouch protocols, and scaling raw axes to the display. The Linux reader is in
// reader_linux.go.
package touch

import (
	"encoding/binary"
	"fmt"
	"sort"
	"time"

	"github.com/nathancoleman/frames/agent/internal/geom"
)

// evdev constants from linux/input-event-codes.h.
const (
	EvSyn = 0x00
	EvKey = 0x01
	EvAbs = 0x03

	SynReport   = 0
	SynMTReport = 2

	BtnTouch = 0x14a

	AbsX            = 0x00
	AbsY            = 0x01
	AbsZ            = 0x02
	AbsMTSlot       = 0x2f
	AbsMTTouchMajor = 0x30
	AbsMTPositionX  = 0x35
	AbsMTPositionY  = 0x36
	AbsMTTrackingID = 0x39
	AbsMTPressure   = 0x3a
)

// InputEvent is struct input_event.
type InputEvent struct {
	Time  time.Time
	Type  uint16
	Code  uint16
	Value int32
}

// EventSize is sizeof(struct input_event): a struct timeval (two longs) plus 8 bytes. That's
// 16 on 32-bit ARM and 24 on 64-bit kernels' native ABI.
func EventSize(longSize int) int { return 2*longSize + 8 }

// ParseEvents decodes whole little-endian input_event structs of the given size from b.
func ParseEvents(b []byte, size int) ([]InputEvent, error) {
	if size != 16 && size != 24 {
		return nil, fmt.Errorf("input_event size %d", size)
	}
	if len(b)%size != 0 {
		return nil, fmt.Errorf("%d bytes isn't a whole number of %d-byte events", len(b), size)
	}
	long := (size - 8) / 2
	var out []InputEvent
	for off := 0; off+size <= len(b); off += size {
		e := b[off : off+size]
		var sec, usec int64
		if long == 4 {
			sec, usec = int64(int32(binary.LittleEndian.Uint32(e))), int64(int32(binary.LittleEndian.Uint32(e[4:])))
		} else {
			sec, usec = int64(binary.LittleEndian.Uint64(e)), int64(binary.LittleEndian.Uint64(e[8:]))
		}
		t := e[2*long:]
		out = append(out, InputEvent{
			Time:  time.Unix(sec, usec*1000),
			Type:  binary.LittleEndian.Uint16(t),
			Code:  binary.LittleEndian.Uint16(t[2:]),
			Value: int32(binary.LittleEndian.Uint32(t[4:])),
		})
	}
	return out, nil
}

// EncodeEvent is the inverse of ParseEvents, for tests and fixtures.
func EncodeEvent(e InputEvent, size int) []byte {
	b := make([]byte, size)
	long := (size - 8) / 2
	usec := e.Time.Nanosecond() / 1000
	if long == 4 {
		binary.LittleEndian.PutUint32(b, uint32(e.Time.Unix()))
		binary.LittleEndian.PutUint32(b[4:], uint32(usec))
	} else {
		binary.LittleEndian.PutUint64(b, uint64(e.Time.Unix()))
		binary.LittleEndian.PutUint64(b[8:], uint64(usec))
	}
	t := b[2*long:]
	binary.LittleEndian.PutUint16(t, e.Type)
	binary.LittleEndian.PutUint16(t[2:], e.Code)
	binary.LittleEndian.PutUint32(t[4:], uint32(e.Value))
	return b
}

// RawContact is the primary finger in the device's raw axis units.
type RawContact struct {
	Down bool
	X, Y int32
	Time time.Time
}

type point struct {
	x, y      int32
	hasPos    bool
	zeroMajor bool
}

type slot struct {
	active bool
	x, y   int32
}

// Decoder follows one finger through evdev frames. It handles single-touch devices
// (ABS_X/ABS_Y + BTN_TOUCH), multitouch protocol A (SYN_MT_REPORT) and protocol B (slots and
// tracking IDs).
type Decoder struct {
	protoA, protoB bool
	// single-touch / BTN_TOUCH
	haveBtn, btn bool
	stX, stY     int32
	// protocol A, the frame being built
	cur    point
	points []point
	// protocol B
	slot  int32
	slots map[int32]*slot
	// last emitted
	last RawContact
}

func NewDecoder() *Decoder { return &Decoder{slots: map[int32]*slot{}} }

func (d *Decoder) slotPtr() *slot {
	s := d.slots[d.slot]
	if s == nil {
		s = &slot{}
		d.slots[d.slot] = s
	}
	return s
}

// Feed consumes one event. At the end of a frame (SYN_REPORT) it returns the contact if it
// changed.
func (d *Decoder) Feed(e InputEvent) (RawContact, bool) {
	switch e.Type {
	case EvKey:
		if e.Code == BtnTouch {
			d.haveBtn, d.btn = true, e.Value != 0
		}
	case EvAbs:
		switch e.Code {
		case AbsX:
			d.stX = e.Value
		case AbsY:
			d.stY = e.Value
		case AbsMTSlot:
			d.protoB = true
			d.slot = e.Value
		case AbsMTTrackingID:
			d.protoB = true
			d.slotPtr().active = e.Value >= 0
		case AbsMTPositionX:
			d.cur.x, d.cur.hasPos = e.Value, true
			d.slotPtr().x = e.Value
		case AbsMTPositionY:
			d.cur.y, d.cur.hasPos = e.Value, true
			d.slotPtr().y = e.Value
		case AbsMTTouchMajor, AbsMTPressure:
			if e.Value == 0 {
				d.cur.zeroMajor = true
			}
		}
	case EvSyn:
		switch e.Code {
		case SynMTReport:
			d.protoA = true
			if d.cur.hasPos && !d.cur.zeroMajor {
				d.points = append(d.points, d.cur)
			}
			d.cur = point{}
		case SynReport:
			return d.endFrame(e.Time)
		}
	}
	return RawContact{}, false
}

func (d *Decoder) endFrame(t time.Time) (RawContact, bool) {
	c := RawContact{Time: t}
	switch {
	// SYN_MT_REPORT only exists in protocol A. Some protocol A panels (the PF1007L's gslX680)
	// also send a tracking ID but never -1 on lift, so a tracking ID alone doesn't make it B.
	case d.protoA:
		if len(d.points) > 0 {
			c.Down, c.X, c.Y = true, d.points[0].x, d.points[0].y
		}
		d.points = d.points[:0]
		d.cur = point{}
	case d.protoB:
		ids := make([]int32, 0, len(d.slots))
		for id, s := range d.slots {
			if s.active {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if len(ids) > 0 {
			s := d.slots[ids[0]]
			c.Down, c.X, c.Y = true, s.x, s.y
		}
		d.cur = point{}
	default:
		c.Down, c.X, c.Y = d.btn, d.stX, d.stY
	}
	if d.haveBtn && !d.btn {
		c.Down = false
	}
	if !c.Down {
		c.X, c.Y = d.last.X, d.last.Y
	}
	changed := c.Down != d.last.Down || (c.Down && (c.X != d.last.X || c.Y != d.last.Y))
	d.last = c
	return c, changed
}

// AbsRange is struct input_absinfo's minimum and maximum.
type AbsRange struct{ Min, Max int32 }

// Mapper scales raw touch axes onto the panel's native pixels, then applies the same rotation
// as the display, giving display coordinates.
type Mapper struct {
	X, Y     AbsRange
	PanelW   int // framebuffer xres, before rotation
	PanelH   int
	Rotation geom.Rotation
	SwapXY   bool // for panels whose touch axes don't follow the framebuffer's
	InvertX  bool
	InvertY  bool
}

func norm(v int32, r AbsRange) float64 {
	if r.Max <= r.Min {
		return 0
	}
	f := float64(v-r.Min) / float64(r.Max-r.Min)
	if f < 0 {
		f = 0
	} else if f > 1 {
		f = 1
	}
	return f
}

// Map converts a raw position to display coordinates.
func (m Mapper) Map(rx, ry int32) (int, int) {
	u, v := norm(rx, m.X), norm(ry, m.Y)
	if m.SwapXY {
		u, v = v, u
	}
	if m.InvertX {
		u = 1 - u
	}
	if m.InvertY {
		v = 1 - v
	}
	px := int(u*float64(m.PanelW-1) + 0.5)
	py := int(v*float64(m.PanelH-1) + 0.5)
	lw, lh := m.Rotation.LogicalSize(m.PanelW, m.PanelH)
	return m.Rotation.FromPanel(px, py, lw, lh)
}
