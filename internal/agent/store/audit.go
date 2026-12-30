package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/hashchain"
	"github.com/mbrosenberg/nodekeep/internal/text"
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
	// RunID is the run that the event is about, if any.
	RunID string `json:"run_id"`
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

// auditText returns value as it is recorded: as valid UTF-8, with every character
// visible, and cut to limit bytes. The hash covers the JSON encoding, in which
// all invalid bytes look the same, so changes to them would go unnoticed.
func auditText(value string, limit int) string {
	return text.Truncate(visibleText(strings.ToValidUTF8(value, "?")), limit)
}

// visibleText replaces the hidden characters of text with their code points,
// such as \u202e. Some of the text of an event comes from users and from the identity
// provider, and nobody may make an event look like another one.
func visibleText(value string) string {
	if strings.IndexFunc(value, text.Unprintable) < 0 {
		return value
	}
	var visible strings.Builder
	for _, r := range value {
		switch {
		case !text.Unprintable(r):
			visible.WriteRune(r)
		case r > 0xffff:
			fmt.Fprintf(&visible, `\U%08x`, r)
		default:
			fmt.Fprintf(&visible, `\u%04x`, r)
		}
	}
	return visible.String()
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

	err := write(ctx, s.db, func(tx *sql.Tx) error { return chain(ctx, tx, record) })
	if err != nil {
		return fmt.Errorf("append audit event: %w", err)
	}
	// The journal of the system is a second copy, which outlasts the database.
	slog.Info("audit", "actor", record.Actor, "action", record.Action, "target", record.Target, "outcome", record.Outcome, "detail", record.Detail, "run", record.RunID)
	return nil
}

// chain adds a record to the end of the chain.
func chain(ctx context.Context, tx *sql.Tx, record AuditRecord) error {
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
		INSERT INTO audit_events (sequence, occurred_at, actor, action, target, outcome, detail, run_id, prev_hash, hash)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		event.Sequence, event.OccurredAt.UnixMicro(), event.Actor, event.Action, event.Target, event.Outcome, event.Detail, event.RunID, event.PrevHash, event.Hash)
	return err
}

func (s *Store) eachAudit(ctx context.Context, clause string, yield func(AuditEvent) error, args ...any) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT sequence, occurred_at, actor, action, target, outcome, detail, run_id, prev_hash, hash FROM audit_events `+clause, args...)
	if err != nil {
		return fmt.Errorf("read audit events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var event AuditEvent
		var occurred int64
		if err := rows.Scan(&event.Sequence, &occurred, &event.Actor, &event.Action, &event.Target, &event.Outcome, &event.Detail, &event.RunID, &event.PrevHash, &event.Hash); err != nil {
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
	last, err := s.verifyAudit(ctx, AuditEvent{})
	return last.Sequence, err
}

// verifyAudit checks the whole chain and returns its last event. The chain must
// contain known, unless that is the zero value: an event that an earlier check
// has seen.
func (s *Store) verifyAudit(ctx context.Context, known AuditEvent) (AuditEvent, error) {
	previous, found := AuditEvent{Hash: hashchain.Genesis}, known.Sequence == 0
	err := s.eachAudit(ctx, `ORDER BY sequence`, func(event AuditEvent) error {
		if err := follows(previous, event); err != nil {
			return err
		}
		if event.Sequence == known.Sequence {
			if event.Hash != known.Hash {
				return fmt.Errorf("audit event %d was replaced since the last check", event.Sequence)
			}
			found = true
		}
		previous = event
		return nil
	})
	if err == nil && !found {
		// A chain that was cut, or computed again, is consistent in itself.
		err = fmt.Errorf("audit event %d is gone since the last check", known.Sequence)
	}
	return previous, err
}

// AuditCheck is the result of a check of the whole chain.
type AuditCheck struct {
	// CheckedAt is when the check ended.
	CheckedAt time.Time
	// Events is how many events are in the chain, as far as it is intact.
	Events int64
	// Err is nil if the chain is intact. It names the first event that does not
	// fit otherwise, or tells that the check itself has failed.
	Err error
}

// CheckAudit checks the whole chain like VerifyAudit, and keeps the result for
// LastAuditCheck. Unlike a single check, a series of them also notices that the
// end of the chain was cut off or computed again: each one expects the last
// event of the one before, as long as this process runs.
func (s *Store) CheckAudit(ctx context.Context) AuditCheck {
	s.auditCheckMu.Lock()
	defer s.auditCheckMu.Unlock()
	last, err := s.verifyAudit(ctx, s.auditHead)
	check := AuditCheck{CheckedAt: time.Now().UTC(), Events: last.Sequence, Err: err}
	if err != nil && ctx.Err() != nil {
		// A check that was interrupted says nothing about the chain.
		return check
	}
	if err == nil {
		s.auditHead = last
	}
	s.auditCheck = &check
	return check
}

// LastAuditCheck returns the result of the last call to CheckAudit, if there
// was one.
func (s *Store) LastAuditCheck() (AuditCheck, bool) {
	s.auditCheckMu.Lock()
	defer s.auditCheckMu.Unlock()
	if s.auditCheck == nil {
		return AuditCheck{}, false
	}
	return *s.auditCheck, true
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
