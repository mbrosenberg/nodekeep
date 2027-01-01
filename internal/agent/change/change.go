// Package change is the only way to change anything on the host. A planner says what
// a change will do. A run then performs the steps, and takes back what it has done if one
// of them fails.
package change

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// planLifetime is how long a plan can be applied.
	planLifetime = 15 * time.Minute
	// maxPlans bounds the plans that wait. They can contain secrets, so they are
	// kept in memory only, and files.
	maxPlans = 20
	// resultLifetime is how long the result of a run can be read.
	resultLifetime = 15 * time.Minute
	// restartTimeout is how long the node may take until it begins to restart.
	restartTimeout = 5 * time.Minute
	// UndoTimeout bounds each step that takes something back, unless the step knows better.
	UndoTimeout = 10 * time.Minute
)

// Errors that are fit for users.
var (
	ErrNoPlan   = fault.Of(connect.CodeNotFound, "the plan has expired; make the change again")
	ErrNoRun    = fault.Of(connect.CodeNotFound, "there is no such run")
	ErrBusy     = fault.Of(connect.CodeAborted, "another run is changing the same thing; wait until it has ended")
	ErrNoResult = fault.Of(connect.CodeNotFound, "the result of this run is not available any more")
	ErrNoTrial  = fault.New("this run does not wait for anybody any more")
	ErrNothing  = Nothing("nothing would change")
	ErrNoUndo   = fault.New("this run cannot be undone")
	ErrNoRetry  = fault.New("Nodekeep does not know this change any more; make it again")
	ErrStopped  = fault.Of(connect.CodeAborted, "Nodekeep is about to restart; try again in a minute")
	errMoved    = fault.Of(connect.CodeAborted, "the repair has gone on meanwhile; try again")
	errEnding   = fault.Of(connect.CodeAborted, "the run that asks for this is ending")
	errFinal    = fault.New("nothing can take this back, so a playbook may not do it; do it yourself in Nodekeep")
	errOnlyLook = fault.New("a check only looks at things, and changes nothing")
)

// Nothing is the error of a planner if everything is as wanted already. It has a code of
// its own, because for a playbook and for an undo this is a success.
func Nothing(text string) error { return fault.Of(connect.CodeAlreadyExists, text) }

func isNothing(err error) bool {
	var known *fault.Error
	return errors.As(err, &known) && known.Code == connect.CodeAlreadyExists
}

// Busy reports whether another run is in the way of a change.
func Busy(err error) bool {
	var known *fault.Error
	return errors.As(err, &known) && known.Code == connect.CodeAborted
}

// Plan is what a planner makes of a change. The log of the run begins with what is different
// afterwards, and with the warnings.
type Plan struct {
	Title       string
	Steps       []Step
	Differences []*nodekeepv1.Difference
	// Lines tell more in the log, such as those of a file that differ, with "+" or "-" in front.
	Lines    []string
	Warnings []string
	// Downtime says what is not reachable meanwhile, and for how long.
	Downtime string
	// ReadOnly tells that the change only looks at things, so that a job may make it.
	ReadOnly bool
	// Sensitive tells that no job may make a change which only looks at things, because it
	// shows a secret, or lets programs of others look.
	Sensitive bool
	// Agreed tells that an administrator has agreed to the change before, so that a job may
	// make it.
	Agreed bool
	// Final tells that nothing can take the change back. Somebody has to do it, because a playbook
	// may run while nobody is there.
	Final bool
	// Stays tells that a part of what the plan does stays if a later step fails.
	Stays bool
	// Undo is the change that takes everything back later, or nil. It is stored, so
	// it must not contain a secret.
	Undo *nodekeepv1.Change
	// Locks names what the run changes. No two runs change the same thing at once.
	Locks []string
	// Exclusive tells that nothing else may change the node meanwhile.
	Exclusive bool
	// Topics are the data that is different afterwards.
	Topics []nodekeepv1.Topic
	// Summary says in a sentence what was achieved. The default is "Done.".
	Summary string
	// Back is the title of the step that takes everything back if the run fails, such as "Go back to
	// 2.4.0". The default is "Go back".
	Back string
	// Restored says what works again after that step, such as "Photos runs with 2.4.0 again."
	Restored string
	// Subject is what the change is about, for example the path of a secret. With it, the
	// runs about one thing can be found.
	Subject string
	// About are the things with a place of their own in the web interface that the change is about,
	// the most important first. The planner adds those that Subjects does not find.
	About []store.Subject
	// Kind is the name of the change in the contract, for one that consists of another one.
	Kind string
	// Job is the name of the job whose plan this is.
	Job string
	// Repairs is the owed repair that the plan makes, or nil. The plan is of no use any more
	// once something else has settled that, or done a part of it.
	Repairs *Owed
	// Replaces tells that the change makes the repair of an earlier run about the same thing
	// unnecessary, so that it does not wait for that.
	Replaces bool
	// Spares tells that the change leaves alone what waits for its repair, so that it does not
	// wait for that either.
	Spares bool
	// Whole tells that the change decides about all of the thing whose locks it has, such as all
	// containers of an app. Then no repair has to start that again.
	Whole bool
	// Completes tells that the repair finishes what a run has begun, instead of taking it back.
	Completes bool
}

