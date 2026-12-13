// Package display draws whole screens: to the Linux framebuffer on a frame, to a browser
// preview in development, and to memory in tests.
package display

import (
	"image"
	"sync"
)

// Display shows full-screen images. Size is after --rotate, so 1280×800 for a landscape panel.
type Display interface {
	Size() (w, h int)
	// Show draws img, which must be Size(); anything else is scaled by the caller first.
	Show(img image.Image) error
	// SetPower blanks (false) or unblanks (true) the panel and backlight.
	SetPower(on bool) error
	Close() error
}

// Memory is a Display for tests: it keeps the last image.
type Memory struct {
	W, H  int
	mu    sync.Mutex
	last  image.Image
	count int
	on    bool
}

func NewMemory(w, h int) *Memory { return &Memory{W: w, H: h, on: true} }

func (m *Memory) Size() (int, int) { return m.W, m.H }

func (m *Memory) Show(img image.Image) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = img
	m.count++
	return nil
}

func (m *Memory) SetPower(on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.on = on
	return nil
}

func (m *Memory) Close() error { return nil }

// Last returns the last image shown and how many have been shown.
func (m *Memory) Last() (image.Image, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last, m.count
}

func (m *Memory) On() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.on
}
