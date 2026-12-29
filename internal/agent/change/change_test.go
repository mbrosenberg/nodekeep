package change

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

var alex = store.User{Subject: "alex", Name: "Alex"}

func newEngine(t *testing.T) (*Engine, *store.Store) {
	t.Helper()
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := NewEngine(t.Context(), db, &events.Bus{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		engine.Close(context.Background())
		_ = db.Close()
	})
	return engine, db
}

func restart(name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Container: name}}}
}

func stop(name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: &nodekeepv1.WorkloadTarget{Container: name}}}
}

func always(string, time.Time) error { return nil }

// handle plans what plan returns for every restart.
func handle(engine *Engine, plan func() *Plan) {
	engine.Handle("restart", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) { return plan(), nil })
}

func apply(t *testing.T, engine *Engine, change *nodekeepv1.Change) store.Run {
	t.Helper()
	plan, err := engine.Plan(t.Context(), alex, change)
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Apply(t.Context(), alex, plan.GetId(), always)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func wait(t *testing.T, engine *Engine, id string) store.Run {
	t.Helper()
	for engine.Running(id) != nil {
		time.Sleep(time.Millisecond)
	}
	run, err := engine.store.Run(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// recorder is a step that writes down what happens to it.
func recorder(log *[]string, name string, err error) Step {
	return Step{
		Title: name,
		Do:    func(context.Context, *Run) error { *log = append(*log, name); return err },
		Undo:  func(context.Context, *Run) error { *log = append(*log, "undo "+name); return nil },
	}
}

func TestRunPerformsSteps(t *testing.T) {
	engine, db := newEngine(t)
	var log []string
	handle(engine, func() *Plan {
		return &Plan{Title: "Restart photos", Steps: []Step{recorder(&log, "one", nil), recorder(&log, "two", nil)}, Undo: stop("photos"), Summary: "It works."}
	})
	run := wait(t, engine, apply(t, engine, restart("photos")).ID)
	if run.Status != store.RunSucceeded || run.Summary != "It works." || !CanUndo(run) || run.FinishedAt == nil {
		t.Errorf("run = %+v", run)
	}
	if !slices.Equal(log, []string{"one", "two"}) || run.Steps[1].Status != store.StepDone {
		t.Errorf("steps = %v, %+v", log, run.Steps)
	}
	lines, err := db.Lines(t.Context(), run.ID, 0)
	if err != nil || len(lines) != 2 || lines[0].Text != "one" {
		t.Errorf("log = %+v, %v", lines, err)
	}
	history, err := db.History(t.Context(), 0, 10, "")
	if err != nil || len(history) != 1 || history[0].RunID != run.ID {
		t.Errorf("history = %+v, %v", history, err)
	}
}

func TestFailureTakesBack(t *testing.T) {
	for name, fail := range map[string]Step{
		"error": {Title: "three", Do: func(context.Context, *Run) error { return errors.New("no space left") }},
		"panic": {Title: "three", Do: func(context.Context, *Run) error { panic("bug") }},
	} {
		t.Run(name, func(t *testing.T) {
			engine, _ := newEngine(t)
			var log []string
			handle(engine, func() *Plan {
				return &Plan{Steps: []Step{recorder(&log, "one", nil), recorder(&log, "two", nil), fail, recorder(&log, "four", nil)}, Undo: stop("photos")}
			})
			run := wait(t, engine, apply(t, engine, restart("photos")).ID)
			if !slices.Equal(log, []string{"one", "two", "undo two", "undo one"}) {
				t.Errorf("steps = %v", log)
			}
			if run.Status != store.RunFailed || CanUndo(run) {
				t.Errorf("run = %+v", run)
			}
			var steps []string
			for _, step := range run.Steps {
				steps = append(steps, step.Status)
			}
			if want := []string{store.StepUndone, store.StepUndone, store.StepFailed, store.StepPending}; !slices.Equal(steps, want) {
				t.Errorf("steps = %v, want %v", steps, want)
			}
		})
	}
}

func TestIncompleteUndoIsReported(t *testing.T) {
	engine, _ := newEngine(t)
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{
			Title: "one",
			Do:    func(context.Context, *Run) error { return errors.New("broken") },
			Undo:  func(context.Context, *Run) error { return errors.New("disk is gone") },
		}}}
	})
	run := wait(t, engine, apply(t, engine, restart("photos")).ID)
	if !strings.Contains(run.Summary, "could not be taken back completely") || !strings.Contains(strings.ToLower(run.Summary), "disk is gone") {
		t.Errorf("summary = %q", run.Summary)
	}
}

