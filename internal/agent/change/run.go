package change

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// maxLines bounds the log of one run.
	maxLines = 20_000
	// watchTimeout is how long a step that disconnects the browser waits for it.
	watchTimeout = 5 * time.Second
	// logDelay is how long the lines of a log may wait for others, so that a long one does not
	// write to the disk line by line. maxWaiting is how many may wait.
	logDelay   = 200 * time.Millisecond
	maxWaiting = 200
)

// done is the summary of a run that has no better one.
const done = "Done."

var (
	errCanceled = errors.New("the run was canceled")
	// errRestarts tells that the run goes on after the restart.
	errRestarts = errors.New("the agent restarts")
	errNotKept  = errors.New("nobody has pressed Keep in time")
)

// Run is a plan that is being performed.
type Run struct {
	engine *Engine
	plan   *Plan
	undoes string
	// subject is the user who started the run.
	subject string
	// change is what the plan is about.
	change *nodekeepv1.Change
	// retries is the failed change that this run makes again, or nil.
	retries *failed
	// first is the step with which the run begins, or goes on.
	first int
	// part is the one of the step in progress that goes on.
	part int
	// idle tells that there was nothing to take back.
	idle bool
	// complete tells that only extra steps are left. Nothing takes the change back any more.
	complete bool
	ctx      context.Context
	cancel   context.CancelCauseFunc

	mu    sync.Mutex
	state store.Run
	lines int
	// explained tells that the store has why containers did not start.
	explained bool
	// waiting are the last ones of these lines, which are not stored yet.
	waiting []store.Line
	ended   bool
	// changed is closed when the state or the log changes, and stays closed after the end.
	changed chan struct{}
	// watched is closed once a browser shows the run.
	watched  chan struct{}
	watch    sync.Once
	question *Question
	// begun has what steps do only once in a run.
	begun map[string]bool
	// parent is the run that has started this one, or nil.
	parent *Run
	// locks are those that the run still has. The mutex of the engine guards them.
	locks []string
	// childless tells that it may start no other run any more. The mutex of the engine guards it.
	childless bool
	// recorded tells that the store has the run. The mutex of the engine guards it.
	recorded bool
	// restored says what works again once a child is taken back, by the ID of that.
	restored map[string]string
	// secrets are what children have shown to this run, and redactor hides them.
	secrets  []string
	redactor command.Redactor
}

// Question is a trial that waits for the user.
type Question struct {
	Text  string
	Until time.Time
	kept  chan struct{}
}

// Once reports whether nobody has asked for the same thing in this run before. Several plans
// that become one can have a step in common.
func (r *Run) Once(thing string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.begun[thing] {
		return false
	}
	if r.begun == nil {
		r.begun = map[string]bool{}
	}
	r.begun[thing] = true
	return true
}

// TakeBackChildren takes back what the runs have done that this one has started, the last
// one first. The run says then what works again.
func (r *Run) TakeBackChildren(ctx context.Context) error {
	// One may have begun just now, and is not in the store yet.
	for _, id := range r.engine.lastChildren(r) {
		_ = r.engine.Cancel(id)
		if _, err := r.engine.Wait(ctx, id); err != nil {
			return err
		}
	}
	children, err := r.engine.store.Children(ctx, r.state.ID)
	problems := []error{err}
	var restored []string
	for _, child := range slices.Backward(children) {
		if !CanUndo(child) {
			continue
		}
		undo, err := r.takeBackChild(ctx, child)
		problems = append(problems, err)
		if err == nil {
			r.mu.Lock()
			restored = appendNew(restored, cmp.Or(r.restored[child.ID], undo.Summary))
			r.mu.Unlock()
		}
	}
	err = errors.Join(problems...)
	r.idle = err == nil && len(restored) == 0
	r.plan.Restored = strings.Join(restored, " ")
	return err
}

