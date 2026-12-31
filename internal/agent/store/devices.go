package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	// maxDevicesPerUser bounds how many browsers of one user the database remembers.
	maxDevicesPerUser = 100
	// deviceLifetime is how long Nodekeep recognizes a browser that nobody uses. Browsers keep no
	// cookie for longer either.
	deviceLifetime = 400 * 24 * time.Hour
	// unknownLifetime is how long one that nobody has accepted stays in the list after its last
	// sign-in.
	unknownLifetime = 30 * 24 * time.Hour
)

// Device is a browser with which somebody has signed in.
type Device struct {
	ID, Subject string
	// Token is a hash of what the browser has in its cookie. It is empty for a browser that was
	// signed in before Nodekeep gave them one.
	Token string
	// Browser says what it is in words, and Address and Origin where it was at the last sign-in.
	Browser, Address, Origin string
	// Provider is its session at the identity provider.
	Provider string
	// Known tells that it is no stranger.
	Known bool
	// First is when it signed in for the first time, or zero if nobody knows. Last is the last time.
	First, Last time.Time
	// Name is that of the user, and Sessions are those that have not ended. Only Devices fills
	// them in.
	Name     string
	Sessions []Session
}

// recognize stores that a device signs in, and fills in what is known about it. The first device
// of a user is no stranger.
func recognize(ctx context.Context, tx *sql.Tx, device *Device, now time.Time) error {
	for _, statement := range []struct {
		text string
		args []any
	}{
		{`DELETE FROM devices WHERE last_at < CASE known WHEN 1 THEN ? ELSE ? END AND id NOT IN (SELECT device FROM sessions)`, []any{now.Add(-deviceLifetime).UnixMicro(), now.Add(-unknownLifetime).UnixMicro()}},
		{`DELETE FROM devices WHERE subject = ?1 AND id NOT IN (SELECT device FROM sessions)
			AND id NOT IN (SELECT id FROM devices WHERE subject = ?1 ORDER BY last_at DESC, rowid DESC LIMIT ?2)`, []any{device.Subject, maxDevicesPerUser - 1}},
	} {
		if _, err := tx.ExecContext(ctx, statement.text, statement.args...); err != nil {
			return err
		}
	}
	var first int64
	// A browser that was signed in before takes the place that was kept for it. Nobody can tell
	// which of several it is, so there is a place for each of them until its sessions end.
	err := tx.QueryRowContext(ctx, `SELECT id, known, first_at FROM devices WHERE subject = ? AND token IN (?, '') ORDER BY token DESC, id LIMIT 1`, device.Subject, device.Token).
		Scan(&device.ID, &device.Known, &first)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		device.ID, first = rand.Text(), now.UnixMicro()
		if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM devices WHERE subject = ? AND known = 1)`, device.Subject).Scan(&device.Known); err != nil {
			return err
		}
	case err != nil:
		return err
	}
	device.First, device.Last = optionalTime(first), now
	_, err = tx.ExecContext(ctx, `
		INSERT INTO devices (id, subject, token, browser, address, origin, provider, known, first_at, last_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO UPDATE
		SET token = excluded.token, browser = excluded.browser, address = excluded.address, origin = excluded.origin, provider = excluded.provider, last_at = excluded.last_at`,
		device.ID, device.Subject, device.Token, device.Browser, device.Address, device.Origin, device.Provider, device.Known, first, now.UnixMicro())
	return err
}

// optionalTime returns nothing for a time that nobody knows.
func optionalTime(micros int64) time.Time {
	if micros == 0 {
		return time.Time{}
	}
	return fromMicros(micros)
}

// Devices returns the devices that are signed in, and those that nobody has accepted. The last
// sign-in comes first.
func (s *Store) Devices(ctx context.Context, now time.Time) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.id, d.subject, u.name, d.browser, d.address, d.origin, d.provider, d.known, d.first_at, d.last_at, s.id, s.host, s.idle_at, s.expires_at
		FROM devices d JOIN users u ON u.subject = d.subject LEFT JOIN sessions s ON s.device = d.id AND min(s.expires_at, s.idle_at) > ?
		WHERE d.known = 0 OR s.id IS NOT NULL ORDER BY d.last_at DESC, d.id, s.expires_at`, now.UnixMicro())
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer rows.Close()
	var devices []Device
	for rows.Next() {
		var (
			device        Device
			first, last   int64
			id, host      sql.NullString
			idle, expires sql.NullInt64
		)
		if err := rows.Scan(&device.ID, &device.Subject, &device.Name, &device.Browser, &device.Address, &device.Origin, &device.Provider, &device.Known, &first, &last, &id, &host, &idle, &expires); err != nil {
			return nil, fmt.Errorf("list devices: %w", err)
		}
		if len(devices) == 0 || devices[len(devices)-1].ID != device.ID {
			device.First, device.Last = optionalTime(first), optionalTime(last)
			devices = append(devices, device)
		}
		if id.Valid {
			current := &devices[len(devices)-1]
			current.Sessions = append(current.Sessions, Session{ID: id.String, Host: host.String, Device: device.ID, IdleAt: fromMicros(idle.Int64), ExpiresAt: fromMicros(expires.Int64)})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	return devices, nil
}

// AcceptDevice notes whether a device is no stranger. It returns ErrNotFound if there is none.
func (s *Store) AcceptDevice(ctx context.Context, id string, known bool) error {
	result, err := s.db.ExecContext(ctx, `UPDATE devices SET known = ? WHERE id = ?`, known, id)
	if err != nil {
		return fmt.Errorf("accept device: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return errors.Join(err, ErrNotFound)
	}
	return nil
}

// ForgetDevicesOf removes all devices of a user who is gone. Their sessions have to end before.
func (s *Store) ForgetDevicesOf(ctx context.Context, subject string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE subject = ?`, subject); err != nil {
		return fmt.Errorf("forget devices: %w", err)
	}
	return nil
}
