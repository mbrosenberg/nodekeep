// Package runstest helps to test what performs runs.
package runstest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// Finished waits until a run has ended, and returns it with its log. It takes the
// results of the function that started the run.
func Finished(t *testing.T, tracker *runs.Tracker, run runs.Run, err error) (runs.Run, string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); run.Status == runs.StatusRunning; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run does not end")
		}
		if run, err = tracker.Get(run.ID); err != nil {
			t.Fatal(err)
		}
	}
	lines, err := tracker.Logs(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	for _, line := range lines {
		fmt.Fprintf(&log, "%s %s\n", line.Level, line.Message)
	}
	return run, log.String()
}
