package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// maxCrashBytes bounds the lines of all crash reports together, because the node may run from a
// small SD card. The reports of the oldest runs go first, and the runs themselves stay.
const maxCrashBytes = 8 << 20

// Crash is why a container did not start during a run.
type Crash struct {
	// ContainerID, StartedAt, and Restarts tell which start of the container it was.
	ContainerID string
	StartedAt   time.Time // zero if it never ran
	Restarts    int
	// Container is the name, Workload the app or the service of the platform, and Service what the
	// Compose file calls it.
	Container, Workload, Service string
	// Reason is one sentence without a period, and Hint what to do about it.
	Reason, Hint string
	// Missing is the variable that the container has asked for, or empty.
	Missing string
	// Lines are the last output, without secrets.
	Lines []Line
}

const crashColumns = `container_id, container, workload, service, started_at, restarts, reason, hint, missing, lines`

func scanCrash(scan func(...any) error) (Crash, error) {
	var crash Crash
	var started int64
	var lines string
	if err := scan(&crash.ContainerID, &crash.Container, &crash.Workload, &crash.Service, &started, &crash.Restarts, &crash.Reason, &crash.Hint, &crash.Missing, &lines); err != nil {
		return Crash{}, err
	}
	crash.StartedAt = startOf(started)
	return crash, json.Unmarshal([]byte(lines), &crash.Lines)
}

// SaveCrashes stores why containers did not start during a run, instead of what it has stored
// before about that run.
func (s *Store) SaveCrashes(ctx context.Context, runID string, crashes []Crash) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM crashes WHERE run_id = ?`, runID); err != nil {
			return err
		}
		for i, crash := range crashes {
			lines, err := json.Marshal(crash.Lines)
			if err != nil {
				return err
			}
			var started int64
			if !crash.StartedAt.IsZero() {
				started = crash.StartedAt.UnixMicro()
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO crashes (run_id, sequence, `+crashColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				runID, i+1, crash.ContainerID, crash.Container, crash.Workload, crash.Service, started, crash.Restarts, crash.Reason, crash.Hint, crash.Missing, string(lines)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `
			DELETE FROM crashes WHERE run_id IN (
				SELECT id FROM (
					SELECT id, SUM(size) OVER (ORDER BY sequence DESC) AS total
					FROM runs JOIN (SELECT run_id, SUM(octet_length(lines)) AS size FROM crashes GROUP BY run_id) ON run_id = id
				) WHERE total > ? AND id <> ?)`, maxCrashBytes, runID)
		return err
	})
	if err != nil {
		return fmt.Errorf("store crash reports: %w", err)
	}
	return nil
}

// Crashes returns why containers did not start during a run.
func (s *Store) Crashes(ctx context.Context, runID string) ([]Crash, error) {
	return query(ctx, s.db, scanCrash, `SELECT `+crashColumns+` FROM crashes WHERE run_id = ? ORDER BY sequence`, runID)
}

// LastCrash returns why a container did not start the last time that this has happened in a run,
// with only what tells which start it was.
func (s *Store) LastCrash(ctx context.Context, containerID string) (Crash, error) {
	list, err := query(ctx, s.db, func(scan func(...any) error) (Crash, error) {
		crash, started := Crash{ContainerID: containerID}, int64(0)
		err := scan(&started, &crash.Restarts, &crash.Reason)
		crash.StartedAt = startOf(started)
		return crash, err
	}, `
		SELECT started_at, restarts, reason FROM crashes WHERE container_id = ?
		ORDER BY (SELECT sequence FROM runs WHERE id = run_id) DESC LIMIT 1`, containerID)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Crash{}, err
	}
	return list[0], nil
}

// startOf reads when a container has started. Zero means never.
func startOf(micros int64) time.Time {
	if micros == 0 {
		return time.Time{}
	}
	return fromMicros(micros)
}
