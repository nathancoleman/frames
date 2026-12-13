package touch

// ioctl request numbers from linux/input.h, computed like the _IOC macros.
const (
	iocRead = 2
)

func ioc(dir, typ, nr, size uintptr) uintptr { return dir<<30 | size<<16 | typ<<8 | nr }

// EVIOCGNAME(len)
func eviocgname(n uintptr) uintptr { return ioc(iocRead, 'E', 0x06, n) }

// EVIOCGBIT(ev, len)
func eviocgbit(ev, n uintptr) uintptr { return ioc(iocRead, 'E', 0x20+ev, n) }

// EVIOCGABS(abs): struct input_absinfo is six __s32.
func eviocgabs(abs uintptr) uintptr { return ioc(iocRead, 'E', 0x40+abs, 24) }

// DeviceKind classifies an input device from its capability bits.
type DeviceKind int

const (
	Other DeviceKind = iota
	Touchscreen
	Accelerometer
)

// Classify decides what a device is from its EV_ABS and EV_KEY bitmaps.
func Classify(absBits, keyBits []byte) DeviceKind {
	has := func(bits []byte, code int) bool {
		return code/8 < len(bits) && bits[code/8]&(1<<(code%8)) != 0
	}
	if has(absBits, AbsMTPositionX) && has(absBits, AbsMTPositionY) {
		return Touchscreen
	}
	if has(absBits, AbsX) && has(absBits, AbsY) {
		if has(keyBits, BtnTouch) {
			return Touchscreen
		}
		if has(absBits, AbsZ) {
			return Accelerometer
		}
	}
	return Other
}
