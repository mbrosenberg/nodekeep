package store

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

const (
	// auditEventsPerWindow is how many events of one kind a user can cause in each
	// window that are recorded one by one.
	auditEventsPerWindow = 10
	auditWindow          = time.Minute
)

// auditLimiter records events that users can cause as often as they like, such
// as signing in and out or requests that are denied, without letting anyone fill
// the audit log, from which nothing is ever deleted. What exceeds the limit is
// counted, and recorded as a single event at the end of the window. The chain
// itself is not affected: an event is either appended as usual or not at all.
type auditLimiter struct {
	record func(AuditRecord)

	mu     sync.Mutex
	closed bool
	counts map[auditKind]*auditCount // for the current windows
}

// auditKind is what the limit applies to. The subject identifies the user: the
// actor contains an email address, which users may be able to change.
type auditKind struct {
	subject, action, outcome string
}

type auditCount struct {
	events int
	// last is the latest event that was not recorded.
	last  AuditRecord
	timer *time.Timer
}

func newAuditLimiter(record func(AuditRecord)) *auditLimiter {
	return &auditLimiter{record: record, counts: map[auditKind]*auditCount{}}
}

// admit reports whether event is to be recorded now.
func (l *auditLimiter) admit(subject string, event AuditRecord) bool {
	kind := auditKind{subject, event.Action, event.Outcome}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return true
	}
	count := l.counts[kind]
	if count == nil {
		count = &auditCount{}
		l.counts[kind] = count
		// The timer also bounds the map: every entry disappears again.
		count.timer = time.AfterFunc(auditWindow, func() { l.closeWindow(kind) })
	}
	count.events++
	if count.events <= auditEventsPerWindow {
		return true
	}
	if count.events == auditEventsPerWindow+1 {
		slog.Warn("too many audit events of one kind; the audit log will contain a summary", "actor", event.Actor, "action", event.Action)
	}
	count.last = event
	return false
}

func (l *auditLimiter) closeWindow(kind auditKind) {
	l.mu.Lock()
	count := l.counts[kind]
	delete(l.counts, kind)
	l.mu.Unlock()
	if count != nil {
		l.summarize(count)
	}
}

func (l *auditLimiter) summarize(count *auditCount) {
	if skipped := count.events - auditEventsPerWindow; skipped > 0 {
		summary := count.last
		summary.OccurredAt = time.Time{}
		summary.Detail = fmt.Sprintf("%d more within %s", skipped, auditWindow)
		l.record(summary)
	}
}

// close records the summaries that are due, and stops limiting.
func (l *auditLimiter) close() {
	l.mu.Lock()
	counts := l.counts
	l.counts, l.closed = map[auditKind]*auditCount{}, true
	l.mu.Unlock()
	for _, count := range counts {
		count.timer.Stop()
		l.summarize(count)
	}
}

// AppendLimitedAudit is like AppendAudit, for events that the user identified by
// subject can cause as often as they like. Of each action and outcome, the first
// ten within a minute are recorded one by one. The others are counted, and
// recorded as a single event at the end of that minute, with the target of the
// last one.
func (s *Store) AppendLimitedAudit(ctx context.Context, subject string, record AuditRecord) error {
	if !s.auditLimits.admit(subject, record) {
		return nil
	}
	return s.AppendAudit(ctx, record)
}

func (s *Store) appendSummary(record AuditRecord) {
	if err := s.AppendAudit(context.Background(), record); err != nil {
		slog.Error("cannot record audit event", "action", record.Action, "error", err)
	}
}
