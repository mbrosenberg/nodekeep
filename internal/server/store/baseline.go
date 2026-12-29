package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// BaselineResult is the result of the last run of the host baseline.
type BaselineResult struct {
	AgentRunID string
	FinishedAt time.Time
	// Status is telemetry.OutcomeSucceeded or telemetry.OutcomeFailed.
	Status, Message string
	// CheckedAt is when the controls were examined, and AppliedAt when the baseline
	// was applied successfully. They are nil if that has not happened.
	CheckedAt, AppliedAt *time.Time
	// Controls have no name and no category, which belong to the baseline.
	Controls []telemetry.BaselineControl
}

// SaveBaseline replaces the stored result, unless that one is later.
func (s *Store) SaveBaseline(ctx context.Context, result BaselineResult) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		var stored int64
		err := tx.QueryRowContext(ctx, `SELECT finished_at FROM baseline_results`).Scan(&stored)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if stored > result.FinishedAt.UnixMicro() {
			return nil
		}
		// This also deletes the controls that belong to it.
		if _, err := tx.ExecContext(ctx, `DELETE FROM baseline_results`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO baseline_results (id, agent_run_id, finished_at, status, message, checked_at, applied_at) VALUES (1, ?, ?, ?, ?, ?, ?)`,
			result.AgentRunID, result.FinishedAt.UnixMicro(), result.Status, result.Message, optionalMicros(result.CheckedAt), optionalMicros(result.AppliedAt)); err != nil {
			return err
		}
		insert, err := tx.PrepareContext(ctx, `INSERT INTO baseline_controls (result_id, control_id, status, summary) VALUES (1, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for _, control := range result.Controls {
			if _, err := insert.ExecContext(ctx, control.ID, control.Status, control.Summary); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("save baseline: %w", err)
	}
	return nil
}

// LastBaseline returns the result of the last run, or nil if there is none.
func (s *Store) LastBaseline(ctx context.Context) (*BaselineResult, error) {
	var result BaselineResult
	// A new result replaces the controls of this one.
	err := read(ctx, s.db, func(tx *sql.Tx) error {
		var finished int64
		var checked, applied sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT agent_run_id, finished_at, status, message, checked_at, applied_at FROM baseline_results`).
			Scan(&result.AgentRunID, &finished, &result.Status, &result.Message, &checked, &applied); err != nil {
			return err
		}
		result.FinishedAt, result.CheckedAt, result.AppliedAt = fromMicros(finished), optionalFromMicros(checked), optionalFromMicros(applied)
		rows, err := tx.QueryContext(ctx, `SELECT control_id, status, summary FROM baseline_controls`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var control telemetry.BaselineControl
			if err := rows.Scan(&control.ID, &control.Status, &control.Summary); err != nil {
				return err
			}
			result.Controls = append(result.Controls, control)
		}
		return rows.Err()
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read baseline: %w", err)
	}
	return &result, nil
}
