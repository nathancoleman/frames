//go:build linux

package display

import (
	"encoding/binary"
	"fmt"
	"os"
	"unsafe"
)

// Allwinner disp2 (A33/PF1007L, kernel 3.4): ioctl(fd, cmd, unsigned long ubuffer[4]).
const (
	dispLayerSetInfo = 0x42
	dispLayerGetInfo = 0x43
	// In this kernel's disp_layer_info: fb.size[0] width at 20, height at 24, fb.addr[0] at 28.
	// Verified on the PF1007L with a read-only GET_INFO before writing.
	sunxiWidthOff = 20
	sunxiAddrOff  = 28
)

// claimSunxiLayer points display layer 0 back at the framebuffer. SurfaceFlinger sets the layer
// to its own buffer through /dev/disp; once the framework is stopped that buffer is freed but the
// layer keeps scanning it, so the panel shows leftover memory while our fb0 drawing is off screen.
// It only writes when layer 0 already shows a buffer the size of the panel, so it leaves boards
// without /dev/disp, or with a different struct layout, alone.
func claimSunxiLayer(addr uint64, panelW, panelH int, logf func(string, ...any)) {
	f, err := os.OpenFile("/dev/disp", os.O_RDWR, 0)
	if err != nil {
		return // not an Allwinner disp2 board
	}
	defer f.Close()
	buf := make([]byte, 1024)
	ub := [4]uint32{0, 0, uint32(uintptr(unsafe.Pointer(&buf[0]))), 0} // screen 0, layer 0, &info
	if err := ioctlPtr(f, dispLayerGetInfo, unsafe.Pointer(&ub[0])); err != nil {
		logf("disp: GET_INFO: %v", err)
		return
	}
	w := binary.LittleEndian.Uint32(buf[sunxiWidthOff:])
	h := binary.LittleEndian.Uint32(buf[sunxiWidthOff+4:])
	cur := binary.LittleEndian.Uint32(buf[sunxiAddrOff:])
	if int(w) != panelW || int(h) != panelH {
		logf("disp: layer 0 is %dx%d, not the %dx%d panel; leaving it", w, h, panelW, panelH)
		return
	}
	if uint64(cur) == addr {
		return
	}
	binary.LittleEndian.PutUint32(buf[sunxiAddrOff:], uint32(addr))
	if err := ioctlPtr(f, dispLayerSetInfo, unsafe.Pointer(&ub[0])); err != nil {
		logf("disp: SET_INFO: %v", err)
		return
	}
	logf("disp: layer 0 %s -> framebuffer %#x", fmt.Sprintf("%#x", cur), addr)
}
