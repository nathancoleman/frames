//go:build !linux

package touch

import (
	"context"
	"errors"
)

// OpenTouch needs Linux evdev; on other systems use the preview display's pointer.
func OpenTouch(ctx context.Context, path string, m Mapper, logf func(string, ...any)) (<-chan Contact, error) {
	return nil, errors.New("evdev touch needs Linux")
}
