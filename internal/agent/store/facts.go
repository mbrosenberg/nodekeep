package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Finding is something that the node has found out.
type Finding struct {
	Kind, Name string
	Value      any
}

func (f Finding) save(ctx context.Context, tx *sql.Tx) error {
	content, err := json.Marshal(f.Value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO facts (kind, name, found_at, content) VALUES (?, ?, ?, ?)
		ON CONFLICT (kind, name) DO UPDATE SET found_at = excluded.found_at, content = excluded.content`,
		f.Kind, f.Name, time.Now().UnixMicro(), string(content))
	return err
}

// SaveFact stores what the node has found out about something. Unlike a document, it has no
// earlier versions.
func (s *Store) SaveFact(ctx context.Context, kind, name string, value any) error {
	return s.SaveFacts(ctx, Finding{kind, name, value})
}

// SaveFacts is SaveFact for several things, of which the store then has all or none.
func (s *Store) SaveFacts(ctx context.Context, findings ...Finding) error {
	return write(ctx, s.db, func(tx *sql.Tx) error {
		for _, finding := range findings {
			if err := finding.save(ctx, tx); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveFactOf is SaveFact for what the node has found out about a document. It stores nothing if
// the document has another version by now.
func (s *Store) SaveFactOf(ctx context.Context, document Document, kind string, value any) error {
	return write(ctx, s.db, func(tx *sql.Tx) error {
		latest, err := latestVersion(ctx, tx, document.Kind, document.Name)
		if err != nil || latest.Version != document.Version {
			return err
		}
		return Finding{kind, document.Name, value}.save(ctx, tx)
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
