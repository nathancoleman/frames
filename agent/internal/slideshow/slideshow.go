// Package slideshow decides which photo is on screen and whether the screen is on, ported from
// the Java frame's Slideshow.java: the interval, optional shuffle (reshuffled at each wrap,
// never repeating across it), next/previous/show from the phone, and the nightly sleep window
// with a manual override that lasts until the next window boundary.
//
// It is pure: callers pass the time in and act on what changes.
package slideshow

import (
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"time"
)

// Window is a daily span in local minutes since midnight; End before Start crosses midnight.
type Window struct{ Start, End int }

// ParseWindow parses "22:00" and "07:00".
func ParseWindow(start, end string) (*Window, error) {
	s, err := parseHHMM(start)
	if err != nil {
		return nil, err
	}
	e, err := parseHHMM(end)
	if err != nil {
		return nil, err
	}
	return &Window{s, e}, nil
}

func parseHHMM(v string) (int, error) {
	var h, m int
	if len(v) != 5 || v[2] != ':' {
		return 0, fmt.Errorf("time %q isn't HH:MM", v)
	}
	if _, err := fmt.Sscanf(v, "%02d:%02d", &h, &m); err != nil || h > 23 || m > 59 {
		return 0, fmt.Errorf("time %q isn't HH:MM", v)
	}
	return h*60 + m, nil
}

// Contains reports whether minute-of-day m is inside the window.
func (w *Window) Contains(m int) bool {
	if w == nil || w.Start == w.End {
		return false
	}
	if w.Start < w.End {
		return m >= w.Start && m < w.End
	}
	return m >= w.Start || m < w.End
}

var ErrUnknownPhoto = errors.New("photo isn't in the playlist")

type Slideshow struct {
	Interval time.Duration
	Night    *Window
	Shuffle  bool
	Loc      *time.Location

	rnd     *rand.Rand
	order   []string
	index   int
	next    time.Time
	awake   bool
	manual  *bool
	lastWin bool
	started bool
	paused  bool // held on the current photo from the frame's controls
}

func New(shuffle bool, loc *time.Location, seed int64) *Slideshow {
	if loc == nil {
		loc = time.Local
	}
	return &Slideshow{Interval: 5 * time.Minute, Shuffle: shuffle, Loc: loc, rnd: rand.New(rand.NewSource(seed)), index: -1, awake: true}
}

func (s *Slideshow) Current() string {
	if s.index >= 0 && s.index < len(s.order) {
		return s.order[s.index]
	}
	return ""
}

func (s *Slideshow) Awake() bool { return s.awake }

func (s *Slideshow) Len() int { return len(s.order) }

// Upcoming returns the next n photos after the current one, for prefetching.
func (s *Slideshow) Upcoming(n int) []string {
	var out []string
	for i := 1; i <= n && i < len(s.order); i++ {
		out = append(out, s.order[(s.index+i)%len(s.order)])
	}
	return out
}

// Order is the playback order from the current photo on.
func (s *Slideshow) Order() []string {
	if len(s.order) == 0 {
		return nil
	}
	return append(append([]string(nil), s.order[s.index:]...), s.order[:s.index]...)
}

// Next is when the photo changes next (zero if it won't).
func (s *Slideshow) Next() time.Time {
	if !s.awake || len(s.order) < 2 {
		return time.Time{}
	}
	return s.next
}

