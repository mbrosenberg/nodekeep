package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"
)

// Run is one operation on the host. FinishedAt is nil while it is in progress.
type Run struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Title      string     `json:"title"`
	Status     string     `json:"status"`
	Initiator  string     `json:"initiator"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Summary    string     `json:"summary"`
}

// AddRun stores a run and returns its ID. The ID field of run is ignored.
func (s *Store) AddRun(ctx context.Context, run Run) (string, error) {
	var finished sql.NullInt64
	if run.FinishedAt != nil {
		finished = sql.NullInt64{Int64: run.FinishedAt.UnixMicro(), Valid: true}
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (kind, title, status, initiator, started_at, finished_at, summary) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		run.Kind, run.Title, run.Status, run.Initiator, run.StartedAt.UnixMicro(), finished, run.Summary)
	if err != nil {
		return "", fmt.Errorf("add run: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(id, 10), nil
}

// Runs returns up to limit runs, most recently started first.
func (s *Store) Runs(ctx context.Context, limit int) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, kind, title, status, initiator, started_at, finished_at, summary
		FROM runs ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()
	runs := []Run{}
	for rows.Next() {
		var run Run
		var started int64
		var finished sql.NullInt64
		if err := rows.Scan(&run.ID, &run.Kind, &run.Title, &run.Status, &run.Initiator, &started, &finished, &run.Summary); err != nil {
			return nil, fmt.Errorf("list runs: %w", err)
		}
		run.StartedAt = fromMicros(started)
		if finished.Valid {
			at := fromMicros(finished.Int64)
			run.FinishedAt = &at
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}
