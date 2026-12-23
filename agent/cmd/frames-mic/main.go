//go:build linux

// frames-mic lists and sets the sound card's mixer controls and records from its capture
// device, printing the level every 100 ms. It talks to ALSA through ioctls, because the frames'
// Android builds have no tinycap or tinymix.
//
//	frames-mic controls             list the mixer controls and their values
//	frames-mic set NAME VALUE...    set a control (numbers, or an enum item's name)
//	frames-mic record [SECONDS]     record and print a level meter (default 10 s)
//
// Built for 32-bit ARM: the struct sizes below assume 4-byte longs and pointers.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const card = 0

func ioc(dir, typ, nr, size uintptr) uintptr { return dir<<30 | size<<16 | typ<<8 | nr }

const (
	iocNone  = 0
	iocWrite = 1
	iocRead  = 2
	iocRW    = 3
)

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// ---- mixer controls ----

type elemID struct {
	Numid     uint32
	Iface     int32
	Device    uint32
	Subdevice uint32
	Name      [44]byte
	Index     uint32
}

type elemList struct {
	Offset, Space, Used, Count uint32
	Pids                       uintptr
	_                          [50]byte
	_                          [2]byte // padding to 72
}

type elemInfo struct {
	ID     elemID
	Type   int32
	Access uint32
	Count  uint32
	Owner  int32
	Value  [128]byte // integer {min,max,step long} or enumerated {items, item, name[64], ...}
	Dimen  [8]byte
	_      [56]byte
}

type elemValue struct {
	ID       elemID
	Indirect uint32
	_        uint32    // the union is 8-byte aligned on ARM EABI
	Value    [512]byte // long[128] or uint32 item[128]
	Tstamp   [8]byte
	_        [120]byte
}

const (
	typeBoolean    = 1
	typeInteger    = 2
	typeEnumerated = 3
)

var (
	ctlElemList  = ioc(iocRW, 'U', 0x10, unsafe.Sizeof(elemList{}))
	ctlElemInfo  = ioc(iocRW, 'U', 0x11, unsafe.Sizeof(elemInfo{}))
	ctlElemRead  = ioc(iocRW, 'U', 0x12, unsafe.Sizeof(elemValue{}))
	ctlElemWrite = ioc(iocRW, 'U', 0x13, unsafe.Sizeof(elemValue{}))
)

type control struct {
	id    elemID
	info  elemInfo
	items []string
}

