package store

import (
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

func TestBaseline(t *testing.T) {
	store, err := Open(t.Context(), Memory)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if result, err := store.LastBaseline(t.Context()); result != nil || err != nil {
		t.Errorf("LastBaseline() of an empty store = %+v, %v", result, err)
	}

	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	first := BaselineResult{
		AgentRunID: "run-1", FinishedAt: at, Status: telemetry.OutcomeSucceeded, CheckedAt: &at,
		Controls: []telemetry.BaselineControl{{ID: "a", Status: telemetry.BaselinePass, Summary: "Fine."}, {ID: "b", Status: telemetry.BaselineDrifted, Summary: "Differs."}},
	}
	if err := store.SaveBaseline(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	result, err := store.LastBaseline(t.Context())
	if err != nil || result.AgentRunID != "run-1" || !result.FinishedAt.Equal(at) || !result.CheckedAt.Equal(at) || result.AppliedAt != nil || len(result.Controls) != 2 || result.Controls[1] != first.Controls[1] {
		t.Errorf("LastBaseline() = %+v, %v", result, err)
	}

	earlier, later := at.Add(-time.Minute), at.Add(time.Minute)
	for _, next := range []BaselineResult{
		{AgentRunID: "run-2", FinishedAt: later, Status: telemetry.OutcomeFailed, Message: "It failed.", AppliedAt: &at},
		{AgentRunID: "run-0", FinishedAt: earlier, Status: telemetry.OutcomeSucceeded},
	} {
		if err := store.SaveBaseline(t.Context(), next); err != nil {
			t.Fatal(err)
		}
	}
	if result, err := store.LastBaseline(t.Context()); err != nil || result.AgentRunID != "run-2" || result.Message != "It failed." || result.CheckedAt != nil || !result.AppliedAt.Equal(at) || len(result.Controls) != 0 {
		t.Errorf("LastBaseline() = %+v, %v; want the latest result only", result, err)
	}

	invalid := first
	invalid.FinishedAt, invalid.Controls = later.Add(time.Minute), []telemetry.BaselineControl{{ID: "a", Status: "other"}}
	if err := store.SaveBaseline(t.Context(), invalid); err == nil {
		t.Error("SaveBaseline() accepts an unknown status")
	}
}
