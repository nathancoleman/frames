package touch

import (
	"context"
	"time"
)

// Contact is the primary finger in display coordinates.
type Contact struct {
	Down bool
	X, Y int
	Time time.Time
}

type Kind int

const (
	Tap Kind = iota
	// Hold fires once when a finger has stayed down for the hold time (10 s).
	Hold
)

func (k Kind) String() string {
	if k == Hold {
		return "hold"
	}
	return "tap"
}

// Event is a recognised gesture.
type Event struct {
	Kind Kind
	X, Y int
}

// Gestures recognises taps (released within TapTime, moved less than Slop px) and holds.
type Gestures struct {
	TapTime time.Duration
	Slop    int
	HoldFor time.Duration

	down    bool
	held    bool
	start   time.Time
	sx, sy  int
	maxMove int
}

func NewGestures() *Gestures {
	// Taps on cheap panels last up to ~0.8 s (measured on the PF1007L), so allow a second.
	return &Gestures{TapTime: time.Second, Slop: 30, HoldFor: 10 * time.Second}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Feed takes a contact change and returns a tap on release if it was one.
func (g *Gestures) Feed(c Contact) (Event, bool) {
	if c.Down {
		if !g.down {
			g.down, g.held, g.start, g.sx, g.sy, g.maxMove = true, false, c.Time, c.X, c.Y, 0
			return Event{}, false
		}
		if m := max(abs(c.X-g.sx), abs(c.Y-g.sy)); m > g.maxMove {
			g.maxMove = m
		}
		return Event{}, false
	}
	if !g.down {
		return Event{}, false
	}
	g.down = false
	if g.held {
		return Event{}, false
	}
	if c.Time.Sub(g.start) < g.TapTime && g.maxMove < g.Slop {
		return Event{Kind: Tap, X: g.sx, Y: g.sy}, true
	}
	return Event{}, false
}

// Tick reports a hold once the finger has been down long enough. Movement doesn't cancel a
// hold: the panel is cheap and fingers drift over 10 seconds.
func (g *Gestures) Tick(now time.Time) (Event, bool) {
	if g.down && !g.held && now.Sub(g.start) >= g.HoldFor {
		g.held = true
		return Event{Kind: Hold, X: g.sx, Y: g.sy}, true
	}
	return Event{}, false
}

// Run reads contacts and writes gestures until ctx ends.
func Run(ctx context.Context, in <-chan Contact, out chan<- Event) {
	g := NewGestures()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	emit := func(e Event, ok bool) {
		if ok {
			select {
			case out <- e:
			case <-ctx.Done():
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case c, ok := <-in:
			if !ok {
				return
			}
			emit(g.Feed(c))
		case now := <-tick.C:
			emit(g.Tick(now))
		}
	}
}
