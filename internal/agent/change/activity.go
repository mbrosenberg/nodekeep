package change

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// endedLifetime is how long Activity has a run that has ended, which is as long as a sign-in
	// lasts, and maxEnded how many of them it has at most. The history has all.
	endedLifetime = 12 * time.Hour
	maxEnded      = 20
)

// signal wakes up whoever waits for a change. It has a mutex of its own, because runs use it while
// they hold theirs.
type signal struct {
	mu      sync.Mutex
	changed chan struct{}
}

func (s *signal) wait() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	return s.changed
}

// send costs nothing if nobody waits.
func (s *signal) send() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

// Active is a run that goes on, or that has ended lately.
type Active struct {
	store.Run
	// Running is the run in progress, or nil after its end. The run can have its result already
	// while it still keeps others from the same thing.
	Running *Run
}

// Changed returns a channel that is closed once Activity is different. The lines of the logs do not
// count.
func (e *Engine) Changed() <-chan struct{} { return e.activity.wait() }

// Activity returns the runs in progress, and the last ones that have ended, without those that
// another run has started. The oldest is first. It needs nothing from the disk.
func (e *Engine) Activity() []Active {
	e.mu.Lock()
	defer e.mu.Unlock()
	var list []Active
	for _, run := range e.ended {
		if run.FinishedAt.After(e.now().Add(-endedLifetime)) {
			list = append(list, Active{Run: run})
		}
	}
	for _, run := range e.running {
		if run.recorded {
			list = append(list, Active{run.State(), run})
		}
	}
	slices.SortStableFunc(list, func(a, b Active) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.ID, b.ID))
	})
	return list
}

// keepEnded adds a run that has ended to those that Activity has. The caller holds e.mu.
func (e *Engine) keepEnded(run store.Run) {
	if run.FinishedAt == nil || run.Parent != "" {
		return
	}
	e.ended = append(e.ended, run)
	e.ended = e.ended[max(0, len(e.ended)-maxEnded):]
}

// Amend stores what is different about a run that has ended already.
func (e *Engine) Amend(ctx context.Context, run store.Run) error {
	if err := e.store.UpdateRun(ctx, run); err != nil {
		return err
	}
	e.mu.Lock()
	if i := slices.IndexFunc(e.ended, func(old store.Run) bool { return old.ID == run.ID }); i >= 0 {
		run.Steps = slices.Clone(run.Steps) // The caller may change its own.
		e.ended[i] = run
	}
	e.mu.Unlock()
	e.activity.send()
	return nil
}

// CanCancel reports whether Cancel still has an effect. A run that goes back does so anyway, and
// nothing holds up a restart.
func (r *Run) CanCancel() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.Status == store.RunRunning && r.state.Boot == "" && context.Cause(r.ctx) == nil &&
		!slices.ContainsFunc(r.state.Steps, func(step store.Step) bool { return step.GoesBack || step.Status == store.StepFailed })
}

// Subject names a thing that a run is about.
func Subject(kind nodekeepv1.SubjectKind, name string) store.Subject {
	return store.Subject{Kind: kind.String(), Name: name}
}
