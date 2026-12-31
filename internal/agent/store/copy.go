package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CopyTo writes a copy of the database to a new file, while others use the database.
func (s *Store) CopyTo(ctx context.Context, path string) error {
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("copy database: %w", err)
	}
	return nil
}

// Check reports whether a copy of a database is complete.
func Check(ctx context.Context, path string) (err error) {
	copied, err := Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, copied.Close()) }()
	var result string
	if err := copied.db.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("the database is damaged: " + result)
	}
	_, err = copied.VerifyAudit(ctx)
	return err
}

// Import takes over the documents, the history, and the runs of a copy of another database.
// What has happened here so far comes after them.
func (s *Store) Import(ctx context.Context, path string) error {
	// It may come from an older version of Nodekeep.
	if err := Check(ctx, path); err != nil {
		return err
	}
	var own []AuditEvent
	if err := s.eachAudit(ctx, `ORDER BY sequence`, func(event AuditEvent) error {
		own = append(own, event)
		return nil
	}); err != nil {
		return err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS old`, path); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), `DETACH DATABASE old`) }()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := merge(ctx, tx, own); err != nil {
		return fmt.Errorf("import database: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.auditCheckMu.Lock()
	defer s.auditCheckMu.Unlock()
	s.auditChecked, s.auditProblem, s.auditHead = false, nil, AuditEvent{}
	return nil
}

func merge(ctx context.Context, tx *sql.Tx, own []AuditEvent) error {
	// Nothing else may change the history, so these triggers are gone for a moment only.
	triggers, err := query(ctx, tx, func(scan func(...any) error) (trigger [2]string, err error) {
		return trigger, scan(&trigger[0], &trigger[1])
	}, `SELECT name, sql FROM main.sqlite_master WHERE type = 'trigger' AND tbl_name = 'audit_events'`)
	if err != nil {
		return err
	}
	for _, trigger := range triggers {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER main.`+trigger[0]); err != nil {
			return err
		}
	}
	for _, statement := range []string{
		`DELETE FROM main.documents`,
		`INSERT INTO main.documents SELECT * FROM old.documents`,
		`UPDATE main.runs SET sequence = sequence + (SELECT COALESCE(MAX(sequence), 0) FROM old.runs) + (SELECT COALESCE(MAX(sequence), 0) FROM main.runs)`,
		`INSERT INTO main.runs SELECT * FROM old.runs WHERE status <> 'running' AND id NOT IN (SELECT id FROM main.runs)`,
		// Nothing of what the runs of the other node have left behind is on this one.
		`UPDATE main.runs SET recovery = '' WHERE id IN (SELECT id FROM old.runs)`,
		`INSERT INTO main.run_lines SELECT * FROM old.run_lines WHERE run_id IN (SELECT id FROM old.runs WHERE status <> 'running') AND run_id NOT IN (SELECT run_id FROM main.run_lines)`,
		`INSERT INTO main.crashes SELECT * FROM old.crashes WHERE run_id IN (SELECT id FROM old.runs WHERE status <> 'running') AND run_id NOT IN (SELECT run_id FROM main.crashes)`,
		`INSERT INTO main.emails (app, at, recipients, result, problem) SELECT app, at, recipients, result, problem FROM old.emails WHERE result <> '' AND app NOT IN (SELECT app FROM main.emails) ORDER BY id`,
		`DELETE FROM main.audit_events`,
		`INSERT INTO main.audit_events SELECT * FROM old.audit_events`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	for _, event := range own {
		if err := chain(ctx, tx, event.AuditRecord); err != nil {
			return err
		}
	}
	for _, trigger := range triggers {
		if _, err := tx.ExecContext(ctx, trigger[1]); err != nil {
			return err
		}
	}
	return nil
}
