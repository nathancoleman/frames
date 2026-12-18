// Package render draws the frame's screens with pure Go: text in the Go fonts, QR codes, and
// photos scaled to fill. Sizes follow the design mock, scaled from its 560-px-wide screen to
// the panel.
package render

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"rsc.io/qr"
)

var (
	White     = color.RGBA{0xff, 0xff, 0xff, 0xff}
	Black     = color.RGBA{0, 0, 0, 0xff}
	Body      = color.RGBA{0xc9, 0xcc, 0xd2, 0xff}
	Muted     = color.RGBA{0xa7, 0xab, 0xb3, 0xff}
	Dim       = color.RGBA{0x3a, 0x3d, 0x43, 0xff}
	ErrorText = color.RGBA{0xff, 0xb4, 0xa8, 0xff}
	SpinTrack = color.RGBA{0x4a, 0x4e, 0x56, 0xff}
	Danger    = color.RGBA{0xb4, 0x23, 0x18, 0xff}
	Button    = color.RGBA{0x2c, 0x2e, 0x33, 0xff}
	Screen    = color.RGBA{0x0b, 0x0b, 0x0c, 0xff}
)

var (
	fontOnce              sync.Once
	regular, medium, mono *opentype.Font
	faceMu                sync.Mutex
	faces                 = map[faceKey]font.Face{}
)

type faceKey struct {
	f    *opentype.Font
	size int
}

func loadFonts() {
	regular, _ = opentype.Parse(goregular.TTF)
	medium, _ = opentype.Parse(gomedium.TTF)
	mono, _ = opentype.Parse(gomono.TTF)
}

func face(f *opentype.Font, px float64) font.Face {
	fontOnce.Do(loadFonts)
	if f == nil {
		f = regular
	}
	k := faceKey{f, int(math.Round(px))}
	faceMu.Lock()
	defer faceMu.Unlock()
	if fc, ok := faces[k]; ok {
		return fc
	}
	fc, err := opentype.NewFace(f, &opentype.FaceOptions{Size: float64(k.size), DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err)
	}
	faces[k] = fc
	return fc
}

// Canvas is a screen being drawn.
type Canvas struct {
	*image.RGBA
	// S scales the mock's pixel sizes to this screen.
	S float64
}

func NewCanvas(w, h int, bg color.Color) *Canvas {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Rect, image.NewUniform(bg), image.Point{}, draw.Src)
	// The mock's screen is 560×350; scale by the shorter side so portrait matches too.
	s := float64(min(w, h)) / 350
	return &Canvas{RGBA: img, S: s}
}

func (c *Canvas) W() int { return c.Rect.Dx() }
func (c *Canvas) H() int { return c.Rect.Dy() }

func (c *Canvas) px(v float64) int { return int(math.Round(v * c.S)) }

// Text is a run of text in one style.
type Text struct {
	S     string
	Font  *opentype.Font
	Size  float64 // mock px
	Color color.Color
}

func measure(fc font.Face, s string) int { return font.MeasureString(fc, s).Ceil() }

// wrap breaks s into lines no wider than max.
func wrap(fc font.Face, s string, max int) []string {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		line := ""
		for _, w := range words {
			try := w
			if line != "" {
				try = line + " " + w
			}
			if line != "" && measure(fc, try) > max {
				lines = append(lines, line)
				line = w
			} else {
				line = try
			}
		}
		lines = append(lines, line)
	}
	return lines
}

// block is laid-out text.
type block struct {
	lines []string
	fc    font.Face
	col   color.Color
	lineH int
	gap   int // space after
}

func (c *Canvas) layout(t Text, maxW int, gap float64) block {
	fc := face(t.Font, t.Size*c.S)
	m := fc.Metrics()
	return block{lines: wrap(fc, t.S, maxW), fc: fc, col: t.Color, lineH: (m.Ascent + m.Descent).Ceil() + int(t.Size*c.S*0.2), gap: c.px(gap)}
}

func (b block) height() int { return len(b.lines)*b.lineH + b.gap }

func (b block) width() int {
	w := 0
	for _, l := range b.lines {
		w = max(w, measure(b.fc, l))
	}
	return w
}

// draw draws the block at y; center aligns each line within [x, x+w).
func (c *Canvas) drawBlock(b block, x, y, w int, center bool) int {
	asc := b.fc.Metrics().Ascent.Ceil()
	for _, l := range b.lines {
		lx := x
		if center {
			lx = x + (w-measure(b.fc, l))/2
		}
		d := font.Drawer{Dst: c.RGBA, Src: image.NewUniform(b.col), Face: b.fc, Dot: fixed.P(lx, y+asc)}
		d.DrawString(l)
		y += b.lineH
	}
	return y + b.gap
}

