package display

import (
	"encoding/binary"
	"image"
	"image/color"
	"testing"

	"github.com/nathancoleman/frames/agent/internal/geom"
)

func varInfoBytes(xres, yres, bpp uint32, r, g, b, a Bitfield) []byte {
	buf := make([]byte, VarInfoSize)
	put := func(i int, v uint32) { binary.LittleEndian.PutUint32(buf[i*4:], v) }
	put(0, xres)
	put(1, yres)
	put(2, xres)
	put(3, yres*2)
	put(5, yres) // showing the second page
	put(6, bpp)
	for i, bf := range []Bitfield{r, g, b, a} {
		put(8+i*3, bf.Offset)
		put(9+i*3, bf.Length)
	}
	return buf
}

func TestParseInfo(t *testing.T) {
	v, err := ParseVarInfo(varInfoBytes(800, 1280, 32, Bitfield{16, 8}, Bitfield{8, 8}, Bitfield{0, 8}, Bitfield{24, 8}))
	if err != nil {
		t.Fatal(err)
	}
	if v.XRes != 800 || v.YRes != 1280 || v.YOffset != 1280 || v.BitsPerPixel != 32 || v.Red.Offset != 16 || v.Transp.Length != 8 {
		t.Fatalf("%+v", v)
	}
	for _, ptr := range []int{4, 8} {
		b := make([]byte, FixInfoSize(ptr))
		copy(b, "rk_fb\x00")
		binary.LittleEndian.PutUint32(b[16+ptr:], 8192000)
		lineOff := map[int]int{4: 44, 8: 48}[ptr]
		binary.LittleEndian.PutUint32(b[lineOff:], 3200)
		f, err := ParseFixInfo(b, ptr)
		if err != nil {
			t.Fatal(err)
		}
		if f.ID != "rk_fb" || f.SmemLen != 8192000 || f.LineLength != 3200 {
			t.Fatalf("ptr %d: %+v", ptr, f)
		}
	}
}

// testImage is 3×2 logical pixels with distinct colours.
func testImage() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	cols := []color.RGBA{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {255, 255, 255, 255}, {0, 0, 0, 255}, {128, 64, 32, 255}}
	for i, c := range cols {
		img.SetRGBA(i%3, i/3, c)
	}
	return img
}

func TestPackRGBA32(t *testing.T) {
	// BGRA in memory (red at offset 16), the common Android layout, with padding in each line.
	f := Format{XRes: 3, YRes: 2, BytesPerPix: 4, LineLength: 16, R: Bitfield{16, 8}, G: Bitfield{8, 8}, B: Bitfield{0, 8}, A: Bitfield{24, 8}}
	buf := make([]byte, f.PageSize())
	if err := f.Pack(buf, testImage()); err != nil {
		t.Fatal(err)
	}
	// Pixel (0,0) red -> B,G,R,A = 0,0,255,255
	if got := buf[0:4]; got[0] != 0 || got[1] != 0 || got[2] != 255 || got[3] != 255 {
		t.Fatalf("pixel 0 = %v", got)
	}
	// Pixel (2,1) = (128,64,32) at line 1, byte 8.
	if got := buf[16+8 : 16+12]; got[0] != 32 || got[1] != 64 || got[2] != 128 {
		t.Fatalf("pixel (2,1) = %v", got)
	}
}

func TestPackRGBX32(t *testing.T) {
	f := Format{XRes: 3, YRes: 2, BytesPerPix: 4, LineLength: 12, R: Bitfield{0, 8}, G: Bitfield{8, 8}, B: Bitfield{16, 8}}
	buf := make([]byte, f.PageSize())
	for i := range buf {
		buf[i] = 0xee
	}
	f.Pack(buf, testImage())
	if got := buf[4:8]; got[0] != 0 || got[1] != 255 || got[2] != 0 || got[3] != 0 {
		t.Fatalf("pixel 1 = %v", got)
	}
}

func TestPackRGB565(t *testing.T) {
	f := Format{XRes: 3, YRes: 2, BytesPerPix: 2, LineLength: 6, R: Bitfield{11, 5}, G: Bitfield{5, 6}, B: Bitfield{0, 5}}
	buf := make([]byte, f.PageSize())
	f.Pack(buf, testImage())
	px := func(i int) uint16 { return binary.LittleEndian.Uint16(buf[i*2:]) }
	if px(0) != 0xF800 || px(1) != 0x07E0 || px(2) != 0x001F || px(3) != 0xFFFF || px(4) != 0 {
		t.Fatalf("got %04x %04x %04x %04x %04x", px(0), px(1), px(2), px(3), px(4))
	}
	// (128,64,32) -> r=16, g=16, b=4
	if want := uint16(16<<11 | 16<<5 | 4); px(5) != want {
		t.Fatalf("px5 %04x want %04x", px(5), want)
	}
}

func TestPackRGB24(t *testing.T) {
	f := Format{XRes: 3, YRes: 2, BytesPerPix: 3, LineLength: 9, R: Bitfield{16, 8}, G: Bitfield{8, 8}, B: Bitfield{0, 8}}
	buf := make([]byte, f.PageSize())
	f.Pack(buf, testImage())
	if buf[0] != 0 || buf[1] != 0 || buf[2] != 255 || buf[3+1] != 255 {
		t.Fatalf("got %v", buf[:6])
	}
}

func TestPackRotation(t *testing.T) {
	img := testImage() // logical 3×2
	for _, rot := range []geom.Rotation{0, 90, 180, 270} {
		pw, ph := rot.PanelSize(3, 2)
		f := Format{XRes: pw, YRes: ph, BytesPerPix: 4, LineLength: pw * 4, R: Bitfield{0, 8}, G: Bitfield{8, 8}, B: Bitfield{16, 8}, A: Bitfield{24, 8}, Rotation: rot}
		if w, h := f.LogicalSize(); w != 3 || h != 2 {
			t.Fatalf("rot %d logical %dx%d", rot, w, h)
		}
		buf := make([]byte, f.PageSize())
		if err := f.Pack(buf, img); err != nil {
			t.Fatal(err)
		}
		want := geom.Rotate(img, rot)
		for i := range buf {
			if buf[i] != want.Pix[i] {
				t.Fatalf("rot %d: byte %d = %d, want %d", rot, i, buf[i], want.Pix[i])
			}
		}
	}
}

func TestPackWrongSize(t *testing.T) {
	f := Format{XRes: 4, YRes: 2, BytesPerPix: 4, LineLength: 16, R: Bitfield{0, 8}, G: Bitfield{8, 8}, B: Bitfield{16, 8}}
	if err := f.Pack(make([]byte, 32), testImage()); err == nil {
		t.Fatal("want size error")
	}
}
