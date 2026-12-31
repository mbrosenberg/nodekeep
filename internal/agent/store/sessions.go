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
	// Device is the ID of the one that has signed in.
	Device string
	// IdleAt is when the session ends unless it is used, and ExpiresAt when it ends anyway.
	IdleAt, ExpiresAt time.Time
}

// CreateSession adds a session of a device, and removes those that have ended by now. It returns
// what is known about the device.
func (s *Store) CreateSession(ctx context.Context, session Session, device Device, now time.Time) (Device, error) {
	groups, err := json.Marshal(session.Groups)
	if err != nil {
		return device, err
	}
	err = write(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO users (subject, name, username, email, groups) VALUES (?, ?, ?, ?, ?) ON CONFLICT (subject) DO UPDATE
			SET name = excluded.name, username = excluded.username, email = excluded.email, groups = excluded.groups`,
			session.Subject, session.Name, session.Username, session.Email, string(groups)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE min(expires_at, idle_at) <= ?`, now.UnixMicro()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM sessions WHERE subject = ?1 AND host = ?2
			AND id NOT IN (SELECT id FROM sessions WHERE subject = ?1 AND host = ?2 ORDER BY idle_at DESC, rowid DESC LIMIT ?3)`,
			session.Subject, session.Host, maxSessionsPerUser-1); err != nil {
			return err
		}
		device.Subject = session.Subject
		if err := recognize(ctx, tx, &device, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO sessions (id, subject, host, device, idle_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
			session.ID, session.Subject, session.Host, device.ID, session.IdleAt.UnixMicro(), session.ExpiresAt.UnixMicro())
		return err
	})
	if err != nil {
		return device, fmt.Errorf("create session: %w", err)
	}
	return device, nil
}

// Session returns the session with the given ID, even if it has expired.
func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	session := Session{ID: id}
	var groups string
	var idle, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT subject, host, device, name, username, email, groups, idle_at, expires_at FROM sessions JOIN users USING (subject) WHERE id = ?`, id).
		Scan(&session.Subject, &session.Host, &session.Device, &session.Name, &session.Username, &session.Email, &groups, &idle, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("read session: %w", err)
	}
	if err := json.Unmarshal([]byte(groups), &session.Groups); err != nil {
		return Session{}, fmt.Errorf("read session: %w", err)
	}
	session.IdleAt, session.ExpiresAt = fromMicros(idle), fromMicros(expires)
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

// DeleteSessionsOf signs a user out everywhere, and returns the IDs of the sessions. It forgets
// the devices that nobody has accepted.
func (s *Store) DeleteSessionsOf(ctx context.Context, subject string) ([]string, error) {
	return s.deleteSessions(ctx, "subject", "subject", subject)
}

// DeleteSessionsOn signs a device out, and returns the IDs of the sessions. It forgets the device
// if nobody has accepted it.
func (s *Store) DeleteSessionsOn(ctx context.Context, device string) ([]string, error) {
	return s.deleteSessions(ctx, "device", "id", device)
}

func scanID(scan func(...any) error) (id string, err error) {
	err = scan(&id)
	return id, err
}

// deleteSessions removes the sessions, and the unknown devices, that have a value in a column. Those
// at the identity provider have to end before.
func (s *Store) deleteSessions(ctx context.Context, ofSession, ofDevice, value string) (ids []string, err error) {
	err = write(ctx, s.db, func(tx *sql.Tx) error {
		ids, err = query(ctx, tx, scanID, `DELETE FROM sessions WHERE `+ofSession+` = ? RETURNING id`, value)
		if err != nil {
			return err
		}
		return execute(ctx, tx,
			statement{`DELETE FROM provider_sessions WHERE device IN (SELECT id FROM devices WHERE ` + ofDevice + ` = ?)`, []any{value}},
			statement{`DELETE FROM devices WHERE known = 0 AND ` + ofDevice + ` = ?`, []any{value}},
		)
	})
	if err != nil {
		return nil, fmt.Errorf("delete sessions: %w", err)
	}
	return ids, nil
}
