package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// What has become of an email.
const (
	EmailSent    = "sent"
	EmailFailed  = "failed"
	EmailUnknown = "unknown"
	EmailLimited = "limited"
)

const (
	// emailDay is the time to which a limit belongs. It goes on with each email, so that nobody can
	// send twice as many around midnight.
	emailDay = 24 * time.Hour
	// emailLifetime is how long the history has an email, except for the last one of each app.
	emailLifetime = 30 * emailDay
	// maxEmailsPerApp bounds the history of an app without a limit, or with one that never works.
	// Whatever counts for the limit stays.
	maxEmailsPerApp = 1000
	// maxFailures is how many emails of an app may fail in failureTime. After more, a mail server
	// could take the node for an attacker.
	maxFailures = 30
	failureTime = 10 * time.Minute
)

var (
	// ErrEmailLimit means that an app has sent as many emails as it may in a day.
	ErrEmailLimit = errors.New("too many emails in a day")
	// ErrEmailsFail means that too many emails of an app have just failed.
	ErrEmailsFail = errors.New("too many emails have failed")
)

// Email is an email that an app has sent.
type Email struct {
	ID         int64
	App        string
	At         time.Time
	Recipients int
	// Result is empty while the email is on its way.
	Result  string
	Problem string
}

// BeginEmail stores that an app sends an email, and returns its ID. It counts for the limit at
// once, once for each recipient, unless it turns out that nobody has it. A limit of 0 is none. The
// history has only the first email of a day above the limit, and the ID is 0 for the others.
func (s *Store) BeginEmail(ctx context.Context, app string, recipients, limit int, at time.Time) (int64, error) {
	var id int64
	var refused error
	day := at.Add(-emailDay).UnixMicro()
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		var failures, sent, limited int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FILTER (WHERE result IN ('failed', 'unknown') AND at > ?2), COALESCE(SUM(recipients) FILTER (WHERE result IN ('', 'sent', 'unknown')), 0), COUNT(*) FILTER (WHERE result = 'limited')
			FROM emails WHERE app = ?1 AND at > ?3`, app, at.Add(-failureTime).UnixMicro(), day).Scan(&failures, &sent, &limited); err != nil {
			return err
		}
		add := func(result string) error {
			done, err := tx.ExecContext(ctx, `INSERT INTO emails (app, at, recipients, result, problem) VALUES (?, ?, ?, ?, '')`, app, at.UnixMicro(), recipients, result)
			if err != nil {
				return err
			}
			id, err = done.LastInsertId()
			return err
		}
		switch {
		case limit > 0 && sent+recipients > limit:
			refused = ErrEmailLimit
			if limited > 0 {
				return nil
			}
			return add(EmailLimited)
		case failures >= maxFailures:
			refused = ErrEmailsFail
			return nil
		}
		if err := add(""); err != nil {
			return err
		}
		return execute(ctx, tx,
			statement{`DELETE FROM emails WHERE at < ? AND id NOT IN (SELECT MAX(id) FROM emails GROUP BY app)`, []any{at.Add(-emailLifetime).UnixMicro()}},
			statement{`DELETE FROM emails WHERE app = ?1 AND (result = 'failed' OR at < ?2) AND id NOT IN (SELECT id FROM emails WHERE app = ?1 ORDER BY id DESC LIMIT ?3)`, []any{app, day, maxEmailsPerApp}},
		)
	})
	if err != nil {
		return 0, fmt.Errorf("store email: %w", err)
	}
	return id, refused
}

// EndEmail stores what has become of an email.
func (s *Store) EndEmail(ctx context.Context, id int64, result, problem string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE emails SET result = ?, problem = ? WHERE id = ?`, result, problem, id)
	return err
}

// EndEmails stores the same problem for all emails that are on their way. The mail server may have
// them.
func (s *Store) EndEmails(ctx context.Context, problem string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE emails SET result = 'unknown', problem = ? WHERE result = ''`, problem)
	return err
}

// ForgetEmails removes the history of an app.
func (s *Store) ForgetEmails(ctx context.Context, app string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM emails WHERE app = ?`, app)
	return err
}

const emailColumns = `id, app, at, recipients, result, problem`

func scanEmail(scan func(...any) error) (Email, error) {
	var email Email
	var at int64
	err := scan(&email.ID, &email.App, &at, &email.Recipients, &email.Result, &email.Problem)
	email.At = fromMicros(at)
	return email, err
}

// Emails returns the last emails of an app. The newest one comes first.
func (s *Store) Emails(ctx context.Context, app string, count int) ([]Email, error) {
	return query(ctx, s.db, scanEmail, `SELECT `+emailColumns+` FROM emails WHERE app = ? ORDER BY id DESC LIMIT ?`, app, count)
}

// LastEmails returns the last email of each app.
func (s *Store) LastEmails(ctx context.Context) ([]Email, error) {
	return query(ctx, s.db, scanEmail, `SELECT `+emailColumns+` FROM emails WHERE id IN (SELECT MAX(id) FROM emails GROUP BY app)`)
}

// LimitedEmails returns the emails of the last day that were the first ones above the limit of
// their app.
func (s *Store) LimitedEmails(ctx context.Context, now time.Time) ([]Email, error) {
	return query(ctx, s.db, scanEmail, `SELECT `+emailColumns+` FROM emails WHERE result = 'limited' AND at > ? ORDER BY id`, now.Add(-emailDay).UnixMicro())
}
