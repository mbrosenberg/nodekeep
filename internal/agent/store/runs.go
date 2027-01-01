package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	// maxRuns bounds the history. The oldest runs go first.
	maxRuns = 2000
	// maxTotalLines bounds the lines of all logs together. The logs of the oldest
	// runs go first, and the runs themselves stay.
	maxTotalLines = 100_000
)

// Statuses of a run.
const (
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
	RunCanceled  = "canceled"
)

// Statuses of a step.
const (
	StepPending = "pending"
	StepRunning = "running"
	StepDone    = "done"
	StepFailed  = "failed"
	StepUndone  = "undone"
)

// Levels of a line in the log of a run.
const (
	LevelInfo    = "info"
	LevelWarning = "warning"
	LevelError   = "error"
)

// Run is a change that is being made, or that was made.
type Run struct {
	ID string
	// Kind is what was changed, such as "show_secret", and Subject what the change was
	// about, such as the path of a secret.
	Kind, Subject string

	Title      string
	Actor      string
	Status     string
	StartedAt  time.Time
	FinishedAt *time.Time
	Summary    string
	Steps      []Step
	// Undo is the change that takes the run back, as JSON. It is empty if nothing
	// can.
	Undo string
	// UndoneBy is the ID of the run that did.
	UndoneBy string
	// Recovery is the change that repairs the node if the agent ends during the run, as
	// JSON. It is empty if nothing has to be repaired.
	Recovery string
	// Boot identifies the start of the node that the run ends when it restarts the node, and
	// Recovery is then what goes on afterwards. It is empty for all other runs.
	Boot string
	// Unchanged says what it means if the restart does not happen. It may be empty.
	Unchanged string
	// Parent is the ID of the run that has started this one, such as that of a playbook.
	Parent string
	// Job is the name of the job whose run this is.
	Job string
	// About are the things that the run changes or looks at, the most important first.
	About []Subject
	// Differences are what is different after the run.
	Differences []Difference
}

// Subject is a thing that a run is about. Kind is one of the contract, such as
// "SUBJECT_KIND_WORKLOAD". Name is empty for the node.
type Subject struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

// Difference compares one thing before and after a run.
type Difference struct {
	Label  string `json:"label"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// Step is one part of a run.
type Step struct {
	Title  string `json:"title"`
	Status string `json:"status"`
	// Started is when the step has begun, or zero if nobody knows.
	Started time.Time `json:"started,omitzero"`
	// Took is how long the step took, or zero if nobody knows.
	Took time.Duration `json:"took,omitempty"`
	// GoesBack tells that the step takes back what the others have done.
	GoesBack bool `json:"goes_back,omitempty"`
	// Result is what is true after the step, in full sentences, or empty.
	Result string `json:"result,omitempty"`
}

// Line is one line in the log of a run.
type Line struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	Text  string    `json:"text"`
}

const runColumns = `id, kind, subject, title, actor, status, started_at, finished_at, summary, steps, undo, undone_by, recovery, boot, unchanged, parent, job, about, differences`

func scanRun(scan func(...any) error) (Run, error) {
	var run Run
	var started int64
	var finished sql.NullInt64
	var steps, about, differences string
	if err := scan(&run.ID, &run.Kind, &run.Subject, &run.Title, &run.Actor, &run.Status, &started, &finished, &run.Summary, &steps, &run.Undo, &run.UndoneBy, &run.Recovery, &run.Boot, &run.Unchanged, &run.Parent, &run.Job, &about, &differences); err != nil {
		return Run{}, err
	}
	run.StartedAt, run.FinishedAt = fromMicros(started), optionalFromMicros(finished)
	return run, errors.Join(json.Unmarshal([]byte(steps), &run.Steps), json.Unmarshal([]byte(about), &run.About), json.Unmarshal([]byte(differences), &run.Differences))
}

// AddRun stores a new run, and removes what exceeds the history.
func (s *Store) AddRun(ctx context.Context, run Run) error {
	steps, err := json.Marshal(run.Steps)
	if err != nil {
		return err
	}
	about, err := json.Marshal(run.About)
	if err != nil {
		return err
	}
	differences, err := json.Marshal(run.Differences)
	if err != nil {
		return err
	}
	err = write(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO runs (`+runColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			run.ID, run.Kind, run.Subject, run.Title, run.Actor, run.Status, run.StartedAt.UnixMicro(), optionalMicros(run.FinishedAt), run.Summary, string(steps), run.Undo, run.UndoneBy, run.Recovery, run.Boot, run.Unchanged, run.Parent, run.Job, string(about), string(differences)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM runs WHERE status <> 'running' AND recovery = '' AND sequence <= (SELECT MAX(sequence) FROM runs) - ?`, maxRuns); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			DELETE FROM run_lines WHERE run_id IN (
				SELECT id FROM (
					SELECT id, status, SUM((SELECT MAX(sequence) FROM run_lines WHERE run_id = runs.id)) OVER (ORDER BY sequence DESC) AS total
					FROM runs
				) WHERE total > ? AND status <> 'running')`, maxTotalLines)
		return err
	})
	if err != nil {
		return fmt.Errorf("add run: %w", err)
	}
	return nil
}

