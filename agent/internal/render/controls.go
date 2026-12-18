package render

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
)

// Intervals are the timing choices on the frame's controls.
var Intervals = []struct {
	Seconds int
	Label   string
}{{30, "30 s"}, {60, "1 min"}, {300, "5 min"}, {900, "15 min"}, {3600, "1 hr"}} // same as the app

// ControlsState is what the controls show.
type ControlsState struct {
	Paused          bool
	IntervalSeconds int
	Fit             string // "cover" or "whole": how the photo on screen is shown now
	GuestURL        string // the QR code for adding a photo; none when empty
	GuestCode       string // the same page as a code to type at SiteHost
	SiteHost        string
	Toast           string // a short confirmation over the controls
	// Large is Easy to see: bigger buttons and no timing or fit choices (those stay in the app).
	Large bool
	// Brightness is the screen's brightness in percent, shown on its button.
	Brightness int
}

// BrightnessSteps are what the brightness button steps down through, starting again at the top.
var BrightnessSteps = []int{100, 70, 40, 20}

// Control is one touchable part of the controls. Action is sleep, hide, previous, pause, play,
// next, fit:cover, fit:whole or every:<seconds>.
type Control struct {
	Action string
	Rect   image.Rectangle
}

var (
	ink      = color.RGBA{0x17, 0x20, 0x2b, 0xff}
	chipBack = color.RGBA{0xff, 0xff, 0xff, 0x38}
)

type controlsLayout struct {
	c        *Canvas
	controls []Control
	labels   map[string]string
	circles  map[string]bool
	qr       image.Rectangle
	every    image.Point // where "Next photo every" goes
}

// layoutControls places everything for a w×h screen. Controls and ControlsAt share it, so a
// touch always lands on what's drawn.
func layoutControls(w, h int, s ControlsState) controlsLayout {
	c := NewCanvas(1, 1, Screen)
	c.S = float64(min(w, h)) / 350
	if s.Large {
		c.S *= 1.3
	}
	l := controlsLayout{c: c, labels: map[string]string{}, circles: map[string]bool{}}
	add := func(action, label string, r image.Rectangle) {
		l.controls = append(l.controls, Control{action, r})
		l.labels[action] = label
	}
	m := c.px(16)
	pillH := c.px(32)
	pill := func(label string) int { return c.layout(Text{label, medium, 14, ink}, w, 0).width() + c.px(32) }
	portrait := h > w

	// Top corners.
	sw := pill("Sleep")
	add("sleep", "Sleep", image.Rect(m, m, m+sw, m+pillH))
	if !s.Large {
		label := strconv.Itoa(max(10, s.Brightness)) + "%" // the sun is drawn, not a glyph
		bw := pill("100%") + c.px(22)
		add("brightness", label, image.Rect(m+sw+c.px(8), m, m+sw+c.px(8)+bw, m+pillH))
	}
	hw := pill("Hide this photo")
	add("hide", "Hide this photo", image.Rect(w-m-hw, m, w-m, m+pillH))

	// The QR card for guests: right of the buttons in landscape, under them in portrait.
	qrSide := c.px(96)
	cardW, cardH := qrSide+c.px(44), qrSide+c.px(50)
	if s.GuestCode != "" {
		cardH += c.px(46)
	}
	cx, cy := w/2, h*40/100
	if portrait {
		cy = h * 30 / 100
	}
	if s.GuestURL != "" && !portrait {
		cx = (w - cardW - m) / 2
		top := max((h-cardH)/2, m+pillH+m) // below the top pills when the card is tall
		l.qr = image.Rect(w-m-cardW, top, w-m, top+cardH)
	}

	// Previous, pause/play, next.
	r := c.px(30)
	gap := c.px(86)
	play := "pause"
	if s.Paused {
		play = "play"
	}
	for i, a := range []string{"previous", play, "next"} {
		x := cx + (i-1)*gap
		add(a, "", image.Rect(x-r, cy-r, x+r, cy+r))
		l.circles[a] = true
	}

	// Cover the screen | Whole photo, for the photo on screen.
	segW, segH := c.px(270), c.px(30)
	sy := cy + r + c.px(20)
	seg := image.Rect(cx-segW/2, sy, cx+segW/2, sy+segH)
	if !s.Large {
		add("fit:cover", "Cover the screen", image.Rect(seg.Min.X, seg.Min.Y, seg.Min.X+segW/2, seg.Max.Y))
		add("fit:whole", "Whole photo", image.Rect(seg.Min.X+segW/2, seg.Min.Y, seg.Max.X, seg.Max.Y))
	} else {
		seg = image.Rect(cx, cy+r, cx, cy+r) // nothing under the buttons
	}

	if s.GuestURL != "" && portrait {
		top := seg.Max.Y + c.px(28)
		l.qr = image.Rect((w-cardW)/2, top, (w+cardW)/2, top+cardH)
	}

	if s.Large {
		return l
	}
	// Timing chips along the bottom.
	chipW, chipH, chipGap := c.px(58), c.px(30), c.px(6)
	rowW := len(Intervals)*chipW + (len(Intervals)-1)*chipGap
	x := cx - rowW/2
	if x < m {
		x = m
	}
	y := h - m - chipH
	for _, iv := range Intervals {
		add("every:"+strconv.Itoa(iv.Seconds), iv.Label, image.Rect(x, y, x+chipW, y+chipH))
		x += chipW + chipGap
	}
	l.every = image.Pt(cx, y-c.px(22))
	return l
}

