package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

// RemoveFact forgets something.
func (s *Store) RemoveFact(ctx context.Context, kind, name string) error {
	return write(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM facts WHERE kind = ? AND name = ?", kind, name)
		return err
	})
}

// Fact returns what the node has found out about something, or ErrNotFound.
func Fact[T any](ctx context.Context, s *Store, kind, name string) (T, error) {
	var value T
	var content string
	err := s.db.QueryRowContext(ctx, "SELECT content FROM facts WHERE kind = ? AND name = ?", kind, name).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal([]byte(content), &value); err != nil {
		return value, fmt.Errorf("read the fact %s/%s: %w", kind, name, err)
	}
	return value, nil
}

// Facts returns all facts of a kind by name.
func Facts[T any](ctx context.Context, s *Store, kind string) (map[string]T, error) {
	type fact struct{ name, content string }
	rows, err := query(ctx, s.db, func(rows *sql.Rows) (fact, error) {
		var item fact
		return item, rows.Scan(&item.name, &item.content)
	}, "SELECT name, content FROM facts WHERE kind = ?", kind)
	if err != nil {
		return nil, err
	}
	values := make(map[string]T, len(rows))
	for _, row := range rows {
		var value T
		if err := json.Unmarshal([]byte(row.content), &value); err != nil {
			return nil, fmt.Errorf("read the fact %s/%s: %w", kind, row.name, err)
		}
		values[row.name] = value
	}
	return values, nil
}
