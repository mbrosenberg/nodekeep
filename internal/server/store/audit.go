package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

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

// auditText returns text as it is recorded: as valid UTF-8, with every character
// visible, and cut to limit bytes. The hash covers the JSON encoding, in which
// all invalid bytes look the same, so changes to them would go unnoticed.
func auditText(text string, limit int) string {
	return runs.Truncate(visibleText(strings.ToValidUTF8(text, "?")), limit)
}

// hidden reports whether a character does not show in a text, or changes how the
// text around it shows: control characters, such as the escape sequences of
// terminals and line breaks, and format characters, such as the ones that turn
// the direction of the text around or have no width. Some of the text of an
// event comes from users and from the identity provider, and nobody may make an
// event look like another one.
func hidden(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) }

// visibleText replaces the hidden characters of text with their code points,
// such as \u202e.
func visibleText(text string) string {
	if strings.IndexFunc(text, hidden) < 0 {
		return text
	}
	var visible strings.Builder
	for _, r := range text {
		switch {
		case !hidden(r):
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
	return s.FindAuditEvents(ctx, AuditFilter{Limit: limit})
}

// AuditFilter selects audit events.
type AuditFilter struct {
	// Limit is the highest number of events to return.
	Limit int
	// Before leaves out the events from this sequence number on, unless it is zero.
	Before int64
	// Actor is a part of the actor, and Action the whole action. Empty ones match
	// every event.
	Actor, Action string
}

// Filtered tells whether the filter leaves out events between the ones it
// returns, so that they do not follow each other.
func (f AuditFilter) Filtered() bool { return f.Actor != "" || f.Action != "" }

// FindAuditEvents returns the events that match filter, newest first.
func (s *Store) FindAuditEvents(ctx context.Context, filter AuditFilter) ([]AuditEvent, error) {
	clause, args := `WHERE 1 = 1`, []any{}
	if filter.Before > 0 {
		clause, args = clause+` AND sequence < ?`, append(args, filter.Before)
	}
	if filter.Actor != "" {
		clause, args = clause+` AND instr(actor, ?) > 0`, append(args, filter.Actor)
	}
	if filter.Action != "" {
		clause, args = clause+` AND action = ?`, append(args, filter.Action)
	}
	events := []AuditEvent{}
	err := s.eachAudit(ctx, clause+` ORDER BY sequence DESC LIMIT ?`, func(event AuditEvent) error {
		events = append(events, event)
		return nil
	}, append(args, filter.Limit)...)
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

// VerifyAuditHashes checks that each of events is intact by itself. Unlike
// VerifyAuditEvents, it accepts events that do not follow each other, as a filter
// returns them.
func VerifyAuditHashes(events []AuditEvent) error {
	for _, event := range events {
		if want, err := event.sum(); err != nil {
			return err
		} else if event.Hash != want {
			return fmt.Errorf("audit event %d was altered", event.Sequence)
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
