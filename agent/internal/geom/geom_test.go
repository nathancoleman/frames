package geom

import (
	"image"
	"image/color"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	w, h := 5, 3
	for _, r := range []Rotation{0, 90, 180, 270} {
		pw, ph := r.PanelSize(w, h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				px, py := r.ToPanel(x, y, w, h)
				if px < 0 || py < 0 || px >= pw || py >= ph {
					t.Fatalf("r=%d (%d,%d) -> out of panel (%d,%d)", r, x, y, px, py)
				}
				if bx, by := r.FromPanel(px, py, w, h); bx != x || by != y {
					t.Fatalf("r=%d round trip (%d,%d) -> (%d,%d) -> (%d,%d)", r, x, y, px, py, bx, by)
				}
			}
		}
	}
}

func TestRotate90Clockwise(t *testing.T) {
	// Logical 2×1: red at left, blue at right. Rotated 90° clockwise: 1×2, red on top.
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	img.Set(1, 0, color.RGBA{0, 0, 255, 255})
	out := Rotate(img, 90)
	if out.Rect.Dx() != 1 || out.Rect.Dy() != 2 {
		t.Fatalf("size %v", out.Rect)
	}
	if out.RGBAAt(0, 0).R != 255 || out.RGBAAt(0, 1).B != 255 {
		t.Fatalf("got %v %v", out.RGBAAt(0, 0), out.RGBAAt(0, 1))
	}
	// 270: blue on top.
	out = Rotate(img, 270)
	if out.RGBAAt(0, 0).B != 255 {
		t.Fatalf("270 got %v", out.RGBAAt(0, 0))
	}
}

// The BIUFRAME notes map a touch on the 800×1280 portrait panel to the 1280×800 landscape
// display as x = 1279 - py, y = px. That is rotation 270 in this package.
func TestBiuframeMapping(t *testing.T) {
	x, y := Rotation(270).FromPanel(100, 200, 1280, 800)
	if x != 1279-200 || y != 100 {
		t.Fatalf("got %d,%d", x, y)
	}
}
