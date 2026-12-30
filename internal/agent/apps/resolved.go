package apps

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
)

const (
	// maxResolutions bounds how many files are remembered.
	maxResolutions = 8
	// resolutionLifetime is short, because the result contains secrets.
	resolutionLifetime = 5 * time.Minute
)

// resolutions remember what Compose has made of the last files. Starting it takes a
// Raspberry Pi a second, and pages and plans ask for the same file several times.
type resolutions struct {
	// turn has a token while Compose does not run. One at a time is enough.
	turn chan struct{}
	list []resolution
}

type resolution struct {
	stack compose.Stack
	data  []byte
	made  time.Time
}

func newResolutions() resolutions {
	turn := make(chan struct{}, 1)
	turn <- struct{}{}
	return resolutions{turn: turn}
}

func (r *resolutions) of(ctx context.Context, c *compose.Compose, stack compose.Stack) ([]byte, error) {
	select {
	case <-r.turn:
		defer func() { r.turn <- struct{}{} }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	now := time.Now()
	r.list = slices.DeleteFunc(r.list, func(old resolution) bool { return now.Sub(old.made) > resolutionLifetime })
	if i := slices.IndexFunc(r.list, func(old resolution) bool { return reflect.DeepEqual(old.stack, stack) }); i >= 0 {
		return r.list[i].data, nil
	}
	data, err := c.Resolve(ctx, stack)
	if err != nil {
		return nil, err
	}
	if len(r.list) == maxResolutions {
		r.list = slices.Delete(r.list, 0, 1)
	}
	r.list = append(r.list, resolution{stack, data, now})
	return data, nil
}
