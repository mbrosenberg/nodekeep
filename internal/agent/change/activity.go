package change

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// endedLifetime is how long a run that has ended is among the last ones of Activity, which is as
	// long as a sign-in lasts, and maxEnded how many these are at most. The history has all.
	endedLifetime = 12 * time.Hour
	maxEnded      = 20
	// maxLate is how many runs Activity has for those who have seen them before.
	maxLate = 200
)

// Active is a run that goes on, or that has ended.
type Active struct {
	store.Run
	// Running is the run in progress, or nil after its end. The run can have its result already
	// while it still keeps others from the same thing.
	Running *Run
	// Late tells that the run is not one of the last ones, or that another one has started it. It is
	// only there for those who have seen it before, and have to learn of its end, or of its undo.
	Late bool
}

// Activity returns the runs in progress, and those that have ended lately. The oldest is first. It
// needs nothing from the disk, so it also knows the end of a run that could not be stored.
func (e *Engine) Activity() []Active {
	e.mu.Lock()
	since := e.now().Add(-endedLifetime)
	var list []Active
	for _, run := range e.late {
		list = append(list, Active{Run: run, Late: true})
	}
	for _, run := range e.ended {
		list = append(list, Active{Run: run, Late: !run.FinishedAt.After(since)})
	}
	for _, run := range e.running {
		if run.recorded {
			list = append(list, Active{Running: run})
		}
	}
	e.mu.Unlock()
	// A run can be writing to the disk. Nobody else has to wait for that.
	for i := range list {
		if run := list[i].Running; run != nil {
			list[i].Run = run.State()
		}
	}
	slices.SortStableFunc(list, func(a, b Active) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.ID, b.ID))
	})
	return list
}

// keepEnded adds a run that has ended to those that Activity has. The caller holds e.mu.
func (e *Engine) keepEnded(run store.Run) {
	switch {
	case run.FinishedAt == nil: // It goes on after a restart.
	case run.Parent != "":
		e.keepLate(run)
	default:
		e.ended = append(e.ended, run)
		if len(e.ended) > maxEnded {
			e.keepLate(e.ended[0])
			e.ended = slices.Delete(e.ended, 0, 1)
		}
	}
}

func (e *Engine) keepLate(run store.Run) {
	e.late = append(e.late, run)
	e.late = slices.Delete(e.late, 0, max(0, len(e.late)-maxLate))
}

// endedRun returns what the engine knows about a run that has ended, or nil. The caller holds e.mu.
func (e *Engine) endedRun(id string) *store.Run {
	for _, list := range [][]store.Run{e.ended, e.late} {
		if i := slices.IndexFunc(list, func(run store.Run) bool { return run.ID == id }); i >= 0 {
			return &list[i]
		}
	}
	return nil
}

// Amend stores what is different about a run that has ended already.
func (e *Engine) Amend(ctx context.Context, run store.Run) error {
	if err := e.store.UpdateRun(ctx, run); err != nil {
		return err
	}
	run.Steps = slices.Clone(run.Steps) // The caller may change its own.
	e.mu.Lock()
	if known := e.endedRun(run.ID); known != nil {
		*known = run
	} else if run.FinishedAt != nil && e.running[run.ID] == nil { // Its end adds it otherwise.
		e.keepLate(run)
	}
	e.mu.Unlock()
	e.events.Publish()
	return nil
}

// Run returns a run from the store. If the disk was full at its end, only the engine knows that.
func (e *Engine) Run(ctx context.Context, id string) (store.Run, error) {
	run, err := e.store.Run(ctx, id)
	if err != nil || run.Status != store.RunRunning {
		return run, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if known := e.endedRun(id); known != nil {
		return *known, nil
	}
	return run, nil
}

// CanCancel reports whether Cancel still has an effect. A run that goes back does so anyway, and
// nothing holds up a restart.
func (r *Run) CanCancel() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.Status == store.RunRunning && r.state.Boot == "" && context.Cause(r.ctx) == nil &&
		!slices.ContainsFunc(r.state.Steps, func(step store.Step) bool { return step.GoesBack || step.Status == store.StepFailed })
}

// TakesBack reports whether the run takes back what it has done if a step fails.
func (r *Run) TakesBack() bool { return r.plan.takesBack() }

// Subject names a thing that a run is about.
func Subject(kind nodekeepv1.SubjectKind, name string) store.Subject {
	return store.Subject{Kind: kind.String(), Name: name}
}
