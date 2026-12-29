package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// maxResults is how many scans, backups, and restore tests are kept of each.
const maxResults = 200

// Kinds of backup results.
const (
	kindBackup      = "backup"
	kindRestoreTest = "restore_test"
)

// names encodes the names of containers for a column.
func names(list []string) (string, error) {
	if list == nil {
		list = []string{}
	}
	encoded, err := json.Marshal(list)
	return string(encoded), err
}

// AddScan stores the result of a scan. The vulnerabilities and the targets
// replace those of earlier scans, of which only the counts stay. A scan that is
// stored already is ignored.
func (s *Store) AddScan(ctx context.Context, scan telemetry.SecurityScan) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		counts := scan.Counts
		result, err := tx.ExecContext(ctx, `
			INSERT INTO security_scans (agent_run_id, finished_at, target_count, failed_target_count, critical, high, medium, low, unknown)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (agent_run_id) DO NOTHING`,
			scan.AgentRunID, scan.FinishedAt.UnixMicro(), scan.TargetCount, scan.FailedTargetCount, counts.Critical, counts.High, counts.Medium, counts.Low, counts.Unknown)
		if err != nil {
			return err
		}
		if added, err := result.RowsAffected(); err != nil || added == 0 {
			return err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return err
		}
		insert, err := tx.PrepareContext(ctx, `
			INSERT INTO vulnerabilities (scan_id, position, vulnerability_id, package, installed_version, fixed_version, severity, target, title, container_names, stack_name, scope)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for i, item := range scan.Vulnerabilities {
			containers, err := names(item.ContainerNames)
			if err != nil {
				return err
			}
			if _, err := insert.ExecContext(ctx, id, i, item.ID, item.Package, item.InstalledVersion, item.FixedVersion, item.Severity, item.Target, item.Title,
				containers, item.StackName, cmp.Or(item.Scope, telemetry.FindingApp)); err != nil {
				return err
			}
		}
		for i, image := range scan.Images {
			containers, err := names(image.ContainerNames)
			if err != nil {
				return err
			}
			counts := image.Counts
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO scanned_images (scan_id, position, image, scanned_at, container_names, stack_name, scope, critical, high, medium, low, unknown, failed)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, i, image.Image, optionalMicros(image.LastScannedAt), containers, image.StackName, cmp.Or(image.Scope, telemetry.FindingApp),
				counts.Critical, counts.High, counts.Medium, counts.Low, counts.Unknown, image.Failed); err != nil {
				return err
			}
		}
		// The rows of the scans before go with them.
		if _, err := tx.ExecContext(ctx, `DELETE FROM scanned_images WHERE scan_id <> ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM vulnerabilities WHERE scan_id <> ?`, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM security_scans WHERE id NOT IN (SELECT id FROM security_scans ORDER BY id DESC LIMIT ?)`, maxResults)
		return err
	})
	if err != nil {
		return fmt.Errorf("add scan: %w", err)
	}
	return nil
}

// LastScan returns the latest scan, or nil if there is none.
func (s *Store) LastScan(ctx context.Context) (*telemetry.SecurityScan, error) {
	scan := telemetry.SecurityScan{Vulnerabilities: []telemetry.Vulnerability{}, Images: []telemetry.ScannedImage{}}
	// A new scan deletes the vulnerabilities of this one.
	err := read(ctx, s.db, func(tx *sql.Tx) error {
		var id, finished int64
		counts := &scan.Counts
		err := tx.QueryRowContext(ctx, `
			SELECT id, agent_run_id, finished_at, target_count, failed_target_count, critical, high, medium, low, unknown
			FROM security_scans ORDER BY id DESC LIMIT 1`).
			Scan(&id, &scan.AgentRunID, &finished, &scan.TargetCount, &scan.FailedTargetCount, &counts.Critical, &counts.High, &counts.Medium, &counts.Low, &counts.Unknown)
		if err != nil {
			return err
		}
		scan.FinishedAt = fromMicros(finished)

		rows, err := tx.QueryContext(ctx, `
			SELECT vulnerability_id, package, installed_version, fixed_version, severity, target, title, container_names, stack_name, scope
			FROM vulnerabilities WHERE scan_id = ? ORDER BY position`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item telemetry.Vulnerability
			var containers string
			if err := rows.Scan(&item.ID, &item.Package, &item.InstalledVersion, &item.FixedVersion, &item.Severity, &item.Target, &item.Title, &containers, &item.StackName, &item.Scope); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(containers), &item.ContainerNames); err != nil {
				return err
			}
			scan.Vulnerabilities = append(scan.Vulnerabilities, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		images, err := tx.QueryContext(ctx, `
			SELECT image, scanned_at, container_names, stack_name, scope, critical, high, medium, low, unknown, failed
			FROM scanned_images WHERE scan_id = ? ORDER BY position`, id)
		if err != nil {
			return err
		}
		defer images.Close()
		for images.Next() {
			var image telemetry.ScannedImage
			var scanned sql.NullInt64
			var containers string
			counts := &image.Counts
			if err := images.Scan(&image.Image, &scanned, &containers, &image.StackName, &image.Scope,
				&counts.Critical, &counts.High, &counts.Medium, &counts.Low, &counts.Unknown, &image.Failed); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(containers), &image.ContainerNames); err != nil {
				return err
			}
			image.LastScannedAt = optionalFromMicros(scanned)
			scan.Images = append(scan.Images, image)
		}
		return images.Err()
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read scan: %w", err)
	}
	return &scan, nil
}

// AddBackup stores the result of a backup, unless it is stored already.
func (s *Store) AddBackup(ctx context.Context, result telemetry.BackupResult) error {
	return s.addResult(ctx, kindBackup, telemetry.RestoreTestResult{
		AgentRunID: result.AgentRunID, FinishedAt: result.FinishedAt, Status: result.Status, SnapshotID: result.SnapshotID, Message: result.Message,
	})
}

// AddRestoreTest stores the result of a restore test, unless it is stored already.
func (s *Store) AddRestoreTest(ctx context.Context, result telemetry.RestoreTestResult) error {
	return s.addResult(ctx, kindRestoreTest, result)
}

func (s *Store) addResult(ctx context.Context, kind string, result telemetry.RestoreTestResult) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO backup_results (agent_run_id, kind, finished_at, status, snapshot_id, verified_file_count, duration_ms, message)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (agent_run_id) DO NOTHING`,
			result.AgentRunID, kind, result.FinishedAt.UnixMicro(), result.Status, result.SnapshotID, result.VerifiedFileCount, result.DurationMS, result.Message); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			DELETE FROM backup_results WHERE kind = ? AND id NOT IN (SELECT id FROM backup_results WHERE kind = ? ORDER BY id DESC LIMIT ?)`, kind, kind, maxResults)
		return err
	})
	if err != nil {
		return fmt.Errorf("add result of a %s: %w", kind, err)
	}
	return nil
}