// Stack draws texts centred horizontally and vertically, around an optional element of
// height extraH drawn by extra at the top.
func (c *Canvas) centredStack(texts []Text, gap float64, maxW int, extraH int, extra func(y int)) {
	var blocks []block
	total := 0
	if extraH > 0 {
		total += extraH + c.px(16)
	}
	for _, t := range texts {
		if t.S == "" {
			continue
		}
		b := c.layout(t, maxW, gap)
		blocks = append(blocks, b)
		total += b.height()
	}
	if len(blocks) > 0 {
		total -= blocks[len(blocks)-1].gap
	}
	y := (c.H() - total) / 2
	if extra != nil {
		extra(y)
		y += extraH + c.px(16)
	}
	for _, b := range blocks {
		y = c.drawBlock(b, (c.W()-maxW)/2, y, maxW, true)
	}
}

func (c *Canvas) fillRect(r image.Rectangle, col color.Color) {
	draw.Draw(c.RGBA, r, image.NewUniform(col), image.Point{}, draw.Src)
}

// roundRect fills a rounded rectangle.
func (c *Canvas) roundRect(r image.Rectangle, radius int, col color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			dx, dy := 0, 0
			if x < r.Min.X+radius {
				dx = r.Min.X + radius - x
			} else if x >= r.Max.X-radius {
				dx = x - (r.Max.X - radius - 1)
			}
			if y < r.Min.Y+radius {
				dy = r.Min.Y + radius - y
			} else if y >= r.Max.Y-radius {
				dy = y - (r.Max.Y - radius - 1)
			}
			if dx*dx+dy*dy <= radius*radius {
				c.SetRGBA(x, y, col)
			}
		}
	}
}

// spinner draws the mock's ring: a grey circle with the top quarter white.
func (c *Canvas) spinner(cx, cy, r, thick int) {
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			d := math.Hypot(float64(x-cx), float64(y-cy))
			if d > float64(r) || d < float64(r-thick) {
				continue
			}
			a := math.Atan2(float64(y-cy), float64(x-cx)) // -pi..pi, -pi/2 is up
			col := SpinTrack
			if a > -3*math.Pi/4 && a < -math.Pi/4 {
				col = White
			}
			c.SetRGBA(x, y, col)
		}
	}
}

// QR draws text as a QR code on a white tile of side px at (x, y).
func (c *Canvas) QR(text string, x, y, side int) error {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return err
	}
	c.roundRect(image.Rect(x, y, x+side, y+side), side*6/170, White)
	// Keep a quiet zone of at least two modules so phone cameras lock on.
	mod := side / (code.Size + 4)
	off := (side - mod*code.Size) / 2
	for my := 0; my < code.Size; my++ {
		for mx := 0; mx < code.Size; mx++ {
			if code.Black(mx, my) {
				x0, y0 := x+off+mx*mod, y+off+my*mod
				c.fillRect(image.Rect(x0, y0, x0+mod, y0+mod), Black)
			}
		}
	}
	return nil
}

// SetupScreen is the QR screen.
type SetupScreen struct {
	QR    string // frames://setup?...
	Title string
	Body  string
	Foot  string // hotspot name
	Error string
}

// Setup draws the QR on the left and the text on the right (stacked in portrait), as in the
// mock, with any error underneath.
func Setup(w, h int, s SetupScreen) *image.RGBA {
	c := NewCanvas(w, h, Screen)
	portrait := h > w
	qrSide := c.px(170)
	gap := c.px(34)
	textW := c.px(280)
	title := c.layout(Text{s.Title, medium, 30, White}, textW, 10)
	body := c.layout(Text{s.Body, regular, 17, Body}, textW, 10)
	foot := c.layout(Text{s.Foot, mono, 15, Muted}, textW, 0)
	textH := title.height() + body.height() + foot.height()
	var errB block
	errH := 0
	if s.Error != "" {
		errB = c.layout(Text{s.Error, regular, 17, ErrorText}, c.W()-2*c.px(40), 0)
		errH = errB.height() + c.px(24)
	}
	if portrait {
		total := qrSide + gap + textH + errH
		y := (h - total) / 2
		c.QR(s.QR, (w-qrSide)/2, y, qrSide)
		y += qrSide + gap
		tw := max(title.width(), body.width(), foot.width())
		x := (w - tw) / 2
		y = c.drawBlock(title, x, y, tw, false)
		y = c.drawBlock(body, x, y, tw, false)
		y = c.drawBlock(foot, x, y, tw, false)
		if s.Error != "" {
			c.drawBlock(errB, c.px(40), y+c.px(24), c.W()-2*c.px(40), true)
		}
		return c.RGBA
	}
	tw := max(title.width(), body.width(), foot.width())
	rowW := qrSide + gap + tw
	rowH := max(qrSide, textH)
	x := (w - rowW) / 2
	y := (h - rowH - errH) / 2
	c.QR(s.QR, x, y+(rowH-qrSide)/2, qrSide)
	ty := y + (rowH-textH)/2
	tx := x + qrSide + gap
	ty = c.drawBlock(title, tx, ty, tw, false)
	ty = c.drawBlock(body, tx, ty, tw, false)
	c.drawBlock(foot, tx, ty, tw, false)
	if s.Error != "" {
		c.drawBlock(errB, c.px(40), y+rowH+c.px(24), c.W()-2*c.px(40), true)
	}
	return c.RGBA
}

