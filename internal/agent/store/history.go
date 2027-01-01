package store

import (
	"cmp"
	"context"
	"time"
)

// ActionRunStart is the action of the event that starts a run, and ActionRunEnd
// of the one that ends it. The history shows only the first. ActionSession is the one of a sign-in or a
// sign-out, ActionAccess of something that a user may not open, and ActionTerminal of a terminal.
const (
	ActionRunStart = "run.start"
	ActionRunEnd   = "run.end"
	ActionSession  = "session"
	ActionAccess   = "access"
	ActionTerminal = "terminal"
)

// Scheduler is the actor of what a schedule starts.
const Scheduler = "Schedule"

// Kinds of what stands in the history.
const (
	HistoryChange     = "change"
	HistoryJob        = "job"
	HistorySignIn     = "sign-in"
	HistorySecretRead = "secret-read"
	HistoryTerminal   = "terminal"
)

// secretReads are the kinds of runs that show a secret, in SQL.
const secretReads = `('show_secret', 'show_recovery_key')`

// historyKind is the kind of an event, in SQL. A run that is not stored any more is a change.
const historyKind = `CASE
	WHEN action = 'terminal' OR runs.kind = 'open_terminal' THEN 'terminal'
	WHEN action IN ('session', 'access') THEN 'sign-in'
	WHEN runs.kind IN ` + secretReads + ` THEN 'secret-read'
	WHEN runs.job <> '' THEN 'job'
	ELSE 'change' END`

// HistoryQuery says which events History returns. Each empty field allows all of them.
type HistoryQuery struct {
	// Before leaves out the events from this sequence number on.
	Before int64
	Limit  int
	// Search is a text that an event contains.
	Search string
	// About is a thing. There are only runs about it then.
	About *Subject
	Kind  string
	Actor string
	Since time.Time
	// OnlyNews leaves out what the schedule has started, and has found nothing new.
	OnlyNews bool
}

// HistoryEvent is an event with its kind.
type HistoryEvent struct {
	AuditEvent
	Kind string
}

// History returns events, the newest first.
func (s *Store) History(ctx context.Context, wanted HistoryQuery) ([]HistoryEvent, error) {
	thing := cmp.Or(wanted.About, &Subject{})
	var since int64
	if !wanted.Since.IsZero() {
		since = wanted.Since.UnixMicro()
	}
	return query(ctx, s.db, func(scan func(...any) error) (HistoryEvent, error) {
		var event HistoryEvent
		var occurred int64
		err := scan(&event.Sequence, &occurred, &event.Actor, &event.Action, &event.Target, &event.Outcome, &event.Detail, &event.RunID, &event.Kind)
		event.OccurredAt = fromMicros(occurred)
		return event, err
	}, `
		SELECT events.sequence, occurred_at, events.actor, action, target, outcome, detail, run_id, `+historyKind+` AS kind_of_event
		FROM audit_events AS events LEFT JOIN runs ON runs.id = run_id
		WHERE action <> 'run.end' AND (?1 = 0 OR events.sequence < ?1)
			AND (?2 = '' OR instr(lower(events.actor || ' ' || target || ' ' || detail), lower(?2)) > 0)
			AND (?4 = '' OR (runs.id IS NOT NULL AND `+aboutThing("runs", "?4", "?5")+`))
			AND (?6 = '' OR kind_of_event = ?6) AND (?7 = '' OR events.actor = ?7) AND occurred_at >= ?8
			-- Nothing before the first one of that time has to be looked at.
			AND events.sequence >= CASE ?8 WHEN 0 THEN 0 ELSE (SELECT MIN(sequence) FROM audit_events WHERE occurred_at >= ?8) END
			AND NOT (?9 AND COALESCE(runs.nothing_new AND events.actor = '`+Scheduler+`', FALSE))
		ORDER BY events.sequence DESC LIMIT ?3`, wanted.Before, wanted.Search, wanted.Limit, thing.Kind, thing.Name, wanted.Kind, wanted.Actor, since, wanted.OnlyNews)
}

// Outcomes of what a mark stands for.
const (
	MarkDone       = "done"
	MarkNothingNew = "nothing-new"
	MarkFailed     = "failed"
	MarkRunning    = "running"
)

// Mark stands for the events of one kind with one outcome that are in the same slot of time.
type Mark struct {
	// Time is that of the last one.
	Time          time.Time
	Kind, Outcome string
	Count         int
}

// Marks returns what happened since a time, the oldest first. slot is how long a mark is at most.
func (s *Store) Marks(ctx context.Context, since time.Time, slot time.Duration) ([]Mark, error) {
	return query(ctx, s.db, func(scan func(...any) error) (mark Mark, err error) {
		var at int64
		err = scan(&at, &mark.Kind, &mark.Outcome, &mark.Count)
		mark.Time = fromMicros(at)
		return mark, err
	}, `
		SELECT MAX(occurred_at) AS at, `+historyKind+` AS kind_of_event, CASE
			WHEN runs.status = 'running' THEN 'running'
			WHEN outcome <> 'success' OR runs.status IN ('failed', 'canceled') THEN 'failed'
			WHEN runs.nothing_new AND events.actor = '`+Scheduler+`' THEN 'nothing-new'
			ELSE 'done' END AS outcome_of_event, COUNT(*)
		FROM audit_events AS events LEFT JOIN runs ON runs.id = run_id
		WHERE action <> 'run.end' AND occurred_at >= ?1
		GROUP BY kind_of_event, outcome_of_event, occurred_at / ?2 ORDER BY at`, since.UnixMicro(), slot.Microseconds())
}

// Actors returns everybody who stands in the history, by name.
func (s *Store) Actors(ctx context.Context) ([]string, error) {
	// It goes from name to name in the index. DISTINCT would read all events, which stay forever.
	return query(ctx, s.db, scanID, `
		WITH RECURSIVE actors (name) AS (
			SELECT MIN(actor) FROM audit_events
			UNION ALL SELECT (SELECT MIN(actor) FROM audit_events WHERE actor > name) FROM actors WHERE name IS NOT NULL
		) SELECT name FROM actors WHERE name IS NOT NULL ORDER BY lower(name)`)
}
