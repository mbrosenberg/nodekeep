package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Document is one version of a text that users edit.
type Document struct {
	Kind, Name string
	Version    int
	CreatedAt  time.Time
	Actor      string
	Content    string
	Removed    bool
}

const documentColumns = `kind, name, version, created_at, actor, content, removed`

func scanDocument(scan func(...any) error) (Document, error) {
	var document Document
	var created int64
	err := scan(&document.Kind, &document.Name, &document.Version, &created, &document.Actor, &document.Content, &document.Removed)
	document.CreatedAt = fromMicros(created)
	return document, err
}

// SaveDocument adds the next version of a document, and returns its number. It
// adds none if the content is the same as before.
func (s *Store) SaveDocument(ctx context.Context, document Document) (version int, err error) {
	err = write(ctx, s.db, func(tx *sql.Tx) error {
		version, err = addVersion(ctx, tx, document)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("save document: %w", err)
	}
	return version, nil
}

// latestVersion returns the newest version of a document, also of one that was removed. It has the
// number zero if there never was one.
func latestVersion(ctx context.Context, tx *sql.Tx, kind, name string) (Document, error) {
	latest, err := scanDocument(tx.QueryRowContext(ctx, `
		SELECT `+documentColumns+` FROM documents WHERE kind = ? AND name = ? ORDER BY version DESC LIMIT 1`, kind, name).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return latest, err
}

func addVersion(ctx context.Context, tx *sql.Tx, document Document) (int, error) {
	latest, err := latestVersion(ctx, tx, document.Kind, document.Name)
	if err != nil {
		return 0, err
	}
	if latest.Version > 0 && latest.Content == document.Content && latest.Removed == document.Removed {
		return latest.Version, nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO documents (`+documentColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		document.Kind, document.Name, latest.Version+1, time.Now().UnixMicro(), document.Actor, document.Content, document.Removed)
	return latest.Version + 1, err
}

// Document returns a version of a document, or the latest one if version is zero.
// It returns ErrNotFound if there is none, or if the document was removed.
func (s *Store) Document(ctx context.Context, kind, name string, version int) (Document, error) {
	document, err := scanDocument(s.db.QueryRowContext(ctx, `
		SELECT `+documentColumns+` FROM documents WHERE kind = ?1 AND name = ?2 AND (?3 = 0 OR version = ?3) ORDER BY version DESC LIMIT 1`, kind, name, version).Scan)
	if errors.Is(err, sql.ErrNoRows) || err == nil && document.Removed {
		return Document{}, ErrNotFound
	}
	if err != nil {
		return Document{}, fmt.Errorf("read document: %w", err)
	}
	return document, nil
}

// DocumentAt returns the version of a document that was the latest one at a moment. It returns
// ErrNotFound if there was none.
func (s *Store) DocumentAt(ctx context.Context, kind, name string, at time.Time) (Document, error) {
	var version int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM documents WHERE kind = ? AND name = ? AND created_at <= ?`, kind, name, at.UnixMicro()).Scan(&version)
	if err != nil {
		return Document{}, fmt.Errorf("read document: %w", err)
	}
	if version == 0 {
		return Document{}, ErrNotFound
	}
	return s.Document(ctx, kind, name, version)
}

// Removed reports whether there was a document that somebody has removed.
func (s *Store) Removed(ctx context.Context, kind, name string) (bool, error) {
	var removed bool
	err := s.db.QueryRowContext(ctx, `SELECT removed FROM documents WHERE kind = ? AND name = ? ORDER BY version DESC LIMIT 1`, kind, name).Scan(&removed)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return removed, err
}

// Documents returns the latest version of each document of a kind, by name.
func (s *Store) Documents(ctx context.Context, kind string) ([]Document, error) {
	return s.latest(ctx, `kind = ?`, kind)
}

// AllDocuments returns the latest version of each document.
func (s *Store) AllDocuments(ctx context.Context) ([]Document, error) { return s.latest(ctx, `TRUE`) }

func (s *Store) latest(ctx context.Context, condition string, args ...any) ([]Document, error) {
	return query(ctx, s.db, scanDocument, `
		SELECT `+documentColumns+` FROM documents
		WHERE (kind, name, version) IN (SELECT kind, name, MAX(version) FROM documents WHERE `+condition+` GROUP BY kind, name) AND removed = 0
		ORDER BY kind, name`, args...)
}

// Versions returns the versions of a document, newest first. What was before it was removed
// belongs to another life of the name.
func (s *Store) Versions(ctx context.Context, kind, name string, limit int) ([]Document, error) {
	return s.versions(ctx, documentColumns, kind, name, limit)
}

// VersionNumbers is Versions for all of them, without their content.
func (s *Store) VersionNumbers(ctx context.Context, kind, name string) ([]Document, error) {
	return s.versions(ctx, strings.Replace(documentColumns, "content", "''", 1), kind, name, -1)
}

func (s *Store) versions(ctx context.Context, columns, kind, name string, limit int) ([]Document, error) {
	return query(ctx, s.db, scanDocument,
		`SELECT `+columns+` FROM documents WHERE kind = ?1 AND name = ?2
		AND version > (SELECT COALESCE(MAX(version), 0) FROM documents WHERE kind = ?1 AND name = ?2 AND removed = 1)
		ORDER BY version DESC LIMIT ?3`, kind, name, limit)
}

// Decode reads the content of a document into a new T.
func Decode[T any](document Document) (T, error) {
	var value T
	if err := json.Unmarshal([]byte(document.Content), &value); err != nil {
		return value, fmt.Errorf("read %s %s: %w", document.Kind, document.Name, err)
	}
	return value, nil
}

// Load decodes the newest version of a document into a new T, and returns the number of
// that version.
func Load[T any](ctx context.Context, s *Store, kind, name string) (T, int, error) {
	return LoadVersion[T](ctx, s, kind, name, 0)
}

// Optional is like Load, but returns an empty value and zero if there is nothing.
func Optional[T any](ctx context.Context, s *Store, kind, name string) (T, int, error) {
	value, version, err := Load[T](ctx, s, kind, name)
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	return value, version, err
}

// LoadVersion is like Load for one version of a document.
func LoadVersion[T any](ctx context.Context, s *Store, kind, name string, version int) (T, int, error) {
	document, err := s.Document(ctx, kind, name, version)
	if err != nil {
		var none T
		return none, 0, err
	}
	value, err := Decode[T](document)
	return value, document.Version, err
}

// LoadAll decodes the newest version of every document of a kind, by name.
func LoadAll[T any](ctx context.Context, s *Store, kind string) (map[string]T, error) {
	documents, err := s.Documents(ctx, kind)
	if err != nil {
		return nil, err
	}
	values := make(map[string]T, len(documents))
	for _, document := range documents {
		if values[document.Name], err = Decode[T](document); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// Save stores value as the newest version of a document.
func Save(ctx context.Context, s *Store, actor, kind, name string, value any) error {
	content, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.SaveDocument(ctx, Document{Kind: kind, Name: name, Actor: actor, Content: string(content)})
	return err
}

// SaveWith is Save together with what the node knows about the new version, whose number findings
// gets. It saves either all or nothing.
func SaveWith(ctx context.Context, s *Store, actor, kind, name string, value any, findings func(version int) []Finding) error {
	content, err := json.Marshal(value)
	if err != nil {
		return err
	}
	err = write(ctx, s.db, func(tx *sql.Tx) error {
		version, err := addVersion(ctx, tx, Document{Kind: kind, Name: name, Actor: actor, Content: string(content)})
		if err != nil {
			return err
		}
		for _, finding := range findings(version) {
			if err := finding.save(ctx, tx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("save document: %w", err)
	}
	return nil
}

// SaveAll is Save for several documents of a kind, by name. It saves either all or none.
func SaveAll[T any](ctx context.Context, s *Store, actor, kind string, values map[string]T) error {
	err := write(ctx, s.db, func(tx *sql.Tx) error {
		for name, value := range values {
			content, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if _, err := addVersion(ctx, tx, Document{Kind: kind, Name: name, Actor: actor, Content: string(content)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("save documents: %w", err)
	}
	return nil
}

// Remove marks a document as removed. Its versions stay.
func Remove(ctx context.Context, s *Store, actor, kind, name string) error {
	_, err := s.SaveDocument(ctx, Document{Kind: kind, Name: name, Actor: actor, Removed: true})
	return err
}
