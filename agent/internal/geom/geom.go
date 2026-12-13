// Package geom has the rotation maths shared by the display, touch and orientation layers.
//
// A rotation R (0, 90, 180, 270, clockwise) turns a logical image of w×h into a panel image:
// 90 and 270 swap the sides. ToPanel and FromPanel map points between the two.
package geom

import (
	"fmt"
	"image"
	"image/draw"
)

type Rotation int

func ParseRotation(deg int) (Rotation, error) {
	switch deg {
	case 0, 90, 180, 270:
		return Rotation(deg), nil
	}
	return 0, fmt.Errorf("rotation must be 0, 90, 180 or 270, not %d", deg)
}

// Swaps reports whether the rotation exchanges width and height.
func (r Rotation) Swaps() bool { return r == 90 || r == 270 }

// PanelSize is the panel's size for a logical image of w×h.
func (r Rotation) PanelSize(w, h int) (int, int) {
	if r.Swaps() {
		return h, w
	}
	return w, h
}

// LogicalSize is the logical size for a panel of pw×ph.
func (r Rotation) LogicalSize(pw, ph int) (int, int) { return r.PanelSize(pw, ph) }

// ToPanel maps logical (x, y) in a w×h image to panel coordinates.
func (r Rotation) ToPanel(x, y, w, h int) (int, int) {
	switch r {
	case 90:
		return h - 1 - y, x
	case 180:
		return w - 1 - x, h - 1 - y
	case 270:
		return y, w - 1 - x
	}
	return x, y
}

// FromPanel maps panel (px, py) back to logical coordinates in a w×h logical image.
func (r Rotation) FromPanel(px, py, w, h int) (int, int) {
	switch r {
	case 90:
		return py, h - 1 - px
	case 180:
		return w - 1 - px, h - 1 - py
	case 270:
		return w - 1 - py, px
	}
	return px, py
}

// Add composes two rotations.
func (r Rotation) Add(o Rotation) Rotation { return (r + o) % 360 }

// Rotate returns img rotated by r into a new RGBA image of the panel's size.
func Rotate(img image.Image, r Rotation) *image.RGBA {
	src := ToRGBA(img)
	w, h := src.Rect.Dx(), src.Rect.Dy()
	pw, ph := r.PanelSize(w, h)
	dst := image.NewRGBA(image.Rect(0, 0, pw, ph))
	if r == 0 {
		copy(dst.Pix, src.Pix)
		return dst
	}
	for py := 0; py < ph; py++ {
		row := dst.Pix[py*dst.Stride:]
		for px := 0; px < pw; px++ {
			x, y := r.FromPanel(px, py, w, h)
			s := src.Pix[y*src.Stride+x*4:]
			d := row[px*4:]
			d[0], d[1], d[2], d[3] = s[0], s[1], s[2], s[3]
		}
	}
	return dst
}

// ToRGBA returns img as an *image.RGBA whose bounds start at (0, 0), copying only if needed.
func ToRGBA(img image.Image) *image.RGBA {
	if m, ok := img.(*image.RGBA); ok && m.Rect.Min == (image.Point{}) && m.Stride == 4*m.Rect.Dx() {
		return m
	}
	b := img.Bounds()
	m := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(m, m.Rect, img, b.Min, draw.Src)
	return m
}