// Expect lets the first step do nothing if check fails, or one of those before.
func (p *Plan) Expect(check func(context.Context) error) {
	first := &p.Steps[0]
	before := first.Check
	if before == nil {
		first.Check = check
		return
	}
	first.Check = func(ctx context.Context) error {
		if err := before(ctx); err != nil {
			return err
		}
		return check(ctx)
	}
}

// takesBack reports whether the run takes back what it has done if a step fails.
func (p *Plan) takesBack() bool {
	return !p.ReadOnly && !p.Final && !p.Stays && slices.ContainsFunc(p.Steps, func(step Step) bool { return step.Undo != nil })
}

// Step is one part of a plan.
type Step struct {
	Title string
	// Parts stand in the run instead of the step, if it has some. Run.Part says which of them goes
	// on. Only one step of a plan can have parts.
	Parts []Part
	// Check returns an error if something is not as it was when the plan was made. The step
	// then does nothing, and has nothing to take back. It may be nil.
	Check func(ctx context.Context) error
	// Do performs the step. The text of its error is shown to the user.
	Do func(ctx context.Context, run *Run) error
	// Undo takes the step back, after a later step or the step itself has failed. It
	// may be nil.
	Undo func(ctx context.Context, run *Run) error
	// UndoTimeout bounds Undo if that takes longer than for most steps.
	UndoTimeout time.Duration
	// Frees are locks that the run gives back before this step, because neither the rest of it
	// nor an undo needs them. Other runs can take them while the step goes on.
	Frees []string
	// Disconnects tells that the step cuts the connection of the browser. The step waits
	// until the browser shows the run, which connects again by itself.
	Disconnects bool
	// Restarts tells that the step ends the agent, together with the node or to replace
	// Nodekeep. The run goes on with the next step after the node or another version has
	// started. For that, the engine makes the plan anew, from the change itself or from Then.
	Restarts bool
	// Then is the change that has the rest of the steps after the restart. Another version
	// may do other ones than this one. It may be nil if the same version goes on.
	Then *nodekeepv1.Change
	// Unchanged says what it means if the agent ends in this step, but comes back without the
	// restart. It may be empty.
	Unchanged string
	// Trial lets the user find out whether everything still works. Without an answer, the
	// step goes back. It may be nil.
	Trial *Trial
	// Recovery is the change that repairs the node if the agent ends after this step and
	// before the end of the run, or before the user has agreed in a trial. It may be nil.
	Recovery *nodekeepv1.Change
	// Guard is for a step that the agent must not leave half done. It returns the change that
	// repairs the node if the agent ends from now on. The run asks for it before Do, and again
	// before Undo. It may be nil.
	Guard func(ctx context.Context) (*nodekeepv1.Change, error)
	// Settles tells that what the run has done stays after this step, also if the agent ends
	// then.
	Settles bool
	// Extra tells that the change is complete without this step.
	Extra bool
}

// Part is something that a step does. One that the step leaves out stays as not done.
type Part struct {
	Title string
	// Lasts tells that the undo of the step leaves the part as it is.
	Lasts bool
}

// titles returns what stands in a run for a step.
func (s Step) titles() []string {
	if len(s.Parts) == 0 {
		return []string{s.Title}
	}
	var titles []string
	for _, part := range s.Parts {
		titles = append(titles, part.Title)
	}
	return titles
}

