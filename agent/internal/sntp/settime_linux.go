//go:build linux

package sntp

import (
	"time"

	"golang.org/x/sys/unix"
)

// SetClock steps the system clock by offset (needs root).
func SetClock(offset time.Duration) error {
	tv := unix.NsecToTimeval(time.Now().Add(offset).UnixNano())
	return unix.Settimeofday(&tv)
}
