package maintenance

import (
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// known returns a baseline as the agent describes it. Without a status, it has
// examined nothing since its start.
func known(status string, last *telemetry.BaselineResult) telemetry.Baseline {
	baseline := telemetry.Baseline{Playbook: "site.yml", Runner: telemetry.ToolStatus{Status: telemetry.ToolReady}, LastResult: last}
	control := telemetry.BaselineControl{ID: "ssh-root-login", Name: "SSH root login disabled", Category: "Access", Status: telemetry.BaselineUnknown, Summary: "Not checked yet."}
	if status != "" {
		control.Status, control.Summary = status, "It is "+status+"."
	}
	baseline.SetControls([]telemetry.BaselineControl{control})
	if last != nil {
		baseline.LastCheckedAt = &last.FinishedAt
	}
	return baseline
}

func result(id string, at time.Time, applied bool, status string) *telemetry.BaselineResult {
	return &telemetry.BaselineResult{AgentRunID: id, FinishedAt: at, Applied: applied, Status: status}
}

func TestBaselineSurvivesRestartOfAgent(t *testing.T) {
	s, agent := newService(t)
	agent.baseline = known("", nil)
	if baseline, err := s.Baseline(t.Context()); err != nil || baseline.Status != telemetry.BaselineUnknown || baseline.LastCheckedAt != nil || baseline.LastAppliedAt != nil {
		t.Errorf("Baseline() before the first check = %+v, %v", baseline, err)
	}

	agent.baseline = known(telemetry.BaselinePass, result("agent-0", now.Add(-time.Hour), true, telemetry.OutcomeSucceeded))
	apply := ended(runs.KindBaselineApply, runs.StatusSucceeded, "1 of 1 control passes")
	apply.AgentRunID = "agent-0"
	s.Record(t.Context(), apply)
	agent.baseline = known(telemetry.BaselineDrifted, result("agent-1", now, false, telemetry.OutcomeSucceeded))
	s.Record(t.Context(), ended(runs.KindBaselineCheck, runs.StatusSucceeded, "0 of 1 control passes, 1 drifted"))

	agent.baseline = known("", nil)
	baseline, err := s.Baseline(t.Context())
	if err != nil || baseline.Status != telemetry.BaselineDrifted || baseline.LastCheckedAt == nil || !baseline.LastCheckedAt.Equal(now) ||
		baseline.LastAppliedAt == nil || !baseline.LastAppliedAt.Equal(now.Add(-time.Hour)) || baseline.Runner.Status != telemetry.ToolReady {
		t.Errorf("Baseline() after a restart of the agent = %+v, %v", baseline, err)
	}
	if control := baseline.Controls[0]; control.Summary != "It is drifted." || control.Name != "SSH root login disabled" {
		t.Errorf("control = %+v", control)
	}

	// Controls that were added since then are unknown.
	agent.baseline.SetControls([]telemetry.BaselineControl{{ID: "new", Status: telemetry.BaselineUnknown}})
	if baseline, err := s.Baseline(t.Context()); err != nil || baseline.Status != telemetry.BaselineUnknown {
		t.Errorf("Baseline() with a new control = %+v, %v", baseline, err)
	}
	// Nothing is known without Ansible.
	agent.baseline = known("", nil)
	agent.baseline.Runner = telemetry.ToolStatus{Status: telemetry.ToolUnavailable, Message: "Ansible is not installed."}
	if baseline, err := s.Baseline(t.Context()); err != nil || baseline.Status != telemetry.BaselineUnknown || baseline.LastCheckedAt != nil || baseline.LastAppliedAt == nil {
		t.Errorf("Baseline() without Ansible = %+v, %v", baseline, err)
	}
}

// TestCheckByOthers checks a run that the server has not started.
func TestCheckByOthers(t *testing.T) {
	s, agent := newService(t)
	agent.baseline = known(telemetry.BaselinePass, result("agent-7", now.Add(500*time.Nanosecond), false, telemetry.OutcomeSucceeded))
	for range 2 {
		if baseline, err := s.Baseline(t.Context()); err != nil || baseline.Status != telemetry.BaselinePass || baseline.LastAppliedAt != nil {
			t.Errorf("Baseline() = %+v, %v", baseline, err)
		}
	}
	if stored, err := s.store.LastBaseline(t.Context()); err != nil || stored == nil || stored.AgentRunID != "agent-7" || !stored.FinishedAt.Equal(now) || len(stored.Controls) != 1 {
		t.Errorf("stored baseline = %+v, %v", stored, err)
	}
}

// TestLostBaselineRun checks an apply that has restarted the agent, or its host.
func TestLostBaselineRun(t *testing.T) {
	s, agent := newService(t)
	agent.baseline = known(telemetry.BaselineDrifted, result("agent-0", now.Add(-time.Hour), false, telemetry.OutcomeSucceeded))
	if _, err := s.Baseline(t.Context()); err != nil {
		t.Fatal(err)
	}
	agent.err = telemetry.ErrUnavailable
	s.Record(t.Context(), ended(runs.KindBaselineApply, runs.StatusFailed, "The host agent stopped responding"))
	agent.err, agent.baseline = nil, known("", nil)

	baseline, err := s.Baseline(t.Context())
	if err != nil || baseline.Runner.Status != telemetry.ToolDegraded || baseline.Runner.Message != "The last run failed: The host agent stopped responding." ||
		baseline.Status != telemetry.BaselineDrifted || !baseline.LastCheckedAt.Equal(now.Add(-time.Hour)) || baseline.LastAppliedAt != nil {
		t.Errorf("Baseline() = %+v, %v", baseline, err)
	}
}

func TestFailedApply(t *testing.T) {
	s, agent := newService(t)
	agent.baseline = known(telemetry.BaselineFailed, result("agent-1", now, true, telemetry.OutcomeFailed))
	s.Record(t.Context(), ended(runs.KindBaselineApply, runs.StatusFailed, "It failed"))
	if baseline, err := s.Baseline(t.Context()); err != nil || baseline.LastAppliedAt != nil || !baseline.LastCheckedAt.Equal(now) || baseline.Status != telemetry.BaselineFailed {
		t.Errorf("Baseline() = %+v, %v; want no successful apply", baseline, err)
	}
}
