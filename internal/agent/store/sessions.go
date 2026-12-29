package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	// maxSessionsPerUser is how many browsers of one user can be signed in. The
	// one that was not used for the longest time has to sign in again.
	maxSessionsPerUser = 10
	// maxNameRunes bounds the name of a user in the history.
	maxNameRunes = 100
)

// User is a person at the identity provider.
type User struct {
	Subject string
	Name    string
	Email   string
	Groups  []string
}

// Actor returns the name under which the history records the user. It always ends with
// the subject, because names and email addresses can change.
func (u User) Actor() string {
	name := u.Name
	if name == "" || name == u.Subject {
		return u.Subject
	}
	if runes := []rune(name); len(runes) > maxNameRunes {
		name = string(runes[:maxNameRunes])
	}
	return name + " (" + u.Subject + ")"
}

// In reports whether the user is a member of group.
func (u User) In(group string) bool { return slices.Contains(u.Groups, group) }

// Session is a signed-in browser. ID is a hash of its token, so that a copy of the
// database does not contain usable ones.
type Session struct {
	ID string
	User
	CreatedAt, LastSeenAt, ExpiresAt time.Time
}

// CreateSession adds a session, and removes those that have expired or were last
// used before idleSince.
func (s *Store) CreateSession(ctx context.Context, session Session, idleSince time.Time) error {
	groups, err := json.Marshal(session.Groups)
	if err != nil {
		return err
	}
	err = write(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR last_seen_at <= ?`, session.CreatedAt.UnixMicro(), idleSince.UnixMicro()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM sessions WHERE subject = ?1
			AND id NOT IN (SELECT id FROM sessions WHERE subject = ?1 ORDER BY last_seen_at DESC, rowid DESC LIMIT ?2)`,
			session.Subject, maxSessionsPerUser-1); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO sessions (id, subject, name, email, groups, created_at, last_seen_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			session.ID, session.Subject, session.Name, session.Email, string(groups),
			session.CreatedAt.UnixMicro(), session.LastSeenAt.UnixMicro(), session.ExpiresAt.UnixMicro())
		return err
	})
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// Session returns the session with the given ID, even if it has expired.
func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	session := Session{ID: id}
	var groups string
	var created, seen, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT subject, name, email, groups, created_at, last_seen_at, expires_at FROM sessions WHERE id = ?`, id).
		Scan(&session.Subject, &session.Name, &session.Email, &groups, &created, &seen, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("read session: %w", err)
	}
	if err := json.Unmarshal([]byte(groups), &session.Groups); err != nil {
		return Session{}, fmt.Errorf("read session: %w", err)
	}
	session.CreatedAt, session.LastSeenAt, session.ExpiresAt = fromMicros(created), fromMicros(seen), fromMicros(expires)
	return session, nil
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

// DeleteSessionsOf signs a user out everywhere.
func (s *Store) DeleteSessionsOf(ctx context.Context, subject string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE subject = ?`, subject); err != nil {
		return fmt.Errorf("delete sessions: %w", err)
	}
	return nil
}
