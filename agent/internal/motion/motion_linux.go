//go:build linux

package motion

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nathancoleman/frames/agent/internal/touch"
)

func readFloat(path string) (float64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
}

// Open finds an accelerometer: IIO sysfs first, then an evdev device with ABS_X/Y/Z and no
// touch. It returns nil, err if there is none.
func Open(ctx context.Context, axes AxisMap, logf func(string, ...any)) (Sensor, error) {
	if devs, _ := filepath.Glob("/sys/bus/iio/devices/*/in_accel_x_raw"); len(devs) > 0 {
		dir := filepath.Dir(devs[0])
		logf("accelerometer: IIO %s", dir)
		read := func() (Sample, error) {
			var v [3]float64
			for i, a := range []string{"x", "y", "z"} {
				f, err := readFloat(filepath.Join(dir, "in_accel_"+a+"_raw"))
				if err != nil {
					return Sample{}, err
				}
				v[i] = f
			}
			return Sample{v[0], v[1], v[2]}, nil
		}
		if _, err := read(); err == nil {
			return NewPoller(ctx, read, axes, logf), nil
		}
	}
	d, err := touch.Find(touch.Accelerometer, "")
	if err != nil {
		return nil, fmt.Errorf("no accelerometer: %w", err)
	}
	// Rockchip-style gsensor drivers only report while enabled.
	if sys, _ := filepath.Glob("/sys/class/input/" + filepath.Base(d.Path) + "/device/enable"); len(sys) > 0 {
		_ = os.WriteFile(sys[0], []byte("1"), 0)
	}
	logf("accelerometer: evdev %s %q", d.Path, d.Name)
	read := func() (Sample, error) {
		var v [3]float64
		for i, axis := range []int{touch.AbsX, touch.AbsY, touch.AbsZ} {
			x, err := d.AbsValue(axis)
			if err != nil {
				return Sample{}, err
			}
			v[i] = float64(x)
		}
		return Sample{v[0], v[1], v[2]}, nil
	}
	return NewPoller(ctx, read, axes, logf), nil
}
