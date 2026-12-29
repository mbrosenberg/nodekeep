package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Identity describes an authenticated user.
type Identity struct {
	Subject         string
	DisplayName     string
	Email           string
	Groups          []string
	Method          string
	Passkey         bool
	AuthenticatedAt time.Time
}

// maxEmailBytes is the longest address that can receive mail (RFC 5321).
const maxEmailBytes = 254

// Actor returns the name under which the audit log records the user. It always
// ends with the subject, because users may be able to change their email address
// at the provider, even to that of someone else.
func (i Identity) Actor() string {
	if i.Email == "" || len(i.Email) > maxEmailBytes {
		return i.Subject
	}
	return i.Email + " (" + i.Subject + ")"
}

// Session is a signed-in browser. ID is a hash of the cookie value, so that a
// copy of the database does not contain usable cookies.
type Session struct {
	ID string
	Identity
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
	// StepUpAt is when the user last confirmed their identity in this session. It
	// is zero if they have not.
	StepUpAt time.Time
}

// CreateSession adds a session, which starts without a step-up.
func (s *Store) CreateSession(ctx context.Context, session Session) error {
	groups, err := json.Marshal(session.Groups)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO sessions (id, subject, display_name, email, groups, method, passkey, authenticated_at, created_at, last_seen_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		session.ID, session.Subject, session.DisplayName, session.Email, string(groups), session.Method, session.Passkey,
		session.AuthenticatedAt.UnixMicro(), session.CreatedAt.UnixMicro(), session.LastSeenAt.UnixMicro(), session.ExpiresAt.UnixMicro())
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// Session returns the session with the given ID, even if it has expired.
func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	session := Session{ID: id}
	var groups string
	var authenticated, created, seen, expires int64
	var stepUp sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT subject, display_name, email, groups, method, passkey, authenticated_at, created_at, last_seen_at, expires_at, step_up_at
		FROM sessions WHERE id = ?`, id).
		Scan(&session.Subject, &session.DisplayName, &session.Email, &groups, &session.Method, &session.Passkey, &authenticated, &created, &seen, &expires, &stepUp)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("read session: %w", err)
	}
	if err := json.Unmarshal([]byte(groups), &session.Groups); err != nil {
		return Session{}, fmt.Errorf("read session groups: %w", err)
	}
	session.AuthenticatedAt, session.CreatedAt = fromMicros(authenticated), fromMicros(created)
	session.LastSeenAt, session.ExpiresAt = fromMicros(seen), fromMicros(expires)
	if stepUp.Valid {
		session.StepUpAt = fromMicros(stepUp.Int64)
	}
	return session, nil
}

// SetSessionIdentity changes the user of an existing session. A step-up of the
// previous user does not count for the new one.
func (s *Store) SetSessionIdentity(ctx context.Context, id string, identity Identity) error {
	groups, err := json.Marshal(identity.Groups)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET subject = ?, display_name = ?, email = ?, groups = ?, method = ?, passkey = ?, authenticated_at = ?, step_up_at = NULL WHERE id = ?`,
		identity.Subject, identity.DisplayName, identity.Email, string(groups), identity.Method, identity.Passkey, identity.AuthenticatedAt.UnixMicro(), id)
	return requireRow(result, err)
}

// SetSessionStepUp records that the user of a session has confirmed their
// identity. It returns ErrNotFound if the session has ended or now belongs to
// someone other than subject.
func (s *Store) SetSessionStepUp(ctx context.Context, id, subject string, at time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE sessions SET step_up_at = ? WHERE id = ? AND subject = ?`, at.UnixMicro(), id, subject)
	return requireRow(result, err)
}

// requireRow returns ErrNotFound if an update changed nothing.
func requireRow(result sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("update session: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchSession records that a session was used.
func (s *Store) TouchSession(ctx context.Context, id string, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, at.UnixMicro(), id); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

// DeleteSession removes a session. It succeeds if there is none.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// PruneSessions removes sessions that expired before now or were last used
// before idleSince, and then makes room for one more session of subject.
//
// Of the sessions of subject it keeps the perSubject-1 most recently used ones;
// zero means that subject may have any number. If the table still holds total
// sessions or more, it removes the least recently used session of whoever has
// the most. So a user who signs in again and again replaces their own sessions,
// and never those of others.
//
// Users in the group protected lose a session to the limit of the table only
// once nobody else has one, unless protected is empty. Many users together
// cannot end the sessions of the administrators this way either.
func (s *Store) PruneSessions(ctx context.Context, now, idleSince time.Time, subject string, perSubject, total int, protected string) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR last_seen_at <= ?`, now.UnixMicro(), idleSince.UnixMicro()); err != nil {
			return err
		}
		if perSubject > 0 {
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM sessions WHERE subject = ?1
				AND id NOT IN (SELECT id FROM sessions WHERE subject = ?1 ORDER BY last_seen_at DESC, rowid DESC LIMIT ?2)`,
				subject, perSubject-1); err != nil {
				return err
			}
		}
		for {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&count); err != nil {
				return err
			}
			if count < max(total, 1) {
				return nil
			}
			// The groups are a JSON list, or null.
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM sessions WHERE id = (
					SELECT id FROM sessions WHERE subject = (
						SELECT subject FROM sessions GROUP BY subject
						ORDER BY MAX(?1 <> '' AND EXISTS (SELECT 1 FROM json_each(sessions.groups) WHERE json_each.value = ?1)),
							COUNT(*) DESC, MIN(last_seen_at), subject LIMIT 1)
					ORDER BY last_seen_at, rowid LIMIT 1)`, protected); err != nil {
				return err
			}
		}
	})
	if err != nil {
		return fmt.Errorf("prune sessions: %w", err)
	}
	return nil
}

// RotateSession gives the session id of subject the new ID newID, with a step-up
// at stepUpAt. The old ID keeps working until oldExpires at the latest, for
// requests that are under way, but without any step-up. It returns ErrNotFound
// if the session has ended or now belongs to someone else.
func (s *Store) RotateSession(ctx context.Context, id, subject, newID string, stepUpAt, oldExpires time.Time) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO sessions (id, subject, display_name, email, groups, method, passkey, authenticated_at, created_at, last_seen_at, expires_at, step_up_at)
			SELECT ?, subject, display_name, email, groups, method, passkey, authenticated_at, created_at, last_seen_at, expires_at, ?
			FROM sessions WHERE id = ? AND subject = ?`, newID, stepUpAt.UnixMicro(), id, subject)
		if err := requireRow(result, err); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET step_up_at = NULL, expires_at = MIN(expires_at, ?) WHERE id = ?`, oldExpires.UnixMicro(), id)
		return err
	})
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("rotate session: %w", err)
	}
	return err
}