// ClaimTV is the unclaimed screen on a TV, which is already online and has no hotspot: the
// QR code on the left and one line of instructions on the right, sized to be read and scanned
// from the sofa. foot (the frame id) sits under the title in small grey type.
func ClaimTV(w, h int, qrText, title, foot string) *image.RGBA {
	c := NewCanvas(w, h, Screen)
	qrSide := min(c.px(190), h*6/10)
	gap := c.px(40)
	textW := min(c.px(300), w-qrSide-gap-2*c.px(40))
	if h > w { // portrait: stack them
		textW = w - 2*c.px(30)
	}
	tb := c.layout(Text{title, medium, 28, White}, textW, 14)
	fb := c.layout(Text{foot, mono, 13, Muted}, textW, 0)
	textH := tb.height() + fb.height()
	if foot == "" {
		textH = tb.height() - tb.gap
	}
	tw := max(tb.width(), fb.width())
	if h > w {
		total := qrSide + gap + textH
		y := (h - total) / 2
		c.QR(qrText, (w-qrSide)/2, y, qrSide)
		y = c.drawBlock(tb, (w-textW)/2, y+qrSide+gap, textW, true)
		if foot != "" {
			c.drawBlock(fb, (w-textW)/2, y, textW, true)
		}
		return c.RGBA
	}
	rowW := qrSide + gap + tw
	x := (w - rowW) / 2
	y := (h - qrSide) / 2
	c.QR(qrText, x, y, qrSide)
	ty := y + (qrSide-textH)/2
	ty = c.drawBlock(tb, x+qrSide+gap, ty, tw, false)
	if foot != "" {
		c.drawBlock(fb, x+qrSide+gap, ty, tw, false)
	}
	return c.RGBA
}

// Message is the centred message with a spinner ("Phone connected…", "Joining…").
func Message(w, h int, text, sub string, spin bool) *image.RGBA {
	c := NewCanvas(w, h, Screen)
	r := c.px(17)
	extraH := 0
	var extra func(int)
	if spin {
		extraH = 2 * r
		extra = func(y int) { c.spinner(w/2, y+r, r, max(2, c.px(3))) }
	}
	c.centredStack([]Text{{text, regular, 24, White}, {sub, regular, 17, Muted}}, 14, w-2*c.px(48), extraH, extra)
	return c.RGBA
}

// Empty is shown when the frame is claimed but has no photos.
func Empty(w, h int) *image.RGBA {
	c := NewCanvas(w, h, Screen)
	c.centredStack([]Text{{"No albums on this frame yet.", regular, 20, color.RGBA{0xe9, 0xea, 0xec, 0xff}}, {"Pick some in the Frames app.", regular, 15, Muted}}, 10, w-2*c.px(48), 0, nil)
	return c.RGBA
}

// Asleep is drawn before the backlight goes off.
func Asleep(w, h int) *image.RGBA {
	c := NewCanvas(w, h, Black)
	c.centredStack([]Text{{"Asleep: tap to wake", regular, 15, Dim}}, 0, w, 0, nil)
	return c.RGBA
}

// Reset is the long-press confirmation. Cancel is the left half, Reset the right half.
func Reset(w, h int) *image.RGBA {
	c := NewCanvas(w, h, Screen)
	title := c.layout(Text{"Reset Wi-Fi?", medium, 30, White}, w-2*c.px(40), 10)
	body := c.layout(Text{"The frame forgets its Wi-Fi network and shows its setup code.", regular, 17, Body}, w-2*c.px(60), 0)
	btnH := c.px(48)
	total := title.height() + body.height() + c.px(36) + btnH
	y := (h - total) / 2
	y = c.drawBlock(title, c.px(40), y, w-2*c.px(40), true)
	y = c.drawBlock(body, c.px(60), y, w-2*c.px(60), true)
	y += c.px(36)
	bw := c.px(150)
	for i, b := range []struct {
		label string
		bg    color.RGBA
	}{{"Cancel", Button}, {"Reset", Danger}} {
		// Each button sits centred in its half; the whole half is the touch zone.
		cx := w/4 + i*w/2
		r := image.Rect(cx-bw/2, y, cx+bw/2, y+btnH)
		c.roundRect(r, btnH/2, b.bg)
		lb := c.layout(Text{b.label, medium, 17, White}, bw, 0)
		c.drawBlock(lb, r.Min.X, y+(btnH-lb.lineH)/2, bw, true)
	}
	return c.RGBA
}

