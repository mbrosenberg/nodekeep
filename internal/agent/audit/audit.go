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

const (
	// recordedPerWindow is how many events of one kind are recorded one by one in
	// each window by AppendLimited.
	recordedPerWindow = 12
	// limitWindow is the length of a window.
	limitWindow = time.Minute
)

// ring holds the latest events that were added to it.
type ring struct {
	events []Event
	// next is where the next event replaces the oldest one, once the ring is full.
	next int
}

func (r *ring) add(event Event) {
	switch {
	case cap(r.events) == 0:
	case len(r.events) < cap(r.events):
		r.events = append(r.events, event)
	default:
		r.events[r.next] = event
		r.next = (r.next + 1) % len(r.events)
	}
}

// newest returns up to limit events, newest first.
func (r *ring) newest(limit int) []Event {
	count := max(min(limit, len(r.events)), 0)
	events := make([]Event, 0, count)
	for i := range count {
		events = append(events, r.events[(r.next-1-i+2*len(r.events))%len(r.events)])
	}
	return events
}

// kind is what the limit of AppendLimited applies to: the calls of one user to
// one action with one outcome. The process ID is left out, because a caller
// chooses how many processes it starts.
type kind struct {
	uid     uint32
	unknown bool // the credentials could not be determined
	action  string
	allowed bool
}

// tally counts the events of one kind in the current window.
type tally struct {
	events int
	// last is the latest event that was not recorded.
	last  Record
	timer *time.Timer
}

// Log writes events to a structured logger and keeps the most recent ones in
// memory. It is safe for concurrent use.
type Log struct {
	logger *slog.Logger
	now    func() time.Time
	// window is variable for tests.
	window time.Duration

	mu sync.Mutex
	// recent holds the latest events, and notable the latest ones that are not
	// permitted reads. Reads are far more frequent, and would push everything
	// else out of a single ring.
	recent, notable ring
	sequence        uint64
	lastHash        string
	tallies         map[kind]*tally
	closed          bool
}

// NewLog returns a log that remembers up to capacity events, and as many changes
// and denials beyond them. The chain starts anew with each process; the
// logger's output is the complete record.
func NewLog(logger *slog.Logger, capacity int) *Log {
	return &Log{
		logger: logger, now: time.Now, window: limitWindow, lastHash: hashchain.Genesis, tallies: map[kind]*tally{},
		recent: ring{events: make([]Event, 0, capacity)}, notable: ring{events: make([]Event, 0, capacity)},
	}
}

// Notable reports whether a record is something other than a permitted read: a
// change of the host, or a request that was denied.
func (r Record) Notable() bool { return !r.Allowed || r.Class != "read" }

// Append adds a record to the chain. If it returns an error, the record is not
// part of the chain.
func (l *Log) Append(record Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.append(record)
}

// AppendLimited is like Append, for what a caller can cause as often as it
// likes without changing anything: reads, and requests that are denied. Of the
// calls of one user to one action with one outcome, the first twelve within a
// minute are recorded one by one. The others are counted, and recorded as a
// single event at the end of that minute, whose reason tells how many they were.
//
// Without the limit, a caller could write to the journal until it discards its
// oldest entries, and with them the record of what the caller did before.
func (l *Log) AppendLimited(record Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return l.append(record)
	}
	key := kind{action: record.Action, allowed: record.Allowed, unknown: record.Peer == nil}
	if record.Peer != nil {
		key.uid = record.Peer.UID
	}
	count := l.tallies[key]
	if count == nil {
		count = &tally{}
		l.tallies[key] = count
		// The timer also bounds the map: every entry disappears again.
		count.timer = time.AfterFunc(l.window, func() { l.closeWindow(key, count) })
	}
	count.events++
	if count.events <= recordedPerWindow {
		return l.append(record)
	}
	count.last = record
	return nil
}

func (l *Log) closeWindow(key kind, count *tally) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tallies[key] == count {
		delete(l.tallies, key)
		l.summarize(count)
	}
}

// summarize records the events of a window that were only counted. The caller
// holds l.mu.
func (l *Log) summarize(count *tally) {
	skipped := count.events - recordedPerWindow
	if skipped <= 0 {
		return
	}
	summary := count.last
	summary.Reason = fmt.Sprintf("%d more within %s", skipped, l.window)
	if err := l.append(summary); err != nil {
		l.logger.Error("cannot record audit event", "action", summary.Action, "error", err)
	}
}

// Close records the events that were only counted so far, and stops counting.
func (l *Log) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, count := range l.tallies {
		count.timer.Stop()
		delete(l.tallies, key)
		l.summarize(count)
	}
	l.closed = true
}

// append adds a record to the chain. The caller holds l.mu.
func (l *Log) append(record Record) error {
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

	l.recent.add(event)
	if record.Notable() {
		l.notable.add(event)
	}
	l.sequence, l.lastHash = event.Sequence, event.Hash
	return nil
}

// Recent returns up to limit events, newest first.
func (l *Log) Recent(limit int) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.recent.newest(limit)
}

// RecentNotable returns up to limit changes and denials, newest first. They
// reach further back than Recent, and do not follow each other without a gap.
func (l *Log) RecentNotable(limit int) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.notable.newest(limit)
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

// VerifyEach checks that each of events, ordered newest first, is intact by
// itself. Unlike Verify, it accepts gaps between them, as RecentNotable leaves
// them.
func VerifyEach(events []Event) error {
	for i, event := range events {
		want, err := event.sum()
		if err != nil {
			return err
		}
		if event.Hash != want {
			return fmt.Errorf("audit event %d was altered", event.Sequence)
		}
		if i > 0 && events[i-1].Sequence <= event.Sequence {
			return fmt.Errorf("audit event %d does not come after event %d", events[i-1].Sequence, event.Sequence)
		}
	}
	return nil
}
