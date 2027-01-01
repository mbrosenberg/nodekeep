package change

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// examineTimeout is how long a run looks for the reason why containers did not start before it
	// goes back. Nothing works meanwhile, so it is short.
	examineTimeout = 10 * time.Second
	// failedLifetime is how long the change of a failed run can be tried again, and maxFailed how
	// many of them the engine keeps. They can contain secrets, so they are only in memory. That is
	// why one that is larger than maxFailedSize, such as one with a long file, is not kept.
	failedLifetime = 24 * time.Hour
	maxFailed      = 20
	maxFailedSize  = 1 << 20
)

// Missed is a variable that a container has asked for, and that its app can get.
type Missed struct{ Workload, Service, Container, Variable string }

// failed is the change of a run that has failed.
type failed struct {
	change *nodekeepv1.Change
	// first is the ID of the run that has made the change for the first time.
	first string
	// missed is what containers have asked for in all tries, because most programs only name the
	// first value that they do not have.
	missed []Missed
	// job is the name of the job whose run it was, or empty.
	job string
	at  time.Time
}

// explain finds out why containers did not start, and stores it. The run must not have gone back
// yet: the containers would be gone, and OpenBao would not know the secrets of this run any more.
// There is nothing if the error is not about containers.
func (r *Run) explain(cause error) (crashes []store.Crash) {
	if r.engine.Examine == nil || errors.Is(cause, errCanceled) || r.ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), examineTimeout)
	defer cancel()
	// Whatever happens here, the run has to go back.
	if err := guard(func() error { crashes = r.engine.Examine(ctx, r.state.StartedAt, cause); return nil }); err != nil {
		slog.Error("cannot find out why containers did not start", "run", r.state.ID, "error", err)
	}
	if len(crashes) > 0 {
		r.saveCrashes(crashes)
	}
	return crashes
}

func (r *Run) saveCrashes(crashes []store.Crash) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range crashes {
		crash := &crashes[i]
		crash.Reason, crash.Hint = r.clean(crash.Reason), r.clean(crash.Hint)
		for j := range crash.Lines {
			crash.Lines[j].Text = r.clean(crash.Lines[j].Text)
		}
	}
	if err := r.engine.store.SaveCrashes(context.WithoutCancel(r.ctx), r.state.ID, crashes); err != nil {
		slog.Error("cannot store why containers did not start", "run", r.state.ID, "error", err)
	}
	r.explained = true
	r.notify()
}

// Explained reports whether the store has the reasons why containers did not start in this run.
func (r *Run) Explained() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.explained
}

// keepFailed keeps the change of a run, so that somebody can try it again. A repair comes again by
// itself, and a playbook decides about its own runs. What Nodekeep takes back or repairs is about a
// state of the node that may be over soon.
func (e *Engine) keepFailed(run *Run, crashes []store.Crash) {
	if run.change == nil || run.parent != nil || run.plan.Repairs != nil || run.subject == Recoverer || proto.Size(run.change) > maxFailedSize {
		return
	}
	item := failed{change: run.change, first: run.state.ID, job: run.state.Job, at: e.now()}
	if run.retries != nil {
		item.first, item.missed = run.retries.first, slices.Clone(run.retries.missed)
	}
	for _, crash := range crashes {
		missed := Missed{crash.Workload, crash.Service, crash.Container, crash.Missing}
		if crash.Missing != "" && !slices.Contains(item.missed, missed) {
			item.missed = append(item.missed, missed)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.forgetFailures()
	if item.job != "" { // One that fails every hour must not push out what a person has entered.
		maps.DeleteFunc(e.failed, func(_ string, old failed) bool { return old.job == item.job })
	}
	e.failed[run.state.ID] = item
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

// forgetFailures drops the changes that are too old to be tried again. The caller holds e.mu.
func (e *Engine) forgetFailures() {
	maps.DeleteFunc(e.failed, func(_ string, item failed) bool { return e.now().After(item.at.Add(failedLifetime)) })
}

// forgetTries drops a change that has worked, with all tries before.
func (e *Engine) forgetTries(done *failed) {
	if done == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	maps.DeleteFunc(e.failed, func(_ string, item failed) bool { return item.first == done.first })
}

// CanRetry reports whether the change of a failed run can be planned again.
func (e *Engine) CanRetry(id string) bool {
	_, ok := e.failedRun(id)
	return ok
}

func (e *Engine) failedRun(id string) (failed, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.forgetFailures()
	item, ok := e.failed[id]
	return item, ok
}

// Missed returns the variables that apps have missed in the changes that can be tried again, by the
// name of the app.
func (e *Engine) Missed() map[string][]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.forgetFailures()
	names := map[string][]string{}
	for _, item := range e.failed {
		for _, missed := range item.missed {
			names[missed.Workload] = append(names[missed.Workload], missed.Variable)
		}
	}
	return names
}

type retriedKey struct{}

// Retried returns what containers have missed when the change was tried before. The planner can then
// give it to them.
func Retried(ctx context.Context) []Missed {
	missed, _ := ctx.Value(retriedKey{}).([]Missed)
	return missed
}

// PlanAgain plans the change of a failed run again.
func (e *Engine) PlanAgain(ctx context.Context, user store.User, id string) (*nodekeepv1.Plan, error) {
	item, ok := e.failedRun(id)
	if !ok {
		return nil, ErrNoRetry
	}
	return e.plan(context.WithValue(ctx, retriedKey{}, item.missed), user, item.change, &item)
}