// LastBackup returns the result of the latest backup, or nil if there is none.
func (s *Store) LastBackup(ctx context.Context) (*telemetry.BackupResult, error) {
	result, err := s.lastResult(ctx, kindBackup)
	if result == nil {
		return nil, err
	}
	return &telemetry.BackupResult{
		AgentRunID: result.AgentRunID, FinishedAt: result.FinishedAt, Status: result.Status, SnapshotID: result.SnapshotID, Message: result.Message,
	}, nil
}

// LastRestoreTest returns the result of the latest restore test, or nil if there
// is none.
func (s *Store) LastRestoreTest(ctx context.Context) (*telemetry.RestoreTestResult, error) {
	return s.lastResult(ctx, kindRestoreTest)
}

func (s *Store) lastResult(ctx context.Context, kind string) (*telemetry.RestoreTestResult, error) {
	var result telemetry.RestoreTestResult
	var finished int64
	err := s.db.QueryRowContext(ctx, `
		SELECT agent_run_id, finished_at, status, snapshot_id, verified_file_count, duration_ms, message
		FROM backup_results WHERE kind = ? ORDER BY finished_at DESC, id DESC LIMIT 1`, kind).
		Scan(&result.AgentRunID, &finished, &result.Status, &result.SnapshotID, &result.VerifiedFileCount, &result.DurationMS, &result.Message)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read result of a %s: %w", kind, err)
	}
	result.FinishedAt = fromMicros(finished)
	return &result, nil
}

// UpdateCheck is the result of a search for updates.
type UpdateCheck struct {
	CheckedAt      time.Time
	Updates        []telemetry.PackageUpdate
	HeldBackCount  int
	RebootRequired bool
}

// SaveUpdateCheck replaces the stored check, unless that one is as recent.
func (s *Store) SaveUpdateCheck(ctx context.Context, check UpdateCheck) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		var stored int64
		err := tx.QueryRowContext(ctx, `SELECT checked_at FROM update_checks`).Scan(&stored)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if stored >= check.CheckedAt.UnixMicro() {
			return nil
		}
		// This also deletes the updates that belong to it.
		if _, err := tx.ExecContext(ctx, `DELETE FROM update_checks`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO update_checks (id, checked_at, held_back_count, reboot_required) VALUES (1, ?, ?, ?)`,
			check.CheckedAt.UnixMicro(), check.HeldBackCount, check.RebootRequired); err != nil {
			return err
		}
		insert, err := tx.PrepareContext(ctx, `
			INSERT INTO pending_updates (check_id, position, package, current_version, candidate_version, security, origin) VALUES (1, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for i, item := range check.Updates {
			if _, err := insert.ExecContext(ctx, i, item.Package, item.CurrentVersion, item.CandidateVersion, item.Security, item.Origin); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("save update check: %w", err)
	}
	return nil
}

// LastUpdateCheck returns the latest search for updates, or nil if there is none.
func (s *Store) LastUpdateCheck(ctx context.Context) (*UpdateCheck, error) {
	check := UpdateCheck{Updates: []telemetry.PackageUpdate{}}
	// A new check replaces the updates of this one.
	err := read(ctx, s.db, func(tx *sql.Tx) error {
		var checked int64
		if err := tx.QueryRowContext(ctx, `SELECT checked_at, held_back_count, reboot_required FROM update_checks`).Scan(&checked, &check.HeldBackCount, &check.RebootRequired); err != nil {
			return err
		}
		check.CheckedAt = fromMicros(checked)
		rows, err := tx.QueryContext(ctx, `SELECT package, current_version, candidate_version, security, origin FROM pending_updates ORDER BY position`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item telemetry.PackageUpdate
			if err := rows.Scan(&item.Package, &item.CurrentVersion, &item.CandidateVersion, &item.Security, &item.Origin); err != nil {
				return err
			}
			check.Updates = append(check.Updates, item)
		}
		return rows.Err()
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read update check: %w", err)
	}
	return &check, nil
}