// Trial is a time in which the user tries what a step has changed.
type Trial struct {
	// Question is what the user should try.
	Question string
	Lifetime time.Duration
	// Finish is the change that completes the run if the agent ends after the user has
	// agreed. It may be nil.
	Finish *nodekeepv1.Change
	// Otherwise goes on with the run if nobody has agreed in time. Without it, the run
	// fails, and all of it goes back.
	Otherwise func(run *Run)
}

// Planner says what a change will do, without changing anything.
type Planner func(ctx context.Context, user store.User, change *nodekeepv1.Change) (*Plan, error)

type waiting struct {
	change  *nodekeepv1.Change
	plan    *Plan
	subject string
	made    time.Time
	// retries is the failed change that this is again, or nil.
	retries *failed
}

// Engine plans and performs changes. It is safe for concurrent use.
type Engine struct {
	store  *store.Store
	events *events.Bus
	now    func() time.Time

	planners map[protoreflect.Name]Planner
	// repairs tell what the repairs are about that the engine tries again and again.
	repairs map[protoreflect.Name]About
	// Pause is how long the engine waits after the first attempt of a repair that did not work.
	// It is longer after each one.
	Pause time.Duration
	// Examine finds out why containers did not start in a run that began at since and has ended with
	// an error. It returns nothing if the error has nothing to do with containers. Set it before the
	// first run.
	Examine func(ctx context.Context, since time.Time, err error) []store.Crash
	// Subjects returns the things that a change is about, from the change itself and from the locks
	// of its plan. It may be nil. Set it before the first run.
	Subjects func(change *nodekeepv1.Change, plan *Plan) []store.Subject
	// boot identifies the last start of the node, and the version of Nodekeep.
	boot string
	// returning are the runs that go on after they have restarted the node or the agent.
	returning []store.Run

	jobs   sync.WaitGroup
	ctx    context.Context
	cancel context.CancelFunc
	// stopping is done when the agent is about to end. No run begins any more.
	stopping context.Context
	stop     context.CancelFunc

	mu      sync.Mutex
	plans   map[string]*waiting
	running map[string]*Run
	results map[string]keptResult
	// ended are the last runs that have ended, the oldest first.
	ended []store.Run
	// late are other runs that have ended or changed lately, for those who have seen them before.
	late []store.Run
	// failed are the changes that can be tried again, by the ID of the run that has failed.
	failed map[string]failed
	// owed are the repairs that have not worked yet. Those about the same thing are in the order
	// of their runs, the oldest first, because no two runs change it at once.
	owed []*owed
	// unsaved are the changes of the store that did not work, for example because the disk is
	// full. Without them, the next start of the agent would repair what is finished.
	unsaved []func(context.Context) error
}

type keptResult struct {
	Result
	subject string
	expires time.Time
}

// NewEngine returns an engine without planners. Runs that the end of the agent has
// interrupted count as failed, unless they have restarted the node or replaced Nodekeep.
// boot is different after that.
func NewEngine(ctx context.Context, db *store.Store, bus *events.Bus, boot string) (*Engine, error) {
	jobs, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopping, stop := context.WithCancel(jobs)
	engine := &Engine{
		store: db, events: bus, now: time.Now, Pause: 15 * time.Second, boot: boot, ctx: jobs, cancel: cancel, stopping: stopping, stop: stop,
		planners: map[protoreflect.Name]Planner{}, repairs: map[protoreflect.Name]About{}, plans: map[string]*waiting{}, running: map[string]*Run{}, results: map[string]keptResult{}, failed: map[string]failed{},
	}
	interrupted, err := db.UnfinishedRuns(ctx)
	if err != nil {
		return nil, err
	}
	for _, run := range interrupted {
		if run.Boot != "" && run.Boot != boot {
			engine.returning = append(engine.returning, run)
			continue
		}
		at := engine.now()
		if run.Boot != "" {
			run.Boot, run.Recovery = "", ""
		}
		if run.Undo != "" && run.Summary != "" { // It was complete, and only extra steps were left.
			run.Status, run.FinishedAt = store.RunSucceeded, &at
		} else {
			run.Status, run.FinishedAt, run.Undo = store.RunFailed, &at, ""
			run.Summary = cmp.Or(run.Unchanged, "Nodekeep was restarted during this run.")
			if run.Recovery != "" {
				run.Summary += " Another run repairs what it has left behind."
			}
		}
		run.Unchanged = ""
		if err := db.UpdateRun(ctx, run); err != nil {
			return nil, err
		}
	}
	if engine.ended, err = db.EndedRuns(ctx, engine.now().Add(-endedLifetime), maxEnded); err != nil {
		return nil, err
	}
	engine.Handle("undo_run", engine.planUndo)
	engine.Handle("several", engine.planSeveral)
	return engine, nil
}

