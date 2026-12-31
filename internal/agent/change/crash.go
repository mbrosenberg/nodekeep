package change

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// examineTimeout is how long a run looks for the reason why containers did not start before it
	// goes back. Nothing works meanwhile, so it is short.
	examineTimeout = 10 * time.Second
	// failedLifetime is how long the change of a failed run can be tried again, and maxFailed how
	// many of them the engine keeps. They can contain secrets, so they are only in memory.
	failedLifetime = 24 * time.Hour
	maxFailed      = 20
)

// Describe returns why containers did not start. Next to an error, the reports are not complete,
// and Describe can be called again.
type Describe func(ctx context.Context) ([]store.Crash, error)

// failed is the change of a run in which containers did not start.
type failed struct {
	change  *nodekeepv1.Change
	crashes []store.Crash
	at      time.Time
}

// explain keeps why containers did not start, before the run goes back. The function that it
// returns does the rest after that, and gives the reason, or nothing if it was not about
// containers.
func (r *Run) explain(cause error) func() string {
	none := func() string { return "" }
	if r.engine.Examine == nil || errors.Is(cause, errCanceled) || r.ctx.Err() != nil {
		return none
	}
	var describe Describe
	var crashes []store.Crash
	var problem error
	bounded := func(do func(ctx context.Context) error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), examineTimeout)
		defer cancel()
		// Whatever happens here, the run has to go back.
		if problem = guard(func() error { return do(ctx) }); problem != nil {
			slog.Warn("cannot find out all about containers that did not start", "run", r.state.ID, "error", problem)
		}
	}
	report := func(ctx context.Context) (err error) {
		if crashes, err = describe(ctx); len(crashes) > 0 {
			r.saveCrashes(crashes)
		}
		return err
	}
	bounded(func(ctx context.Context) error {
		if describe = r.engine.Examine(ctx, r.state.StartedAt, cause); describe == nil {
			return nil
		}
		return report(ctx)
	})
	if describe == nil {
		return none
	}
	return func() string {
		// What was missing before may be there now, such as an OpenBao that has gone back.
		if problem != nil {
			bounded(report)
		}
		if len(crashes) == 0 {
			return ""
		}
		r.engine.keepFailed(r, crashes)
		var reasons []string
		for _, crash := range crashes {
			reasons = append(reasons, crash.Reason+".")
		}
		return strings.Join(reasons, " ")
	}
}

func (r *Run) saveCrashes(crashes []store.Crash) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.secrets) > 0 {
		for i := range crashes {
			for j, line := range crashes[i].Lines {
				crashes[i].Lines[j].Text = r.redactor.Clean(line.Text)
			}
		}
	}
	if err := r.engine.store.SaveCrashes(context.WithoutCancel(r.ctx), r.state.ID, crashes); err != nil {
		slog.Error("cannot store why containers did not start", "run", r.state.ID, "error", err)
	}
	r.notify()
}

// keepFailed keeps the change of a run, so that somebody can try it again. A repair comes again by
// itself, and a playbook decides about its own runs.
func (e *Engine) keepFailed(run *Run, crashes []store.Crash) {
	if run.change == nil || run.parent != nil || run.plan.Repairs != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.failed[run.state.ID] = failed{run.change, crashes, e.now()}
	for len(e.failed) > maxFailed {
		oldest := ""
		for id, item := range e.failed {
			if oldest == "" || item.at.Before(e.failed[oldest].at) {
				oldest = id
			}
		}
		delete(e.failed, oldest)
	}
}

func (e *Engine) forgetFailed(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.failed, id)
}

// CanRetry reports whether the change of a failed run can be planned again.
func (e *Engine) CanRetry(id string) bool {
	_, ok := e.failedRun(id)
	return ok
}

func (e *Engine) failedRun(id string) (failed, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	item, ok := e.failed[id]
	if ok && e.now().After(item.at.Add(failedLifetime)) {
		delete(e.failed, id)
		return failed{}, false
	}
	return item, ok
}

// Missed returns the variables that apps have missed in the changes that can be tried again, by the
// name of the app.
func (e *Engine) Missed() map[string][]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	missed := map[string][]string{}
	for _, item := range e.failed {
		for _, crash := range item.crashes {
			if crash.Missing != "" && !e.now().After(item.at.Add(failedLifetime)) {
				missed[crash.Workload] = append(missed[crash.Workload], crash.Missing)
			}
		}
	}
	return missed
}

type retriedKey struct{}

// Retried returns why containers did not start when the change was tried before. The planner can
// then do better.
func Retried(ctx context.Context) []store.Crash {
	crashes, _ := ctx.Value(retriedKey{}).([]store.Crash)
	return crashes
}

// PlanAgain plans the change of a failed run again.
func (e *Engine) PlanAgain(ctx context.Context, user store.User, id string) (*nodekeepv1.Plan, error) {
	item, ok := e.failedRun(id)
	if !ok {
		return nil, ErrNoRetry
	}
	return e.plan(context.WithValue(ctx, retriedKey{}, item.crashes), user, item.change, id)
}