// ControlsAt returns the control at (x, y) on a w×h screen, if any.
func ControlsAt(w, h int, s ControlsState, x, y int) (Control, bool) {
	p := image.Pt(x, y)
	for _, ctl := range layoutControls(w, h, s).controls {
		// Pad small targets so a fingertip near the edge still counts.
		pad := ctl.Rect.Inset(-ctl.Rect.Dy() / 5)
		if p.In(pad) {
			return ctl, true
		}
	}
	return Control{}, false
}

// Controls draws the controls over a dimmed copy of base.
func Controls(base *image.RGBA, s ControlsState) *image.RGBA {
	w, h := base.Rect.Dx(), base.Rect.Dy()
	l := layoutControls(w, h, s)
	img := image.NewRGBA(base.Rect)
	num := 2 // keep 2/5 of the photo's brightness; 1/5 in Easy to see, for contrast
	if s.Large {
		num = 1
	}
	for i := 0; i < len(base.Pix); i += 4 {
		img.Pix[i] = uint8(int(base.Pix[i]) * num / 5)
		img.Pix[i+1] = uint8(int(base.Pix[i+1]) * num / 5)
		img.Pix[i+2] = uint8(int(base.Pix[i+2]) * num / 5)
		img.Pix[i+3] = 0xff
	}
	c := &Canvas{RGBA: img, S: l.c.S}

	if !s.Large {
		every := c.layout(Text{"Next photo every", regular, 13, Body}, w, 0)
		c.drawBlock(every, l.every.X-every.width()/2, l.every.Y, every.width(), false)
	}

	for _, ctl := range l.controls {
		r := ctl.Rect
		switch {
		case l.circles[ctl.Action]:
			c.roundRect(r, r.Dx()/2, White)
			c.icon(ctl.Action, r)
		case ctl.Action == "fit:cover" || ctl.Action == "fit:whole":
			on := ctl.Action == "fit:"+s.Fit
			c.label(r, l.labels[ctl.Action], on, 13)
		case len(ctl.Action) > 6 && ctl.Action[:6] == "every:":
			on := ctl.Action == "every:"+strconv.Itoa(s.IntervalSeconds)
			c.label(r, l.labels[ctl.Action], on, 13)
		case ctl.Action == "brightness":
			c.roundRect(r, r.Dy()/2, White)
			sun := c.px(16)
			cx, cy := r.Min.X+c.px(14)+sun/2, r.Min.Y+r.Dy()/2
			c.sun(cx, cy, sun/2)
			t := c.layout(Text{l.labels[ctl.Action], medium, 14, ink}, r.Dx(), 0)
			tx := cx + sun/2 + c.px(6)
			c.drawBlock(t, tx, r.Min.Y+(r.Dy()-t.lineH)/2+c.px(1), r.Max.X-tx-c.px(12), true)
		default:
			c.label(r, l.labels[ctl.Action], true, 14)
		}
	}

	if !l.qr.Empty() {
		c.roundRect(l.qr, c.px(12), White)
		side := c.px(96)
		c.QR(s.GuestURL, l.qr.Min.X+(l.qr.Dx()-side)/2, l.qr.Min.Y+c.px(10), side)
		t := c.layout(Text{"Add your photo", medium, 13, ink}, l.qr.Dx(), 0)
		y := l.qr.Min.Y + c.px(10) + side + c.px(8)
		c.drawBlock(t, l.qr.Min.X, y, l.qr.Dx(), true)
		if s.GuestCode != "" {
			code := s.GuestCode
			if len(code) == 6 {
				code = code[:3] + "-" + code[3:]
			}
			sub := c.layout(Text{"or enter", regular, 10, Dim}, l.qr.Dx(), 0)
			y += t.lineH + c.px(2)
			c.drawBlock(sub, l.qr.Min.X, y, l.qr.Dx(), true)
			cb := c.layout(Text{code, mono, 15, ink}, l.qr.Dx(), 0)
			y += sub.lineH
			c.drawBlock(cb, l.qr.Min.X, y, l.qr.Dx(), true)
			at := c.layout(Text{"at " + s.SiteHost, regular, 9, Dim}, l.qr.Dx(), 0)
			c.drawBlock(at, l.qr.Min.X, y+cb.lineH, l.qr.Dx(), true)
		}
	}

	if s.Toast != "" {
		t := c.layout(Text{s.Toast, medium, 15, ink}, w-c.px(64), 0)
		tw, th := t.width()+c.px(36), c.px(40)
		r := image.Rect((w-tw)/2, c.px(60), (w+tw)/2, c.px(60)+th)
		c.roundRect(r, th/2, White)
		c.drawBlock(t, r.Min.X, r.Min.Y+(th-t.lineH)/2, r.Dx(), true)
	}
	return img
}

