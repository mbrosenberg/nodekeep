// Package audit keeps the agent's own record of authorization decisions, which
// nodekeep-server cannot alter.
package audit

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/hashchain"
)

// Peer identifies the calling process as reported by the kernel.
type Peer struct {
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
	PID int32  `json:"pid"`
}

// Record describes one authorization decision.
type Record struct {
	// Peer is nil if the credentials could not be determined.
	Peer    *Peer  `json:"peer"`
	Action  string `json:"action"`
	Class   string `json:"class"`
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

// Event is a Record in the chain.
type Event struct {
	Record
	Sequence uint64
	Time     time.Time
	PrevHash string
	Hash     string
}

// sum computes the hash the event should have.
func (e Event) sum() (string, error) {
	return hashchain.Sum(e.PrevHash, struct {
		Sequence uint64    `json:"sequence"`
		Time     time.Time `json:"time"`
		Record
	}{e.Sequence, e.Time, e.Record})
}

// Log writes events to a structured logger and keeps the most recent ones in
// memory. It is safe for concurrent use.
type Log struct {
	logger *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	ring     []Event // ring[(sequence-1) % cap] holds the event with that sequence
	sequence uint64
	lastHash string
}

// NewLog returns a log that remembers up to capacity events. The chain starts
// anew with each process; the logger's output is the complete record.
func NewLog(logger *slog.Logger, capacity int) *Log {
	return &Log{logger: logger, now: time.Now, ring: make([]Event, 0, capacity), lastHash: hashchain.Genesis}
}

// Append adds a record to the chain. If it returns an error, the record is not
// part of the chain.
func (l *Log) Append(record Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	event := Event{Record: record, Sequence: l.sequence + 1, Time: l.now().UTC(), PrevHash: l.lastHash}
	hash, err := event.sum()
	if err != nil {
		return err
	}
	event.Hash = hash

	level := slog.LevelInfo
	if !record.Allowed {
		level = slog.LevelWarn
	}
	line := slog.NewRecord(event.Time, level, "audit", 0)
	line.AddAttrs(
		slog.Uint64("sequence", event.Sequence),
		slog.Time("event_time", event.Time),
		slog.Any("peer", record.Peer),
		slog.String("action", record.Action),
		slog.String("class", record.Class),
		slog.Bool("allowed", record.Allowed),
		slog.String("reason", record.Reason),
		slog.String("prev_hash", event.PrevHash),
		slog.String("hash", event.Hash),
	)
	// Written under the lock, so the output has the order of the chain. The
	// methods of slog.Logger would discard the error.
	if err := l.logger.Handler().Handle(context.Background(), line); err != nil {
		return fmt.Errorf("write audit event: %w", err)
	}

	if len(l.ring) < cap(l.ring) {
		l.ring = append(l.ring, event)
	} else {
		l.ring[l.sequence%uint64(cap(l.ring))] = event
	}
	l.sequence, l.lastHash = event.Sequence, event.Hash
	return nil
}

// Recent returns up to limit events, newest first.
func (l *Log) Recent(limit int) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()

	count := min(limit, len(l.ring))
	events := make([]Event, 0, count)
	for i := range uint64(count) {
		events = append(events, l.ring[(l.sequence-1-i)%uint64(cap(l.ring))])
	}
	return events
}

// Verify checks that events, ordered newest first, are intact and follow each
// other without a gap.
func Verify(events []Event) error {
	for i, event := range events {
		want, err := event.sum()
		if err != nil {
			return err
		}
		if event.Hash != want {
			return fmt.Errorf("audit event %d was altered", event.Sequence)
		}
		if i > 0 && (events[i-1].PrevHash != event.Hash || events[i-1].Sequence != event.Sequence+1) {
			return fmt.Errorf("audit event %d does not follow event %d", events[i-1].Sequence, event.Sequence)
		}
	}
	return nil
}