// Handle sets the planner for one kind of change, which is named after its field in
// the contract.
func (e *Engine) Handle(field protoreflect.Name, planner Planner) {
	e.planners[protoreflect.Name(Kind(field))] = planner
}

// Kind returns the kind of the runs that make a change. It panics if the contract has no
// such change.
func Kind(field protoreflect.Name) string {
	if (&nodekeepv1.Change{}).ProtoReflect().Descriptor().Fields().ByName(field) == nil {
		panic("the contract has no change " + string(field))
	}
	return string(field)
}

// Missing returns the changes of the contract that have no planner.
func (e *Engine) Missing() []string {
	var missing []string
	fields := (&nodekeepv1.Change{}).ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		if name := fields.Get(i).Name(); e.planners[name] == nil {
			missing = append(missing, string(name))
		}
	}
	return missing
}

// kindOf returns the name of a change in the contract, or nothing.
func kindOf(change *nodekeepv1.Change) protoreflect.Name {
	message := change.ProtoReflect()
	if field := message.WhichOneof(message.Descriptor().Oneofs().Get(0)); field != nil {
		return field.Name()
	}
	return ""
}

// Prepare returns what change will do, without keeping it.
func (e *Engine) Prepare(ctx context.Context, user store.User, change *nodekeepv1.Change) (*Plan, error) {
	kind := kindOf(change)
	if kind == "" {
		return nil, fault.New("The request names no change.")
	}
	planner := e.planners[kind]
	if planner == nil {
		return nil, fault.New("This node cannot do that.")
	}
	plan, err := planner(ctx, user, change)
	if err != nil {
		return nil, err
	}
	plan.Kind = cmp.Or(plan.Kind, string(kind))
	if e.Subjects != nil {
		plan.About = appendNew(nil, append(plan.About, e.Subjects(change, plan)...)...)
	}
	return plan, nil
}

// Plan returns what change will do. The plan waits for the user until it expires.
func (e *Engine) Plan(ctx context.Context, user store.User, change *nodekeepv1.Change) (*nodekeepv1.Plan, error) {
	return e.plan(ctx, user, change, nil)
}

func (e *Engine) plan(ctx context.Context, user store.User, change *nodekeepv1.Change, retries *failed) (*nodekeepv1.Plan, error) {
	plan, err := e.Prepare(ctx, user, change)
	if err != nil {
		return nil, err
	}
	if plan.Undo != nil && hasSecret(plan.Undo.ProtoReflect()) {
		return nil, errors.New("the undo of a plan contains a secret")
	}
	e.mu.Lock()
	err = e.waits(plan)
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	now := e.now()
	view := &nodekeepv1.Plan{Id: NewID(), Title: plan.Title, Differences: plan.Differences, Warnings: plan.Warnings, Final: plan.Final}
	for _, step := range plan.Steps {
		view.Steps = append(view.Steps, step.titles()...)
	}
	item := &waiting{change: change, plan: plan, subject: user.Subject, made: now, retries: retries}

	e.mu.Lock()
	defer e.mu.Unlock()
	for id, old := range e.plans {
		if now.After(old.made.Add(planLifetime)) {
			delete(e.plans, id)
		}
	}
	if len(e.plans) >= maxPlans {
		oldest := ""
		for id, old := range e.plans {
			if oldest == "" || old.made.Before(e.plans[oldest].made) {
				oldest = id
			}
		}
		delete(e.plans, oldest)
	}
	e.plans[view.GetId()] = item
	return view, nil
}

// Apply starts a run for a plan of user, who can apply it once. parent is the run that asks
// for this one, or nil.
func (e *Engine) Apply(ctx context.Context, user store.User, id string, parent *Run) (store.Run, error) {
	run, err := e.take(user, id, parent)
	if err != nil {
		return store.Run{}, err
	}
	return e.start(ctx, run)
}

