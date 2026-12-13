//go:build !linux

package display

import (
	"errors"
	"image"

	"github.com/nathancoleman/frames/agent/internal/geom"
)

// Framebuffer is only available on Linux.
type Framebuffer struct{}

func OpenFramebuffer(path string, rot geom.Rotation, logf func(string, ...any)) (*Framebuffer, error) {
	return nil, errors.New("the framebuffer display needs Linux; use --dev")
}

func (d *Framebuffer) Size() (int, int)       { return 0, 0 }
func (d *Framebuffer) Show(image.Image) error { return nil }
func (d *Framebuffer) SetPower(bool) error    { return nil }
func (d *Framebuffer) Close() error           { return nil }

func (d *Framebuffer) PanelSize() (int, int) { return 0, 0 }
