package slideshow

import (
	"testing"
	"time"
)

var la, _ = time.LoadLocation("America/Los_Angeles")

func at(h, m int) time.Time { return time.Date(2026, 12, 13, h, m, 0, 0, la) }

func TestWindow(t *testing.T) {
	w, err := ParseWindow("22:00", "07:00")
	if err != nil {
		t.Fatal(err)
	}
	for m, want := range map[int]bool{21*60 + 59: false, 22 * 60: true, 23*60 + 59: true, 0: true, 6*60 + 59: true, 7 * 60: false, 12 * 60: false} {
		if w.Contains(m) != want {
			t.Errorf("minute %d: %v", m, !want)
		}
	}
	day, _ := ParseWindow("09:00", "17:00")
	if !day.Contains(12*60) || day.Contains(8*60) || day.Contains(17*60) {
		t.Fatal("same-day window")
	}
	if _, err := ParseWindow("25:00", "07:00"); err == nil {
		t.Fatal("bad time accepted")
	}
	var none *Window
	if none.Contains(0) {
		t.Fatal("nil window")
	}
}

func TestInterval(t *testing.T) {
	s := New(false, la, 1)
	s.Interval = time.Minute
	now := at(12, 0)
	s.SetPlaylist([]string{"a", "b", "c"}, now)
	s.Tick(now)
	if s.Current() != "a" {
		t.Fatal(s.Current())
	}
	if p, _ := s.Tick(now.Add(59 * time.Second)); p {
		t.Fatal("advanced early")
	}
	if p, _ := s.Tick(now.Add(time.Minute)); !p || s.Current() != "b" {
		t.Fatal("didn't advance", s.Current())
	}
	if got := s.Upcoming(3); len(got) != 2 || got[0] != "c" || got[1] != "a" {
		t.Fatal(got)
	}
	// Playlist change keeps the current photo.
	s.SetPlaylist([]string{"x", "b", "y"}, now)
	if s.Current() != "b" {
		t.Fatal(s.Current())
	}
	// Current photo removed: same position.
	s.SetPlaylist([]string{"x", "y", "z"}, now)
	if s.Current() != "y" {
		t.Fatal(s.Current())
	}
	s.SetPlaylist(nil, now)
	if s.Current() != "" {
		t.Fatal("empty")
	}
}

func TestShuffleNoRepeatAcrossWrap(t *testing.T) {
	s := New(true, la, 7)
	now := at(12, 0)
	ids := []string{"a", "b", "c", "d", "e"}
	s.SetPlaylist(ids, now)
	seen := map[string]bool{}
	prev := s.Current()
	seen[prev] = true
	for i := 0; i < 4; i++ {
		s.Command("next", "", now)
		seen[s.Current()] = true
	}
	if len(seen) != 5 {
		t.Fatalf("one pass didn't show all photos: %v", seen)
	}
	for i := 0; i < 50; i++ {
		last := s.Current()
		s.Command("next", "", now)
		if s.Current() == last {
			t.Fatal("same photo twice in a row")
		}
	}
	// Reordering the same set doesn't reshuffle.
	cur := s.Current()
	if s.SetPlaylist([]string{"e", "d", "c", "b", "a"}, now) || s.Current() != cur {
		t.Fatal("reshuffled on same set")
	}
}