func TestCancel(t *testing.T) {
	engine, _ := newEngine(t)
	var log []string
	started := make(chan struct{})
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{recorder(&log, "one", nil), {Title: "two", Do: func(ctx context.Context, _ *Run) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}}}}
	})
	id := apply(t, engine, restart("photos")).ID
	<-started
	if err := engine.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if run := wait(t, engine, id); run.Status != store.RunCanceled || !slices.Equal(log, []string{"one", "undo one"}) {
		t.Errorf("run = %+v, steps %v", run, log)
	}
	if err := engine.Cancel(id); !errors.Is(err, ErrNoRun) {
		t.Errorf("Cancel() of a run that has ended = %v", err)
	}
}

func TestPlanCanBeAppliedOnce(t *testing.T) {
	engine, _ := newEngine(t)
	handle(engine, func() *Plan { return &Plan{} })
	plan, err := engine.Plan(t.Context(), alex, restart("photos"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Apply(t.Context(), store.User{Subject: "sam"}, plan.GetId(), always); !errors.Is(err, ErrNoPlan) {
		t.Errorf("Apply() by someone else = %v", err)
	}
	refused := errors.New("refused")
	if _, err := engine.Apply(t.Context(), alex, plan.GetId(), func(nonce string, _ time.Time) error {
		if nonce != plan.GetNonce() || len(nonce) < 32 {
			t.Errorf("nonce = %q, want %q", nonce, plan.GetNonce())
		}
		return refused
	}); !errors.Is(err, refused) {
		t.Errorf("Apply() without a confirmation = %v", err)
	}
	if _, err := engine.Apply(t.Context(), alex, plan.GetId(), always); err != nil {
		t.Errorf("Apply() = %v", err)
	}
	if _, err := engine.Apply(t.Context(), alex, plan.GetId(), always); !errors.Is(err, ErrNoPlan) {
		t.Errorf("second Apply() = %v", err)
	}
}

func TestPlanExpires(t *testing.T) {
	engine, _ := newEngine(t)
	handle(engine, func() *Plan { return &Plan{} })
	plan, err := engine.Plan(t.Context(), alex, restart("photos"))
	if err != nil {
		t.Fatal(err)
	}
	engine.now = func() time.Time { return time.Now().Add(planLifetime + time.Second) }
	if _, err := engine.Waiting(alex, plan.GetId()); !errors.Is(err, ErrNoPlan) {
		t.Errorf("Waiting() after the plan has expired = %v", err)
	}
}

func TestPlansAreBounded(t *testing.T) {
	engine, _ := newEngine(t)
	handle(engine, func() *Plan { return &Plan{} })
	for range maxPlans + 5 {
		if _, err := engine.Plan(t.Context(), alex, restart("photos")); err != nil {
			t.Fatal(err)
		}
	}
	if len(engine.plans) != maxPlans {
		t.Errorf("%d plans wait, want %d", len(engine.plans), maxPlans)
	}
}

func TestLocks(t *testing.T) {
	engine, _ := newEngine(t)
	release := make(chan struct{})
	engine.Handle("restart", func(_ context.Context, _ store.User, c *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Locks: []string{c.GetRestart().GetContainer()}, Steps: []Step{{Title: "wait", Do: func(context.Context, *Run) error { <-release; return nil }}}}, nil
	})
	apply(t, engine, restart("photos"))
	apply(t, engine, restart("budget"))
	plan, err := engine.Plan(t.Context(), alex, restart("photos"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Apply(t.Context(), alex, plan.GetId(), always); !errors.Is(err, ErrBusy) {
		t.Errorf("Apply() during another run = %v", err)
	}
	// The plan is still there, for when the other run has ended.
	if _, err := engine.Waiting(alex, plan.GetId()); err != nil {
		t.Errorf("Waiting() = %v", err)
	}
	close(release)
}

func TestUndo(t *testing.T) {
	engine, db := newEngine(t)
	var stopped string
	handle(engine, func() *Plan { return &Plan{Title: "Restart photos", Undo: stop("photos")} })
	engine.Handle("stop", func(_ context.Context, _ store.User, c *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Title: "Stop photos", Steps: []Step{{Title: "Stop", Do: func(context.Context, *Run) error { stopped = c.GetStop().GetContainer(); return nil }}}}, nil
	})
	first := wait(t, engine, apply(t, engine, restart("photos")).ID)
	undo := &nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: first.ID}}}
	second := wait(t, engine, apply(t, engine, undo).ID)
	if stopped != "photos" || second.Title != "Undo: Restart photos" {
		t.Errorf("run = %+v, stopped %q", second, stopped)
	}
	if first, _ = db.Run(t.Context(), first.ID); first.UndoneBy != second.ID || CanUndo(first) {
		t.Errorf("first run = %+v, want it undone by %s", first, second.ID)
	}
	if _, err := engine.Plan(t.Context(), alex, undo); !errors.Is(err, ErrNoUndo) {
		t.Errorf("Plan() of a second undo = %v", err)
	}
}

