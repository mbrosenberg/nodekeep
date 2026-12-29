package runs

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
)

// trackerCapacity is how many runs a Tracker remembers. Runs in progress are
// always kept.
const trackerCapacity = 100

// reservedLines is how much of a log only errors can use.
const reservedLines = 10

// Job performs a run. It returns the result, or an error whose text is fit for
// users, because it becomes the summary. The context is canceled when the run
// takes too long or the tracker is closed.
type Job func(ctx context.Context, log *Log) (Result, error)

// Result describes what a run has done. Of a run that fails, the error is the
// summary.
type Result struct {
	Summary string
	// CommitSHA replaces the commit of the run, unless it is empty. It counts for
	// a run that fails too: the job may have made a commit before.
	CommitSHA string
}

type tracked struct {
	run Run
	log Log
}

// Tracker performs runs in the background and remembers them until the process
// ends. It is safe for concurrent use.
type Tracker struct {
	ctx    context.Context
	cancel context.CancelFunc
	jobs   sync.WaitGroup
	// heavy is held by the job of StartHeavy that is at work.
	heavy chan struct{}

	mu   sync.Mutex
	runs []*tracked // in order of their start
}

// NewTracker returns a tracker without runs.
func NewTracker() *Tracker {
	ctx, cancel := context.WithCancel(context.Background())
	return &Tracker{ctx: ctx, cancel: cancel, heavy: make(chan struct{}, 1)}
}

// Start begins a run and returns at once. The caller sets what the run is; the
// tracker sets its ID, status, and times. It returns ErrBusy if a run of the same
// kind is in progress on the target. A closed tracker returns the run as canceled
// and does not perform it.
func (t *Tracker) Start(run Run, timeout time.Duration, job Job) (Run, error) {
	return t.start(run, timeout, job, false)
}

// StartHeavy is like Start, for jobs that need so much memory or so many disk
// operations that a small host can perform only one at a time. The others wait
// for their turn, which does not count toward the timeout.
func (t *Tracker) StartHeavy(run Run, timeout time.Duration, job Job) (Run, error) {
	return t.start(run, timeout, job, true)
}

func (t *Tracker) start(run Run, timeout time.Duration, job Job, heavy bool) (Run, error) {
	run.ID, run.Status, run.StartedAt = strings.ToLower(rand.Text()), StatusRunning, now()
	item := &tracked{run: run, log: Log{run: run.ID}}

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running(run.Kind, run.Target) {
		return Run{}, ErrBusy
	}
	t.runs = append(t.runs, item)
	if excess := len(t.runs) - trackerCapacity; excess > 0 {
		t.runs = slices.DeleteFunc(t.runs, func(old *tracked) bool {
			if excess == 0 || old.run.Status == StatusRunning {
				return false
			}
			excess--
			return true
		})
	}
	if t.ctx.Err() != nil {
		item.finish(StatusCanceled, "The agent is shutting down")
		return item.run, nil
	}

	t.jobs.Go(func() {
		if heavy {
			defer t.takeTurn(&item.log)()
		}
		ctx, cancel := context.WithTimeout(t.ctx, timeout)
		defer cancel()
		result, err := job(ctx, &item.log)

		t.mu.Lock()
		defer t.mu.Unlock()
		if result.CommitSHA != "" {
			item.run.CommitSHA = result.CommitSHA
		}
		switch {
		case err == nil:
			item.finish(StatusSucceeded, result.Summary)
		case t.ctx.Err() != nil:
			item.log.Warn("The agent is shutting down")
			item.finish(StatusCanceled, "Interrupted because the agent was shut down")
		case ctx.Err() != nil:
			item.log.Error("Stopped after %s", timeout)
			item.finish(StatusFailed, fmt.Sprintf("Stopped after %s", timeout))
		default:
			item.log.Error("%s", err)
			item.finish(StatusFailed, err.Error())
		}
	})
	return item.run, nil
}