// takeBackChild returns the run that has taken another one back. It is empty if there was nothing
// left to do.
func (r *Run) takeBackChild(ctx context.Context, child store.Run) (store.Run, error) {
	r.Log("Take back: " + child.Title)
	change := &nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: child.ID}}}
	// Nobody waits for a question, such as whether something still works.
	undo, err := r.engine.perform(ctx, Recoverer, change, false, child.ID, true)
	for errors.Is(err, ErrBusy) { // For example, a backup is in progress.
		if wait.For(ctx, time.Second) != nil {
			return undo, err
		}
		undo, err = r.engine.perform(ctx, Recoverer, change, false, child.ID, true)
	}
	if isNothing(err) {
		return undo, nil
	}
	if err != nil {
		return undo, err
	}
	if undo, err = r.engine.Wait(ctx, undo.ID); err == nil && undo.Status != store.RunSucceeded {
		err = errors.New(undo.Summary)
	}
	return undo, err
}

// learnRestored keeps what a child says about the time after it is taken back.
func (r *Run) learnRestored(child, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.restored == nil {
		r.restored = map[string]string{}
	}
	r.restored[child] = text
}

// conceal keeps a secret out of all that the run stores from now on.
func (r *Run) conceal(secret string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Contains(r.secrets, secret) {
		r.secrets = append(r.secrets, secret)
		r.redactor = command.NewRedactor(r.secrets)
	}
}

// clean returns a text as the run stores it. The caller holds r.mu.
func (r *Run) clean(line string) string {
	if len(r.secrets) > 0 {
		line = r.redactor.Clean(line)
	}
	return text.Clean(line)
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

// notify wakes up whoever watches this run. The caller holds r.mu.
func (r *Run) notify() {
	close(r.changed)
	r.changed = make(chan struct{})
}

// notifyAll is notify for more than new lines of the log. It also wakes up those who watch all runs.
func (r *Run) notifyAll() {
	r.notify()
	r.engine.events.Publish()
}

// Watched tells that a browser shows the run now.
func (r *Run) Watched() { r.watch.Do(func() { close(r.watched) }) }

// Guard is like that of a step, for one that stops several things one after the other. Without a
// change, nothing has to be repaired any more.
func (r *Run) Guard(change *nodekeepv1.Change) error { return r.setRecovery(change) }

// setRecovery stores the change that repairs the node if the agent ends before the run
// does. Without a change, nothing has to be repaired any more.
func (r *Run) setRecovery(change *nodekeepv1.Change) error {
	ctx := context.WithoutCancel(r.ctx)
	if repairs, err := r.engine.advance(ctx, r, change); repairs || err != nil {
		return err
	}
	encoded, err := encode(change)
	if err != nil {
		return err
	}
	if err := r.save(func(state *store.Run) { state.Recovery = encoded }); err != nil {
		return err
	}
	// The next step may be what the node does not survive. A repair that is not needed any more
	// must not come back either.
	return r.engine.store.Sync(ctx)
}

// recovery returns what repairs the node if the agent ends during a step, or nil.
func (s Step) recovery(ctx context.Context) (*nodekeepv1.Change, error) {
	if s.Guard == nil {
		return nil, nil
	}
	return s.Guard(ctx)
}

// settle notes that what the run has done so far stays. If the steps after index are extra, the
// change is complete.
func (r *Run) settle(index int) error {
	r.complete = !slices.ContainsFunc(r.plan.Steps[index+1:], func(step Step) bool { return !step.Extra })
	if !r.complete {
		return r.setRecovery(nil)
	}
	undo := r.undo()
	err := r.save(func(state *store.Run) {
		state.Undo, state.Summary, state.Recovery = undo, cmp.Or(state.Summary, r.plan.Summary, done), ""
	})
	ctx := context.WithoutCancel(r.ctx)
	return errors.Join(err, r.engine.repaired(ctx, r), r.engine.store.Sync(ctx))
}

// undo returns the change that takes the run back, as the store keeps it.
func (r *Run) undo() string {
	if r.plan.Undo != nil && hasSecret(r.plan.Undo.ProtoReflect()) {
		slog.Error("cannot store how to undo a run", "run", r.state.ID, "error", "it contains a secret")
		return ""
	}
	undo, err := encode(r.plan.Undo)
	if err != nil {
		slog.Error("cannot store how to undo a run", "run", r.state.ID, "error", err)
	}
	return undo
}

// Question returns the one that waits for the user, or nil.
func (r *Run) Question() *Question {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.question
}

func (r *Run) setQuestion(question *Question) {
	r.mu.Lock()
	r.question = question
	r.notify()
	r.mu.Unlock()
	r.engine.events.Publish(nodekeepv1.Topic_TOPIC_RUNS)
}

// try waits until the user agrees to what a step has changed, or takes it back.
func (r *Run) try(step Step) error {
	question := &Question{Text: step.Trial.Question, Until: r.engine.now().Add(step.Trial.Lifetime), kept: make(chan struct{})}
	r.setQuestion(question)
	defer r.setQuestion(nil)
	r.Log(question.Text)
	select {
	case <-question.kept:
		return r.setRecovery(step.Trial.Finish)
	case <-r.ctx.Done():
		return context.Cause(r.ctx)
	case <-time.After(step.Trial.Lifetime):
		if !r.expire(question) { // The user has agreed at the last moment.
			return r.setRecovery(step.Trial.Finish)
		}
	}
	if step.Trial.Otherwise == nil {
		return errNotKept
	}
	r.Warn(text.Sentence(errNotKept.Error()))
	if step.Undo != nil {
		if err := step.Undo(r.ctx, r); err != nil {
			return err
		}
	}
	step.Trial.Otherwise(r)
	return r.setRecovery(nil)
}

// expire ends a question, so that nobody can agree while the step goes back. It reports
// false if somebody has agreed already.
func (r *Run) expire(question *Question) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.question != question {
		return false
	}
	r.question = nil
	r.notifyAll()
	return true
}

