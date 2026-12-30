package change

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// recoveryLifetime is how long the engine makes a repair at each start of the agent if
	// nothing keeps others from the same thing. Later, the node may have changed on purpose.
	recoveryLifetime = 24 * time.Hour
	// The pause between two attempts of a repair doubles up to longPause. An attempt that finds
	// out in advance that something is not there, such as a disk, leaves nothing in the history,
	// so the next one comes after shortPause at the latest.
	shortPause = 10 * time.Minute
	longPause  = time.Hour
)

// Recoverer is who repairs the node after an interruption, in the history.
const Recoverer = "Nodekeep"

// About returns the locks of what a repair is about. holds tells that nothing else may change
// that until the repair has worked, for example because half of its data is missing.
type About func(change *nodekeepv1.Change) (locks []string, holds bool)

// Owed is a repair that has not worked yet.
type Owed struct {
	// Run is the ID of the run that has made it necessary, and Title is the title of that run.
	Run, Title string
	Change     *nodekeepv1.Change
	// Holds tells that nothing else may change the same thing until then.
	Holds bool
	// Problem is why the last attempt did not work. It is empty before the first one has ended.
	Problem string
	// Next is when the engine tries again.
	Next time.Time
}

type owed struct {
	Owed
	locks  []string
	pause  time.Duration
	trying bool
}

// HandleRepair is Handle for a change that repairs what an interrupted run has left behind. The
// engine tries it again until it has worked, or until somebody has changed the same thing.
func (e *Engine) HandleRepair(field protoreflect.Name, planner Planner, about About) {
	e.Handle(field, planner)
	e.repairs[field] = about
}

// about returns nothing for a change that is no repair.
func (e *Engine) about(change *nodekeepv1.Change) (locks []string, holds bool) {
	if about := e.repairs[kindOf(change)]; change != nil && about != nil {
		return about(change)
	}
	return nil, false
}

func share(one, two []string) bool {
	return slices.ContainsFunc(one, func(lock string) bool { return slices.Contains(two, lock) })
}

func (e *Engine) sameThing(one, two *nodekeepv1.Change) bool {
	a, _ := e.about(one)
	b, _ := e.about(two)
	return share(a, b)
}

// Recover looks for what runs have left behind when the agent ended during them. It repairs
// that, or leaves it to Retry. All planners have to be there. It comes before Resume, whose
// runs let no other one begin.
func (e *Engine) Recover(ctx context.Context) error {
	broken, err := e.store.RunsToRecover(ctx)
	for _, run := range broken {
		change := &nodekeepv1.Change{}
		problem := protojson.Unmarshal([]byte(run.Recovery), change)
		switch {
		case problem != nil:
		case e.repairs[kindOf(change)] != nil:
			e.owe(run.ID, run.Title, change, "")
		case run.StartedAt.After(e.now().Add(-recoveryLifetime)):
			_, problem = e.perform(ctx, Recoverer, change, false, run.ID, false)
			if !isNothing(problem) {
				break
			}
			fallthrough
		default:
			run.Recovery = ""
			problem = e.store.UpdateRun(ctx, run)
		}
		err = errors.Join(err, problem)
	}
	return err
}

