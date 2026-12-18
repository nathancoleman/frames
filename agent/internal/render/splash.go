package render

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
)

// splashPNG is the boot splash (tools/splash.swift), so the screen goes from the boot
// animation to the same picture while the agent starts, instead of to leftover memory.
//
//go:embed splash.png
var splashPNG []byte

// Splash is the boot splash at w×h: the landscape picture, centred and cropped to fit.
func Splash(w, h int) *image.RGBA {
	img, err := png.Decode(bytes.NewReader(splashPNG))
	if err != nil {
		return NewCanvas(w, h, Screen).RGBA
	}
	return Fill(img, w, h)
}
