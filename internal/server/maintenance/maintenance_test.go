package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

var now = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// fakeAgent answers with what it currently knows.
type fakeAgent struct {
	posture  telemetry.Posture
	backups  telemetry.Backups
	updates  telemetry.Updates
	baseline telemetry.Baseline
	err      error
}

func (a *fakeAgent) Posture(context.Context) (telemetry.Posture, error)   { return a.posture, a.err }
func (a *fakeAgent) Backups(context.Context) (telemetry.Backups, error)   { return a.backups, a.err }
func (a *fakeAgent) Updates(context.Context) (telemetry.Updates, error)   { return a.updates, a.err }
func (a *fakeAgent) Baseline(context.Context) (telemetry.Baseline, error) { return a.baseline, a.err }

func newService(t *testing.T) (*Service, *fakeAgent) {
	t.Helper()
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	agent := &fakeAgent{
		posture: telemetry.Posture{Scanner: telemetry.ToolStatus{Status: telemetry.ToolReady}},
		backups: telemetry.Backups{Status: telemetry.BackupsHealthy},
		updates: telemetry.Updates{ToolStatus: telemetry.ToolStatus{Status: telemetry.ToolReady}},
	}
	return New(agent, db), agent
}

func ended(kind, status, summary string) runs.Run {
	finished := now
	return runs.Run{ID: "1", Kind: kind, Status: status, Summary: summary, AgentRunID: "agent-1", StartedAt: now.Add(-time.Minute), FinishedAt: &finished}
}

func TestScanSurvivesRestartOfAgent(t *testing.T) {
	s, agent := newService(t)
	agent.posture.LastScan = &telemetry.SecurityScan{AgentRunID: "agent-1", FinishedAt: now, Counts: telemetry.SeverityCounts{High: 1}}
	s.Record(t.Context(), ended(runs.KindSecurityScan, runs.StatusSucceeded, "Found 1"))
	agent.posture.LastScan = nil
	if posture, err := s.Posture(t.Context()); err != nil || posture.LastScan == nil || posture.LastScan.Counts.High != 1 {
		t.Errorf("Posture() = %+v, %v; want the stored scan", posture, err)
	}

	// A run that fails leaves the previous scan of the agent in place.
	agent.posture.LastScan = &telemetry.SecurityScan{AgentRunID: "agent-0", Counts: telemetry.SeverityCounts{Low: 9}}
	s.Record(t.Context(), ended(runs.KindSecurityScan, runs.StatusFailed, "no image could be scanned"))
	if scan, err := s.store.LastScan(t.Context()); err != nil || scan.AgentRunID != "agent-1" {
		t.Errorf("stored scan = %+v, %v", scan, err)
	}
}

func TestBackupResults(t *testing.T) {
	s, agent := newService(t)
	if backups, err := s.Backups(t.Context()); err != nil || backups.LastBackup != nil || backups.LastRestoreTest != nil || backups.Status != telemetry.BackupsHealthy {
		t.Errorf("Backups() without results = %+v, %v", backups, err)
	}
	agent.backups.LastBackup = &telemetry.BackupResult{AgentRunID: "agent-1", FinishedAt: now, Status: telemetry.OutcomeSucceeded, SnapshotID: "5f0c1e7a"}
	s.Record(t.Context(), ended(runs.KindBackup, runs.StatusSucceeded, "Backed up"))
	agent.backups.LastRestoreTest = &telemetry.RestoreTestResult{AgentRunID: "agent-2", FinishedAt: now, Status: telemetry.OutcomeSucceeded, VerifiedFileCount: 1284, DurationMS: 41000}
	test := ended(runs.KindRestoreTest, runs.StatusSucceeded, "Restored")
	test.AgentRunID = "agent-2"
	s.Record(t.Context(), test)

	agent.backups.LastBackup, agent.backups.LastRestoreTest = nil, nil
	backups, err := s.Backups(t.Context())
	if err != nil || backups.LastBackup == nil || backups.LastBackup.SnapshotID != "5f0c1e7a" || backups.LastRestoreTest == nil || backups.LastRestoreTest.VerifiedFileCount != 1284 {
		t.Errorf("Backups() after a restart of the agent = %+v, %v", backups, err)
	}
	// A timer has made a later backup.
	agent.backups.LastBackup = &telemetry.BackupResult{FinishedAt: now.Add(time.Hour), Status: telemetry.OutcomeSucceeded, SnapshotID: "0a4b39c7"}
	if backups, err := s.Backups(t.Context()); err != nil || backups.LastBackup.SnapshotID != "0a4b39c7" {
		t.Errorf("Backups() with a later snapshot = %+v, %v", backups.LastBackup, err)
	}
}