func TestPerformOnlyLooks(t *testing.T) {
	engine, _ := newEngine(t)
	readOnly := false
	handle(engine, func() *Plan { return &Plan{ReadOnly: readOnly} })
	if _, err := engine.Perform(t.Context(), "Schedule", restart("photos")); err == nil {
		t.Error("a job has changed something")
	}
	readOnly = true
	if _, err := engine.Perform(t.Context(), "Schedule", restart("photos")); err != nil {
		t.Errorf("Perform() = %v", err)
	}
}

func TestInterruptedRunsHaveFailed(t *testing.T) {
	_, db := newEngine(t)
	if err := db.AddRun(t.Context(), store.Run{ID: "old", Status: store.RunRunning, StartedAt: time.Now(), Undo: "{}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewEngine(t.Context(), db, &events.Bus{}); err != nil {
		t.Fatal(err)
	}
	if run, err := db.Run(t.Context(), "old"); err != nil || run.Status != store.RunFailed || run.FinishedAt == nil || CanUndo(run) {
		t.Errorf("run = %+v, %v", run, err)
	}
}

func TestEmptyChange(t *testing.T) {
	engine, _ := newEngine(t)
	var refusal *fault.Error
	for _, change := range []*nodekeepv1.Change{nil, {}, restart("photos")} {
		if _, err := engine.Plan(t.Context(), alex, change); !errors.As(err, &refusal) {
			t.Errorf("Plan(%v) = %v, want a refusal", change, err)
		}
	}
	if missing := engine.Missing(); !slices.Contains(missing, "restart") || slices.Contains(missing, "undo_run") {
		t.Errorf("Missing() = %v", missing)
	}
}

func waitForTrial(t *testing.T, run *Run) *Trial {
	t.Helper()
	for range 5000 {
		if trial := run.Trial(); trial != nil {
			return trial
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the run does not ask")
	return nil
}

func TestTrial(t *testing.T) {
	engine, _ := newEngine(t)
	lifetime := time.Hour
	var kept bool
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{Title: "Try", Do: func(_ context.Context, run *Run) (err error) {
			kept, err = run.Wait("Does it work?", lifetime)
			return err
		}}}}
	})

	id := apply(t, engine, restart("photos")).ID
	if trial := waitForTrial(t, engine.Running(id)); trial.Question != "Does it work?" || time.Until(trial.Until) < 50*time.Minute {
		t.Errorf("trial = %+v", trial)
	}
	if err := engine.Keep(id); err != nil {
		t.Errorf("Keep() = %v", err)
	}
	if wait(t, engine, id); !kept {
		t.Error("the user has agreed, and the step does not know")
	}
	if err := engine.Keep(id); !errors.Is(err, ErrNoTrial) {
		t.Errorf("Keep() after the end = %v", err)
	}

	lifetime = time.Millisecond
	if run := wait(t, engine, apply(t, engine, restart("photos")).ID); kept || run.Status != store.RunSucceeded {
		t.Errorf("nobody has agreed: kept = %v, run = %+v", kept, run)
	}

	lifetime = time.Hour
	id = apply(t, engine, restart("photos")).ID
	waitForTrial(t, engine.Running(id))
	if err := engine.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if run := wait(t, engine, id); kept || run.Status == store.RunSucceeded {
		t.Errorf("canceled: kept = %v, run = %+v", kept, run)
	}
}

func TestRecovery(t *testing.T) {
	engine, db := newEngine(t)
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{Title: "Change", Do: func(_ context.Context, run *Run) error {
			if err := run.SetRecovery(stop("photos")); err != nil {
				return err
			}
			_, err := run.Wait("Does it work?", time.Hour)
			return err
		}}}}
	})
	interrupted := apply(t, engine, restart("photos"))
	waitForTrial(t, engine.Running(interrupted.ID))

	// The agent has ended during the run, and starts again.
	next, err := NewEngine(t.Context(), db, &events.Bus{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { next.Close(context.Background()) })
	repaired := make(chan string, 2)
	next.Handle("stop", func(_ context.Context, _ store.User, change *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Steps: []Step{{Title: "Repair", Do: func(context.Context, *Run) error {
			repaired <- change.GetStop().GetContainer()
			return nil
		}}}}, nil
	})
	if err := errors.Join(next.Recover(t.Context()), next.Recover(t.Context())); err != nil {
		t.Fatal(err)
	}
	next.Close(t.Context())
	if len(repaired) != 1 || <-repaired != "photos" {
		t.Error("the node was not repaired exactly once")
	}
	if err := engine.Keep(interrupted.ID); err != nil {
		t.Fatal(err)
	}
	if run := wait(t, engine, interrupted.ID); run.Recovery != "" {
		t.Errorf("a run that has ended still wants a repair: %s", run.Recovery)
	}
}
