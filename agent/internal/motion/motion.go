// Package motion watches the accelerometer: "moved" when the frame is picked up or knocked,
// and which way is down for orientation "auto".
package motion

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/nathancoleman/frames/agent/internal/geom"
)

// Sample is one accelerometer reading in raw device units.
type Sample struct{ X, Y, Z float64 }

// Sensor is the accelerometer as the agent sees it. Nil means the frame has none.
type Sensor interface {
	// Moved fires on a sustained change in acceleration.
	Moved() <-chan struct{}
	// Down returns the content rotation that puts the image's bottom toward the floor, relative
	// to the display, and whether a reading is available.
	Down() (geom.Rotation, bool)
}

// AxisMap maps raw accelerometer axes onto the display's x (right) and y (down), e.g. "x,y"
// or "-y,x". After mapping, gravity should point toward the floor.
type AxisMap struct {
	xi, yi int // 0=x 1=y 2=z
	xs, ys float64
}

func ParseAxisMap(s string) (AxisMap, error) {
	parts := strings.Split(strings.ReplaceAll(s, " ", ""), ",")
	if len(parts) != 2 {
		return AxisMap{}, fmt.Errorf("axis map %q: want two axes like x,y", s)
	}
	var m AxisMap
	for i, p := range parts {
		sign := 1.0
		if strings.HasPrefix(p, "-") {
			sign, p = -1, p[1:]
		}
		idx := strings.Index("xyz", p)
		if len(p) != 1 || idx < 0 {
			return AxisMap{}, fmt.Errorf("axis map %q: bad axis %q", s, p)
		}
		if i == 0 {
			m.xi, m.xs = idx, sign
		} else {
			m.yi, m.ys = idx, sign
		}
	}
	return m, nil
}

func (m AxisMap) apply(s Sample) (float64, float64) {
	v := [3]float64{s.X, s.Y, s.Z}
	return v[m.xi] * m.xs, v[m.yi] * m.ys
}

// Detector turns samples into "moved" events and a gravity direction. It is pure so it can be
// tested with synthetic samples.
type Detector struct {
	// Threshold is the change, as a fraction of gravity, that counts as movement.
	Threshold float64
	// Sustain is how long the change must last.
	Sustain time.Duration
	// Cooldown suppresses repeats.
	Cooldown time.Duration
	Axes     AxisMap

	baseline, fast Sample
	have           bool
	since          time.Time
	lastMoved      time.Time
}

func NewDetector(axes AxisMap) *Detector {
	return &Detector{Threshold: 0.2, Sustain: 800 * time.Millisecond, Cooldown: 30 * time.Second, Axes: axes}
}

func mix(a, b Sample, k float64) Sample {
	return Sample{a.X + (b.X-a.X)*k, a.Y + (b.Y-a.Y)*k, a.Z + (b.Z-a.Z)*k}
}

func norm(s Sample) float64 { return math.Sqrt(s.X*s.X + s.Y*s.Y + s.Z*s.Z) }

// Add takes a sample and reports whether the frame just moved.
func (d *Detector) Add(s Sample, now time.Time) bool {
	if !d.have {
		d.baseline, d.fast, d.have = s, s, true
		return false
	}
	d.fast = mix(d.fast, s, 0.5)
	g := norm(d.baseline)
	if g == 0 {
		d.baseline = d.fast
		return false
	}
	diff := norm(Sample{d.fast.X - d.baseline.X, d.fast.Y - d.baseline.Y, d.fast.Z - d.baseline.Z}) / g
	if diff < d.Threshold {
		d.since = time.Time{}
		d.baseline = mix(d.baseline, d.fast, 0.02)
		return false
	}
	if d.since.IsZero() {
		d.since = now
	}
	if now.Sub(d.since) < d.Sustain {
		return false
	}
	// Settle on the new position either way, so a frame that was turned doesn't fire forever.
	d.baseline, d.since = d.fast, time.Time{}
	if !d.lastMoved.IsZero() && now.Sub(d.lastMoved) < d.Cooldown {
		return false
	}
	d.lastMoved = now
	return true
}

// Down returns the content rotation for the current gravity direction.
func (d *Detector) Down() (geom.Rotation, bool) {
	if !d.have {
		return 0, false
	}
	x, y := d.Axes.apply(d.fast)
	if math.Abs(x) < 1e-9 && math.Abs(y) < 1e-9 {
		return 0, false
	}
	if math.Abs(y) >= math.Abs(x) {
		if y >= 0 {
			return 0, true
		}
		return 180, true
	}
	if x > 0 {
		return 270, true // floor at the display's right: the image's bottom goes right
	}
	return 90, true
}

// Poller samples a read function at 5 Hz.
type Poller struct {
	mu    sync.Mutex
	det   *Detector
	moved chan struct{}
}

func NewPoller(ctx context.Context, read func() (Sample, error), axes AxisMap, logf func(string, ...any)) *Poller {
	p := &Poller{det: NewDetector(axes), moved: make(chan struct{}, 1)}
	go func() {
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		fails := 0
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				s, err := read()
				if err != nil {
					fails++
					if fails == 1 || fails%300 == 0 {
						logf("accelerometer: %v", err)
					}
					continue
				}
				p.mu.Lock()
				moved := p.det.Add(s, now)
				p.mu.Unlock()
				if moved {
					select {
					case p.moved <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	return p
}

func (p *Poller) Moved() <-chan struct{} { return p.moved }

func (p *Poller) Down() (geom.Rotation, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.det.Down()
}

// Fake is a Sensor driven by tests and the dev preview.
type Fake struct {
	mu    sync.Mutex
	rot   geom.Rotation
	ok    bool
	moved chan struct{}
}

func NewFake() *Fake { return &Fake{moved: make(chan struct{}, 1)} }

func (f *Fake) Moved() <-chan struct{} { return f.moved }

func (f *Fake) Move() {
	select {
	case f.moved <- struct{}{}:
	default:
	}
}

func (f *Fake) SetDown(r geom.Rotation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rot, f.ok = r, true
}

func (f *Fake) Down() (geom.Rotation, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rot, f.ok
}
