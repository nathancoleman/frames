//go:build linux

package display

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/nathancoleman/frames/agent/internal/geom"
)

const (
	fbioGetVScreenInfo = 0x4600
	fbioGetFScreenInfo = 0x4602
	fbioPanDisplay     = 0x4606
	fbioBlank          = 0x4611
	fbBlankUnblank     = 0
	fbBlankPowerdown   = 4
)

// Framebuffer draws to a Linux fbdev such as /dev/graphics/fb0 (Android) or /dev/fb0.
type Framebuffer struct {
	mu        sync.Mutex
	f         *os.File
	varInfo   []byte
	v         VarInfo
	format    Format
	offset    int64
	buf       []byte
	mem       []byte // mmap of the framebuffer; nil falls back to write()
	backlight []backlight
	level     int // brightness, 10-100 percent
	powered   bool
	log       func(string, ...any)
}

type backlight struct {
	path string
	on   string // full brightness (max_brightness, or 255)
}

// OpenFramebuffer opens path and reads its geometry. rot turns the logical image onto the
// panel (the RK3126 panel is 800×1280 mounted landscape).
func OpenFramebuffer(path string, rot geom.Rotation, logf func(string, ...any)) (*Framebuffer, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	vb := make([]byte, VarInfoSize)
	if err := ioctlPtr(f, fbioGetVScreenInfo, unsafe.Pointer(&vb[0])); err != nil {
		f.Close()
		return nil, fmt.Errorf("FBIOGET_VSCREENINFO: %w", err)
	}
	ptr := int(unsafe.Sizeof(uintptr(0)))
	fb := make([]byte, FixInfoSize(ptr)+16)
	if err := ioctlPtr(f, fbioGetFScreenInfo, unsafe.Pointer(&fb[0])); err != nil {
		f.Close()
		return nil, fmt.Errorf("FBIOGET_FSCREENINFO: %w", err)
	}
	v, err := ParseVarInfo(vb)
	if err != nil {
		f.Close()
		return nil, err
	}
	fix, err := ParseFixInfo(fb, ptr)
	if err != nil {
		f.Close()
		return nil, err
	}
	format, err := FormatFrom(v, fix, rot)
	if err != nil {
		f.Close()
		return nil, err
	}
	d := &Framebuffer{f: f, varInfo: vb, v: v, format: format, log: logf, level: 100}
	// Draw on the page that is showing now; with surfaceflinger stopped nothing flips pages.
	d.offset = int64(v.YOffset)*int64(format.LineLength) + int64(v.XOffset)*int64(format.BytesPerPix)
	if end := d.offset + int64(format.PageSize()); fix.SmemLen > 0 && end > int64(fix.SmemLen) {
		d.offset = 0
	}
	d.buf = make([]byte, format.PageSize())
	// mmap the framebuffer and draw into it directly. On sunxi (and others) a write() lands in
	// the page cache but the display controller scans physical DRAM, so written pixels never
	// appear (the panel shows uninitialized memory). MAP_SHARED maps the scanout memory itself,
	// so writes are coherent with what the panel reads.
	mapLen := int(fix.SmemLen)
	if min := int(d.offset) + format.PageSize(); mapLen < min {
		mapLen = min
	}
	if mem, err := unix.Mmap(int(f.Fd()), 0, mapLen, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED); err == nil {
		d.mem = mem
	} else {
		logf("framebuffer: mmap failed (%v); falling back to write()", err)
	}
	// On Allwinner boards the display layer may still be on SurfaceFlinger's freed buffer.
	if fix.SmemStart != 0 {
		claimSunxiLayer(fix.SmemStart+uint64(d.offset), int(v.XRes), int(v.YRes), logf)
	}
	matches, _ := filepath.Glob("/sys/class/backlight/*/brightness")
	for _, m := range matches {
		on := "255"
		if max, err := os.ReadFile(filepath.Join(filepath.Dir(m), "max_brightness")); err == nil {
			on = strings.TrimSpace(string(max))
		}
		d.backlight = append(d.backlight, backlight{path: m, on: on})
	}
	// Allwinner/sunxi boards (e.g. the PF1007L) have no /sys/class/backlight; the disp driver
	// exposes the backlight level at /sys/class/disp/disp/attr/lcdbl (0–255). Android's
	// auto-brightness may have left it near zero, so we must drive it ourselves.
	if len(d.backlight) == 0 {
		const sunxi = "/sys/class/disp/disp/attr/lcdbl"
		if _, err := os.Stat(sunxi); err == nil {
			d.backlight = append(d.backlight, backlight{path: sunxi, on: "255"})
		}
	}
	logf("framebuffer %s %q: %dx%d (virtual %dx%d, offset %d,%d) %d bpp, line %d, R%d/%d G%d/%d B%d/%d A%d/%d, rotate %d -> logical %dx%d",
		path, fix.ID, v.XRes, v.YRes, v.XResVirtual, v.YResVirtual, v.XOffset, v.YOffset, v.BitsPerPixel, fix.LineLength,
		v.Red.Offset, v.Red.Length, v.Green.Offset, v.Green.Length, v.Blue.Offset, v.Blue.Length, v.Transp.Offset, v.Transp.Length,
		rot, d.Width(), d.Height())
	return d, nil
}

func ioctlPtr(f *os.File, req uint, p unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), uintptr(req), uintptr(p))
	if errno != 0 {
		return errno
	}
	return nil
}

func (d *Framebuffer) Width() int  { w, _ := d.format.LogicalSize(); return w }
func (d *Framebuffer) Height() int { _, h := d.format.LogicalSize(); return h }

func (d *Framebuffer) Size() (int, int) { return d.format.LogicalSize() }

func (d *Framebuffer) Show(img image.Image) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.format.Pack(d.buf, img); err != nil {
		return err
	}
	if d.mem != nil {
		copy(d.mem[d.offset:], d.buf)
	} else if _, err := d.f.WriteAt(d.buf, d.offset); err != nil {
		return err
	}
	// Some drivers (sunxi among them) only scan out after a pan; harmless elsewhere.
	_ = ioctlPtr(d.f, fbioPanDisplay, unsafe.Pointer(&d.varInfo[0]))
	return nil
}

func (d *Framebuffer) SetPower(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	mode := fbBlankPowerdown
	if on {
		mode = fbBlankUnblank
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, d.f.Fd(), fbioBlank, uintptr(mode))
	// FBIOBLANK doesn't switch the backlight off on every board, so do that too.
	d.powered = on
	d.writeBacklight()
	if errno != 0 {
		return fmt.Errorf("FBIOBLANK: %w", errno)
	}
	return nil
}

// SetBrightness sets the backlight to pct percent of full (10-100) while the screen is on.
func (d *Framebuffer) SetBrightness(pct int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.level = min(100, max(10, pct))
	if d.powered {
		d.writeBacklight()
	}
	return nil
}

func (d *Framebuffer) writeBacklight() {
	for _, b := range d.backlight {
		val := "0"
		if d.powered {
			full, err := strconv.Atoi(b.on)
			if err != nil || full <= 0 {
				full = 255
			}
			val = strconv.Itoa(max(1, full*d.level/100))
		}
		_ = os.WriteFile(b.path, []byte(val), 0)
	}
}

func (d *Framebuffer) Close() error {
	if d.mem != nil {
		_ = unix.Munmap(d.mem)
		d.mem = nil
	}
	return d.f.Close()
}

// PanelSize is the framebuffer's own resolution, before rotation.
func (d *Framebuffer) PanelSize() (int, int) { return d.format.XRes, d.format.YRes }