// take makes the run for a plan, which does not wait any more then.
func (e *Engine) take(user store.User, id string, parent *Run) (*Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	item := e.plans[id]
	if item == nil || item.subject != user.Subject || e.now().After(item.made.Add(planLifetime)) {
		return nil, ErrNoPlan
	}
	if parent != nil && parent.plan.ReadOnly && !item.plan.ReadOnly {
		return nil, errOnlyLook
	}
	if parent != nil && item.plan.Final {
		return nil, errFinal
	}
	run, err := e.reserve(user, item.change, item.plan, item.change.GetUndoRun().GetRunId(), parent, false)
	if err == nil {
		delete(e.plans, id)
		run.retries = item.retries
	}
	return run, err
}

// Perform plans a change and starts it at once. Jobs use it, for changes that only look at
// things, and for those to which somebody has agreed.
func (e *Engine) Perform(ctx context.Context, actor string, change *nodekeepv1.Change) (store.Run, error) {
	return e.perform(ctx, actor, change, true, "", false)
}

// perform plans and starts a change. late tells that it belongs to a run that is taking back
// what it has done, which has to work also while the agent stops.
func (e *Engine) perform(ctx context.Context, actor string, change *nodekeepv1.Change, job bool, undoes string, late bool) (store.Run, error) {
	user := store.User{Subject: actor, Name: actor}
	plan, err := e.Prepare(ctx, user, change)
	if err != nil {
		return store.Run{}, err
	}
	if job && (!plan.ReadOnly || plan.Sensitive) && !plan.Agreed {
		return store.Run{}, errors.New("nobody has agreed to this change")
	}
	e.mu.Lock()
	run, err := e.reserve(user, change, plan, undoes, nil, late)
	e.mu.Unlock()
	if err != nil {
		return store.Run{}, err
	}
	return e.start(ctx, run)
}

// Repair starts a change that nobody has asked for, because the node does not work as it
// should without it.
func (e *Engine) Repair(ctx context.Context, change *nodekeepv1.Change) error {
	_, err := e.perform(ctx, Recoverer, change, false, "", false)
	return err
}

// Resume goes on with the runs that have restarted the node. All planners have to be there.
func (e *Engine) Resume(ctx context.Context) error {
	var failed error
	for _, state := range e.returning {
		if err := e.resume(ctx, state); err != nil {
			at := e.now()
			state.Status, state.FinishedAt, state.Summary, state.Recovery, state.Boot = store.RunFailed, &at, "Nodekeep has restarted, but could not go on.", "", ""
			failed = errors.Join(failed, err, e.store.UpdateRun(ctx, state))
			e.mu.Lock()
			e.keepEnded(state)
			e.mu.Unlock()
			e.events.Publish()
		}
	}
	e.returning = nil
	return failed
}

func (e *Engine) resume(ctx context.Context, state store.Run) error {
	change := &nodekeepv1.Change{}
	if err := protojson.Unmarshal([]byte(state.Recovery), change); err != nil {
		return err
	}
	plan, err := e.Prepare(ctx, store.User{Subject: Recoverer, Name: Recoverer}, change)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(state.Steps, func(step store.Step) bool { return step.GoesBack }) {
		return errors.New("the run was going back already")
	}
	done := slices.IndexFunc(state.Steps, func(step store.Step) bool { return step.Status == store.StepRunning }) + 1
	if done == 0 { // The step had failed already when the agent ended.
		return errors.New("no step of the run was in progress")
	}
	if slices.ContainsFunc(plan.Steps, func(step Step) bool { return step.Restarts }) {
		if len(plan.Steps) != len(state.Steps) {
			return errors.New("the plan is not the same any more")
		}
	} else {
		plan.Steps = append(make([]Step, done), plan.Steps...)
		state.Steps = state.Steps[:done]
		for _, step := range plan.Steps[done:] {
			state.Steps = append(state.Steps, store.Step{Title: step.Title, Status: store.StepPending})
		}
	}
	lines, err := e.store.Lines(ctx, state.ID, 0)
	if err != nil {
		return err
	}
	state.Steps[done-1].Status, state.Recovery, state.Boot, state.Unchanged = store.StepDone, "", "", ""
	run := e.newRun(e.ctx, plan, state)
	run.first, run.lines, run.recorded = done, len(lines), true
	e.mu.Lock()
	e.running[state.ID] = run
	e.jobs.Add(1)
	e.mu.Unlock()
	run.update(func(*store.Run) {})
	run.Log("It goes on after the restart")
	go run.perform()
	return nil
}