// TestLostRuns checks runs whose details the agent has forgotten.
func TestLostRuns(t *testing.T) {
	for _, kind := range []string{runs.KindBackup, runs.KindRestoreTest} {
		s, agent := newService(t)
		agent.err = telemetry.ErrUnavailable
		s.Record(t.Context(), ended(kind, runs.StatusFailed, "The host agent stopped responding"))
		agent.err = nil
		backups, err := s.Backups(t.Context())
		if err != nil || backups.Status != telemetry.BackupsDegraded || backups.Message == "" {
			t.Errorf("Backups() after a lost %s = %+v, %v; want a degraded state", kind, backups, err)
		}
	}

	// A run that the agent refused is no attempt.
	s, _ := newService(t)
	refused := ended(runs.KindBackup, runs.StatusFailed, "Restic is not installed on this host.")
	refused.AgentRunID = ""
	s.Record(t.Context(), refused)
	if backups, err := s.Backups(t.Context()); err != nil || backups.LastBackup != nil {
		t.Errorf("Backups() after a refused run = %+v, %v", backups, err)
	}
}

func TestUpdates(t *testing.T) {
	s, agent := newService(t)
	checked := now
	agent.updates.SetUpdates([]telemetry.PackageUpdate{{Package: "openssl", Security: true}, {Package: "curl"}})
	agent.updates.LastCheckedAt, agent.updates.HeldBackCount = &checked, 2
	if updates, err := s.Updates(t.Context()); err != nil || updates.TotalCount != 2 || updates.SecurityCount != 1 {
		t.Errorf("Updates() = %+v, %v", updates, err)
	}

	agent.updates = telemetry.Updates{ToolStatus: telemetry.ToolStatus{Status: telemetry.ToolDegraded, Message: "Still searching."}}
	if updates, err := s.Updates(t.Context()); err != nil || updates.TotalCount != 2 || updates.SecurityCount != 1 || updates.HeldBackCount != 2 || !updates.LastCheckedAt.Equal(now) || updates.Status != telemetry.ToolDegraded {
		t.Errorf("Updates() after a restart of the agent = %+v, %v; want the stored ones", updates, err)
	}
	agent.updates.Status = telemetry.ToolUnavailable
	if updates, err := s.Updates(t.Context()); err != nil || updates.LastCheckedAt != nil {
		t.Errorf("Updates() without a package manager = %+v, %v", updates, err)
	}

	checked = now.Add(time.Hour)
	agent.updates = telemetry.Updates{LastCheckedAt: &checked}
	s.Record(t.Context(), ended(runs.KindHostUpdates, runs.StatusSucceeded, "Updated 2 packages"))
	if check, err := s.store.LastUpdateCheck(t.Context()); err != nil || len(check.Updates) != 0 || !check.CheckedAt.Equal(checked) {
		t.Errorf("stored check = %+v, %v; want an empty list", check, err)
	}
}

// TestKnownCheckIsNotStoredAgain checks that reading does not wait for writers if
// there is nothing new. The time of the agent is more precise than the stored one.
func TestKnownCheckIsNotStoredAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodekeep.db")
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checked := now.Add(500 * time.Nanosecond)
	s := New(&fakeAgent{updates: telemetry.Updates{LastCheckedAt: &checked}}, db)
	if _, err := s.Updates(t.Context()); err != nil {
		t.Fatal(err)
	}

	other, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	writer, err := other.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Rollback() }()
	start := time.Now()
	if _, err := s.Updates(t.Context()); err != nil || time.Since(start) > 2*time.Second {
		t.Errorf("Updates() = %v after %s, although another connection writes", err, time.Since(start))
	}
}

func TestUnavailableAgent(t *testing.T) {
	s, agent := newService(t)
	agent.err = telemetry.ErrUnavailable
	_, postureErr := s.Posture(t.Context())
	_, backupsErr := s.Backups(t.Context())
	_, updatesErr := s.Updates(t.Context())
	_, baselineErr := s.Baseline(t.Context())
	for _, err := range []error{postureErr, backupsErr, updatesErr, baselineErr} {
		if !errors.Is(err, telemetry.ErrUnavailable) {
			t.Errorf("error = %v, want %v", err, telemetry.ErrUnavailable)
		}
	}
}
