package latest

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

// counter returns a value that counts its checks, which take some time.
func counter(took *time.Duration, ok bool) *Value[int] {
	return New(time.Minute, time.Hour, func(_ context.Context, previous int) (int, bool) {
		time.Sleep(*took)
		return previous + 1, ok
	})
}

func expect(t *testing.T, v *Value[int], want int) {
	t.Helper()
	if got, known := v.Get(t.Context()); got != want || !known {
		t.Errorf("Get() = %d, %t, want %d", got, known, want)
	}
}

func TestGetSharesChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		took := time.Second
		v := counter(&took, true)
		for range 3 {
			go expect(t, v, 1)
		}
		expect(t, v, 1)
		time.Sleep(59 * time.Second)
		expect(t, v, 1)
		time.Sleep(2 * time.Second)

		// The old result is better than a long wait.
		took = 10 * time.Second
		start := time.Now()
		expect(t, v, 1)
		if waited := time.Since(start); waited != patience {
			t.Errorf("waited %s for a slow check, want %s", waited, patience)
		}
		time.Sleep(10 * time.Second)
		expect(t, v, 2)
	})
}

func TestFailedChecksAreRepeatedSooner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		took := time.Second
		v := counter(&took, false)
		expect(t, v, 1)
		time.Sleep(retryAfter - time.Second)
		expect(t, v, 1)
		time.Sleep(time.Second)
		expect(t, v, 2)
	})
}

func TestInvalidate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		took := 2 * time.Second
		v := counter(&took, true)
		expect(t, v, 1)
		v.Invalidate()
		expect(t, v, 2)

		// A check that is already in progress may have missed the change.
		v.Invalidate()
		go v.Get(t.Context())
		time.Sleep(time.Second)
		v.Invalidate()
		expect(t, v, 3)
		expect(t, v, 4)
	})
}

func TestGetWithoutResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		took := 12 * time.Second
		v := counter(&took, true)
		if _, known := v.Get(t.Context()); known {
			t.Error("Get() reports a result that does not exist")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		start := time.Now()
		if _, known := v.Get(ctx); known || time.Since(start) != 0 {
			t.Error("Get() waits after the caller has left")
		}
		time.Sleep(patience)
		expect(t, v, 1)
	})
}
