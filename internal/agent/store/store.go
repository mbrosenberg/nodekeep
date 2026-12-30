// Package store keeps what the agent has to remember in SQLite: sessions, runs, the
// audit log, versions of documents, and settings. It never contains a secret.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	_ "modernc.org/sqlite" // registers the "sqlite" driver, which needs no cgo

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// Memory is the path of a private database that is lost when it is closed.
const Memory = ":memory:"

// ErrNotFound is returned if the requested record does not exist.
var ErrNotFound = fault.Of(connect.CodeNotFound, "there is no such entry")

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Store is safe for concurrent use.
type Store struct {
	db *sql.DB

	// auditLimits bounds the events that users can cause at will.
	auditLimits *auditLimiter

	auditCheckMu sync.Mutex
	// auditCheck is the result of the last check of the whole audit log, and
	// auditHead the last event that a successful one has seen.
	auditChecked bool
	auditProblem error
	auditHead    AuditEvent
}

// Open opens the database at path, creates it if needed, and applies pending
// migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	if path != Memory {
		// SQLite gives its -wal and -shm files the permissions of the database.
		file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create database: %w", err)
		}
		if err := file.Close(); err != nil {
			return nil, fmt.Errorf("create database: %w", err)
		}
	}
	// The driver runs these for every new connection. Write transactions take
	// their lock at the start, so that waiting for it respects busy_timeout.
	options := url.Values{
		"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "foreign_keys(ON)", "synchronous(NORMAL)"},
		"_txlock": {"immediate"},
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: options.Encode()}).String())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if path == Memory {
		// Every connection to :memory: is a database of its own.
		db.SetMaxOpenConns(1)
		db.SetConnMaxLifetime(0)
	} else {
		db.SetMaxOpenConns(4)
		// Page loads send several requests at once. By default, all but two of
		// their connections would be closed again.
		db.SetMaxIdleConns(4)
	}
	store := &Store{db: db}
	store.auditLimits = newAuditLimiter(store.appendSummary)
	if err := store.migrate(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return store, nil
}

// Close closes the database, after it has recorded how many audit events were
// left out because there were too many.
func (s *Store) Close() error {
	s.auditLimits.close()
	return s.db.Close()
}

// Sync brings everything to the disk that was stored so far. By itself, the database may
// lose the last changes if the power fails.
func (s *Store) Sync(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
		return fmt.Errorf("sync database: %w", err)
	}
	return nil
}

// migrate applies the embedded migrations that the database lacks. A migration
// file is named after its version, such as 0001_init.sql, and never changes
// after a release.
func (s *Store) migrate(ctx context.Context) error {
	const create = `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT`
	if _, err := s.db.ExecContext(ctx, create); err != nil {
		return fmt.Errorf("create migration table: %w", err)
	}
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)

	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if current > len(names) {
		return fmt.Errorf("database has schema version %d, but this program supports only %d", current, len(names))
	}
	for i, name := range names {
		prefix, _, _ := strings.Cut(strings.TrimPrefix(name, "migrations/"), "_")
		version, err := strconv.Atoi(prefix)
		if err != nil || version != i+1 {
			return fmt.Errorf("migration %s: want version %d", name, i+1)
		}
		if version <= current {
			continue
		}
		if err := s.apply(ctx, version, name); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return nil
}

func (s *Store) apply(ctx context.Context, version int, name string) error {
	statements, err := migrationFiles.ReadFile(name)
	if err != nil {
		return err
	}
	return write(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, string(statements)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, version, time.Now().UnixMicro())
		return err
	})
}

// write runs fn in a transaction.
func write(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// Times are stored as integers, which keeps comparisons in SQL simple.
func fromMicros(micros int64) time.Time { return time.UnixMicro(micros).UTC() }

// optionalMicros returns NULL for a time that is not known.
func optionalMicros(at *time.Time) any {
	if at == nil {
		return nil
	}
	return at.UnixMicro()
}

func optionalFromMicros(micros sql.NullInt64) *time.Time {
	if !micros.Valid {
		return nil
	}
	at := fromMicros(micros.Int64)
	return &at
}
