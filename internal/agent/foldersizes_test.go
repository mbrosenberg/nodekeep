package agent

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A folder that takes too long is complete for the next request, and holds no other one up after that.
func TestFolderSizes(t *testing.T) {
	var sizes folderSizes
	count := func(size uint64) func(context.Context) (uint64, error) {
		return func(ctx context.Context) (uint64, error) { return size, ctx.Err() }
	}
	ctx, cancel := context.WithCancel(t.Context())
	got, err := sizes.of(ctx, "/srv/2024", time.Minute, func(inner context.Context) (uint64, error) {
		cancel() // The user does not wait for it.
		return count(61)(inner)
	})
	if got != 61 || err != nil {
		t.Errorf("the folder has %d, %v", got, err)
	}
	if _, err := sizes.of(ctx, "/srv/2025", time.Minute, count(84)); !errors.Is(err, context.Canceled) {
		t.Errorf("nobody waits for the next folder: %v", err)
	}
	if _, ok := sizes.get("/srv/2025"); ok {
		t.Error("a folder that nobody has counted is known")
	}
	if got, err := sizes.of(ctx, "/srv/2024", time.Minute, count(0)); got != 61 || err != nil {
		t.Errorf("the next request gets %d, %v", got, err)
	}
	if got, err := sizes.of(t.Context(), "/srv/2025", 0, count(84)); got != 84 || err != nil {
		t.Errorf("the next folder has %d, %v", got, err)
	}
	time.Sleep(time.Millisecond)
	if got, err := sizes.of(t.Context(), "/srv/2025", 0, count(85)); got != 85 || err != nil {
		t.Errorf("later, it has %d, %v", got, err)
	}
}
