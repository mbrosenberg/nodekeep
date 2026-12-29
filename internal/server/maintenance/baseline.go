package maintenance

import (
	"context"
	"log/slog"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// Baseline returns the controls of the host baseline with their latest states.
func (s *Service) Baseline(ctx context.Context) (telemetry.Baseline, error) {
	baseline, stored, err := s.baseline(ctx)
	if err != nil || stored == nil {
		return baseline, err
	}
	baseline.LastAppliedAt = stored.AppliedAt
	// Without its files or Ansible, the state of the host is unknown, whatever it was.
	if baseline.LastResult != nil || baseline.Runner.Status == telemetry.ToolUnavailable {
		return baseline, nil
	}
	baseline.LastCheckedAt = stored.CheckedAt
	known := map[string]telemetry.BaselineControl{}
	for _, control := range stored.Controls {
		known[control.ID] = control
	}
	controls := baseline.Controls
	for i := range controls {
		// The list may have changed since the last run.
		if control, ok := known[controls[i].ID]; ok {
			controls[i].Status, controls[i].Summary = control.Status, control.Summary
		}
	}
	baseline.SetControls(controls)
	if stored.Status == telemetry.OutcomeFailed && baseline.Runner.Status == telemetry.ToolReady {
		baseline.Runner = telemetry.ToolStatus{Status: telemetry.ToolDegraded, Message: "The last run failed: " + stored.Message}
	}
	return baseline, nil
}

// baseline returns what the agent knows, and the stored result. If the agent has a
// later one, for example because someone used nodekeepctl, it is stored first.
func (s *Service) baseline(ctx context.Context) (telemetry.Baseline, *store.BaselineResult, error) {
	baseline, err := s.source.Baseline(ctx)
	if err != nil {
		return telemetry.Baseline{}, nil, err
	}
	stored, err := s.store.LastBaseline(ctx)
	if err != nil {
		return telemetry.Baseline{}, nil, err
	}
	last := baseline.LastResult
	// The store keeps microseconds.
	if last == nil || (stored != nil && last.FinishedAt.UnixMicro() <= stored.FinishedAt.UnixMicro()) {
		return baseline, stored, nil
	}
	next := store.BaselineResult{
		AgentRunID: last.AgentRunID, FinishedAt: last.FinishedAt, Status: last.Status, Message: last.Message, CheckedAt: &last.FinishedAt, Controls: baseline.Controls,
	}
	if last.Applied && last.Status == telemetry.OutcomeSucceeded {
		next.AppliedAt = &last.FinishedAt
	} else if stored != nil {
		next.AppliedAt = stored.AppliedAt
	}
	if err := s.store.SaveBaseline(ctx, next); err != nil {
		slog.Error("cannot store the state of the host baseline", "error", err)
	}
	return baseline, &next, nil
}

// recordBaseline stores the result of a run. If the agent does not know it any
// more, the states of the controls stay as they were.
func (s *Service) recordBaseline(ctx context.Context, run runs.Run) error {
	baseline, stored, err := s.baseline(ctx)
	if err == nil && baseline.LastResult != nil && baseline.LastResult.AgentRunID == run.AgentRunID {
		return nil
	}
	if err != nil {
		if stored, err = s.store.LastBaseline(ctx); err != nil {
			return err
		}
	}
	lost := store.BaselineResult{}
	if stored != nil {
		lost = *stored
	}
	lost.AgentRunID, lost.FinishedAt = run.AgentRunID, *run.FinishedAt
	lost.Status, lost.Message = outcome(run)
	return s.store.SaveBaseline(ctx, lost)
}