func TestNightWindowAndOverride(t *testing.T) {
	s := New(false, la, 1)
	s.Night, _ = ParseWindow("22:00", "07:00")
	s.SetPlaylist([]string{"a", "b"}, at(21, 0))
	if _, chg := s.Tick(at(21, 0)); chg || !s.Awake() {
		t.Fatal("should be awake at 21:00")
	}
	if _, chg := s.Tick(at(22, 0)); !chg || s.Awake() {
		t.Fatal("should sleep at 22:00")
	}
	// Asleep: no advancing.
	if p, _ := s.Tick(at(23, 0)); p {
		t.Fatal("advanced while asleep")
	}
	// Touch at 23:30 wakes it until the next boundary.
	s.Wake(at(23, 30))
	if _, chg := s.Tick(at(23, 31)); chg || !s.Awake() {
		t.Fatal("manual wake didn't stick")
	}
	// Across midnight still the same window: stays awake.
	if s.Tick(time.Date(2026, 12, 14, 3, 0, 0, 0, la)); !s.Awake() {
		t.Fatal("override lost at midnight")
	}
	// 07:00 boundary: the window ends, override cleared, awake by schedule.
	s.Tick(time.Date(2026, 12, 14, 7, 0, 0, 0, la))
	// 22:00 next day sleeps again (override doesn't carry over).
	if s.Tick(time.Date(2026, 12, 14, 22, 0, 0, 0, la)); s.Awake() {
		t.Fatal("didn't sleep the next night")
	}
	// Manual sleep during the day lasts until 22:00's boundary... and the 07:00 one wakes it.
	s.Tick(time.Date(2026, 12, 15, 7, 0, 0, 0, la))
	s.Sleep(time.Date(2026, 12, 15, 12, 0, 0, 0, la))
	if s.Tick(time.Date(2026, 12, 15, 13, 0, 0, 0, la)); s.Awake() {
		t.Fatal("manual sleep lost")
	}
	if s.Tick(time.Date(2026, 12, 15, 22, 0, 0, 0, la)); s.Awake() {
		t.Fatal("asleep in window")
	}
	if s.Tick(time.Date(2026, 12, 16, 7, 0, 0, 0, la)); !s.Awake() {
		t.Fatal("didn't wake at 07:00")
	}
}

func TestCommands(t *testing.T) {
	s := New(false, la, 1)
	now := at(12, 0)
	s.SetPlaylist([]string{"a", "b", "c"}, now)
	s.Tick(now)
	s.Command("previous", "", now)
	if s.Current() != "c" {
		t.Fatal(s.Current())
	}
	s.Command("next", "", now)
	if s.Current() != "a" {
		t.Fatal(s.Current())
	}
	if err := s.Command("show", "b", now); err != nil || s.Current() != "b" {
		t.Fatal(err, s.Current())
	}
	if err := s.Command("show", "zzz", now); err != ErrUnknownPhoto {
		t.Fatal(err)
	}
	s.Command("sleep", "", now)
	if s.Awake() {
		t.Fatal("sleep")
	}
	// next while asleep wakes it.
	s.Command("next", "", now)
	if !s.Awake() || s.Current() != "c" {
		t.Fatal("next didn't wake")
	}
	s.Command("sleep", "", now)
	s.Command("wake", "", now)
	if !s.Awake() {
		t.Fatal("wake")
	}
	if err := s.Command("dance", "", now); err == nil {
		t.Fatal("unknown action accepted")
	}
	// The timer restarts on a manual move.
	s.Interval = time.Minute
	s.Command("next", "", now.Add(50*time.Second))
	if p, _ := s.Tick(now.Add(70 * time.Second)); p {
		t.Fatal("manual next didn't restart the interval")
	}
}

func TestPause(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	s := New(false, time.UTC, 1)
	s.Interval = time.Minute
	s.SetPlaylist([]string{"a", "b", "c"}, now)
	s.Tick(now)
	first := s.Current()
	s.SetPaused(true, now)
	if photo, _ := s.Tick(now.Add(5 * time.Minute)); photo || s.Current() != first {
		t.Fatalf("moved while paused: %s", s.Current())
	}
	s.SetPaused(false, now.Add(5*time.Minute))
	if photo, _ := s.Tick(now.Add(5*time.Minute + 30*time.Second)); photo {
		t.Fatal("moved before a full interval after resuming")
	}
	if photo, _ := s.Tick(now.Add(6 * time.Minute)); !photo {
		t.Fatal("didn't move a full interval after resuming")
	}
}
