package change

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// maxLines bounds the log of one run.
const maxLines = 20_000

var errCanceled = errors.New("the run was canceled")

// Run is a plan that is being performed.
type Run struct {
	engine *Engine
	plan   *Plan
	undoes string
	// subject is the user who started the run.
	subject string
	ctx     context.Context
	cancel  context.CancelCauseFunc

	mu    sync.Mutex
	state store.Run
	lines int
	// changed is closed when the state or the log changes, and stays closed after the end.
	changed chan struct{}
}

// ID identifies the run.
func (r *Run) ID() string { return r.state.ID }

// State returns the current state.
func (r *Run) State() store.Run {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.state
	state.Steps = slices.Clone(state.Steps)
	return state
}

// Changed returns a channel that is closed at the next change.
func (r *Run) Changed() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}

func (r *Run) notify() {
	close(r.changed)
	r.changed = make(chan struct{})
}

// Notify wakes up whoever watches the run.
func (r *Run) Notify() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notify()
}

// Log adds a line to the log of the run.
func (r *Run) Log(line string) { r.log(store.LevelInfo, line) }

// Logf is like Log with a format.
func (r *Run) Logf(format string, args ...any) { r.log(store.LevelInfo, fmt.Sprintf(format, args...)) }

// Warn adds a warning to the log of the run.
func (r *Run) Warn(line string) { r.log(store.LevelWarning, line) }

func (r *Run) log(level, line string) {
	line = text.Clean(line)
	if line == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lines >= maxLines && level != store.LevelError {
		return
	}
	r.lines++
	if err := r.engine.store.AppendLine(context.WithoutCancel(r.ctx), r.state.ID, r.lines, store.Line{Time: r.engine.now(), Level: level, Text: line}); err != nil {
		slog.Error("cannot store a line of a run", "run", r.state.ID, "error", err)
	}
	r.notify()
}

// SetSummary says what the run has achieved, in one sentence.
func (r *Run) SetSummary(summary string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.Summary = text.Clean(summary)
}

// Result is something that a run has made for the user who started it.
type Result struct{ Label, Value, Hint string }

// SetResult keeps a result for the user for a while. It never reaches the log, the
// history, or the disk.
func (r *Run) SetResult(result Result) {
	r.engine.mu.Lock()
	defer r.engine.mu.Unlock()
	r.engine.results[r.state.ID] = keptResult{Result: result, subject: r.subject, expires: r.engine.now().Add(resultLifetime)}
}

// SetUndo replaces the change that takes the run back, for a run that learns only on
// the way how it was before.
func (r *Run) SetUndo(undo *nodekeepv1.Change) { r.plan.Undo = undo }

func (r *Run) setStep(index int, status string) {
	r.update(func(state *store.Run) { state.Steps[index].Status = status })
}

func (r *Run) update(change func(*store.Run)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(&r.state)
	if err := r.engine.store.UpdateRun(context.WithoutCancel(r.ctx), r.state); err != nil {
		slog.Error("cannot store the state of a run", "run", r.state.ID, "error", err)
	}
	r.notify()
}

func (r *Run) perform() {
	defer r.engine.events.Publish(append(r.plan.Topics, nodekeepv1.Topic_TOPIC_RUNS)...)
	defer r.engine.finish(r)

	failed, err := r.steps()
	status, summary := store.RunSucceeded, cmp.Or(r.State().Summary, r.plan.Summary, "Done.")
	undo := ""
	if err == nil {
		var encodeErr error
		if r.plan.Undo != nil && hasSecret(r.plan.Undo.ProtoReflect()) {
			encodeErr = errors.New("it contains a secret")
		} else {
			undo, encodeErr = encode(r.plan.Undo)
		}
		if encodeErr != nil {
			slog.Error("cannot store how to undo a run", "run", r.state.ID, "error", encodeErr)
		}
	} else {
		status, summary = store.RunFailed, text.Sentence(err.Error())
		r.log(store.LevelError, summary)
		if errors.Is(err, errCanceled) {
			status = store.RunCanceled
		}
		if problem := r.takeBack(failed); problem != nil {
			// The user has to know that the host is neither in the old nor the new state.
			summary += " It could not be taken back completely: " + text.Sentence(problem.Error())
		}
	}

	r.update(func(state *store.Run) {
		at := r.engine.now()
		state.Status, state.Summary, state.FinishedAt, state.Undo = status, summary, &at, undo
	})
	ctx := context.WithoutCancel(r.ctx)
	if status == store.RunSucceeded && r.undoes != "" {
		if old, err := r.engine.store.Run(ctx, r.undoes); err == nil {
			old.UndoneBy = r.state.ID
			if err := r.engine.store.UpdateRun(ctx, old); err != nil {
				slog.Error("cannot mark a run as undone", "run", r.undoes, "error", err)
			}
		}
	}
	outcome := store.OutcomeSuccess
	if status != store.RunSucceeded {
		outcome = store.OutcomeFailure
	}
	if err := r.engine.store.AppendAudit(ctx, store.AuditRecord{Actor: r.state.Actor, Action: store.ActionRunEnd, Target: r.state.Title, Outcome: outcome, Detail: summary, RunID: r.state.ID}); err != nil {
		slog.Error("cannot record the end of a run", "run", r.state.ID, "error", err)
	}
}

// steps performs the steps in order. It returns the index of the one that failed.
func (r *Run) steps() (int, error) {
	for i, step := range r.plan.Steps {
		if err := context.Cause(r.ctx); err != nil {
			return i - 1, err
		}
		r.setStep(i, store.StepRunning)
		r.Log(step.Title)
		if err := guard(func() error { return step.Do(r.ctx, r) }); err != nil {
			r.setStep(i, store.StepFailed)
			if cause := context.Cause(r.ctx); cause != nil {
				err = cause
			}
			return i, err
		}
		r.setStep(i, store.StepDone)
	}
	return len(r.plan.Steps), nil
}

// takeBack undoes the steps up to last, in reverse order. It continues after an error,
// because each step that is taken back brings the host closer to its old state.
func (r *Run) takeBack(last int) error {
	var problems []error
	for i := last; i >= 0; i-- {
		step := r.plan.Steps[i]
		if step.Undo == nil {
			continue
		}
		r.Logf("Take back: %s", step.Title)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), undoTimeout)
		err := guard(func() error { return step.Undo(ctx, r) })
		cancel()
		if err != nil {
			r.log(store.LevelError, text.Sentence(err.Error()))
			problems = append(problems, err)
		} else if i != last || r.State().Steps[i].Status != store.StepFailed {
			r.setStep(i, store.StepUndone)
		}
	}
	return errors.Join(problems...)
}

// guard turns a panic into an error, so that the rest of a run is still taken back.
func guard(do func() error) (err error) {
	defer func() {
		if problem := recover(); problem != nil {
			slog.Error("a step has panicked", "problem", problem, "stack", string(debug.Stack()))
			err = errors.New("Nodekeep has a bug; its log has the details")
		}
	}()
	return do()
}

// describe returns a plan as the user sees it.
func describe(plan *Plan, expires time.Time) *nodekeepv1.Plan {
	view := &nodekeepv1.Plan{
		Id: newID(), Title: plan.Title, Differences: plan.Differences, Lines: plan.Lines, Warnings: plan.Warnings, Downtime: plan.Downtime,
		OnFailure: onFailure(plan), NeedsPasskey: !plan.ReadOnly, Nonce: rand.Text() + rand.Text(), ExpireTime: timestamppb.New(expires),
	}
	for _, step := range plan.Steps {
		view.Steps = append(view.Steps, step.Title)
	}
	return view
}
