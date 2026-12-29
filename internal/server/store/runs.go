package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// Retention of the history. Runs in progress are never removed.
const (
	maxAge = 180 * 24 * time.Hour
	// maxRuns bounds the number of runs.
	maxRuns = 1000
	// maxTotalLines bounds the log lines of all runs together. The logs of the
	// oldest runs are removed first, and the runs themselves stay.
	maxTotalLines = 50_000
)

// Runs keeps the history of operations on the host. It is safe for concurrent
// use.
type Runs struct {
	db *sql.DB

	// Retention; variable for tests.
	maxRuns, maxTotalLines int
}

func newRuns(db *sql.DB) *Runs {
	return &Runs{db: db, maxRuns: maxRuns, maxTotalLines: maxTotalLines}
}

const runColumns = `id, kind, title, target, actor, status, started_at, finished_at, summary, commit_sha, agent_run_id`

// Add stores a run and returns it with its ID. It also removes runs and logs
// that exceed the retention.
func (r *Runs) Add(ctx context.Context, run runs.Run) (runs.Run, error) {
	var finished sql.NullInt64
	if run.FinishedAt != nil {
		finished = sql.NullInt64{Int64: run.FinishedAt.UnixMicro(), Valid: true}
	}
	run.StartedAt = run.StartedAt.UTC().Truncate(time.Microsecond)
	err := write(ctx, r.db, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO runs (kind, title, target, actor, status, started_at, finished_at, summary, commit_sha, agent_run_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			run.Kind, run.Title, run.Target, run.Actor, run.Status, run.StartedAt.UnixMicro(), finished, run.Summary, run.CommitSHA, run.AgentRunID)
		if err != nil {
			return err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return err
		}
		run.ID = strconv.FormatInt(id, 10)
		return r.prune(ctx, tx)
	})
	if err != nil {
		return runs.Run{}, fmt.Errorf("add run: %w", err)
	}
	return run, nil
}

func (r *Runs) prune(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM runs WHERE status <> 'running'
		AND (started_at < ? OR id NOT IN (SELECT id FROM runs ORDER BY id DESC LIMIT ?))`,
		time.Now().Add(-maxAge).UnixMicro(), r.maxRuns); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		DELETE FROM run_logs WHERE run_id IN (
			SELECT run_id FROM (
				SELECT run_id, SUM(COUNT(*)) OVER (ORDER BY run_id DESC) AS total FROM run_logs GROUP BY run_id
			) WHERE total > ?
		) AND run_id NOT IN (SELECT id FROM runs WHERE status = 'running')`, r.maxTotalLines)
	return err
}

// SetAgentRunID records under which ID the agent performs a run.
func (r *Runs) SetAgentRunID(ctx context.Context, id, agentRunID string) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE runs SET agent_run_id = ? WHERE id = ?`, agentRunID, id); err != nil {
		return fmt.Errorf("update run: %w", err)
	}
	return nil
}

// Finish records the end of a run and returns its final state. It does not
// change a run that has already finished. An empty commit keeps the one the run
// was started with.
func (r *Runs) Finish(ctx context.Context, id, status, summary, commit string, at time.Time) (runs.Run, error) {
	if _, err := r.db.ExecContext(ctx, `
		UPDATE runs SET status = ?, summary = ?, finished_at = ?, commit_sha = CASE WHEN ? = '' THEN commit_sha ELSE ? END
		WHERE id = ? AND status = 'running'`, status, runs.CleanText(summary), at.UnixMicro(), commit, commit, id); err != nil {
		return runs.Run{}, fmt.Errorf("finish run: %w", err)
	}
	return r.Get(ctx, id)
}

// Get returns a run, or runs.ErrNotFound.
func (r *Runs) Get(ctx context.Context, id string) (runs.Run, error) {
	list, err := r.query(ctx, `WHERE id = ?`, id)
	if err != nil {
		return runs.Run{}, err
	}
	if len(list) == 0 {
		return runs.Run{}, runs.ErrNotFound
	}
	return list[0], nil
}

// RunFilter selects runs. Empty fields match every run.
type RunFilter struct {
	Kind, Status string
	Limit        int
}

// List returns the runs that match filter, most recently started first.
func (r *Runs) List(ctx context.Context, filter RunFilter) ([]runs.Run, error) {
	return r.query(ctx, `WHERE (? = '' OR kind = ?) AND (? = '' OR status = ?) ORDER BY started_at DESC, id DESC LIMIT ?`,
		filter.Kind, filter.Kind, filter.Status, filter.Status, filter.Limit)
}

func (r *Runs) query(ctx context.Context, clause string, args ...any) ([]runs.Run, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs `+clause, args...)
	if err != nil {
		return nil, fmt.Errorf("read runs: %w", err)
	}
	defer rows.Close()
	list := []runs.Run{}
	for rows.Next() {
		var run runs.Run
		var started int64
		var finished sql.NullInt64
		if err := rows.Scan(&run.ID, &run.Kind, &run.Title, &run.Target, &run.Actor, &run.Status, &started, &finished, &run.Summary, &run.CommitSHA, &run.AgentRunID); err != nil {
			return nil, fmt.Errorf("read runs: %w", err)
		}
		run.StartedAt = fromMicros(started)
		if finished.Valid {
			at := fromMicros(finished.Int64)
			run.FinishedAt = &at
		}
		list = append(list, run)
	}
	return list, rows.Err()
}

// AppendLogs adds lines to the log of a run. Lines whose sequence number is
// already present, or beyond the maximum, are ignored.
func (r *Runs) AppendLogs(ctx context.Context, id string, lines []runs.LogLine) error {
	if len(lines) == 0 {
		return nil
	}
	err := write(ctx, r.db, func(tx *sql.Tx) error {
		insert, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO run_logs (run_id, sequence, logged_at, level, message) VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for _, line := range lines {
			if line.Sequence < 1 || line.Sequence > runs.MaxLogLines {
				continue
			}
			if _, err := insert.ExecContext(ctx, id, line.Sequence, line.Timestamp.UnixMicro(), line.Level, runs.CleanText(line.Message)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("append run log: %w", err)
	}
	return nil
}

// Logs returns the log lines of a run whose sequence number is higher than
// after, oldest first.
func (r *Runs) Logs(ctx context.Context, id string, after int) ([]runs.LogLine, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT sequence, logged_at, level, message FROM run_logs WHERE run_id = ? AND sequence > ? ORDER BY sequence`, id, after)
	if err != nil {
		return nil, fmt.Errorf("read run log: %w", err)
	}
	defer rows.Close()
	lines := []runs.LogLine{}
	for rows.Next() {
		var line runs.LogLine
		var logged int64
		if err := rows.Scan(&line.Sequence, &logged, &line.Level, &line.Message); err != nil {
			return nil, fmt.Errorf("read run log: %w", err)
		}
		line.Timestamp = fromMicros(logged)
		lines = append(lines, line)
	}
	return lines, rows.Err()
}
