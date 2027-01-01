package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// SaveFact stores what the node has found out about something. Unlike a document, it has no
// earlier versions.
func (s *Store) SaveFact(ctx context.Context, kind, name string, value any) error {
	content, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return write(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO facts (kind, name, found_at, content) VALUES (?, ?, ?, ?)
			ON CONFLICT (kind, name) DO UPDATE SET found_at = excluded.found_at, content = excluded.content`,
			kind, name, time.Now().UnixMicro(), string(content))
		return err
	})
}

// ForgetFacts removes the facts of a kind that nobody has found again since a time.
func (s *Store) ForgetFacts(ctx context.Context, kind string, before time.Time) error {
	return write(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM facts WHERE kind = ? AND found_at < ?", kind, before.UnixMicro())
		return err
	})
}

// RemoveFact forgets something.
func (s *Store) RemoveFact(ctx context.Context, kind, name string) error {
	return write(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM facts WHERE kind = ? AND name = ?", kind, name)
		return err
	})
}

// RemoveFactsBelow forgets all whose names begin with a name and a slash.
func (s *Store) RemoveFactsBelow(ctx context.Context, kind, name string) error {
	return write(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM facts WHERE kind = ? AND name > ? AND name < ?", kind, name+"/", name+"0")
		return err
	})
}

// Fact returns what the node has found out about something, or ErrNotFound.
func Fact[T any](ctx context.Context, s *Store, kind, name string) (T, error) {
	var none T
	var content string
	err := s.db.QueryRowContext(ctx, "SELECT content FROM facts WHERE kind = ? AND name = ?", kind, name).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return none, ErrNotFound
	}
	if err != nil {
		return none, err
	}
	return Decode[T](Document{Kind: kind, Name: name, Content: content})
}

// OptionalFact is like Fact, but returns an empty value if there is nothing.
func OptionalFact[T any](ctx context.Context, s *Store, kind, name string) (T, error) {
	value, err := Fact[T](ctx, s, kind, name)
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	return value, err
}

// Facts returns everything of a kind, by its name.
func Facts[T any](ctx context.Context, s *Store, kind string) (map[string]T, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name, content FROM facts WHERE kind = ?", kind)
	return readFacts[T](kind, rows, err)
}

// FactsBelow returns those whose names begin with a name and a slash. In the order of names, the
// character after the slash is the zero.
func FactsBelow[T any](ctx context.Context, s *Store, kind, name string) (map[string]T, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name, content FROM facts WHERE kind = ? AND name > ? AND name < ?", kind, name+"/", name+"0")
	return readFacts[T](kind, rows, err)
}

func readFacts[T any](kind string, rows *sql.Rows, err error) (map[string]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facts := map[string]T{}
	for rows.Next() {
		document := Document{Kind: kind}
		if err := rows.Scan(&document.Name, &document.Content); err != nil {
			return nil, err
		}
		if facts[document.Name], err = Decode[T](document); err != nil {
			return nil, err
		}
	}
	return facts, rows.Err()
}
