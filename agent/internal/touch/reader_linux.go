//go:build linux

package touch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Device is an opened evdev node.
type Device struct {
	Path string
	Name string
	Kind DeviceKind
	f    *os.File
}

func ioctl(fd uintptr, req uintptr, p unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, req, uintptr(p))
	if errno != 0 {
		return errno
	}
	return nil
}

// OpenDevice opens an evdev node and classifies it.
func OpenDevice(path string) (*Device, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fd := f.Fd()
	name := make([]byte, 256)
	_ = ioctl(fd, eviocgname(uintptr(len(name))), unsafe.Pointer(&name[0]))
	abs := make([]byte, 0x40/8)
	key := make([]byte, 0x300/8)
	_ = ioctl(fd, eviocgbit(EvAbs, uintptr(len(abs))), unsafe.Pointer(&abs[0]))
	_ = ioctl(fd, eviocgbit(EvKey, uintptr(len(key))), unsafe.Pointer(&key[0]))
	return &Device{Path: path, Name: strings.TrimRight(string(name), "\x00"), Kind: Classify(abs, key), f: f}, nil
}

// AbsRange reads EVIOCGABS for an axis.
func (d *Device) AbsRange(axis int) (AbsRange, error) {
	var info [6]int32
	if err := ioctl(d.f.Fd(), eviocgabs(uintptr(axis)), unsafe.Pointer(&info[0])); err != nil {
		return AbsRange{}, err
	}
	return AbsRange{Min: info[1], Max: info[2]}, nil
}

// AbsValue reads the current value of an axis.
func (d *Device) AbsValue(axis int) (int32, error) {
	var info [6]int32
	if err := ioctl(d.f.Fd(), eviocgabs(uintptr(axis)), unsafe.Pointer(&info[0])); err != nil {
		return 0, err
	}
	return info[0], nil
}

func (d *Device) Close() error { return d.f.Close() }

// Find opens every /dev/input/event* and returns the first device of the kind. path, if
// set, is used instead of searching.
func Find(kind DeviceKind, path string) (*Device, error) {
	if path != "" {
		d, err := OpenDevice(path)
		if err != nil {
			return nil, err
		}
		return d, nil
	}
	paths, _ := filepath.Glob("/dev/input/event*")
	for _, p := range paths {
		d, err := OpenDevice(p)
		if err != nil {
			continue
		}
		if d.Kind == kind {
			return d, nil
		}
		d.Close()
	}
	return nil, fmt.Errorf("no %s under /dev/input", map[DeviceKind]string{Touchscreen: "touchscreen", Accelerometer: "accelerometer"}[kind])
}

// eventSize is sizeof(struct input_event) for this process's ABI.
var eventSize = EventSize(int(unsafe.Sizeof(uintptr(0))))

// ReadEvents reads input events until ctx ends or the device fails, calling fn for each.
func (d *Device) ReadEvents(ctx context.Context, fn func(InputEvent)) error {
	go func() {
		<-ctx.Done()
		d.f.Close()
	}()
	buf := make([]byte, eventSize*64)
	for {
		n, err := d.f.Read(buf)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		evs, err := ParseEvents(buf[:n-n%eventSize], eventSize)
		if err != nil {
			return err
		}
		for _, e := range evs {
			fn(e)
		}
	}
}

// OpenTouch finds the touchscreen and returns a channel of contacts in display coordinates.
// m's X, Y ranges are filled from the device.
func OpenTouch(ctx context.Context, path string, m Mapper, logf func(string, ...any)) (<-chan Contact, error) {
	d, err := Find(Touchscreen, path)
	if err != nil {
		return nil, err
	}
	xr, err1 := d.AbsRange(AbsMTPositionX)
	yr, err2 := d.AbsRange(AbsMTPositionY)
	if err1 != nil || err2 != nil || xr.Max <= xr.Min {
		xr, _ = d.AbsRange(AbsX)
		yr, _ = d.AbsRange(AbsY)
	}
	m.X, m.Y = xr, yr
	logf("touch %s %q: x %d..%d y %d..%d -> panel %dx%d rotate %d swap %v", d.Path, d.Name, xr.Min, xr.Max, yr.Min, yr.Max, m.PanelW, m.PanelH, m.Rotation, m.SwapXY)
	out := make(chan Contact, 16)
	go func() {
		defer close(out)
		dec := NewDecoder()
		err := d.ReadEvents(ctx, func(e InputEvent) {
			if rc, ok := dec.Feed(e); ok {
				x, y := m.Map(rc.X, rc.Y)
				select {
				case out <- Contact{Down: rc.Down, X: x, Y: y, Time: time.Now()}:
				default:
				}
			}
		})
		if err != nil && ctx.Err() == nil {
			logf("touch: %v", err)
		}
	}()
	return out, nil
}
