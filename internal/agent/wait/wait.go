// Package wait lets a program stand still for a while.
package wait

import (
	"context"
	"time"
)

// For waits, and returns the error of the context if that ends before.
func For(ctx context.Context, duration time.Duration) error {
	select {
	case <-time.After(duration):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