// label draws a pill: white with ink text when on, translucent with white text when off.
func (c *Canvas) label(r image.Rectangle, text string, on bool, size float64) {
	col, txt := chipBack, color.Color(White)
	if on {
		col, txt = White, ink
	}
	if on {
		c.roundRect(r, r.Dy()/2, col)
	} else {
		c.blendRoundRect(r, r.Dy()/2, col)
	}
	t := c.layout(Text{text, medium, size, txt}, r.Dx(), 0)
	c.drawBlock(t, r.Min.X, r.Min.Y+(r.Dy()-t.lineH)/2+c.px(1), r.Dx(), true)
}

// blendRoundRect lays a translucent rounded rectangle over what's there.
func (c *Canvas) blendRoundRect(r image.Rectangle, radius int, col color.RGBA) {
	mask := image.NewRGBA(r)
	(&Canvas{RGBA: mask}).roundRect(r, radius, color.RGBA{0, 0, 0, 0xff})
	draw.DrawMask(c.RGBA, r, image.NewUniform(col), image.Point{}, mask, r.Min, draw.Over)
}

// icon draws previous, next, pause or play in ink inside a circle.
func (c *Canvas) icon(action string, r image.Rectangle) {
	cx, cy := float64(r.Min.X+r.Dx()/2), float64(r.Min.Y+r.Dy()/2)
	u := float64(r.Dx()) / 6
	switch action {
	case "pause":
		c.fillRect(image.Rect(int(cx-u*0.95), int(cy-u*1.2), int(cx-u*0.3), int(cy+u*1.2)), ink)
		c.fillRect(image.Rect(int(cx+u*0.3), int(cy-u*1.2), int(cx+u*0.95), int(cy+u*1.2)), ink)
	case "play":
		c.triangle(cx-u*0.7, cy-u*1.25, cx-u*0.7, cy+u*1.25, cx+u*1.3, cy)
	case "next":
		c.triangle(cx-u*1.1, cy-u*1.1, cx-u*1.1, cy+u*1.1, cx+u*0.5, cy)
		c.fillRect(image.Rect(int(cx+u*0.55), int(cy-u*1.1), int(cx+u*1.1), int(cy+u*1.1)), ink)
	case "previous":
		c.triangle(cx+u*1.1, cy-u*1.1, cx+u*1.1, cy+u*1.1, cx-u*0.5, cy)
		c.fillRect(image.Rect(int(cx-u*1.1), int(cy-u*1.1), int(cx-u*0.55), int(cy+u*1.1)), ink)
	}
}

// sun draws a small sun in ink: a disc and eight rays, within radius rad of (cx, cy).
func (c *Canvas) sun(cx, cy, rad int) {
	core := rad * 45 / 100
	for y := -rad; y <= rad; y++ {
		for x := -rad; x <= rad; x++ {
			d := math.Hypot(float64(x), float64(y))
			if d <= float64(core) {
				c.SetRGBA(cx+x, cy+y, ink)
				continue
			}
			if d < float64(rad)*0.62 || d > float64(rad) {
				continue
			}
			a := math.Atan2(float64(y), float64(x))
			k := math.Round(a / (math.Pi / 4))
			if math.Abs(a-k*math.Pi/4)*d <= float64(rad)*0.09 {
				c.SetRGBA(cx+x, cy+y, ink)
			}
		}
	}
}

// triangle fills a triangle in ink.
func (c *Canvas) triangle(x1, y1, x2, y2, x3, y3 float64) {
	minX, maxX := math.Min(x1, math.Min(x2, x3)), math.Max(x1, math.Max(x2, x3))
	minY, maxY := math.Min(y1, math.Min(y2, y3)), math.Max(y1, math.Max(y2, y3))
	side := func(ax, ay, bx, by, px, py float64) float64 { return (bx-ax)*(py-ay) - (by-ay)*(px-ax) }
	for y := int(minY); y <= int(maxY); y++ {
		for x := int(minX); x <= int(maxX); x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			d1, d2, d3 := side(x1, y1, x2, y2, px, py), side(x2, y2, x3, y3, px, py), side(x3, y3, x1, y1, px, py)
			neg, pos := d1 < 0 || d2 < 0 || d3 < 0, d1 > 0 || d2 > 0 || d3 > 0
			if !(neg && pos) {
				c.SetRGBA(x, y, ink)
			}
		}
	}
}

// ControlRect is where a control is drawn on a w×h screen.
func ControlRect(w, h int, s ControlsState, action string) (image.Rectangle, bool) {
	for _, ctl := range layoutControls(w, h, s).controls {
		if ctl.Action == action {
			return ctl.Rect, true
		}
	}
	return image.Rectangle{}, false
}