// UpdateRun stores the state of a run that exists.
func (s *Store) UpdateRun(ctx context.Context, run Run) error {
	steps, err := json.Marshal(run.Steps)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE runs SET status = ?, finished_at = ?, summary = ?, steps = ?, undo = ?, undone_by = ?, recovery = ?, boot = ?, unchanged = ? WHERE id = ?`,
		run.Status, optionalMicros(run.FinishedAt), run.Summary, string(steps), run.Undo, run.UndoneBy, run.Recovery, run.Boot, run.Unchanged, run.ID)
	if err != nil {
		return fmt.Errorf("update run: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return errors.Join(err, ErrNotFound)
	}
	return nil
}

// Run returns the run with the given ID.
func (s *Store) Run(ctx context.Context, id string) (Run, error) {
	run, err := scanRun(s.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("read run: %w", err)
	}
	return run, nil
}

// Runs returns the runs with the given IDs that are still stored.
func (s *Store) Runs(ctx context.Context, ids []string) (map[string]Run, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	runs, err := query(ctx, s.db, scanRun,
		`SELECT `+runColumns+` FROM runs WHERE id IN (SELECT value FROM json_each(?))`, string(list))
	byID := make(map[string]Run, len(runs))
	for _, run := range runs {
		byID[run.ID] = run
	}
	return byID, err
}

// UnfinishedRuns returns the runs that were in progress when the agent stopped.
func (s *Store) UnfinishedRuns(ctx context.Context) ([]Run, error) {
	return query(ctx, s.db, scanRun,
		`SELECT `+runColumns+` FROM runs WHERE status = 'running' ORDER BY sequence`)
}

// RunsToRecover returns the runs that have left something to repair, the oldest first.
func (s *Store) RunsToRecover(ctx context.Context) ([]Run, error) {
	return query(ctx, s.db, scanRun,
		`SELECT `+runColumns+` FROM runs WHERE status <> 'running' AND recovery <> '' ORDER BY sequence`)
}

// EndedRuns returns the last runs that have ended since a time, the oldest first, without those that
// another run has started.
func (s *Store) EndedRuns(ctx context.Context, since time.Time, limit int) ([]Run, error) {
	runs, err := query(ctx, s.db, scanRun,
		`SELECT `+runColumns+` FROM runs WHERE status <> 'running' AND finished_at >= ? AND parent = '' ORDER BY finished_at DESC, sequence DESC LIMIT ?`, since.UnixMicro(), limit)
	slices.Reverse(runs)
	return runs, err
}

// AppendLines adds lines to the log of a run, which has count lines already.
func (s *Store) AppendLines(ctx context.Context, runID string, count int, lines []Line) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		for i, line := range lines {
			if _, err := tx.ExecContext(ctx, `INSERT INTO run_lines (run_id, sequence, logged_at, level, text) VALUES (?, ?, ?, ?, ?)`,
				runID, count+i+1, line.Time.UnixMicro(), line.Level, line.Text); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("append to the log of a run: %w", err)
	}
	return nil
}

// Lines returns the log of a run after the given number of lines.
func (s *Store) Lines(ctx context.Context, runID string, after int) ([]Line, error) {
	return query(ctx, s.db, func(scan func(...any) error) (Line, error) {
		var line Line
		var logged int64
		err := scan(&logged, &line.Level, &line.Text)
		line.Time = fromMicros(logged)
		return line, err
	}, `SELECT logged_at, level, text FROM run_lines WHERE run_id = ? AND sequence > ? ORDER BY sequence`, runID, after)
}

// ActionRunStart is the action of the event that starts a run, and ActionRunEnd
// of the one that ends it. The history shows only the first.
const (
	ActionRunStart = "run.start"
	ActionRunEnd   = "run.end"
)

// History returns up to limit events that contain search, newest first. before leaves
// out the events from this sequence number on, unless it is zero. With about, there are only runs
// about this thing.
func (s *Store) History(ctx context.Context, before int64, limit int, search string, about *Subject) ([]AuditEvent, error) {
	thing := cmp.Or(about, &Subject{})
	return query(ctx, s.db, func(scan func(...any) error) (AuditEvent, error) {
		var event AuditEvent
		var occurred int64
		err := scan(&event.Sequence, &occurred, &event.Actor, &event.Action, &event.Target, &event.Outcome, &event.Detail, &event.RunID)
		event.OccurredAt = fromMicros(occurred)
		return event, err
	}, `
		SELECT events.sequence, occurred_at, events.actor, action, target, outcome, detail, run_id
		FROM audit_events AS events
		WHERE action <> 'run.end' AND (?1 = 0 OR events.sequence < ?1)
			AND (?2 = '' OR instr(lower(events.actor || ' ' || target || ' ' || detail), lower(?2)) > 0)
			AND (?4 = '' OR run_id IN (
				SELECT runs.id FROM runs, json_each(runs.about) AS thing
				WHERE thing.value ->> 'kind' = ?4 AND COALESCE(thing.value ->> 'name', '') = ?5))
		ORDER BY events.sequence DESC LIMIT ?3`, before, search, limit, thing.Kind, thing.Name)
}

// reader is a database or a transaction.
type reader interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// query returns what scan makes of each row.
func query[T any](ctx context.Context, db reader, scan func(func(...any) error) (T, error), statement string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, fmt.Errorf("read database: %w", err)
	}
	defer rows.Close()
	var list []T
	for rows.Next() {
		item, err := scan(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("read database: %w", err)
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

// LastRuns returns the newest run of one kind about each subject.
func (s *Store) LastRuns(ctx context.Context, kind string) (map[string]Run, error) {
	return s.lastRuns(ctx, func(run Run) string { return run.Subject }, `SELECT MAX(sequence) FROM runs WHERE kind = ? GROUP BY subject`, kind)
}

// LastJobs returns the newest run of each job.
func (s *Store) LastJobs(ctx context.Context) (map[string]Run, error) {
	return s.lastRuns(ctx, func(run Run) string { return run.Job }, `SELECT MAX(sequence) FROM runs WHERE job <> '' GROUP BY job`)
}

func (s *Store) lastRuns(ctx context.Context, key func(Run) string, sequences string, args ...any) (map[string]Run, error) {
	runs, err := query(ctx, s.db, scanRun,
		`SELECT `+runColumns+` FROM runs WHERE sequence IN (`+sequences+`)`, args...)
	found := make(map[string]Run, len(runs))
	for _, run := range runs {
		found[key(run)] = run
	}
	return found, err
}

// Children returns the runs that another run has started, the oldest first.
func (s *Store) Children(ctx context.Context, parent string) ([]Run, error) {
	return query(ctx, s.db, scanRun,
		`SELECT `+runColumns+` FROM runs WHERE parent = ? ORDER BY sequence`, parent)
}

// RunsOf returns the newest runs that have made one kind of change.
func (s *Store) RunsOf(ctx context.Context, kind string, limit int) ([]Run, error) {
	return query(ctx, s.db, scanRun,
		`SELECT `+runColumns+` FROM runs WHERE kind = ? ORDER BY sequence DESC LIMIT ?`, kind, limit)
}