func (e *Engine) newRun(ctx context.Context, plan *Plan, state store.Run) *Run {
	ctx, cancel := context.WithCancelCause(ctx)
	return &Run{engine: e, plan: plan, locks: plan.Locks, state: state, ctx: ctx, cancel: cancel, changed: make(chan struct{}), watched: make(chan struct{})}
}

// inTheWay returns why a change has to wait, and for which run.
func inTheWay(run *Run, cause error) error {
	state := run.State()
	text := "“" + state.Title + "” is still in progress. Wait until it has ended."
	return fault.With(connect.CodeAborted, text, cause, &nodekeepv1.InTheWay{RunId: state.ID, Title: state.Title})
}

// reserve makes the run and takes its locks. The caller holds e.mu.
func (e *Engine) reserve(user store.User, change *nodekeepv1.Change, plan *Plan, undoes string, parent *Run, late bool) (*Run, error) {
	ctx := e.ctx
	if late {
		ctx = context.WithoutCancel(ctx)
	} else if e.stopping.Err() != nil {
		return nil, ErrStopped
	} else if err := e.waits(plan); err != nil {
		return nil, err
	}
	if plan.Repairs != nil {
		undoes = plan.Repairs.Run
	}
	if parent != nil && parent.childless {
		return nil, errEnding
	}
	for _, other := range e.running {
		if slices.ContainsFunc(plan.Locks, func(lock string) bool { return slices.Contains(other.locks, lock) }) {
			return nil, inTheWay(other, ErrBusy)
		}
		if other.plan.Exclusive || plan.Exclusive && len(other.locks) > 0 {
			return nil, inTheWay(other, nil)
		}
	}
	run := e.newRun(ctx, plan, store.Run{ID: NewID(), Kind: plan.Kind, Job: plan.Job, Subject: plan.Subject, About: plan.About, Title: plan.Title, Actor: user.Actor(), Status: store.RunRunning, StartedAt: e.now()})
	run.undoes, run.subject, run.change, run.parent = undoes, user.Subject, change, parent
	if parent != nil {
		run.state.Parent = parent.ID()
	}
	for _, item := range plan.Differences {
		run.state.Differences = append(run.state.Differences, store.Difference{Label: text.Clean(item.GetLabel()), Before: text.Clean(item.GetBefore()), After: text.Clean(item.GetAfter())})
	}
	for _, step := range plan.Steps {
		for _, title := range step.titles() {
			run.state.Steps = append(run.state.Steps, store.Step{Title: title, Status: store.StepPending})
		}
		if step.Guard != nil && undoes == "" {
			run.state.Unchanged = "Nodekeep was restarted before this run has changed anything."
		}
	}
	e.running[run.state.ID] = run
	e.jobs.Add(1)
	return run, nil
}

func (e *Engine) start(ctx context.Context, run *Run) (store.Run, error) {
	state := run.State()
	// What cannot be recorded must not happen.
	err := e.store.AddRun(ctx, state)
	if err == nil {
		// Otherwise the run would seem to be in progress for ever.
		defer func() {
			if err != nil {
				at := e.now()
				state.Status, state.FinishedAt, state.Summary = store.RunFailed, &at, "The run could not be recorded, so it did not start."
				if err := e.store.UpdateRun(context.WithoutCancel(ctx), state); err != nil {
					slog.Error("cannot store the state of a run", "run", state.ID, "error", err)
				}
			}
		}()
		err = e.store.AppendAudit(ctx, store.AuditRecord{Actor: state.Actor, Action: store.ActionRunStart, Target: state.Title, Outcome: store.OutcomeSuccess, RunID: state.ID})
	}
	if err != nil {
		e.finish(run)
		return store.Run{}, err
	}
	e.mu.Lock()
	run.recorded = true
	e.mu.Unlock()
	e.events.Publish(nodekeepv1.Topic_TOPIC_RUNS)
	go run.perform()
	return state, nil
}

func (e *Engine) finish(run *Run) {
	e.mu.Lock()
	delete(e.running, run.state.ID)
	e.keepEnded(run.State())
	e.mu.Unlock()
	run.cancel(nil)
	// Whoever watches the run learns only now that it has ended. The channel stays closed,
	// because someone may have found the run before, and asks for the channel only now.
	run.mu.Lock()
	run.storeLines()
	run.ended = true
	close(run.changed)
	run.mu.Unlock()
	e.jobs.Done()
}