func cstr(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func (c control) name() string { return cstr(c.id.Name[:]) }

func openControl() (*os.File, []control, error) {
	f, err := os.OpenFile(fmt.Sprintf("/dev/snd/controlC%d", card), os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	var l elemList
	if err := ioctl(f.Fd(), ctlElemList, unsafe.Pointer(&l)); err != nil {
		return nil, nil, fmt.Errorf("ELEM_LIST: %w", err)
	}
	ids := make([]elemID, l.Count)
	l.Space = l.Count
	if l.Count > 0 {
		l.Pids = uintptr(unsafe.Pointer(&ids[0]))
	}
	if err := ioctl(f.Fd(), ctlElemList, unsafe.Pointer(&l)); err != nil {
		return nil, nil, fmt.Errorf("ELEM_LIST: %w", err)
	}
	var cs []control
	for _, id := range ids[:l.Used] {
		c := control{id: id}
		c.info.ID = id
		if err := ioctl(f.Fd(), ctlElemInfo, unsafe.Pointer(&c.info)); err != nil {
			return nil, nil, fmt.Errorf("ELEM_INFO %s: %w", c.name(), err)
		}
		if c.info.Type == typeEnumerated {
			n := binary.LittleEndian.Uint32(c.info.Value[0:])
			for i := uint32(0); i < n; i++ {
				info := elemInfo{ID: id}
				binary.LittleEndian.PutUint32(info.Value[4:], i)
				if err := ioctl(f.Fd(), ctlElemInfo, unsafe.Pointer(&info)); err != nil {
					return nil, nil, err
				}
				c.items = append(c.items, cstr(info.Value[8:72]))
			}
		}
		cs = append(cs, c)
	}
	return f, cs, nil
}

func readValues(f *os.File, c control) ([]int32, error) {
	v := elemValue{ID: c.id}
	if err := ioctl(f.Fd(), ctlElemRead, unsafe.Pointer(&v)); err != nil {
		return nil, err
	}
	out := make([]int32, c.info.Count)
	for i := range out {
		out[i] = int32(binary.LittleEndian.Uint32(v.Value[i*4:]))
	}
	return out, nil
}

func describe(f *os.File, c control) string {
	vals, err := readValues(f, c)
	if err != nil {
		return "read error: " + err.Error()
	}
	var parts []string
	for _, v := range vals {
		if c.info.Type == typeEnumerated && int(v) < len(c.items) {
			parts = append(parts, strconv.Quote(c.items[v]))
		} else {
			parts = append(parts, strconv.Itoa(int(v)))
		}
	}
	s := strings.Join(parts, " ")
	switch c.info.Type {
	case typeBoolean:
		s += "  (bool)"
	case typeInteger:
		lo := int32(binary.LittleEndian.Uint32(c.info.Value[0:]))
		hi := int32(binary.LittleEndian.Uint32(c.info.Value[4:]))
		s += fmt.Sprintf("  (%d..%d)", lo, hi)
	case typeEnumerated:
		s += "  [" + strings.Join(c.items, ", ") + "]"
	}
	return s
}

func listControls() error {
	f, cs, err := openControl()
	if err != nil {
		return err
	}
	defer f.Close()
	for _, c := range cs {
		fmt.Printf("%3d %-40s %s\n", c.id.Numid, strconv.Quote(c.name()), describe(f, c))
	}
	return nil
}

func setControl(name string, args []string) error {
	f, cs, err := openControl()
	if err != nil {
		return err
	}
	defer f.Close()
	for _, c := range cs {
		if c.name() != name {
			continue
		}
		v := elemValue{ID: c.id}
		for i := 0; i < int(c.info.Count); i++ {
			a := args[min(i, len(args)-1)]
			n, err := strconv.Atoi(a)
			if err != nil && c.info.Type == typeEnumerated {
				n = -1
				for j, it := range c.items {
					if it == a {
						n = j
					}
				}
				if n < 0 {
					return fmt.Errorf("%s has no item %q", name, a)
				}
			} else if err != nil {
				return err
			}
			binary.LittleEndian.PutUint32(v.Value[i*4:], uint32(int32(n)))
		}
		if err := ioctl(f.Fd(), ctlElemWrite, unsafe.Pointer(&v)); err != nil {
			return fmt.Errorf("ELEM_WRITE %s: %w", name, err)
		}
		fmt.Printf("%s = %s\n", name, describe(f, c))
		return nil
	}
	return fmt.Errorf("no control named %q", name)
}

// ---- capture ----

type interval struct {
	Min, Max uint32
	Flags    uint32 // openmin:1 openmax:1 integer:1 empty:1
}

type hwParams struct {
	Flags     uint32
	Masks     [3][8]uint32
	Mres      [5][8]uint32
	Intervals [12]interval
	Ires      [9]interval
	Rmask     uint32
	Cmask     uint32
	Info      uint32
	Msbits    uint32
	RateNum   uint32
	RateDen   uint32
	FifoSize  uint32
	_         [64]byte
}

type xferi struct {
	Result int32
	Buf    uintptr
	Frames uint32
}

const (
	paramAccess      = 0
	paramFormat      = 1
	paramSubformat   = 2
	paramFirstIntvl  = 8
	paramChannels    = 10
	paramRate        = 11
	paramPeriodSize  = 13
	paramPeriods     = 15
	accessRWInterlvd = 3
	formatS16LE      = 2
)

var (
	pcmHwParams = ioc(iocRW, 'A', 0x11, unsafe.Sizeof(hwParams{}))
	pcmPrepare  = ioc(iocNone, 'A', 0x40, 0)
	pcmReadi    = ioc(iocRead, 'A', 0x51, unsafe.Sizeof(xferi{}))
	pcmDrop     = ioc(iocNone, 'A', 0x43, 0)
)

func setInterval(p *hwParams, param int, lo, hi uint32) {
	iv := &p.Intervals[param-paramFirstIntvl]
	iv.Min, iv.Max, iv.Flags = lo, hi, 1<<2 // integer
}

func record(seconds float64) error {
	f, err := os.OpenFile(fmt.Sprintf("/dev/snd/pcmC%dD0c", card), os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var p hwParams
	for i := range p.Masks {
		for j := range p.Masks[i] {
			p.Masks[i][j] = ^uint32(0)
		}
	}
	for i := range p.Intervals {
		p.Intervals[i] = interval{Min: 0, Max: ^uint32(0)}
	}
	p.Rmask = ^uint32(0)
	p.Masks[paramAccess] = [8]uint32{1 << accessRWInterlvd}
	p.Masks[paramFormat] = [8]uint32{1 << formatS16LE}
	setInterval(&p, paramChannels, 1, 2)
	setInterval(&p, paramRate, 16000, 48000)
	setInterval(&p, paramPeriodSize, 256, 4096)
	setInterval(&p, paramPeriods, 2, 8)
	if err := ioctl(f.Fd(), pcmHwParams, unsafe.Pointer(&p)); err != nil {
		return fmt.Errorf("HW_PARAMS: %w", err)
	}
	ch := p.Intervals[paramChannels-paramFirstIntvl].Min
	rate := p.Intervals[paramRate-paramFirstIntvl].Min
	fmt.Printf("capturing %d ch, %d Hz, S16_LE\n", ch, rate)
	if err := ioctl(f.Fd(), pcmPrepare, nil); err != nil {
		return fmt.Errorf("PREPARE: %w", err)
	}
	defer ioctl(f.Fd(), pcmDrop, nil)

	window := int(rate / 10) // 100 ms
	buf := make([]int16, window*int(ch))
	start := time.Now()
	for time.Since(start).Seconds() < seconds {
		x := xferi{Buf: uintptr(unsafe.Pointer(&buf[0])), Frames: uint32(window)}
		if err := ioctl(f.Fd(), pcmReadi, unsafe.Pointer(&x)); err != nil {
			if err == syscall.EPIPE { // overrun: prepare and carry on
				ioctl(f.Fd(), pcmPrepare, nil)
				continue
			}
			return fmt.Errorf("READI: %w", err)
		}
		n := int(x.Result) * int(ch)
		var sum float64
		var peak int
		for _, s := range buf[:n] {
			v := float64(s)
			sum += v * v
			if a := int(math.Abs(v)); a > peak {
				peak = a
			}
		}
		rms := math.Sqrt(sum / float64(max(n, 1)))
		db := 20 * math.Log10(math.Max(rms, 1)/32768)
		bar := int((db + 90) / 2)
		fmt.Printf("%5.1fs rms %6.1f dBFS peak %5d %s\n", time.Since(start).Seconds(), db, peak,
			strings.Repeat("#", max(bar, 0)))
	}
	return nil
}

func main() {
	var err error
	args := os.Args[1:]
	switch {
	case len(args) >= 1 && args[0] == "controls":
		err = listControls()
	case len(args) >= 3 && args[0] == "set":
		err = setControl(args[1], args[2:])
	case len(args) >= 1 && args[0] == "record":
		secs := 10.0
		if len(args) > 1 {
			secs, err = strconv.ParseFloat(args[1], 64)
		}
		if err == nil {
			err = record(secs)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: frames-mic controls | set NAME VALUE... | record [SECONDS]")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "frames-mic:", err)
		os.Exit(1)
	}
}