// SetPlaylist replaces the photos, keeping the current one where it's still listed, or the
// same position if it was removed.
func (s *Slideshow) SetPlaylist(ids []string, now time.Time) (changed bool) {
	cur := s.Current()
	if !s.Shuffle && slices.Equal(ids, s.order) {
		return false
	}
	if s.Shuffle && sameSet(ids, s.order) {
		return false
	}
	order := append([]string(nil), ids...)
	if s.Shuffle {
		s.rnd.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	}
	old := s.index
	s.order = order
	switch {
	case len(order) == 0:
		s.index = -1
	case slices.Contains(order, cur):
		s.index = slices.Index(order, cur)
	case cur != "":
		s.index = min(max(old, 0), len(order)-1)
	default:
		s.index = 0
	}
	if s.Current() != cur {
		s.next = now.Add(s.Interval)
		return true
	}
	if s.next.IsZero() {
		s.next = now.Add(s.Interval)
	}
	return false
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// SetInterval changes the interval; the current photo gets a fresh interval.
func (s *Slideshow) SetInterval(d time.Duration, now time.Time) {
	if d < time.Second {
		d = time.Second
	}
	if d != s.Interval {
		s.Interval = d
		s.next = now.Add(d)
	}
}

func (s *Slideshow) step(delta int, now time.Time) {
	if len(s.order) == 0 {
		return
	}
	n := len(s.order)
	s.index = ((s.index+delta)%n + n) % n
	if delta > 0 && s.index == 0 && s.Shuffle && n > 2 {
		last := s.order[n-1]
		s.rnd.Shuffle(n, func(i, j int) { s.order[i], s.order[j] = s.order[j], s.order[i] })
		if s.order[0] == last { // never the same photo twice across a reshuffle
			s.order[0], s.order[n-1] = s.order[n-1], s.order[0]
		}
	}
	s.next = now.Add(s.Interval)
}

func (s *Slideshow) setAwake(on bool, now time.Time) bool {
	if s.awake == on {
		return false
	}
	s.awake = on
	if on {
		s.next = now.Add(s.Interval)
	}
	return true
}

func (s *Slideshow) minute(now time.Time) int {
	t := now.In(s.Loc)
	return t.Hour()*60 + t.Minute()
}

// Tick advances the photo if due and applies the sleep window. It reports what changed.
func (s *Slideshow) Tick(now time.Time) (photo, awake bool) {
	win := s.Night.Contains(s.minute(now))
	if !s.started || win != s.lastWin {
		s.started, s.lastWin = true, win
		s.manual = nil // a window boundary ends a manual sleep or wake
	}
	want := !win
	if s.manual != nil {
		want = *s.manual
	}
	awake = s.setAwake(want, now)
	if s.awake && !s.paused && len(s.order) > 1 && !s.next.IsZero() && !now.Before(s.next) {
		s.step(1, now)
		photo = true
	}
	return photo, awake
}

// Paused reports whether the slideshow is holding on the current photo.
func (s *Slideshow) Paused() bool { return s.paused }

// SetPaused holds the current photo, or lets the slideshow move on a full interval from now.
func (s *Slideshow) SetPaused(on bool, now time.Time) {
	if on == s.paused {
		return
	}
	s.paused = on
	if !on {
		s.next = now.Add(s.Interval)
	}
}

// Wake and Sleep are manual overrides (the phone, a touch, or the server's awake flag).
func (s *Slideshow) Wake(now time.Time) bool {
	on := true
	s.manual = &on
	return s.setAwake(true, now)
}

func (s *Slideshow) Sleep(now time.Time) bool {
	off := false
	s.manual = &off
	return s.setAwake(false, now)
}

// Command runs next, previous, show, sleep, wake, pause or play. Moving the slideshow also wakes it.
func (s *Slideshow) Command(action, photoID string, now time.Time) error {
	switch action {
	case "next":
		s.step(1, now)
	case "previous":
		s.step(-1, now)
	case "show":
		i := slices.Index(s.order, photoID)
		if i < 0 {
			return ErrUnknownPhoto
		}
		s.index = i
		s.next = now.Add(s.Interval)
	case "sleep":
		s.Sleep(now)
		return nil
	case "wake":
		s.Wake(now)
		return nil
	case "pause", "play":
		s.SetPaused(action == "pause", now)
		return nil
	default:
		return fmt.Errorf("unknown action %q", action)
	}
	if !s.awake {
		s.Wake(now)
	}
	return nil
}

// JumpTo makes id current without touching the timer's other state (used to skip photos that
// can't be loaded offline).
func (s *Slideshow) JumpTo(id string, now time.Time) bool {
	i := slices.Index(s.order, id)
	if i < 0 {
		return false
	}
	s.index = i
	s.next = now.Add(s.Interval)
	return true
}
