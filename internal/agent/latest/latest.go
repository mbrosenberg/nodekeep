// Package latest keeps the results of checks that take too long to repeat for
// each request.
package latest

import (
	"context"
	"sync"
	"time"
)

const (
	// retryAfter is when a check that failed is repeated.
	retryAfter = 30 * time.Second
	// patience is how long Get waits for a check. The server waits only a little
	// longer for an answer.
	patience = 5 * time.Second
)

// Check returns a new result, and whether it succeeded. A check that fails can
// keep parts of the previous result.
type Check[T any] func(ctx context.Context, previous T) (result T, ok bool)

// Value is the latest result of a check. It is safe for concurrent use.
type Value[T any] struct {
	check   Check[T]
	maxAge  time.Duration
	timeout time.Duration

	mu     sync.Mutex
	result T
	// due is when the next check is necessary.
	due time.Time
	// known tells whether there is a result.
	known bool
	// checking is closed when the current check ends. It is nil if there is none.
	checking chan struct{}
	// outdated tells that the current check may have missed a change.
	outdated bool
}

// New returns a value without a result. Results are used for maxAge, and a check
// may take as long as timeout.
func New[T any](maxAge, timeout time.Duration, check Check[T]) *Value[T] {
	return &Value[T]{check: check, maxAge: maxAge, timeout: timeout}
}

// Get returns the latest result. If it is too old, Get starts a check and waits
// for a while. A slow check continues in the background, and Get returns the old
// result, or false if there is none yet.
func (v *Value[T]) Get(ctx context.Context) (T, bool) {
	v.mu.Lock()
	if v.checking == nil && time.Now().Before(v.due) {
		defer v.mu.Unlock()
		return v.result, true
	}
	if v.checking == nil {
		v.start()
	}
	checking := v.checking
	v.mu.Unlock()

	select {
	case <-checking:
	case <-time.After(patience):
	case <-ctx.Done():
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.result, v.known
}

// start begins a check. The caller holds the lock.
func (v *Value[T]) start() {
	done, previous := make(chan struct{}), v.result
	v.checking, v.outdated = done, false
	go func() {
		// Not the context of a request, because other requests wait as well.
		ctx, cancel := context.WithTimeout(context.Background(), v.timeout)
		defer cancel()
		result, ok := v.check(ctx, previous)

		v.mu.Lock()
		defer v.mu.Unlock()
		v.result, v.known, v.checking = result, true, nil
		switch {
		case v.outdated:
			v.due = time.Time{}
		case ok:
			v.due = time.Now().Add(v.maxAge)
		default:
			v.due = time.Now().Add(min(retryAfter, v.maxAge))
		}
		close(done)
	}()
}

// Invalidate makes the next Get start a check, because something has changed.
func (v *Value[T]) Invalidate() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.due, v.outdated = time.Time{}, true
}