// MaxFillStretch is how far a photo's shape may differ from the screen's and still fill it
// (cropping the overflow): 4:3 on a 16:10 screen fills, a landscape photo on a portrait screen
// doesn't. Beyond it the whole photo is shown over a blurred copy of itself.
const MaxFillStretch = 1.34

// FitFor says how to show a pw×ph photo on a w×h screen: "fill" or "contain". Unknown sizes fill.
func FitFor(pw, ph, w, h int) string {
	if pw <= 0 || ph <= 0 || w <= 0 || h <= 0 {
		return "fill"
	}
	r := (float64(pw) / float64(ph)) / (float64(w) / float64(h))
	if r < 1 {
		r = 1 / r
	}
	if r <= MaxFillStretch {
		return "fill"
	}
	return "contain"
}

// DecodePhoto decodes a JPEG for a w×h screen. With fit "fill" it covers the screen (the server
// has usually cropped it already); with "contain" the whole photo is drawn over a blurred copy of
// itself, unless it's already exactly the screen's size.
func DecodePhoto(b []byte, w, h int, fit string) (*image.RGBA, error) {
	src, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if sb := src.Bounds(); fit == "contain" && (sb.Dx() != w || sb.Dy() != h) {
		return Matte(src, w, h), nil
	}
	return Fill(src, w, h), nil
}

// Matte draws the whole of src centred on a w×h canvas, over a blurred, darkened copy of src
// that fills the rest.
func Matte(src image.Image, w, h int) *image.RGBA {
	// Blur cheaply: shrink the filled copy to a few dozen pixels, then stretch it back.
	tiny := Fill(src, max(1, w/32), max(1, h/32))
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(dst, dst.Rect, tiny, tiny.Rect, draw.Src, nil)
	for i := 0; i < len(dst.Pix); i += 4 { // darken so the photo stands out
		dst.Pix[i] = uint8(int(dst.Pix[i]) * 5 / 8)
		dst.Pix[i+1] = uint8(int(dst.Pix[i+1]) * 5 / 8)
		dst.Pix[i+2] = uint8(int(dst.Pix[i+2]) * 5 / 8)
	}
	sb := src.Bounds()
	scale := math.Min(float64(w)/float64(sb.Dx()), float64(h)/float64(sb.Dy()))
	cw, ch := int(math.Round(float64(sb.Dx())*scale)), int(math.Round(float64(sb.Dy())*scale))
	r := image.Rect((w-cw)/2, (h-ch)/2, (w-cw)/2+cw, (h-ch)/2+ch)
	xdraw.ApproxBiLinear.Scale(dst, r, src, sb, draw.Src, nil)
	return dst
}

// Fill scales src to cover w×h, centred.
func Fill(src image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	sb := src.Bounds()
	if sb.Dx() == w && sb.Dy() == h {
		draw.Draw(dst, dst.Rect, src, sb.Min, draw.Src)
		return dst
	}
	scale := math.Max(float64(w)/float64(sb.Dx()), float64(h)/float64(sb.Dy()))
	cw, ch := int(float64(w)/scale), int(float64(h)/scale)
	min := image.Pt(sb.Min.X+(sb.Dx()-cw)/2, sb.Min.Y+(sb.Dy()-ch)/2)
	crop := image.Rectangle{Min: min, Max: min.Add(image.Pt(cw, ch))}
	xdraw.ApproxBiLinear.Scale(dst, dst.Rect, src, crop, draw.Src, nil)
	return dst
}

// Blend writes a×(1-t) + b×t into dst. All three must be the same size.
func Blend(dst, a, b *image.RGBA, t float64) {
	k := uint32(t*256 + 0.5)
	ik := 256 - k
	ap, bp, dp := a.Pix, b.Pix, dst.Pix
	for i := 0; i+3 < len(dp) && i+3 < len(ap) && i+3 < len(bp); i += 4 {
		dp[i] = uint8((uint32(ap[i])*ik + uint32(bp[i])*k) >> 8)
		dp[i+1] = uint8((uint32(ap[i+1])*ik + uint32(bp[i+1])*k) >> 8)
		dp[i+2] = uint8((uint32(ap[i+2])*ik + uint32(bp[i+2])*k) >> 8)
		dp[i+3] = 0xff
	}
}
