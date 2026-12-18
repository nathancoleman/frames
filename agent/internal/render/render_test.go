package render

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// Set RENDER_OUT=dir to write every screen as a PNG for a look.
func save(t *testing.T, name string, img image.Image) {
	dir := os.Getenv("RENDER_OUT")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, img)
}

func distinct(img *image.RGBA) int {
	seen := map[color.RGBA]bool{}
	for i := 0; i < len(img.Pix); i += 4 * 7 {
		seen[color.RGBA{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}] = true
	}
	return len(seen)
}

func TestScreens(t *testing.T) {
	setup := SetupScreen{QR: "frames://setup?id=7Q2CABCDEFGHIJKL&ssid=Frame-7Q2C&pass=abcd2345&key=ABCDEFGHIJKLMNOPQRSTUVWXYZ", Title: "Set up this frame", Body: "Open the Frames app on your iPhone and scan this code.", Foot: "Frame-7Q2C"}
	withErr := setup
	withErr.Error = "Wrong password for Coleman Home. Try again from your iPhone."
	for _, sz := range [][2]int{{1280, 800}, {800, 1280}} {
		w, h := sz[0], sz[1]
		suffix := map[bool]string{true: "-portrait", false: ""}[h > w]
		screens := map[string]*image.RGBA{
			"setup":       Setup(w, h, setup),
			"setup-error": Setup(w, h, withErr),
			"phone":       Message(w, h, "Phone connected. Choose Wi-Fi on your phone.", "", true),
			"joining":     Message(w, h, "Joining Coleman Home…", "", true),
			"online":      Message(w, h, "Online. Finish on your iPhone.", "Name this frame in the Frames app.", false),
			"empty":       Empty(w, h),
			"asleep":      Asleep(w, h),
			"reset":       Reset(w, h),
		}
		for name, img := range screens {
			if img.Rect.Dx() != w || img.Rect.Dy() != h {
				t.Fatalf("%s: %v", name, img.Rect)
			}
			if distinct(img) < 2 {
				t.Errorf("%s%s is blank", name, suffix)
			}
			save(t, name+suffix, img)
		}
	}
}

func TestQRTile(t *testing.T) {
	c := NewCanvas(400, 400, Black)
	if err := c.QR("frames://setup?id=x", 10, 10, 300); err != nil {
		t.Fatal(err)
	}
	// The tile's quiet-zone corner is white and a finder pattern corner is black.
	if c.RGBAAt(160, 12) != White {
		t.Fatalf("tile edge %v", c.RGBAAt(160, 12))
	}
	black := 0
	for y := 10; y < 310; y++ {
		for x := 10; x < 310; x++ {
			if c.RGBAAt(x, y) == Black {
				black++
			}
		}
	}
	if black < 300*300/5 {
		t.Fatalf("only %d black pixels", black)
	}
}

func TestFillAndBlend(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 120, 100)) // 1.2:1, close enough to square to fill
	for x := 0; x < 120; x++ {
		for y := 0; y < 100; y++ {
			if x < 60 {
				src.Set(x, y, color.RGBA{255, 0, 0, 255})
			} else {
				src.Set(x, y, color.RGBA{0, 0, 255, 255})
			}
		}
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, src, &jpeg.Options{Quality: 95})
	img, err := DecodePhoto(buf.Bytes(), 100, 100, "fill") // crops the middle square
	if err != nil {
		t.Fatal(err)
	}
	if l, r := img.RGBAAt(5, 50), img.RGBAAt(95, 50); l.R < 200 || r.B < 200 {
		t.Fatalf("left %v right %v", l, r)
	}
	a := NewCanvas(4, 4, Black).RGBA
	b := NewCanvas(4, 4, White).RGBA
	d := image.NewRGBA(a.Rect)
	Blend(d, a, b, 0.5)
	if v := d.Pix[0]; v < 126 || v > 129 {
		t.Fatal(v)
	}
}

// The TV claim screen: QR and text fit inside 1920×1080 (and portrait), with a big enough QR
// to scan from across a room.
func TestClaimTV(t *testing.T) {
	qr := "frames://setup?id=7Q2CABCDEFGHIJKL&key=ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for _, sz := range [][2]int{{1920, 1080}, {1080, 1920}, {1280, 720}} {
		w, h := sz[0], sz[1]
		img := ClaimTV(w, h, qr, "Scan with the Frames app to add this TV", "Frame 7Q2CABCDEFGHIJKL")
		if img.Rect.Dx() != w || img.Rect.Dy() != h {
			t.Fatalf("%v", img.Rect)
		}
		save(t, "claim-tv-"+itoa(w)+"x"+itoa(h), img)
		// Nothing drawn in the outer 2% (text or QR running off the edge).
		mx, my := w/50, h/50
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if x >= mx && x < w-mx && y >= my && y < h-my {
					continue
				}
				if img.RGBAAt(x, y) != Screen {
					t.Fatalf("%dx%d: drawn at the edge (%d,%d)", w, h, x, y)
				}
			}
		}
		// The white QR tile is at least 40% of the short edge.
		white := 0
		for x := 0; x < w; x++ {
			if img.RGBAAt(x, h/2) == White {
				white++
			}
		}
		if h > w {
			white = 0
			for y := 0; y < h; y++ {
				if img.RGBAAt(w/2, y) == White {
					white++
				}
			}
		}
		if white < min(w, h)*2/10 { // the row crosses QR modules, so count loosely
			t.Errorf("%dx%d: QR too small (%d white px across)", w, h, white)
		}
	}
}

func itoa(n int) string {
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestFitFor(t *testing.T) {
	for _, c := range []struct {
		pw, ph, w, h int
		want         string
	}{
		{4032, 3024, 1280, 800, "fill"},    // 4:3 on a landscape 16:10 screen
		{3024, 4032, 800, 1280, "fill"},    // 3:4 on a portrait screen
		{4032, 3024, 800, 1280, "contain"}, // landscape photo, frame standing portrait
		{3024, 4032, 1280, 800, "contain"}, // portrait photo, frame standing landscape
		{0, 0, 1280, 800, "fill"},          // unknown size (older server)
	} {
		if got := FitFor(c.pw, c.ph, c.w, c.h); got != c.want {
			t.Errorf("FitFor(%d, %d, %d, %d) = %s, want %s", c.pw, c.ph, c.w, c.h, got, c.want)
		}
	}
}

func TestDecodePhotoContainsOddShapes(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 200, 100)) // 2:1 on a square screen: shown whole
	for x := 0; x < 200; x++ {
		for y := 0; y < 100; y++ {
			c := color.RGBA{255, 0, 0, 255}
			if x >= 100 {
				c = color.RGBA{0, 0, 255, 255}
			}
			src.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, src, &jpeg.Options{Quality: 95})
	img, err := DecodePhoto(buf.Bytes(), 100, 100, FitFor(200, 100, 100, 100))
	if err != nil {
		t.Fatal(err)
	}
	// The whole photo sits in the middle band, red edge to blue edge.
	if l, r := img.RGBAAt(3, 50), img.RGBAAt(96, 50); l.R < 200 || r.B < 200 {
		t.Fatalf("photo edges: left %v right %v", l, r)
	}
	// Above it is the darkened backdrop, never full brightness.
	if top := img.RGBAAt(50, 5); top.R > 200 || top.B > 200 {
		t.Fatalf("backdrop too bright: %v", top)
	}
}