func (r *Run) keep() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.question == nil {
		return false
	}
	close(r.question.kept)
	r.question = nil // Nobody can agree twice.
	r.notifyAll()
	return true
}

// Notify wakes up whoever watches the run. A run that has ended stays as it is.
func (r *Run) Notify() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.ended {
		r.notifyAll()
	}
}

// Log adds a line to the log of the run.
func (r *Run) Log(line string) { r.log(store.LevelInfo, line) }

// Logf is like Log with a format.
func (r *Run) Logf(format string, args ...any) { r.log(store.LevelInfo, fmt.Sprintf(format, args...)) }

// Warn adds a warning to the log of the run.
func (r *Run) Warn(line string) { r.log(store.LevelWarning, line) }

func (r *Run) log(level, line string) { r.logAll(level, []string{line}) }

// LogAll is like Log for several lines at once.
func (r *Run) LogAll(lines []string) { r.logAll(store.LevelInfo, lines) }

func (r *Run) logAll(level string, texts []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended { // Something of a step that was given up still speaks.
		return
	}
	before := len(r.waiting)
	for _, line := range texts {
		if line = r.clean(line); line != "" && (r.lines < maxLines || level == store.LevelError) {
			r.waiting = append(r.waiting, store.Line{Time: r.engine.now(), Level: level, Text: line})
			r.lines++
		}
	}
	switch {
	case len(r.waiting) >= maxWaiting:
		r.storeLines()
		r.notify()
	case before == 0 && len(r.waiting) > 0:
		time.AfterFunc(logDelay, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(r.waiting) > 0 {
				r.storeLines()
				r.notify()
			}
		})
	}
}

func (r *Run) storeLines() {
	if len(r.waiting) == 0 {
		return
	}
	if err := r.engine.store.AppendLines(context.WithoutCancel(r.ctx), r.state.ID, r.lines-len(r.waiting), r.waiting); err != nil {
		slog.Error("cannot store the log of a run", "run", r.state.ID, "error", err)
	}
	r.waiting = nil
}

// SetSummary says what the run has achieved, in one sentence.
func (r *Run) SetSummary(summary string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.Summary, r.state.NothingNew = r.clean(summary), false
}

