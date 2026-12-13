//go:build !linux

package sntp

import (
	"errors"
	"time"
)

// SetClock never touches the clock off Linux (development Macs keep their own time).
func SetClock(offset time.Duration) error {
	return errors.New("not setting the clock on this OS")
}