// Cancel asks a run to stop. It then takes back what it has done.
func (e *Engine) Cancel(id string) error {
	run := e.Running(id)
	if run == nil {
		return ErrNoRun
	}
	run.cancel(errCanceled)
	run.Notify()
	return nil
}

// Keep agrees that a run on trial may stay.
func (e *Engine) Keep(id string) error {
	run := e.Running(id)
	if run == nil || !run.keep() {
		return ErrNoTrial
	}
	return nil
}

// Result returns what a run has made for user.
func (e *Engine) Result(user store.User, id string) (Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.forgetResults()
	result, ok := e.results[id]
	if !ok || result.subject != user.Subject {
		return Result{}, ErrNoResult
	}
	return result.Result, nil
}

// forgetResults drops the results that have expired. The caller holds e.mu.
func (e *Engine) forgetResults() {
	for id, result := range e.results {
		if e.now().After(result.expires) {
			delete(e.results, id)
		}
	}
}

// Wait returns a run once it has ended.
func (e *Engine) Wait(ctx context.Context, id string) (store.Run, error) {
	for {
		run := e.Running(id)
		if run == nil {
			return e.Run(ctx, id)
		}
		changed := run.Changed()
		if e.Running(id) == nil {
			continue
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return store.Run{}, ctx.Err()
		}
	}
}

// Running returns a run that is in progress, or nil.
func (e *Engine) Running(id string) *Run {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running[id]
}

// lastChildren returns the runs in progress that a run has started, and lets no more begin.
func (e *Engine) lastChildren(parent *Run) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	parent.childless = true
	var ids []string
	for id, run := range e.running {
		if run.parent == parent {
			ids = append(ids, id)
		}
	}
	return ids
}

// free gives back locks of a run.
func (e *Engine) free(run *Run, locks []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	run.locks = slices.DeleteFunc(slices.Clone(run.locks), func(lock string) bool { return slices.Contains(locks, lock) })
}

// Holder returns the ID of a run in progress that has one of the locks, or nothing.
func (e *Engine) Holder(locks ...string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, run := range e.running {
		if slices.ContainsFunc(locks, func(lock string) bool { return slices.Contains(run.locks, lock) }) {
			return id
		}
	}
	return ""
}

// Locked reports whether a run in progress has one of the locks.
func (e *Engine) Locked(locks ...string) bool { return e.Holder(locks...) != "" }

// Claimed reports whether is agrees to one of the locks of the runs in progress, or of the repairs
// that have to come before other changes. A thing between two attempts of its repair has no run.
func (e *Engine) Claimed(is func(lock string) bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, run := range e.running {
		if slices.ContainsFunc(run.locks, is) {
			return true
		}
	}
	return slices.ContainsFunc(e.owed, func(item *owed) bool { return item.Holds && slices.ContainsFunc(item.Locks, is) })
}

// Asking returns a run that waits for the user, or nil.
func (e *Engine) Asking() *Run {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, run := range e.running {
		if run.Question() != nil {
			return run
		}
	}
	return nil
}

// Close lets the runs in progress end, until ctx is done. It then cancels them.
func (e *Engine) Close(ctx context.Context) {
	e.mu.Lock()
	e.stop()
	e.mu.Unlock()
	done := make(chan struct{})
	go func() { e.jobs.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		slog.Warn("runs are canceled, because the agent stops")
		e.cancel()
		<-done
	}
}

// undoing marks the context of a planner whose change takes something back.
type undoing struct{}

// IsUndo reports whether a planner plans a part of an undo. What it brings back may be over by
// now, which must not keep the other parts back.
func IsUndo(ctx context.Context) bool { return ctx.Value(undoing{}) != nil }

// planUndo plans the change that takes a run back.
func (e *Engine) planUndo(ctx context.Context, user store.User, change *nodekeepv1.Change) (*Plan, error) {
	run, err := e.Run(ctx, change.GetUndoRun().GetRunId())
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNoRun
	}
	if err != nil {
		return nil, err
	}
	if !CanUndo(run) {
		return nil, ErrNoUndo
	}
	undo := &nodekeepv1.Change{}
	ctx = context.WithValue(ctx, undoing{}, true)
	if err := protojson.Unmarshal([]byte(run.Undo), undo); err != nil {
		return nil, fmt.Errorf("read the undo of a run: %w", err)
	}
	plan, err := e.Prepare(ctx, user, undo)
	if err != nil {
		return nil, err
	}
	plan.Title, plan.Kind = "Undo: "+run.Title, ""
	return plan, nil
}

