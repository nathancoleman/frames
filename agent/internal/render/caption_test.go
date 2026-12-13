package render

import (
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
)

var positions = []string{"topLeft", "topCenter", "topRight", "bottomLeft", "bottomCenter", "bottomRight"}

func TestCaptionLayoutPositions(t *testing.T) {
	c := Caption{Text: "Grandma's 90th birthday", Location: "Pismo Beach, California"}
	for _, sz := range [][2]int{{1280, 800}, {800, 1280}} {
		w, h := sz[0], sz[1]
		mx, my := int(math.Round(float64(w)*0.04)), int(math.Round(float64(h)*0.04))
		for _, pos := range positions {
			c.Position = pos
			l := LayoutCaption(w, h, c)
			name := pos + map[bool]string{true: " portrait", false: " landscape"}[h > w]
			if len(l.Lines) != 1 || l.Location != c.Location {
				t.Errorf("%s: lines %q location %q", name, l.Lines, l.Location)
			}
			b := l.Block
			if b.Dx() <= 0 || b.Dy() <= 0 || b.Dx() > int(float64(w)*0.6) {
				t.Errorf("%s: block %v", name, b)
			}
			switch {
			case strings.HasSuffix(pos, "Left") && b.Min.X != mx:
				t.Errorf("%s: left edge %d, want %d", name, b.Min.X, mx)
			case strings.HasSuffix(pos, "Right") && b.Max.X != w-mx:
				t.Errorf("%s: right edge %d, want %d", name, b.Max.X, w-mx)
			case strings.HasSuffix(pos, "Center") && abs(b.Min.X+b.Max.X-w) > 1:
				t.Errorf("%s: not centred: %v", name, b)
			}
			top := strings.HasPrefix(pos, "top")
			if top && (b.Min.Y != my || l.Scrim.Min.Y != 0) {
				t.Errorf("%s: top %d (want %d), scrim %v", name, b.Min.Y, my, l.Scrim)
			}
			if !top && (b.Max.Y != h-my || l.Scrim.Max.Y != h) {
				t.Errorf("%s: bottom %d (want %d), scrim %v", name, b.Max.Y, h-my, l.Scrim)
			}
			if l.Scrim.Dx() != w || abs(l.Scrim.Dy()-int(float64(h)*0.3)) > 1 || !b.In(l.Scrim) {
				t.Errorf("%s: scrim %v doesn't cover the block %v", name, l.Scrim, b)
			}
		}
	}
	// Unknown or missing positions fall back to bottomLeft.
	if top, a := ParsePosition(""); top || a != AlignLeft {
		t.Fatal("default position")
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestCaptionWrapAndTruncate(t *testing.T) {
	long := strings.Repeat("The whole family on the pier at sunset after the long drive down the coast. ", 4)
	for _, sz := range [][2]int{{1280, 800}, {800, 1280}} {
		w, h := sz[0], sz[1]
		l := LayoutCaption(w, h, Caption{Text: long, Location: strings.Repeat("Very Long Place Name, ", 10), Position: "bottomCenter"})
		if len(l.Lines) != 3 {
			t.Fatalf("%dx%d: %d lines", w, h, len(l.Lines))
		}
		if !strings.HasSuffix(l.Lines[2], "…") || !strings.HasSuffix(l.Location, "…") {
			t.Fatalf("no ellipsis: %q / %q", l.Lines[2], l.Location)
		}
		for _, line := range l.Lines {
			if measure(l.captionFace, line) > int(float64(w)*0.6) {
				t.Fatalf("line too wide: %q", line)
			}
		}
		if l.Block.Dx() > int(float64(w)*0.6) {
			t.Fatalf("block %v", l.Block)
		}
	}
	// Two lines that fit aren't truncated.
	l := LayoutCaption(1280, 800, Caption{Text: "A caption that is long enough to wrap onto a second line on this screen, but no more"})
	if len(l.Lines) != 2 || strings.Contains(strings.Join(l.Lines, " "), "…") {
		t.Fatalf("%q", l.Lines)
	}
	// One unbroken overlong word is cut to fit.
	l = LayoutCaption(1280, 800, Caption{Text: strings.Repeat("x", 200)})
	if len(l.Lines) != 1 || !strings.HasSuffix(l.Lines[0], "…") {
		t.Fatalf("%q", l.Lines)
	}
	// Location only, caption only.
	if l := LayoutCaption(1280, 800, Caption{Location: "Paris"}); len(l.Lines) != 0 || l.Location != "Paris" || l.Block.Dy() == 0 {
		t.Fatalf("%+v", l.Block)
	}
}

func grey(w, h int, v uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = v, v, v, 255
	}
	return img
}

func TestDrawCaption(t *testing.T) {
	img := grey(1280, 800, 200)
	DrawCaption(img, Caption{Text: "Hello", Location: "Pismo Beach", Position: "bottomLeft"})
	// The scrim darkens the bottom edge (~55%) and leaves the top alone.
	if v := img.RGBAAt(1270, 799).R; v > 100 || v < 80 {
		t.Fatalf("bottom edge %d", v)
	}
	if v := img.RGBAAt(1270, 10).R; v != 200 {
		t.Fatalf("top %d", v)
	}
	// White text pixels inside the block.
	l := LayoutCaption(1280, 800, Caption{Text: "Hello", Location: "Pismo Beach", Position: "bottomLeft"})
	white := 0
	for y := l.Block.Min.Y; y < l.Block.Max.Y; y++ {
		for x := l.Block.Min.X; x < l.Block.Max.X; x++ {
			if img.RGBAAt(x, y) == (color.RGBA{255, 255, 255, 255}) {
				white++
			}
		}
	}
	if white < 200 {
		t.Fatalf("only %d white pixels", white)
	}
	// Nothing at all for an empty caption.
	img2 := grey(100, 100, 50)
	DrawCaption(img2, Caption{Text: "  ", Position: "topLeft"})
	for i := range img2.Pix {
		if i%4 != 3 && img2.Pix[i] != 50 {
			t.Fatal("empty caption drew something")
		}
	}
	for _, pos := range positions {
		for _, sz := range [][2]int{{1280, 800}, {800, 1280}} {
			im := grey(sz[0], sz[1], 140)
			DrawCaption(im, Caption{Text: "Grandma's 90th birthday party at the beach house with everyone", Location: "Pismo Beach, California", Position: pos})
			save(t, "caption-"+pos+map[bool]string{true: "-portrait", false: ""}[sz[1] > sz[0]], im)
		}
	}
}

// Emoji have no glyph in the Go fonts: they're left out rather than drawn as boxes.
func TestCaptionDropsEmoji(t *testing.T) {
	l := LayoutCaption(1920, 1080, Caption{Text: "First snow of the year ❄️", Location: "Lake Tahoe 🏔️, Nevada"})
	if len(l.Lines) != 1 || l.Lines[0] != "First snow of the year" {
		t.Fatalf("lines %q", l.Lines)
	}
	if l.Location != "Lake Tahoe, Nevada" {
		t.Fatalf("location %q", l.Location)
	}
	// Accented letters and curly quotes are in the font and stay.
	if l := LayoutCaption(1920, 1080, Caption{Text: "Café “Ñandú” — Zürich"}); l.Lines[0] != "Café “Ñandú” — Zürich" {
		t.Fatalf("lines %q", l.Lines)
	}
	// Only emoji: nothing to draw.
	if l := LayoutCaption(1920, 1080, Caption{Text: "🎂🎉"}); len(l.Lines) != 0 {
		t.Fatalf("lines %q", l.Lines)
	}
}
