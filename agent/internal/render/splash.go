package render

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
)

// The boot splash (tools/splash.swift) in both shapes, so the screen goes from the boot animation
// to the same picture while the agent starts, upright whichever way the frame stands.
var (
	//go:embed splash.png
	splashLandscape []byte
	//go:embed splash-portrait.png
	splashPortrait []byte
)

// Splash is the boot splash at w×h, in the shape that matches.
func Splash(w, h int) *image.RGBA {
	src := splashLandscape
	if h > w {
		src = splashPortrait
	}
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return NewCanvas(w, h, Screen).RGBA
	}
	return Fill(img, w, h)
}