// takeTurn waits until no other heavy job is at work, or the tracker is closed.
// It returns a function that ends the turn.
func (t *Tracker) takeTurn(log *Log) (end func()) {
	select {
	case t.heavy <- struct{}{}:
		return func() { <-t.heavy }
	default:
		log.Info("Waiting until another operation has finished")
	}
	select {
	case t.heavy <- struct{}{}:
		return func() { <-t.heavy }
	case <-t.ctx.Done():
		return func() {}
	}
}

// Running tells whether a run of this kind is in progress on the target.
func (t *Tracker) Running(kind, target string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.running(kind, target)
}

func (t *Tracker) running(kind, target string) bool {
	return slices.ContainsFunc(t.runs, func(item *tracked) bool {
		return item.run.Status == StatusRunning && item.run.Kind == kind && item.run.Target == target
	})
}

// finish records the end of a run. The caller holds the lock of the tracker.
func (r *tracked) finish(status, summary string) {
	at := now()
	r.run.Status, r.run.Summary, r.run.FinishedAt = status, CleanText(summary), &at
	slog.Info("run finished", "run", r.run.ID, "kind", r.run.Kind, "target", r.run.Target, "status", status, "summary", r.run.Summary)
}

func (t *Tracker) find(id string) *tracked {
	for _, item := range t.runs {
		if item.run.ID == id {
			return item
		}
	}
	return nil
}

// Get returns the current state of a run, or ErrNotFound.
func (t *Tracker) Get(id string) (Run, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if item := t.find(id); item != nil {
		return item.run, nil
	}
	return Run{}, ErrNotFound
}

// List returns up to limit runs, most recently started first.
func (t *Tracker) List(limit int) []Run {
	t.mu.Lock()
	defer t.mu.Unlock()
	list := make([]Run, 0, min(limit, len(t.runs)))
	for _, item := range slices.Backward(t.runs) {
		if len(list) == limit {
			break
		}
		list = append(list, item.run)
	}
	return list
}

// Logs returns the log lines of a run whose sequence number is higher than
// after, or ErrNotFound.
func (t *Tracker) Logs(id string, after int) ([]LogLine, error) {
	t.mu.Lock()
	item := t.find(id)
	t.mu.Unlock()
	if item == nil {
		return nil, ErrNotFound
	}
	return item.log.since(after), nil
}

// Close cancels all runs and waits until they have ended or ctx is done.
func (t *Tracker) Close(ctx context.Context) {
	// With the lock, so that no job starts afterwards.
	t.mu.Lock()
	t.cancel()
	t.mu.Unlock()
	done := make(chan struct{})
	go func() {
		t.jobs.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Log collects the output of a run. It is safe for concurrent use.
type Log struct {
	run       string
	mu        sync.Mutex
	lines     []LogLine
	truncated bool
}

// Run returns the ID of the run that the log belongs to.
func (l *Log) Run() string { return l.run }

// Info adds an ordinary line.
func (l *Log) Info(format string, args ...any) { l.add(LevelInfo, fmt.Sprintf(format, args...)) }

// Warn adds a line that deserves attention.
func (l *Log) Warn(format string, args ...any) { l.add(LevelWarn, fmt.Sprintf(format, args...)) }

// Error adds a line that explains a failure.
func (l *Log) Error(format string, args ...any) { l.add(LevelError, fmt.Sprintf(format, args...)) }

func (l *Log) add(level, message string) {
	message = CleanText(message)
	if message == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) >= MaxLogLines {
		return
	}
	// Errors come last and matter most, so there is some room left for them.
	if level != LevelError && len(l.lines) >= MaxLogLines-reservedLines {
		if l.truncated {
			return
		}
		l.truncated = true
		level, message = LevelWarn, "Further output was discarded"
	}
	l.lines = append(l.lines, LogLine{Sequence: len(l.lines) + 1, Timestamp: now(), Level: level, Message: message})
}

func (l *Log) since(after int) []LogLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines[min(max(after, 0), len(l.lines)):])
}

// now returns the time with the precision that the store keeps.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
