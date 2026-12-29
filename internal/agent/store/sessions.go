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
	// maxSessionsPerUser is how many browsers of one user can be signed in at one address. The
	// one that was not used for the longest time has to sign in again.
	maxSessionsPerUser = 10
	// maxNameRunes bounds the name of a user in the history.
	maxNameRunes = 100
)

// User is a person at the identity provider.
type User struct {
	Subject string
	Name    string
	// Username is how apps know the user.
	Username string
	Email    string
	Groups   []string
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
	// Host is the address of the app that the session is for. It is empty for Nodekeep itself.
	Host string
	User
	CreatedAt time.Time
	// IdleAt is when the session ends unless it is used, and ExpiresAt when it ends anyway.
	IdleAt, ExpiresAt time.Time
}

// CreateSession adds a session, and removes those that have ended.
func (s *Store) CreateSession(ctx context.Context, session Session) error {
	groups, err := json.Marshal(session.Groups)
	if err != nil {
		return err
	}
	err = write(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO users (subject, name, username, email, groups) VALUES (?, ?, ?, ?, ?) ON CONFLICT (subject) DO UPDATE
			SET name = excluded.name, username = excluded.username, email = excluded.email, groups = excluded.groups`,
			session.Subject, session.Name, session.Username, session.Email, string(groups)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE min(expires_at, idle_at) <= ?`, session.CreatedAt.UnixMicro()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM sessions WHERE subject = ?1 AND host = ?2
			AND id NOT IN (SELECT id FROM sessions WHERE subject = ?1 AND host = ?2 ORDER BY idle_at DESC, rowid DESC LIMIT ?3)`,
			session.Subject, session.Host, maxSessionsPerUser-1); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO sessions (id, subject, host, created_at, idle_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
			session.ID, session.Subject, session.Host, session.CreatedAt.UnixMicro(), session.IdleAt.UnixMicro(), session.ExpiresAt.UnixMicro())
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
	var created, idle, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT subject, host, name, username, email, groups, created_at, idle_at, expires_at FROM sessions JOIN users USING (subject) WHERE id = ?`, id).
		Scan(&session.Subject, &session.Host, &session.Name, &session.Username, &session.Email, &groups, &created, &idle, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("read session: %w", err)
	}
	if err := json.Unmarshal([]byte(groups), &session.Groups); err != nil {
		return Session{}, fmt.Errorf("read session: %w", err)
	}
	session.CreatedAt, session.IdleAt, session.ExpiresAt = fromMicros(created), fromMicros(idle), fromMicros(expires)
	return session, nil
}

// TouchSession records that a session was used, and now lasts until idleAt.
func (s *Store) TouchSession(ctx context.Context, id string, idleAt time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET idle_at = ? WHERE id = ?`, idleAt.UnixMicro(), id); err != nil {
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

// UpdateUsers changes what all sessions of these users know about them. It leaves out those
// who have never signed in.
func (s *Store) UpdateUsers(ctx context.Context, users []User) error {
	return write(ctx, s.db, func(tx *sql.Tx) error {
		for _, user := range users {
			groups, err := json.Marshal(user.Groups)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE users SET name = ?, username = ?, email = ?, groups = ? WHERE subject = ?`,
				user.Name, user.Username, user.Email, string(groups), user.Subject); err != nil {
				return fmt.Errorf("update user: %w", err)
			}
		}
		return nil
	})
}

// DeleteSessionsOf signs a user out everywhere.
func (s *Store) DeleteSessionsOf(ctx context.Context, subject string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE subject = ?`, subject); err != nil {
		return fmt.Errorf("delete sessions: %w", err)
	}
	return nil
}
