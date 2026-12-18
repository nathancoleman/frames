package render

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// Caption is the text drawn over a photo. Position is one of topLeft, topCenter, topRight,
// bottomLeft (the default), bottomCenter, bottomRight, relative to the screen as it stands.
type Caption struct {
	Text     string
	Location string
	Position string
	// Large is Easy to see: half again as big, wider, on a solid band instead of a soft scrim.
	Large bool
}

func (c Caption) Empty() bool {
	return strings.TrimSpace(c.Text) == "" && strings.TrimSpace(c.Location) == ""
}

// Align is the horizontal alignment of a caption block.
type Align int

const (
	AlignLeft Align = iota
	AlignCenter
	AlignRight
)

// CaptionLayout is where a caption goes on a w×h screen. It is computed separately from
// drawing so the placement can be tested.
type CaptionLayout struct {
	Large    bool
	Lines    []string // caption lines after wrapping and truncation
	Location string   // after truncation
	Align    Align
	Top      bool
	// Block bounds the text and the pin, inside the 4% margins.
	Block image.Rectangle
	// Scrim is the gradient behind the text: full width, 30% of the height on its side.
	Scrim image.Rectangle

	captionFace, locationFace font.Face
	captionLineH, locationH   int
	gap, pinW, pinGap         int
}

const (
	captionPx     = 34 // on a 1280×800 screen, scaled by the short edge
	locationPx    = 22
	maxLines      = 3
	maxWidthFrac  = 0.6
	marginFrac    = 0.04
	scrimFrac     = 0.30
	scrimMaxAlpha = 0.55
	ellipsis      = "…"
)

// ParsePosition returns the side and alignment for a captionPosition, defaulting to bottomLeft.
func ParsePosition(p string) (top bool, a Align) {
	switch p {
	case "topLeft":
		return true, AlignLeft
	case "topCenter":
		return true, AlignCenter
	case "topRight":
		return true, AlignRight
	case "bottomCenter":
		return false, AlignCenter
	case "bottomRight":
		return false, AlignRight
	}
	return false, AlignLeft
}

// drawable drops what f has no glyph for, such as emoji (and their variation selectors and
// joiners), which would otherwise show as empty boxes. The Go fonts have no emoji.
func drawable(f *opentype.Font, s string) string {
	var buf sfnt.Buffer
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' {
			return r
		}
		if i, err := f.GlyphIndex(&buf, r); err != nil || i == 0 {
			return -1
		}
		return r
	}, s)
}

// cleanText is s with runs of space collapsed and what f can't draw removed, without leaving
// a space before punctuation where an emoji was ("Tahoe 🏔️, Nevada").
func cleanText(f *opentype.Font, s string) string {
	d := drawable(f, s)
	t := strings.Join(strings.Fields(d), " ")
	if d != s {
		for _, p := range []string{",", ".", ";", ":", "!", "?", ")"} {
			t = strings.ReplaceAll(t, " "+p, p)
		}
	}
	return t
}

// truncate shortens s with an ellipsis until it fits max pixels.
func truncate(fc font.Face, s string, max int) string {
	if measure(fc, s) <= max {
		return s
	}
	for s != "" {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
		t := strings.TrimRight(s, " ,.;:") + ellipsis
		if measure(fc, t) <= max {
			return t
		}
	}
	return ellipsis
}

// LayoutCaption wraps and places c on a w×h screen.
func LayoutCaption(w, h int, c Caption) CaptionLayout {
	fontOnce.Do(loadFonts)
	s := float64(min(w, h)) / 800
	l := CaptionLayout{Large: c.Large}
	l.Top, l.Align = ParsePosition(c.Position)
	maxW := int(float64(w) * maxWidthFrac)
	if c.Large {
		s *= 1.5
		maxW = int(float64(w) * 0.86)
	}
	l.captionFace = face(medium, captionPx*s)
	l.locationFace = face(regular, locationPx*s)
	m := l.captionFace.Metrics()
	l.captionLineH = (m.Ascent + m.Descent).Ceil() + int(captionPx*s*0.12)
	lm := l.locationFace.Metrics()
	l.locationH = (lm.Ascent + lm.Descent).Ceil()
	l.gap = int(math.Round(8 * s))
	l.pinW = int(math.Round(locationPx * s * 0.62))
	l.pinGap = int(math.Round(6 * s))

	if text := cleanText(medium, c.Text); text != "" {
		lines := wrap(l.captionFace, text, maxW)
		if len(lines) > maxLines {
			lines[maxLines-1] = truncate(l.captionFace, strings.Join(lines[maxLines-1:], " ")+" "+ellipsis, maxW)
			// Make sure it visibly ends in an ellipsis even if the joined text happened to fit.
			if !strings.HasSuffix(lines[maxLines-1], ellipsis) {
				lines[maxLines-1] += ellipsis
			}
			lines = lines[:maxLines]
		}
		for i := range lines {
			lines[i] = truncate(l.captionFace, lines[i], maxW) // a single overlong word
		}
		l.Lines = lines
	}
	if loc := cleanText(regular, c.Location); loc != "" {
		l.Location = truncate(l.locationFace, loc, maxW-l.pinW-l.pinGap)
	}

	// Block size.
	bw, bh := 0, 0
	for _, line := range l.Lines {
		bw = max(bw, measure(l.captionFace, line))
	}
	bh = len(l.Lines) * l.captionLineH
	if l.Location != "" {
		bw = max(bw, l.pinW+l.pinGap+measure(l.locationFace, l.Location))
		if len(l.Lines) > 0 {
			bh += l.gap
		}
		bh += l.locationH
	}
	mx := int(math.Round(float64(w) * marginFrac))
	my := int(math.Round(float64(h) * marginFrac))
	var x, y int
	switch l.Align {
	case AlignLeft:
		x = mx
	case AlignCenter:
		x = (w - bw) / 2
	case AlignRight:
		x = w - mx - bw
	}
	if l.Top {
		y = my
	} else {
		y = h - my - bh
	}
	l.Block = image.Rect(x, y, x+bw, y+bh)
	sh := int(math.Round(float64(h) * scrimFrac))
	if l.Large { // a solid band from the screen edge to just past the text
		sh = bh + my + int(math.Round(20*s))
	}
	if l.Top {
		l.Scrim = image.Rect(0, 0, w, sh)
	} else {
		l.Scrim = image.Rect(0, h-sh, w, h)
	}
	return l
}

