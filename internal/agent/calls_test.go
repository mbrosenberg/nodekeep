package agent

import (
	"context"
	"testing"
	"time"
)

func TestCalls(t *testing.T) {
	var calls calls
	mine, done := calls.begin(t.Context(), "mine")
	defer done()
	other, doneToo := calls.begin(t.Context(), "other")
	defer doneToo()
	calls.end([]string{"mine", "nobody"})
	if context.Cause(mine) != errSignIn || other.Err() != nil { //nolint:errorlint // It is this very error.
		t.Errorf("mine = %v, other = %v", context.Cause(mine), other.Err())
	}
	// This one had looked at its session just before it ended.
	late, doneLate := calls.begin(t.Context(), "mine")
	doneLate()
	if context.Cause(late) != errSignIn { //nolint:errorlint // It is this very error.
		t.Errorf("a late call = %v", context.Cause(late))
	}
	calls.ended["mine"] = time.Now().Add(-2 * endedTime)
	calls.end(nil)
	if len(calls.ended) != 1 || len(calls.open) != 2 {
		t.Errorf("%d sessions and %d calls are left", len(calls.ended), len(calls.open))
	}
}