// SetNothingNew is SetSummary for a run that has looked for something, and has found nothing new.
func (r *Run) SetNothingNew(summary string) {
	r.SetSummary(summary)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.NothingNew = true
}

// Result is something that a run has made for the user who started it.
type Result struct {
	Label, Value, Hint string
	// Link tells that the value is an address to open.
	Link bool
	// File is where the value comes from, if it is the content of a file.
	File *nodekeepv1.FilePath
	// Version tells the content of the file from others.
	Version string
}

// SetResult keeps a result for the user for a while. It never reaches the log, the
// history, or the disk.
func (r *Run) SetResult(result Result) {
	if r.parent != nil {
		r.parent.conceal(result.Value)
	}
	defer r.Notify()
	r.engine.mu.Lock()
	defer r.engine.mu.Unlock()
	r.engine.forgetResults()
	r.engine.results[r.state.ID] = keptResult{Result: result, subject: r.subject, expires: r.engine.now().Add(resultLifetime)}
}

// DropResult forgets the result, because it is of no use any more.
func (r *Run) DropResult() {
	defer r.Notify()
	r.engine.mu.Lock()
	defer r.engine.mu.Unlock()
	delete(r.engine.results, r.state.ID)
}

// SetUndo replaces the change that takes the run back, for a run that learns only on
// the way how it was before.
func (r *Run) SetUndo(undo *nodekeepv1.Change) { r.plan.Undo = undo }

// place returns where a step of the plan, or the first of its parts, is among those of the run.
func (r *Run) place(index int) int {
	place := 0
	for _, step := range r.plan.Steps[:min(index, len(r.plan.Steps))] {
		place += max(1, len(step.Parts))
	}
	return place
}

// setStep changes the state of a step of the plan. If it has parts, that is the one that goes on.
func (r *Run) setStep(index int, status string) {
	place, parts := r.place(index), r.plan.Steps[index].Parts
	if len(parts) == 0 {
		r.mark(place, status)
		return
	}
	if status != store.StepUndone {
		r.mark(place+r.part, status)
		return
	}
	r.update(func(state *store.Run) {
		for i, part := range parts {
			if step := &state.Steps[place+i]; step.Status == store.StepDone && !part.Lasts {
				step.Status = store.StepUndone
			}
		}
	})
}

// Part begins with a part of the step in progress. What came before it is done.
func (r *Run) Part(index int) {
	step := slices.IndexFunc(r.plan.Steps, func(step Step) bool { return len(step.Parts) > 0 })
	if step < 0 || index <= r.part {
		return
	}
	place := r.place(step)
	r.mark(place+r.part, store.StepDone)
	r.part = index
	r.mark(place+index, store.StepRunning)
}

// mark changes the state of one of the steps that the run shows.
func (r *Run) mark(place int, status string) {
	r.update(func(state *store.Run) {
		step := &state.Steps[place]
		switch now := r.engine.now(); status {
		case store.StepRunning:
			step.Started = now.UTC()
		case store.StepDone, store.StepFailed:
			step.Took = now.Sub(step.Started).Round(time.Millisecond)
		}
		step.Status = status
	})
}

// update is save for what the run can go on without.
func (r *Run) update(change func(*store.Run)) {
	if err := r.save(change); err != nil {
		slog.Error("cannot store the state of a run", "run", r.state.ID, "error", err)
	}
}

func (r *Run) save(change func(*store.Run)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(&r.state)
	r.storeLines()
	defer r.notifyAll()
	return r.engine.store.UpdateRun(context.WithoutCancel(r.ctx), r.state)
}