// planSeveral plans changes that happen one after the other.
func (e *Engine) planSeveral(ctx context.Context, user store.User, change *nodekeepv1.Change) (*Plan, error) {
	var plans []*Plan
	for _, item := range change.GetSeveral().GetChanges() {
		plan, err := e.Prepare(ctx, user, item)
		if isNothing(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// After a restart of the node, nobody could tell which of the others are done.
		if plan.Exclusive && len(change.GetSeveral().GetChanges()) > 1 {
			return nil, fault.Newf("“%s” does not go together with other changes.", plan.Title)
		}
		plans = append(plans, plan)
	}
	if len(plans) == 0 {
		return nil, ErrNothing
	}
	return Merge(plans...), nil
}

// Merge makes one plan of several, which happen one after the other. If one of them fails,
// the run takes back all.
func Merge(plans ...*Plan) *Plan {
	if len(plans) == 1 {
		return plans[0]
	}
	merged := &Plan{Title: "Several changes", ReadOnly: true, Replaces: true, Spares: true, Whole: true}
	var downtimes, summaries []string
	var undos []*nodekeepv1.Change
	for _, plan := range plans {
		for _, step := range plan.Steps {
			step.Frees = nil // The other plans may need them.
			merged.Steps = append(merged.Steps, step)
		}
		merged.Differences = append(merged.Differences, plan.Differences...)
		merged.Lines = append(merged.Lines, plan.Lines...)
		merged.Final, merged.Stays = merged.Final || plan.Final, merged.Stays || plan.Stays
		merged.ReadOnly = merged.ReadOnly && plan.ReadOnly
		merged.Sensitive = merged.Sensitive || plan.Sensitive
		merged.Replaces, merged.Spares, merged.Whole = merged.Replaces && plan.Replaces, merged.Spares && plan.Spares, merged.Whole && plan.Whole
		merged.Warnings = appendNew(merged.Warnings, plan.Warnings...)
		merged.Locks = appendNew(merged.Locks, plan.Locks...)
		merged.Topics = appendNew(merged.Topics, plan.Topics...)
		merged.About = appendNew(merged.About, plan.About...)
		downtimes = appendNew(downtimes, plan.Downtime)
		summaries = appendNew(summaries, plan.Summary)
		if plan.Undo != nil {
			undos = append(undos, plan.Undo)
		}
	}
	merged.Downtime, merged.Summary = strings.Join(downtimes, " "), strings.Join(summaries, " ")
	if len(undos) == len(plans) { // Half an undo would be a surprise.
		slices.Reverse(undos)
		merged.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Several{Several: &nodekeepv1.Several{Changes: undos}}}
	}
	return merged
}

// appendNew appends the items that are not in a list yet, and not empty.
func appendNew[T comparable](list []T, items ...T) []T {
	var empty T
	for _, item := range items {
		if item != empty && !slices.Contains(list, item) {
			list = append(list, item)
		}
	}
	return list
}

// CanUndo reports whether a run can be taken back.
func CanUndo(run store.Run) bool {
	return run.Undo != "" && run.UndoneBy == "" && run.Status == store.RunSucceeded
}

// NewID returns an ID that nobody can guess.
func NewID() string { return strings.ToLower(rand.Text()) }

// hasSecret reports whether a field that the contract marks as a secret is set.
func hasSecret(message protoreflect.Message) bool {
	found := false
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		options, _ := field.Options().(*descriptorpb.FieldOptions)
		switch {
		case options.GetDebugRedact():
			found = true
		case field.Message() == nil || field.IsMap():
		case field.IsList():
			for i := range value.List().Len() {
				found = found || hasSecret(value.List().Get(i).Message())
			}
		default:
			found = hasSecret(value.Message())
		}
		return !found
	})
	return found
}

func encode(change *nodekeepv1.Change) (string, error) {
	if change == nil {
		return "", nil
	}
	data, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(proto.Clone(change))
	return string(data), err
}