// lineX aligns a line of width lw inside the block.
func (l CaptionLayout) lineX(lw int) int {
	switch l.Align {
	case AlignCenter:
		return l.Block.Min.X + (l.Block.Dx()-lw)/2
	case AlignRight:
		return l.Block.Max.X - lw
	}
	return l.Block.Min.X
}

// DrawCaption draws c over img (the photo at its logical size, the way the frame stands), in place.
func DrawCaption(img *image.RGBA, c Caption) {
	if c.Empty() {
		return
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	l := LayoutCaption(w, h, c)
	if len(l.Lines) == 0 && l.Location == "" {
		return
	}
	drawScrim(img, l)
	white := image.NewUniform(White)
	y := l.Block.Min.Y
	asc := l.captionFace.Metrics().Ascent.Ceil()
	for _, line := range l.Lines {
		d := font.Drawer{Dst: img, Src: white, Face: l.captionFace, Dot: fixed.P(l.lineX(measure(l.captionFace, line)), y+asc)}
		d.DrawString(line)
		y += l.captionLineH
	}
	if l.Location != "" {
		if len(l.Lines) > 0 {
			y += l.gap
		}
		lw := l.pinW + l.pinGap + measure(l.locationFace, l.Location)
		x := l.lineX(lw)
		drawPin(img, x, y, l.pinW, l.locationH)
		d := font.Drawer{Dst: img, Src: white, Face: l.locationFace, Dot: fixed.P(x+l.pinW+l.pinGap, y+l.locationFace.Metrics().Ascent.Ceil())}
		d.DrawString(l.Location)
	}
}

// drawScrim darkens the caption's side: 0% black at the inner edge to 55% at the screen edge,
// eased so it has no visible line.
func drawScrim(img *image.RGBA, l CaptionLayout) {
	r := l.Scrim.Intersect(img.Rect)
	n := r.Dy()
	if n <= 0 {
		return
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		// t is 0 at the inner edge and 1 at the screen edge.
		t := float64(y-r.Min.Y) / float64(n)
		if l.Top {
			t = 1 - t
		}
		a := scrimMaxAlpha * t * t * (3 - 2*t) // smoothstep
		if l.Large {
			a = 0.78 // solid, for contrast
		}
		k := uint32((1 - a) * 256)
		row := img.Pix[y*img.Stride+r.Min.X*4 : y*img.Stride+r.Max.X*4]
		for i := 0; i < len(row); i += 4 {
			row[i] = uint8(uint32(row[i]) * k >> 8)
			row[i+1] = uint8(uint32(row[i+1]) * k >> 8)
			row[i+2] = uint8(uint32(row[i+2]) * k >> 8)
		}
	}
}

// drawPin draws a map pin (a teardrop with a hole) in the box at (x, y) of pw×lineH.
func drawPin(img *image.RGBA, x, y, pw, lineH int) {
	r := float32(pw) / 2
	ph := r * 2.6
	cx := float32(x) + r
	top := float32(y) + (float32(lineH)-ph)/2
	cy := top + r
	tip := top + ph
	z := vector.NewRasterizer(img.Rect.Dx(), img.Rect.Dy())
	z.DrawOp = draw.Over
	const k = 0.5523 // cubic approximation of a quarter circle
	z.MoveTo(cx, tip)
	z.CubeTo(cx-0.55*r, tip-0.55*r, cx-r, cy+0.75*r, cx-r, cy)
	z.CubeTo(cx-r, cy-k*r, cx-k*r, cy-r, cx, cy-r)
	z.CubeTo(cx+k*r, cy-r, cx+r, cy-k*r, cx+r, cy)
	z.CubeTo(cx+r, cy+0.75*r, cx+0.55*r, tip-0.55*r, cx, tip)
	z.ClosePath()
	// The hole, wound the other way.
	hr := r * 0.42
	z.MoveTo(cx+hr, cy)
	z.CubeTo(cx+hr, cy-k*hr, cx+k*hr, cy-hr, cx, cy-hr)
	z.CubeTo(cx-k*hr, cy-hr, cx-hr, cy-k*hr, cx-hr, cy)
	z.CubeTo(cx-hr, cy+k*hr, cx-k*hr, cy+hr, cx, cy+hr)
	z.CubeTo(cx+k*hr, cy+hr, cx+hr, cy+k*hr, cx+hr, cy)
	z.ClosePath()
	z.Draw(img, img.Rect, image.NewUniform(color.RGBA{255, 255, 255, 255}), image.Point{})
}
