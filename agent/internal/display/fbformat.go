package display

import (
	"encoding/binary"
	"fmt"
	"image"

	"github.com/nathancoleman/frames/agent/internal/geom"
)

// Bitfield mirrors struct fb_bitfield.
type Bitfield struct {
	Offset, Length uint32
}

// VarInfo is the part of struct fb_var_screeninfo the agent uses.
type VarInfo struct {
	XRes, YRes, XResVirtual, YResVirtual, XOffset, YOffset uint32
	BitsPerPixel                                           uint32
	Red, Green, Blue, Transp                               Bitfield
	Rotate                                                 uint32
}

// VarInfoSize is sizeof(struct fb_var_screeninfo): 40 __u32 fields on every architecture.
const VarInfoSize = 160

// ParseVarInfo decodes struct fb_var_screeninfo (little-endian, as on ARM and x86).
func ParseVarInfo(b []byte) (VarInfo, error) {
	if len(b) < VarInfoSize {
		return VarInfo{}, fmt.Errorf("fb_var_screeninfo: %d bytes", len(b))
	}
	u := func(i int) uint32 { return binary.LittleEndian.Uint32(b[i*4:]) }
	bf := func(i int) Bitfield { return Bitfield{Offset: u(i), Length: u(i + 1)} }
	return VarInfo{
		XRes: u(0), YRes: u(1), XResVirtual: u(2), YResVirtual: u(3), XOffset: u(4), YOffset: u(5),
		BitsPerPixel: u(6),
		// u(7) is grayscale; each bitfield is offset, length, msb_right.
		Red: bf(8), Green: bf(11), Blue: bf(14), Transp: bf(17),
		Rotate: u(34),
	}, nil
}

// FixInfo is the part of struct fb_fix_screeninfo the agent uses.
type FixInfo struct {
	ID         string
	SmemStart  uint64 // physical address of the framebuffer memory
	SmemLen    uint32
	LineLength uint32
}

// FixInfoSize is sizeof(struct fb_fix_screeninfo) for a pointer size (unsigned long fields).
func FixInfoSize(ptrSize int) int {
	if ptrSize == 8 {
		return 80
	}
	return 68
}

// ParseFixInfo decodes struct fb_fix_screeninfo. Its layout depends on sizeof(unsigned long):
// 4 on armv7, 8 on arm64/amd64.
func ParseFixInfo(b []byte, ptrSize int) (FixInfo, error) {
	if len(b) < FixInfoSize(ptrSize) {
		return FixInfo{}, fmt.Errorf("fb_fix_screeninfo: %d bytes", len(b))
	}
	id := b[:16]
	for i, c := range id {
		if c == 0 {
			id = id[:i]
			break
		}
	}
	// id[16], smem_start (ulong), smem_len, type, type_aux, visual, xpanstep, ypanstep,
	// ywrapstep (u16 each, then 2 bytes padding), line_length.
	var start uint64
	if ptrSize == 8 {
		start = binary.LittleEndian.Uint64(b[16:])
	} else {
		start = uint64(binary.LittleEndian.Uint32(b[16:]))
	}
	off := 16 + ptrSize
	smem := binary.LittleEndian.Uint32(b[off:])
	line := binary.LittleEndian.Uint32(b[off+4+4*3+2*3+2:])
	return FixInfo{ID: string(id), SmemStart: start, SmemLen: smem, LineLength: line}, nil
}

// Format describes the visible page of a framebuffer.
type Format struct {
	XRes, YRes  int // panel pixels
	BytesPerPix int
	LineLength  int
	R, G, B, A  Bitfield
	Rotation    geom.Rotation
}

func FormatFrom(v VarInfo, f FixInfo, rot geom.Rotation) (Format, error) {
	bpp := int(v.BitsPerPixel)
	if bpp != 16 && bpp != 24 && bpp != 32 {
		return Format{}, fmt.Errorf("unsupported %d bits per pixel", bpp)
	}
	line := int(f.LineLength)
	if line == 0 {
		line = int(v.XRes) * bpp / 8
	}
	return Format{
		XRes: int(v.XRes), YRes: int(v.YRes), BytesPerPix: bpp / 8, LineLength: line,
		R: v.Red, G: v.Green, B: v.Blue, A: v.Transp, Rotation: rot,
	}, nil
}

// LogicalSize is what the agent draws at: the panel size with the rotation undone.
func (f Format) LogicalSize() (int, int) { return f.Rotation.LogicalSize(f.XRes, f.YRes) }

// PageSize is the number of bytes Pack writes.
func (f Format) PageSize() int { return f.LineLength * f.YRes }

func scale(c uint8, bf Bitfield) uint32 {
	if bf.Length == 0 {
		return 0
	}
	v := uint32(c)
	if bf.Length < 8 {
		v >>= 8 - bf.Length
	} else if bf.Length > 8 {
		v = v<<(bf.Length-8) | v>>(16-bf.Length)
	}
	return v << bf.Offset
}

// Pack converts img (the logical size) into the panel's pixel format and rotation, writing
// f.PageSize() bytes to dst.
func (f Format) Pack(dst []byte, img image.Image) error {
	src := geom.ToRGBA(img)
	w, h := f.LogicalSize()
	if src.Rect.Dx() != w || src.Rect.Dy() != h {
		return fmt.Errorf("image is %dx%d, display is %dx%d", src.Rect.Dx(), src.Rect.Dy(), w, h)
	}
	if len(dst) < f.PageSize() {
		return fmt.Errorf("buffer is %d bytes, need %d", len(dst), f.PageSize())
	}
	stride := src.Stride
	fast32 := f.BytesPerPix == 4 && f.R.Length == 8 && f.G.Length == 8 && f.B.Length == 8 &&
		f.R.Offset%8 == 0 && f.G.Offset%8 == 0 && f.B.Offset%8 == 0 && (f.A.Length == 0 || f.A.Length == 8 && f.A.Offset%8 == 0)
	ro, gro, bo := int(f.R.Offset/8), int(f.G.Offset/8), int(f.B.Offset/8)
	ao := -1
	if f.A.Length == 8 {
		ao = int(f.A.Offset / 8)
	}
	alpha := scale(255, f.A)
	for py := 0; py < f.YRes; py++ {
		var idx, delta int
		switch f.Rotation {
		case 0:
			idx, delta = py*stride, 4
		case 90:
			idx, delta = (h-1)*stride+py*4, -stride
		case 180:
			idx, delta = (h-1-py)*stride+(w-1)*4, -4
		case 270:
			idx, delta = (w-1-py)*4, stride
		}
		row := dst[py*f.LineLength:]
		p := src.Pix
		switch {
		case fast32:
			for px := 0; px < f.XRes; px++ {
				d := row[px*4 : px*4+4]
				if ao < 0 {
					d[0], d[1], d[2], d[3] = 0, 0, 0, 0
				}
				d[ro], d[gro], d[bo] = p[idx], p[idx+1], p[idx+2]
				if ao >= 0 {
					d[ao] = 255
				}
				idx += delta
			}
		default:
			bpp := f.BytesPerPix
			for px := 0; px < f.XRes; px++ {
				v := scale(p[idx], f.R) | scale(p[idx+1], f.G) | scale(p[idx+2], f.B) | alpha
				d := row[px*bpp:]
				d[0] = byte(v)
				d[1] = byte(v >> 8)
				if bpp >= 3 {
					d[2] = byte(v >> 16)
				}
				if bpp == 4 {
					d[3] = byte(v >> 24)
				}
				idx += delta
			}
		}
	}
	return nil
}
