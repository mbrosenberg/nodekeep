package httpapi

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/store"
)

const (
	// denialsPerWindow is how many denied requests of one user are recorded one
	// by one in each window.
	denialsPerWindow = 10
	denialWindow     = time.Minute
)

// denialLog records denied requests without letting anyone fill the audit log,
// from which nothing is ever deleted. What exceeds the limit is counted, and
// recorded as a single event at the end of the window. The chain itself is not
// affected: an event is either appended as usual or not at all.
type denialLog struct {
	record func(store.AuditRecord)

	mu     sync.Mutex
	counts map[string]int // by actor, for the current window
}

func newDenialLog(record func(store.AuditRecord)) *denialLog {
	return &denialLog{record: record, counts: map[string]int{}}
}

func (l *denialLog) add(event store.AuditRecord) {
	l.mu.Lock()
	l.counts[event.Actor]++
	count := l.counts[event.Actor]
	l.mu.Unlock()

	switch {
	case count == 1:
		// The timer also bounds the map: every entry disappears again.
		time.AfterFunc(denialWindow, func() { l.closeWindow(event.Actor) })
	case count == denialsPerWindow+1:
		slog.Warn("too many denied requests; the audit log will contain a summary", "actor", event.Actor)
	}
	if count <= denialsPerWindow {
		l.record(event)
	}
}

func (l *denialLog) closeWindow(actor string) {
	l.mu.Lock()
	skipped := l.counts[actor] - denialsPerWindow
	delete(l.counts, actor)
	l.mu.Unlock()
	if skipped > 0 {
		l.record(store.AuditRecord{
			Actor: actor, Action: "access.denied", Target: "/api/v1/admin/", Outcome: store.OutcomeDenied,
			Detail: fmt.Sprintf("%d more within %s", skipped, denialWindow),
		})
	}
}
