package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/hashchain"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// auditTimeout bounds the time it takes to record an event.
	auditTimeout = 10 * time.Second
	// maxAuditText is where long texts in an event are cut. Events are never
	// deleted, and some texts, such as the path of a request, come from users.
	maxAuditText = 512
	// maxAuditDetail is the same for the details, which name all keys of a secret.
	maxAuditDetail = 10 << 10
)

// Outcomes of an audited action.
const (
	OutcomeSuccess = "success"
	OutcomeDenied  = "denied"
	OutcomeFailure = "failure"
)

// AuditRecord describes something a user did or attempted.
type AuditRecord struct {
	OccurredAt time.Time `json:"occurred_at"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	Target     string    `json:"target"`
	Outcome    string    `json:"outcome"`
	Detail     string    `json:"detail"`
}

// AuditEvent is an AuditRecord in the hash chain.
type AuditEvent struct {
	Sequence int64 `json:"sequence"`
	AuditRecord
	PrevHash string `json:"prev_hash"`
	Hash     string `json:"hash"`
}

// sum computes the hash the event should have.
func (e AuditEvent) sum() (string, error) {
	return hashchain.Sum(e.PrevHash, struct {
		Sequence int64 `json:"sequence"`
		AuditRecord
	}{e.Sequence, e.AuditRecord})
}

// auditText returns text as it is recorded: cut to limit bytes, and as
// valid UTF-8. The hash covers the JSON encoding, in which all invalid bytes look
// the same, so changes to them would go unnoticed.
func auditText(text string, limit int) string {
	return runs.Truncate(strings.ToValidUTF8(text, "?"), limit)
}

// AppendAudit adds a record to the end of the chain. A zero OccurredAt means
// now. The event is recorded even if ctx is canceled: what it describes has
// happened, and nobody may avoid the record by closing the connection.
func (s *Store) AppendAudit(ctx context.Context, record AuditRecord) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()

	record.Actor, record.Action = auditText(record.Actor, maxAuditText), auditText(record.Action, maxAuditText)
	record.Target, record.Detail = auditText(record.Target, maxAuditText), auditText(record.Detail, maxAuditDetail)
	if record.OccurredAt.IsZero() {
		record.OccurredAt = time.Now()
	}
	// The hash covers the time, so it must have the precision that is stored.
	record.OccurredAt = record.OccurredAt.UTC().Truncate(time.Microsecond)

	err := write(ctx, s.db, func(tx *sql.Tx) error {
		event := AuditEvent{AuditRecord: record, PrevHash: hashchain.Genesis}
		err := tx.QueryRowContext(ctx, `SELECT sequence, hash FROM audit_events ORDER BY sequence DESC LIMIT 1`).Scan(&event.Sequence, &event.PrevHash)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		event.Sequence++
		if event.Hash, err = event.sum(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO audit_events (sequence, occurred_at, actor, action, target, outcome, detail, prev_hash, hash)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			event.Sequence, event.OccurredAt.UnixMicro(), event.Actor, event.Action, event.Target, event.Outcome, event.Detail, event.PrevHash, event.Hash)
		return err
	})
	if err != nil {
		return fmt.Errorf("append audit event: %w", err)
	}
	return nil
}

// AuditEvents returns up to limit events, newest first.
func (s *Store) AuditEvents(ctx context.Context, limit int) ([]AuditEvent, error) {
	events := []AuditEvent{}
	err := s.eachAudit(ctx, `ORDER BY sequence DESC LIMIT ?`, func(event AuditEvent) error {
		events = append(events, event)
		return nil
	}, limit)
	return events, err
}

func (s *Store) eachAudit(ctx context.Context, clause string, yield func(AuditEvent) error, args ...any) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT sequence, occurred_at, actor, action, target, outcome, detail, prev_hash, hash FROM audit_events `+clause, args...)
	if err != nil {
		return fmt.Errorf("read audit events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var event AuditEvent
		var occurred int64
		if err := rows.Scan(&event.Sequence, &occurred, &event.Actor, &event.Action, &event.Target, &event.Outcome, &event.Detail, &event.PrevHash, &event.Hash); err != nil {
			return fmt.Errorf("read audit events: %w", err)
		}
		event.OccurredAt = fromMicros(occurred)
		if err := yield(event); err != nil {
			return err
		}
	}
	return rows.Err()
}

// VerifyAudit checks the whole chain and returns its length. It returns an
// error that names the first event that does not fit.
func (s *Store) VerifyAudit(ctx context.Context) (int64, error) {
	previous := AuditEvent{Hash: hashchain.Genesis}
	err := s.eachAudit(ctx, `ORDER BY sequence`, func(event AuditEvent) error {
		if err := follows(previous, event); err != nil {
			return err
		}
		previous = event
		return nil
	})
	return previous.Sequence, err
}

// VerifyAuditEvents checks that events, ordered newest first, are intact and
// follow each other without a gap.
func VerifyAuditEvents(events []AuditEvent) error {
	for i, event := range events {
		// The oldest event has no predecessor in the list to compare with.
		previous := AuditEvent{Sequence: event.Sequence - 1, Hash: event.PrevHash}
		if i+1 < len(events) {
			previous = events[i+1]
		}
		if err := follows(previous, event); err != nil {
			return err
		}
	}
	return nil
}

func follows(previous, event AuditEvent) error {
	want, err := event.sum()
	if err != nil {
		return err
	}
	if event.Hash != want {
		return fmt.Errorf("audit event %d was altered", event.Sequence)
	}
	if event.Sequence != previous.Sequence+1 || event.PrevHash != previous.Hash {
		return fmt.Errorf("audit event %d does not follow event %d", event.Sequence, previous.Sequence)
	}
	return nil
}