func (r *Run) perform() {
	defer r.engine.events.Publish(append(r.plan.Topics, nodekeepv1.Topic_TOPIC_RUNS)...)
	defer r.engine.finish(r)

	failed, err := r.steps()
	if errors.Is(err, errRestarts) {
		return
	}
	status, summary := store.RunSucceeded, cmp.Or(r.State().Summary, r.plan.Summary, done)
	undo, recovery := "", ""
	if err == nil {
		undo = r.undo()
		if r.parent != nil {
			r.parent.learnRestored(r.state.ID, r.plan.Restored)
		}
	} else {
		status, summary = store.RunFailed, text.Sentence(err.Error())
		r.DropResult()
		r.log(store.LevelError, summary)
		if errors.Is(err, errCanceled) {
			status = store.RunCanceled
		}
		crashes := r.explain(err)
		left, problem := r.takeBack(failed)
		if status == store.RunFailed {
			r.engine.keepFailed(r, crashes)
		}
		if len(crashes) > 0 {
			var reasons []string
			for _, crash := range crashes {
				reasons = append(reasons, crash.Reason+".")
			}
			summary = strings.Join(reasons, " ")
		}
		if problem != nil {
			// The user has to know that the host is neither in the old nor the new state.
			summary += " It could not be taken back completely: " + text.Sentence(problem.Error())
		}
		if left != nil {
			summary += " Another run repairs what is left."
			if recovery, err = encode(left); err == nil {
				r.engine.owe(r.state.ID, r.state.Title, left, text.Sentence(problem.Error()))
			}
		}
		r.SetSummary(summary)
		summary = r.State().Summary
	}

	repairable := r.State().Recovery
	err = r.save(func(state *store.Run) {
		at := r.engine.now()
		state.Status, state.Summary, state.FinishedAt, state.Undo = status, summary, &at, undo
		state.Recovery, state.Boot, state.Unchanged = recovery, "", ""
	})
	ctx := context.WithoutCancel(r.ctx)
	if err != nil {
		slog.Error("cannot store the end of a run", "run", r.state.ID, "error", err)
		r.engine.saveLater(r.saveEnd)
	}
	if repairable != recovery { // It must not come back, because the data may be newer then.
		if err := r.engine.store.Sync(ctx); err != nil {
			slog.Error("cannot store the end of a run", "run", r.state.ID, "error", err)
		}
	}
	if status == store.RunSucceeded {
		r.engine.forgetTries(r.retries)
		if err := r.engine.repaired(ctx, r); err != nil {
			slog.Error("cannot mark a run as undone", "run", r.undoes, "error", err)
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

// saveEnd stores the end of the run if the store does not have it yet.
func (r *Run) saveEnd(ctx context.Context) error {
	stored, err := r.engine.store.Run(ctx, r.state.ID)
	if err != nil || stored.Status != store.RunRunning {
		return err
	}
	return errors.Join(r.engine.store.UpdateRun(ctx, r.State()), r.engine.store.Sync(ctx))
}

// steps performs the steps in order. After an error, it returns the index of the last one
// that has something to take back.
func (r *Run) steps() (int, error) {
	if r.first == 0 {
		r.describe()
	}
	for i := r.first; i < len(r.plan.Steps); i++ {
		step := r.plan.Steps[i]
		if err := context.Cause(r.ctx); err != nil {
			if r.complete {
				break
			}
			return i - 1, err
		}
		r.setStep(i, store.StepRunning)
		if len(step.Parts) == 0 { // Otherwise, each of them says itself what it does.
			r.Log(step.Title)
		}
		if step.Disconnects {
			select {
			case <-r.watched:
			case <-time.After(watchTimeout): // Nobody has to watch.
			case <-r.ctx.Done():
			}
		}
		if len(step.Frees) > 0 {
			r.engine.free(r, step.Frees)
		}
		if step.Undo != nil || step.Guard != nil {
			r.update(func(state *store.Run) { state.Unchanged = "" })
		}
		begun := false
		err := guard(func() error {
			if step.Check != nil {
				if err := step.Check(r.ctx); err != nil {
					return err
				}
			}
			if recovery, err := step.recovery(r.ctx); err != nil {
				return err
			} else if recovery != nil {
				if err := r.setRecovery(recovery); err != nil {
					return err
				}
			}
			begun = true
			if step.Restarts {
				return r.restart(step)
			}
			err := step.Do(r.ctx, r)
			if err == nil && step.Recovery != nil {
				err = r.setRecovery(step.Recovery)
			}
			if err == nil && step.Trial != nil {
				err = r.try(step)
			}
			if err == nil && step.Settles {
				err = r.settle(i)
			}
			return err
		})
		if err != nil {
			if errors.Is(err, errRestarts) {
				return i, err
			}
			r.setStep(i, store.StepFailed)
			if r.complete {
				r.Warn(text.Sentence(err.Error()))
				continue
			}
			if cause := context.Cause(r.ctx); cause != nil {
				err = cause
			}
			if !begun {
				return i - 1, err
			}
			return i, err
		}
		r.setStep(i, store.StepDone)
	}
	return len(r.plan.Steps), nil
}

// restart performs a step that restarts the node or the agent, and waits for the end of the agent.
func (r *Run) restart(step Step) error {
	next, err := encode(cmp.Or(step.Then, r.change))
	if err != nil {
		return err
	}
	r.update(func(state *store.Run) {
		state.Recovery, state.Boot, state.Unchanged = next, r.engine.boot, step.Unchanged
	})
	if err := r.engine.store.Sync(context.WithoutCancel(r.ctx)); err != nil {
		return err
	}
	if err := step.Do(r.ctx, r); err != nil {
		return err
	}
	select {
	case <-r.engine.stopping.Done():
		return errRestarts
	case <-time.After(restartTimeout):
		return errors.New("the restart did not begin")
	}
}

// takeBack undoes the steps up to last, in reverse order. It continues after an error,
// because each step that is taken back brings the host closer to its old state. But nothing may
// start with incomplete data: a repair does the rest then. left is that repair, or nil.
func (r *Run) takeBack(last int) (left *nodekeepv1.Change, err error) {
	var problems []error
	back := -1
	for i := last; i >= 0; i-- {
		step := r.plan.Steps[i]
		if step.Undo == nil {
			continue
		}
		if back < 0 {
			back = len(r.State().Steps)
			r.update(func(state *store.Run) {
				state.Steps = append(state.Steps, store.Step{Title: cmp.Or(r.plan.Back, "Go back"), GoesBack: true})
			})
			r.mark(back, store.StepRunning)
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), cmp.Or(step.UndoTimeout, UndoTimeout))
		recovery, err := step.recovery(ctx)
		if r.engine.sameThing(left, recovery) {
			cancel()
			continue
		}
		r.Logf("Take back: %s", step.Title)
		if err == nil && recovery != nil && left == nil { // Otherwise, there is more to repair.
			err = r.setRecovery(recovery)
		}
		err = errors.Join(err, guard(func() error { return step.Undo(ctx, r) }))
		cancel()
		if err != nil {
			r.log(store.LevelError, text.Sentence(err.Error()))
			problems = append(problems, err)
			if left == nil && r.engine.about(recovery).Unsafe {
				left = recovery
			}
		} else if i != last || len(step.Parts) > 0 || r.State().Steps[r.place(i)].Status != store.StepFailed {
			r.setStep(i, store.StepUndone)
		}
	}
	switch {
	case len(problems) > 0:
		r.mark(back, store.StepFailed)
	case r.idle:
		r.update(func(state *store.Run) { state.Steps = state.Steps[:back] })
	case back >= 0:
		r.update(func(state *store.Run) { state.Steps[back].Result = r.plan.Restored })
		r.mark(back, store.StepDone)
	}
	return left, errors.Join(problems...)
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

// describe says in the log what the user should know, and then what will be different. The
// page of a run shows the warnings with which its log begins.
func (r *Run) describe() {
	r.logAll(store.LevelWarning, r.plan.Warnings)
	lines := []string{r.plan.Downtime}
	for _, item := range r.plan.Differences {
		lines = append(lines, item.GetLabel()+": "+cmp.Or(item.GetBefore(), "nothing")+" → "+cmp.Or(item.GetAfter(), "nothing"))
	}
	r.LogAll(append(lines, r.plan.Lines...))
}
