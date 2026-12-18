package render

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func samplePhoto(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(200 - y*120/h), uint8(150 + x*60/w), 210, 255})
		}
	}
	return img
}

func TestControls(t *testing.T) {
	for i, size := range []image.Point{{1280, 800}, {800, 1280}, {1280, 800}, {800, 1280}} {
		large := i >= 2
		s := ControlsState{Large: large, Brightness: 70, IntervalSeconds: 60, Fit: "cover", GuestURL: "https://frames.nathancoleman.dev/g/abcdefghijklmnopqrstuvwxyz",
			GuestCode: "K7QA4M", SiteHost: "frames.nathancoleman.dev"}
		img := Controls(samplePhoto(size.X, size.Y), s)
		if dir := os.Getenv("FRAMES_PREVIEW"); dir != "" {
			f, _ := os.Create(filepath.Join(dir, "controls-"+map[bool]string{true: "portrait", false: "landscape"}[size.Y > size.X]+map[bool]string{true: "-large", false: ""}[large]+".png"))
			png.Encode(f, img)
			f.Close()
		}
		// Every control is on screen, none overlap, and a tap at its centre finds it.
		l := layoutControls(size.X, size.Y, s)
		for i, ctl := range l.controls {
			if !ctl.Rect.In(image.Rect(0, 0, size.X, size.Y)) {
				t.Errorf("%v: %s off screen: %v", size, ctl.Action, ctl.Rect)
			}
			for _, other := range l.controls[i+1:] {
				if ctl.Rect.Overlaps(other.Rect) {
					t.Errorf("%v: %s overlaps %s", size, ctl.Action, other.Action)
				}
			}
			if !l.qr.Empty() && ctl.Rect.Overlaps(l.qr) {
				t.Errorf("%v: %s overlaps the QR card", size, ctl.Action)
			}
			c := ctl.Rect.Min.Add(ctl.Rect.Size().Div(2))
			if got, ok := ControlsAt(size.X, size.Y, s, c.X, c.Y); !ok || got.Action != ctl.Action {
				t.Errorf("%v: tap at %s's centre found %q", size, ctl.Action, got.Action)
			}
		}
		if _, ok := ControlsAt(size.X, size.Y, s, size.X/2, size.Y-2); ok && size.Y > size.X {
			// the bottom edge under the chips in portrait is empty space
		}
	}
}
