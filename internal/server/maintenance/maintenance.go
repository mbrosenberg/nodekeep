// Package maintenance describes scans, backups, updates, and the baseline of the
// host. It combines what nodekeep-agent knows with the results that the server has stored,
// because the agent forgets them when it restarts.
package maintenance

import (
	"context"
	"log/slog"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// Service is safe for concurrent use.
type Service struct {
	source telemetry.MaintenanceSource
	store  *store.Store
}

// New returns a service that asks source, and keeps results in store.
func New(source telemetry.MaintenanceSource, store *store.Store) *Service {
	return &Service{source: source, store: store}
}

// Posture returns the security posture with the latest scan.
func (s *Service) Posture(ctx context.Context) (telemetry.Posture, error) {
	posture, err := s.source.Posture(ctx)
	if err != nil {
		return telemetry.Posture{}, err
	}
	// The scan of the agent is the latest one, if it has any, and complete unless
	// the agent says otherwise.
	if posture.LastScan != nil && !posture.LastScan.Partial {
		return posture, nil
	}
	stored, err := s.store.LastScan(ctx)
	if err != nil {
		return telemetry.Posture{}, err
	}
	if stored == nil {
		return posture, nil
	}
	if posture.LastScan != nil {
		stored = new(posture.LastScan.Merged(stored))
	}
	// The store keeps no waivers: they change without a scan.
	posture.LastScan, posture.Waivers = stored, stored.ApplyWaivers(posture.Waivers, time.Now())
	return posture, nil
}

// Backups returns the state of the repository with the latest results.
func (s *Service) Backups(ctx context.Context) (telemetry.Backups, error) {
	backups, err := s.source.Backups(ctx)
	if err != nil {
		return telemetry.Backups{}, err
	}
	backup, err := s.store.LastBackup(ctx)
	if err != nil {
		return telemetry.Backups{}, err
	}
	// The agent may know a later one, which a timer of the host has made.
	if backup != nil && (backups.LastBackup == nil || backup.FinishedAt.After(backups.LastBackup.FinishedAt)) {
		backups.LastBackup = backup
	}
	test, err := s.store.LastRestoreTest(ctx)
	if err != nil {
		return telemetry.Backups{}, err
	}
	if test != nil && (backups.LastRestoreTest == nil || test.FinishedAt.After(backups.LastRestoreTest.FinishedAt)) {
		backups.LastRestoreTest = test
	}
	if backups.Status == telemetry.BackupsHealthy {
		switch last, test := backups.LastBackup, backups.LastRestoreTest; {
		case last != nil && last.Status == telemetry.OutcomeFailed:
			backups.Status, backups.Message = telemetry.BackupsDegraded, "The last backup failed: "+last.Message
		case test != nil && test.Status == telemetry.OutcomeFailed:
			backups.Status, backups.Message = telemetry.BackupsDegraded, "The last restore test failed: "+test.Message
		}
	}
	return backups, nil
}

// Updates returns the pending updates.
func (s *Service) Updates(ctx context.Context) (telemetry.Updates, error) {
	updates, err := s.source.Updates(ctx)
	if err != nil {
		return telemetry.Updates{}, err
	}
	stored, err := s.store.LastUpdateCheck(ctx)
	if err != nil {
		return telemetry.Updates{}, err
	}
	switch {
	case updates.LastCheckedAt == nil && stored != nil && updates.Status != telemetry.ToolUnavailable:
		// The agent has not finished its first check yet, or cannot check.
		updates.SetUpdates(stored.Updates)
		updates.HeldBackCount, updates.LastCheckedAt = stored.HeldBackCount, &stored.CheckedAt
	// The store keeps microseconds. Without the same precision here, each request
	// would take the write lock of the database for a check that it has already.
	case updates.LastCheckedAt != nil && (stored == nil || updates.LastCheckedAt.UnixMicro() > stored.CheckedAt.UnixMicro()):
		s.saveUpdates(ctx, updates)
	}
	return updates, nil
}

func (s *Service) saveUpdates(ctx context.Context, updates telemetry.Updates) {
	check := store.UpdateCheck{CheckedAt: *updates.LastCheckedAt, Updates: updates.Updates, HeldBackCount: updates.HeldBackCount, RebootRequired: updates.RebootRequired}
	if err := s.store.SaveUpdateCheck(ctx, check); err != nil {
		slog.Error("cannot store the search for updates", "error", err)
	}
}

// Record stores the result of a run that has ended. Runs of other kinds, and runs
// that never started, have none.
func (s *Service) Record(ctx context.Context, run runs.Run) {
	if run.AgentRunID == "" || run.FinishedAt == nil {
		return
	}
	var err error
	switch run.Kind {
	case runs.KindSecurityScan:
		err = s.recordScan(ctx, run)
	case runs.KindBackup:
		err = s.recordBackup(ctx, run)
	case runs.KindRestoreTest:
		err = s.recordRestoreTest(ctx, run)
	case runs.KindHostUpdates:
		// This stores the list as well.
		_, err = s.Updates(ctx)
	case runs.KindBaselineCheck, runs.KindBaselineApply:
		err = s.recordBaseline(ctx, run)
	}
	if err != nil {
		slog.Error("cannot store the result of a run", "run", run.ID, "kind", run.Kind, "error", err)
	}
}

func (s *Service) recordScan(ctx context.Context, run runs.Run) error {
	posture, err := s.source.Posture(ctx)
	if err != nil {
		return err
	}
	if posture.LastScan == nil || posture.LastScan.AgentRunID != run.AgentRunID {
		return nil // the scan has failed
	}
	scan := *posture.LastScan
	if scan.Partial {
		// What is stored knows the targets that the agent has forgotten.
		stored, err := s.store.LastScan(ctx)
		if err != nil {
			return err
		}
		scan = scan.Merged(stored)
	}
	return s.store.AddScan(ctx, scan)
}

// outcome describes the end of a run whose details the agent does not know, for
// example because it was restarted.
func outcome(run runs.Run) (status, message string) {
	if run.Status == runs.StatusSucceeded {
		return telemetry.OutcomeSucceeded, ""
	}
	return telemetry.OutcomeFailed, runs.Sentence(run.Summary)
}

func (s *Service) recordBackup(ctx context.Context, run runs.Run) error {
	result := telemetry.BackupResult{AgentRunID: run.AgentRunID, FinishedAt: *run.FinishedAt}
	result.Status, result.Message = outcome(run)
	backups, err := s.source.Backups(ctx)
	if err == nil && backups.LastBackup != nil && backups.LastBackup.AgentRunID == run.AgentRunID {
		result = *backups.LastBackup
	}
	return s.store.AddBackup(ctx, result)
}

func (s *Service) recordRestoreTest(ctx context.Context, run runs.Run) error {
	result := telemetry.RestoreTestResult{AgentRunID: run.AgentRunID, FinishedAt: *run.FinishedAt, DurationMS: run.FinishedAt.Sub(run.StartedAt).Milliseconds()}
	result.Status, result.Message = outcome(run)
	backups, err := s.source.Backups(ctx)
	if err == nil && backups.LastRestoreTest != nil && backups.LastRestoreTest.AgentRunID == run.AgentRunID {
		result = *backups.LastRestoreTest
	}
	return s.store.AddRestoreTest(ctx, result)
}