// owe adds a repair that Retry has to make. problem is why the run could not do it itself.
func (e *Engine) owe(run, title string, change *nodekeepv1.Change, problem string) {
	item := &owed{Owed: Owed{Run: run, Title: title, Change: change, Problem: problem}}
	item.locks, item.Holds = e.about(change)
	if problem != "" {
		item.pause, item.Next = e.Pause, e.now().Add(e.Pause)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.owed = append(e.owed, item)
}

// Owed returns the repairs that have not worked yet, the oldest first.
func (e *Engine) Owed() []Owed {
	e.mu.Lock()
	defer e.mu.Unlock()
	var list []Owed
	for _, item := range e.owed {
		list = append(list, item.Owed)
	}
	return list
}

// Retry begins the repairs whose time has come. None of them holds up another one, or the
// caller.
func (e *Engine) Retry(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopping.Err() != nil {
		return nil
	}
	for _, item := range e.owed {
		if item.trying || e.now().Before(item.Next) {
			continue
		}
		item.trying = true
		e.jobs.Add(1)
		go func(run string, change *nodekeepv1.Change) {
			defer e.jobs.Done()
			e.attempt(item, run, change)
		}(item.Run, item.Change)
	}
	return nil
}

func (e *Engine) attempt(item *owed, id string, change *nodekeepv1.Change) {
	run, err := e.perform(e.stopping, Recoverer, change, false, "", false)
	began := err == nil
	if began {
		if run, err = e.Wait(e.stopping, run.ID); err == nil && run.Status != store.RunSucceeded {
			err = errors.New(run.Summary)
		}
	}
	if isNothing(err) && e.owes(change) {
		err = e.over(context.WithoutCancel(e.stopping), []string{id}, "")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	item.trying = false
	switch {
	case err == nil || isNothing(err) || e.stopping.Err() != nil: // Nothing is left, or something else was faster.
		return
	case !began && Busy(err): // It is soon its turn.
		item.Next = e.now().Add(e.Pause)
		return
	}
	limit := shortPause
	if began {
		limit = longPause
	}
	item.pause = min(max(2*item.pause, e.Pause), limit)
	item.Problem, item.Next = text.Sentence(err.Error()), e.now().Add(item.pause)
	slog.Warn("a repair has not worked", "run", id, "error", err)
	e.events.Publish(nodekeepv1.Topic_TOPIC_WORKLOADS)
}

// owes reports whether a repair is still necessary, and nothing has done a part of it.
func (e *Engine) owes(change *nodekeepv1.Change) bool {
	return slices.ContainsFunc(e.Owed(), func(item Owed) bool { return item.Change == change })
}

// waits returns an error if a plan is about something that waits for its repair. The caller
// holds e.mu.
func (e *Engine) waits(plan *Plan) error {
	if plan.Repairs != nil && !slices.ContainsFunc(e.owed, func(item *owed) bool { return item.Change == plan.Repairs.Change }) {
		return ErrNothing
	}
	if plan.Replaces {
		return nil
	}
	for _, item := range e.owed {
		if item.Holds && (plan.Repairs == nil || item.Run != plan.Repairs.Run) && share(item.locks, plan.Locks) {
			return fault.New(strings.TrimSpace("“" + item.Title + "” was interrupted, and has to be repaired first. " + item.Problem))
		}
	}
	return nil
}

// advance notes what is left of the repair that a run makes. It returns false if the run makes
// none that is owed.
func (e *Engine) advance(ctx context.Context, r *Run, left *nodekeepv1.Change) (bool, error) {
	e.mu.Lock()
	i := slices.IndexFunc(e.owed, func(item *owed) bool { return item.Run == r.undoes })
	if i >= 0 && left != nil {
		e.owed[i].Change = left
		e.owed[i].locks, e.owed[i].Holds = e.about(left)
	}
	e.mu.Unlock()
	if i < 0 || left == nil { // The end of the repair settles it.
		return i >= 0, nil
	}
	old, err := e.store.Run(ctx, r.undoes)
	if err != nil {
		return true, err
	}
	if old.Recovery, err = encode(left); err != nil {
		return true, err
	}
	return true, errors.Join(e.store.UpdateRun(ctx, old), e.store.Sync(ctx))
}

// repaired notes that a run that has worked has taken another one back, and has made the
// repairs of the same thing unnecessary.
func (e *Engine) repaired(ctx context.Context, r *Run) error {
	var others []string
	e.mu.Lock()
	for _, item := range e.owed {
		if item.Run != r.undoes && !r.plan.ReadOnly && share(item.locks, r.plan.Locks) {
			others = append(others, item.Run)
		}
	}
	e.mu.Unlock()
	err := e.over(ctx, others, "")
	switch {
	case r.undoes == "":
		return err
	case r.plan.Completes:
		return errors.Join(err, e.over(ctx, []string{r.undoes}, ""))
	default:
		return errors.Join(err, e.over(ctx, []string{r.undoes}, r.ID()))
	}
}

// over notes that nothing has to be repaired any more after some runs, because of the run by.
func (e *Engine) over(ctx context.Context, ids []string, by string) error {
	var failed error
	for _, id := range ids {
		run, err := e.store.Run(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err == nil {
			run.UndoneBy, run.Recovery = by, ""
			err = e.store.UpdateRun(ctx, run)
		}
		failed = errors.Join(failed, err)
	}
	e.mu.Lock()
	before := len(e.owed)
	e.owed = slices.DeleteFunc(e.owed, func(item *owed) bool { return slices.Contains(ids, item.Run) })
	settled := len(e.owed) < before
	e.mu.Unlock()
	if settled {
		// After a power failure, a repair that comes back would overwrite newer data.
		failed = errors.Join(failed, e.store.Sync(ctx))
		e.events.Publish(nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_RUNS)
	}
	return failed
}
