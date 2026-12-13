//go:build !linux

package motion

import (
	"context"
	"errors"
)

func Open(ctx context.Context, axes AxisMap, logf func(string, ...any)) (Sensor, error) {
	return nil, errors.New("no accelerometer support on this OS")
}
