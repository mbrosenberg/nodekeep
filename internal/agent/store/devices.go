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
	// maxDevicesPerUser bounds how many browsers of one user the database remembers, and how many
	// sign-ins of strangers.
	maxDevicesPerUser = 100
	// deviceLifetime is how long Nodekeep recognizes a browser that nobody uses. Browsers keep no
	// cookie for longer either.
	deviceLifetime = 400 * 24 * time.Hour
	// unknownLifetime is how long one that nobody has accepted stays in the list after its last
	// sign-in.
	unknownLifetime = 30 * 24 * time.Hour
	// providerLifetime is how long the database remembers a session at the identity provider, which
	// ends long before.
	providerLifetime = 30 * 24 * time.Hour
)

// Device is a browser with which somebody has signed in.
type Device struct {
	ID, Subject string
	// Token is a hash of what the browser has in its cookie.
	Token string
	// Replaced is the ID of the session that the browser had until this sign-in, or empty. It
	// proves that a browser was signed in before Nodekeep gave them tokens.
	Replaced string
	// Domain is the one at which the cookies are. Another one is a new beginning for everybody.
	Domain string
	// Browser says what it is in words, and Address and Origin where it was at the last sign-in.
	Browser, Address, Origin string
	// Provider is the session at the identity provider of this sign-in. Empty if nobody knows.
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

// Stranger is the first sign-in of a device that nobody had seen before.
type Stranger struct {
	// ID is higher than that of each earlier one.
	ID int64
	// Name is that of the user.
	Subject, Name, Browser, Origin string
}

// recognize stores that a device signs in, and fills in what is known about it. The first device
// of a user is no stranger.
func recognize(ctx context.Context, tx *sql.Tx, device *Device, now time.Time) error {
	if err := forgetDevices(ctx, tx, device.Subject, now); err != nil {
		return err
	}
	var first int64
	err := tx.QueryRowContext(ctx, `SELECT id, known, first_at FROM devices WHERE subject = ?1 AND token IN (?2, ?3) ORDER BY token = ?2 DESC LIMIT 1`, device.Subject, device.Token, device.Replaced).
		Scan(&device.ID, &device.Known, &first)
	isNew := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isNew {
		return err
	}
	if isNew {
		device.ID, first = rand.Text(), now.UnixMicro()
		// The mark is in the user, because the devices of somebody who was away for long are gone.
		if err := tx.QueryRowContext(ctx, `SELECT device_domain <> ? FROM users WHERE subject = ?`, device.Domain, device.Subject).Scan(&device.Known); err != nil {
			return err
		}
	}
	device.First, device.Last = optionalTime(first), now
	statements := []statement{
		{`INSERT INTO devices (id, subject, token, browser, address, origin, known, first_at, last_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO UPDATE
			SET token = excluded.token, browser = excluded.browser, address = excluded.address, origin = excluded.origin, last_at = excluded.last_at`,
			[]any{device.ID, device.Subject, device.Token, device.Browser, device.Address, device.Origin, device.Known, first, now.UnixMicro()}},
		{`INSERT INTO provider_sessions (device, id, at) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET at = excluded.at`, []any{device.ID, device.Provider, now.UnixMicro()}},
		// The same browser can have had one session from before at each address.
		{`UPDATE sessions SET device = ? WHERE id = ? AND subject = ?`, []any{device.ID, device.Replaced, device.Subject}},
		{`UPDATE users SET device_domain = ? WHERE subject = ?`, []any{device.Domain, device.Subject}},
	}
	if isNew && !device.Known {
		statements = append(statements, statement{`INSERT INTO strangers (subject, browser, origin, at) VALUES (?, ?, ?, ?)`, []any{device.Subject, device.Browser, device.Origin, now.UnixMicro()}})
	}
	return execute(ctx, tx, statements...)
}

// forgetDevices removes what is too old, and makes place for one more device of a user.
func forgetDevices(ctx context.Context, tx *sql.Tx, subject string, now time.Time) error {
	before := func(lifetime time.Duration) int64 { return now.Add(-lifetime).UnixMicro() }
	return execute(ctx, tx,
		statement{`DELETE FROM devices WHERE last_at < CASE known WHEN 1 THEN ? ELSE ? END AND id NOT IN (SELECT device FROM sessions)`, []any{before(deviceLifetime), before(unknownLifetime)}},
		statement{`DELETE FROM devices WHERE subject = ?1 AND id NOT IN (SELECT device FROM sessions)
			AND id NOT IN (SELECT id FROM devices WHERE subject = ?1 ORDER BY last_at DESC, rowid DESC LIMIT ?2)`, []any{subject, maxDevicesPerUser - 1}},
		statement{`DELETE FROM provider_sessions WHERE at < ?`, []any{before(providerLifetime)}},
		statement{`DELETE FROM strangers WHERE at < ?`, []any{before(unknownLifetime)}},
		statement{`DELETE FROM strangers WHERE subject = ?1 AND id NOT IN (SELECT id FROM strangers WHERE subject = ?1 ORDER BY id DESC LIMIT ?2)`, []any{subject, maxDevicesPerUser - 1}},
	)
}

// statement is one that returns nothing.
type statement struct {
	text string
	args []any
}

func execute(ctx context.Context, tx *sql.Tx, statements ...statement) error {
	for _, s := range statements {
		if _, err := tx.ExecContext(ctx, s.text, s.args...); err != nil {
			return err
		}
	}
	return nil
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
		SELECT d.id, d.subject, u.name, d.browser, d.address, d.origin, d.known, d.first_at, d.last_at, s.id, s.host, s.idle_at, s.expires_at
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
		if err := rows.Scan(&device.ID, &device.Subject, &device.Name, &device.Browser, &device.Address, &device.Origin, &device.Known, &first, &last, &id, &host, &idle, &expires); err != nil {
			return nil, fmt.Errorf("list devices: %w", err)
		}
		if len(devices) == 0 || devices[len(devices)-1].ID != device.ID {
			device.First, device.Last = optionalTime(first), fromMicros(last)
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

// LastSignIns returns when each user has signed in the last time, by their subjects.
func (s *Store) LastSignIns(ctx context.Context) (map[string]time.Time, error) {
	type signIn struct {
		subject string
		at      int64
	}
	list, err := query(ctx, s.db, func(scan func(...any) error) (item signIn, err error) {
		return item, scan(&item.subject, &item.at)
	}, `SELECT subject, MAX(last_at) FROM devices GROUP BY subject`)
	last := make(map[string]time.Time, len(list))
	for _, item := range list {
		last[item.subject] = fromMicros(item.at)
	}
	return last, err
}

// Device returns a device of a user, also one that is not signed in, or ErrNotFound.
func (s *Store) Device(ctx context.Context, subject, id string) (Device, error) {
	device := Device{ID: id, Subject: subject}
	err := s.db.QueryRowContext(ctx, `SELECT browser, known FROM devices WHERE id = ? AND subject = ?`, id, subject).Scan(&device.Browser, &device.Known)
	if errors.Is(err, sql.ErrNoRows) {
		return device, ErrNotFound
	}
	if err != nil {
		return device, fmt.Errorf("read device: %w", err)
	}
	return device, nil
}

// ProviderSessions returns the sessions at the identity provider with which a device has signed in.
// One that nobody knows is empty.
func (s *Store) ProviderSessions(ctx context.Context, device string) ([]string, error) {
	return query(ctx, s.db, scanID, `SELECT id FROM provider_sessions WHERE device = ? ORDER BY id`, device)
}

// Strangers returns the first sign-ins of devices that nobody had seen before, also of those that
// somebody has accepted or signed out since. The oldest comes first.
func (s *Store) Strangers(ctx context.Context) ([]Stranger, error) {
	return query(ctx, s.db, func(scan func(...any) error) (item Stranger, err error) {
		err = scan(&item.ID, &item.Subject, &item.Name, &item.Browser, &item.Origin)
		return item, err
	}, `SELECT id, subject, name, browser, origin FROM strangers JOIN users USING (subject) ORDER BY id`)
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
