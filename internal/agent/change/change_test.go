package change

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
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
	engine, err := NewEngine(t.Context(), db, &events.Bus{}, "first")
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
	run, err := engine.Apply(t.Context(), alex, plan.GetId(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func finish(t *testing.T, engine *Engine, id string) store.Run {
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
	run := finish(t, engine, apply(t, engine, restart("photos")).ID)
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
	history, err := db.History(t.Context(), store.HistoryQuery{Limit: 10})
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
			run := finish(t, engine, apply(t, engine, restart("photos")).ID)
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
			if want := []string{store.StepUndone, store.StepUndone, store.StepFailed, store.StepPending, store.StepDone}; !slices.Equal(steps, want) {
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
	run := finish(t, engine, apply(t, engine, restart("photos")).ID)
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
	if run := finish(t, engine, id); run.Status != store.RunCanceled || !slices.Equal(log, []string{"one", "undo one"}) {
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
	if _, err := engine.Apply(t.Context(), store.User{Subject: "sam"}, plan.GetId(), nil); !errors.Is(err, ErrNoPlan) {
		t.Errorf("Apply() by someone else = %v", err)
	}
	if _, err := engine.Apply(t.Context(), alex, plan.GetId(), nil); err != nil {
		t.Errorf("Apply() = %v", err)
	}
	if _, err := engine.Apply(t.Context(), alex, plan.GetId(), nil); !errors.Is(err, ErrNoPlan) {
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
	if _, err := engine.Apply(t.Context(), alex, plan.GetId(), nil); !errors.Is(err, ErrNoPlan) {
		t.Errorf("Apply() after the plan has expired = %v", err)
	}
}

// TestLogBeginsWithThePlan checks that a run says first what the user should know.
func TestLogBeginsWithThePlan(t *testing.T) {
	engine, db := newEngine(t)
	handle(engine, func() *Plan {
		return &Plan{
			Warnings: []string{"The volumes stay."}, Downtime: "Photos is gone.", Lines: []string{"+ new"},
			Differences: []*nodekeepv1.Difference{{Label: "Image", Before: "photos:1", After: "photos:2"}, {Label: "Name", Before: "photos"}},
			Steps:       []Step{{Title: "Restart", Do: func(context.Context, *Run) error { return nil }}},
		}
	})
	run := finish(t, engine, apply(t, engine, restart("photos")).ID)
	lines, err := db.Lines(t.Context(), run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range lines {
		got = append(got, line.Level+": "+line.Text)
	}
	want := []string{
		store.LevelWarning + ": The volumes stay.", store.LevelInfo + ": Photos is gone.", store.LevelInfo + ": Image: photos:1 → photos:2",
		store.LevelInfo + ": Name: photos → nothing", store.LevelInfo + ": + new", store.LevelInfo + ": Restart",
	}
	if !slices.Equal(got, want) {
		t.Errorf("log = %q, want %q", got, want)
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

// isInTheWay reports whether an error names the run that a change has to wait for.
func isInTheWay(err error, run store.Run) bool {
	var known *fault.Error
	if !errors.As(err, &known) {
		return false
	}
	detail, ok := known.Detail.(*nodekeepv1.InTheWay)
	return ok && detail.GetRunId() == run.ID && detail.GetTitle() == run.Title && strings.Contains(err.Error(), run.Title)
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
	if _, err := engine.Apply(t.Context(), alex, plan.GetId(), nil); !errors.Is(err, ErrBusy) {
		t.Errorf("Apply() during another run = %v", err)
	} else if other := engine.Activity()[0]; !isInTheWay(err, other.Run) {
		t.Errorf("Apply() during %q names another run: %v", other.Title, err)
	}
	if len(engine.plans) != 1 {
		t.Error("the plan is not there any more for when the other run has ended")
	}
	close(release)
}

// TestFreeLocks lets another run begin during a step that does not need the lock any more.
func TestFreeLocks(t *testing.T) {
	engine, _ := newEngine(t)
	started, release := make(chan struct{}), make(chan struct{})
	engine.Handle("restart", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Locks: []string{"backups", "copies"}, Steps: []Step{
			{Title: "copy", Frees: []string{"backups"}, Do: func(context.Context, *Run) error { close(started); <-release; return nil }},
		}}, nil
	})
	apply(t, engine, restart("budget"))
	<-started
	if engine.Locked("backups") || !engine.Locked("copies") {
		t.Error("the run has the wrong locks")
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
	first := finish(t, engine, apply(t, engine, restart("photos")).ID)
	undo := &nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: first.ID}}}
	second := finish(t, engine, apply(t, engine, undo).ID)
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
	if _, err := NewEngine(t.Context(), db, &events.Bus{}, "first"); err != nil {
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

func waitForQuestion(t *testing.T, run *Run) *Question {
	t.Helper()
	for range 5000 {
		if question := run.Question(); question != nil {
			return question
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the run does not ask")
	return nil
}

func TestTrial(t *testing.T) {
	engine, _ := newEngine(t)
	trial := &Trial{Question: "Does it work?", Lifetime: time.Hour, Finish: stop("photos")}
	var back, after atomic.Int32
	var recovery string
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{
			{Title: "Try", Do: func(context.Context, *Run) error { return nil }, Undo: func(context.Context, *Run) error { back.Add(1); return nil }, Trial: trial},
			{Title: "Go on", Do: func(_ context.Context, run *Run) error { recovery = run.State().Recovery; after.Add(1); return nil }},
		}}
	})

	id := apply(t, engine, restart("photos")).ID
	if question := waitForQuestion(t, engine.Running(id)); question.Text != "Does it work?" || time.Until(question.Until) < 50*time.Minute {
		t.Errorf("question = %+v", question)
	}
	if err := engine.Keep(id); err != nil {
		t.Errorf("Keep() = %v", err)
	}
	if run := finish(t, engine, id); run.Status != store.RunSucceeded || run.Recovery != "" || back.Load() != 0 || after.Load() != 1 || !strings.Contains(recovery, "photos") {
		t.Errorf("the user has agreed: run = %+v, finished by %q", run, recovery)
	}
	if err := engine.Keep(id); !errors.Is(err, ErrNoTrial) {
		t.Errorf("Keep() after the end = %v", err)
	}

	id = apply(t, engine, restart("photos")).ID
	waitForQuestion(t, engine.Running(id))
	if err := engine.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if run := finish(t, engine, id); run.Status != store.RunCanceled || back.Load() != 1 {
		t.Errorf("canceled: run = %+v", run)
	}

	trial.Lifetime = time.Millisecond
	if run := finish(t, engine, apply(t, engine, restart("photos")).ID); run.Status != store.RunFailed || back.Load() != 2 || after.Load() != 1 {
		t.Errorf("nobody has agreed: run = %+v", run)
	}
	trial.Otherwise = func(run *Run) { run.SetSummary("The rest stays.") }
	if run := finish(t, engine, apply(t, engine, restart("photos")).ID); run.Status != store.RunSucceeded || run.Summary != "The rest stays." || back.Load() != 3 || after.Load() != 2 {
		t.Errorf("nobody has agreed, and the run goes on: run = %+v", run)
	}
}

func TestRecovery(t *testing.T) {
	engine, db := newEngine(t)
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{
			{Title: "Prepare", Do: func(context.Context, *Run) error { return nil }, Recovery: stop("photos")},
			{Title: "Change", Do: func(context.Context, *Run) error { return nil }, Trial: &Trial{Question: "Does it work?", Lifetime: time.Hour}},
		}}
	})
	interrupted := apply(t, engine, restart("photos"))
	waitForQuestion(t, engine.Running(interrupted.ID))

	// The agent has ended during the run, and starts again. The first repair fails.
	works := false
	repair := func() store.Run {
		t.Helper()
		next, err := NewEngine(t.Context(), db, &events.Bus{}, "first")
		if err != nil {
			t.Fatal(err)
		}
		next.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
			return &Plan{Title: "Repair", Steps: []Step{{Title: "Repair", Do: func(context.Context, *Run) error {
				if !works {
					return errors.New("not yet")
				}
				return nil
			}}}}, nil
		})
		if err := next.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
		next.Close(t.Context())
		run, err := db.Run(t.Context(), interrupted.ID)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	if run := repair(); run.Status != store.RunFailed || run.Recovery == "" || run.UndoneBy != "" {
		t.Errorf("the repair has failed: %+v", run)
	}
	works = true
	first := repair()
	if first.Recovery != "" || first.UndoneBy == "" {
		t.Errorf("the repair has worked: %+v", first)
	}
	if again := repair(); again.UndoneBy != first.UndoneBy {
		t.Error("the node was repaired twice")
	}
	if err := engine.Keep(interrupted.ID); err != nil { // Otherwise the engine would wait for it.
		t.Error(err)
	}
}

func TestNobodyAgreesAfterTheTrial(t *testing.T) {
	engine, _ := newEngine(t)
	var late error
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{
			Title: "Try", Do: func(context.Context, *Run) error { return nil },
			Undo:  func(_ context.Context, run *Run) error { late = engine.Keep(run.ID()); return nil },
			Trial: &Trial{Question: "Does it work?", Lifetime: time.Millisecond, Otherwise: func(*Run) {}},
		}}}
	})
	finish(t, engine, apply(t, engine, restart("photos")).ID)
	if !errors.Is(late, ErrNoTrial) {
		t.Errorf("Keep() while the step goes back = %v", late)
	}
}

func TestRestartOfTheNode(t *testing.T) {
	engine, db := newEngine(t)
	restarted := make(chan struct{})
	var after bool
	plan := func() *Plan {
		return &Plan{Title: "Restart", Exclusive: true, Locks: []string{"node"}, Steps: []Step{
			{Title: "Restart", Restarts: true, Unchanged: "It did not work.", Do: func(context.Context, *Run) error { close(restarted); return nil }},
			{Title: "Look", Do: func(context.Context, *Run) error { after = true; return nil }},
		}}
	}
	handle(engine, plan)
	engine.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Locks: []string{"app"}, Steps: []Step{{Title: "Stop"}}}, nil
	})
	run := apply(t, engine, restart("node"))
	<-restarted
	other, err := engine.Plan(t.Context(), alex, stop("photos"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Apply(t.Context(), alex, other.GetId(), nil); err == nil {
		t.Error("something changes while the node restarts")
	}
	engine.Close(t.Context()) // It must not wait for the timeout of the restart.
	if state, err := db.Run(t.Context(), run.ID); err != nil || state.Status != store.RunRunning || after {
		t.Fatalf("run = %+v, %v", state, err)
	}

	next, err := NewEngine(t.Context(), db, &events.Bus{}, "second")
	if err != nil {
		t.Fatal(err)
	}
	handle(next, plan)
	if err := next.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	next.Close(t.Context())
	state, err := db.Run(t.Context(), run.ID)
	if err != nil || state.Status != store.RunSucceeded || !after || state.Boot != "" || state.Recovery != "" || state.Summary != "Done." || state.Steps[0].Status != store.StepDone || state.Steps[1].Status != store.StepDone {
		t.Errorf("run = %+v, %v", state, err)
	}
}

// Another version of Nodekeep may do other steps after the restart than the one before.
func TestAnotherVersionGoesOn(t *testing.T) {
	engine, db := newEngine(t)
	restarted := make(chan struct{})
	handle(engine, func() *Plan {
		return &Plan{Title: "Update", Steps: []Step{
			{Title: "Download", Do: func(context.Context, *Run) error { return nil }},
			{Title: "Restart", Restarts: true, Then: stop("photos"), Do: func(context.Context, *Run) error { close(restarted); return nil }},
			{Title: "Go on"},
		}}
	})
	run := apply(t, engine, restart("node"))
	<-restarted
	engine.Close(t.Context())

	next, err := NewEngine(t.Context(), db, &events.Bus{}, "second")
	if err != nil {
		t.Fatal(err)
	}
	var undone []string
	next.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Title: "Follow", Steps: []Step{
			{Title: "First", Do: func(context.Context, *Run) error { return nil }, Undo: func(context.Context, *Run) error { undone = append(undone, "First"); return nil }},
			{Title: "Second", Do: func(context.Context, *Run) error { return errors.New("no") }},
		}}, nil
	})
	if err := next.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	next.Close(t.Context())
	state, err := db.Run(t.Context(), run.ID)
	want := []store.Step{{Title: "Download", Status: store.StepDone}, {Title: "Restart", Status: store.StepDone}, {Title: "First", Status: store.StepUndone}, {Title: "Second", Status: store.StepFailed}, {Title: "Go back", Status: store.StepDone, GoesBack: true}}
	for i := range state.Steps {
		state.Steps[i].Started, state.Steps[i].Took = time.Time{}, 0
	}
	if err != nil || state.Title != "Update" || state.Status != store.RunFailed || !slices.Equal(state.Steps, want) || !slices.Equal(undone, []string{"First"}) {
		t.Errorf("run = %+v, %v, undone %v", state, err, undone)
	}
}

// What an earlier run has left behind is repaired also if the node has restarted on purpose.
func TestRepairNextToARestart(t *testing.T) {
	engine, db := newEngine(t)
	restarted, repaired := make(chan struct{}), make(chan struct{})
	plan := func() *Plan {
		return &Plan{Title: "Restart", Exclusive: true, Locks: []string{"node"}, Steps: []Step{
			{Title: "Restart", Restarts: true, Do: func(context.Context, *Run) error { close(restarted); return nil }},
			{Title: "Look", Do: func(ctx context.Context, _ *Run) error {
				select {
				case <-repaired:
					return nil
				case <-time.After(5 * time.Second):
					return errors.New("nobody has repaired the node")
				}
			}},
		}}
	}
	handle(engine, plan)
	broken := store.Run{ID: NewID(), Title: "Break", Status: store.RunFailed, StartedAt: time.Now(), Recovery: `{"stop":{"container":"photos"}}`}
	if err := db.AddRun(t.Context(), broken); err != nil {
		t.Fatal(err)
	}
	run := apply(t, engine, restart("node"))
	<-restarted
	engine.Close(t.Context())

	next, err := NewEngine(t.Context(), db, &events.Bus{}, "second")
	if err != nil {
		t.Fatal(err)
	}
	handle(next, plan)
	next.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Title: "Repair", Locks: []string{"app"}, Steps: []Step{{Title: "Repair", Do: func(context.Context, *Run) error { close(repaired); return nil }}}}, nil
	})
	if err := errors.Join(next.Recover(t.Context()), next.Resume(t.Context())); err != nil {
		t.Fatal(err)
	}
	next.Close(t.Context())
	if state, err := db.Run(t.Context(), run.ID); err != nil || state.Status != store.RunSucceeded {
		t.Errorf("run = %+v, %v", state, err)
	}
	if state, err := db.Run(t.Context(), broken.ID); err != nil || state.UndoneBy == "" {
		t.Errorf("run = %+v, %v", state, err)
	}
}

func TestRestartGoesAlone(t *testing.T) {
	engine, _ := newEngine(t)
	handle(engine, func() *Plan {
		return &Plan{Title: "Restart", Exclusive: true, Steps: []Step{{Title: "Restart", Restarts: true}}}
	})
	engine.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Steps: []Step{{Title: "Stop"}}}, nil
	})
	several := func(changes ...*nodekeepv1.Change) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_Several{Several: &nodekeepv1.Several{Changes: changes}}}
	}
	if _, err := engine.Plan(t.Context(), alex, several(stop("photos"), restart("node"))); err == nil {
		t.Error("a restart of the node goes together with another change")
	}
	if _, err := engine.Plan(t.Context(), alex, several(restart("node"))); err != nil {
		t.Error(err)
	}
}

// The agent can end without the node, such as after a crash.
func TestRestartThatDidNotHappen(t *testing.T) {
	engine, db := newEngine(t)
	restarted := make(chan struct{})
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{Title: "Restart", Restarts: true, Unchanged: "The old one is back.", Do: func(context.Context, *Run) error { close(restarted); return nil }}}}
	})
	run := apply(t, engine, restart("node"))
	<-restarted
	engine.Close(t.Context())
	if _, err := NewEngine(t.Context(), db, &events.Bus{}, "first"); err != nil {
		t.Fatal(err)
	}
	if state, err := db.Run(t.Context(), run.ID); err != nil || state.Status != store.RunFailed || state.Recovery != "" || state.Summary != "The old one is back." {
		t.Errorf("run = %+v, %v", state, err)
	}
}

// The power can go after the restart has failed, and before the run has.
func TestRestartHadFailedBefore(t *testing.T) {
	engine, db := newEngine(t)
	next, err := encode(restart("node"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddRun(t.Context(), store.Run{
		ID: "failed", Kind: "restart_node", Title: "Restart", Status: store.RunRunning, Boot: "first", Recovery: next, StartedAt: engine.now(),
		Steps: []store.Step{{Title: "Restart", Status: store.StepFailed}},
	}); err != nil {
		t.Fatal(err)
	}
	second, err := NewEngine(t.Context(), db, &events.Bus{}, "second")
	if err != nil {
		t.Fatal(err)
	}
	handle(second, func() *Plan { return &Plan{Steps: []Step{{Title: "Restart", Restarts: true}}} })
	if err := second.Resume(t.Context()); err == nil {
		t.Error("the run goes on")
	}
	if state, err := db.Run(t.Context(), "failed"); err != nil || state.Status != store.RunFailed || state.Boot != "" {
		t.Errorf("run = %+v, %v", state, err)
	}
}

// TestChild covers runs that another run starts, as a playbook does.
func TestChild(t *testing.T) {
	engine, db := newEngine(t)
	secret, stopped := "correct horse", 0
	engine.Handle("stop", func(_ context.Context, _ store.User, c *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Title: "Stop", Undo: start(c.GetStop().GetContainer()), Steps: []Step{{Title: "Stop", Do: func(context.Context, *Run) error {
			stopped++
			return nil
		}}}}, nil
	})
	engine.Handle("start", func(_ context.Context, _ store.User, c *nodekeepv1.Change) (*Plan, error) {
		if c.GetStart().GetContainer() == "wiki" {
			return nil, Nothing("wiki runs already")
		}
		return &Plan{Title: "Start", Steps: []Step{{Title: "Start", Do: func(context.Context, *Run) error {
			stopped--
			return nil
		}}}}, nil
	})
	engine.Handle("show_secret", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Title: "Show", ReadOnly: true, Sensitive: true, Steps: []Step{{Title: "Show", Do: func(_ context.Context, run *Run) error {
			run.SetResult(Result{Value: secret})
			return nil
		}}}}, nil
	})
	child := func(run *Run, change *nodekeepv1.Change) error {
		plan, err := engine.Plan(t.Context(), alex, change)
		if err != nil {
			return err
		}
		started, err := engine.Apply(t.Context(), alex, plan.GetId(), run)
		if err != nil {
			return err
		}
		_, err = engine.Wait(t.Context(), started.ID)
		return err
	}
	var readOnly bool
	handle(engine, func() *Plan {
		return &Plan{Title: "Run", ReadOnly: readOnly, Steps: []Step{{Title: "Run", Do: func(_ context.Context, run *Run) error {
			show := &nodekeepv1.Change{Change: &nodekeepv1.Change_ShowSecret{ShowSecret: &nodekeepv1.ShowSecret{}}}
			if err := errors.Join(child(run, show), child(run, stop("photos")), child(run, stop("wiki"))); err != nil {
				return err
			}
			run.Log("The secret is " + secret)
			return errors.New("the server refuses " + secret)
		}, Undo: func(ctx context.Context, run *Run) error {
			err := run.TakeBackChildren(ctx)
			if !readOnly && !errors.Is(child(run, stop("photos")), errEnding) {
				t.Error("a run that has taken everything back starts another one")
			}
			return err
		}}}}
	})

	run := finish(t, engine, apply(t, engine, restart("photos")).ID)
	if run.Status != store.RunFailed || strings.Contains(run.Summary, "horse") || !strings.Contains(run.Summary, "refuses ***") || strings.Contains(run.Summary, "completely") {
		t.Errorf("the run ends with %s: %s", run.Status, run.Summary)
	}
	if stopped != 1 {
		t.Errorf("%d containers are still stopped, but only the one that runs already has nothing to take back", stopped)
	}
	children, err := db.Children(t.Context(), run.ID)
	if err != nil || len(children) != 3 {
		t.Errorf("Children() = %v, %v", children, err)
	}
	lines, err := db.Lines(t.Context(), run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		if strings.Contains(line.Text, "horse") {
			t.Errorf("the log has the secret: %s", line.Text)
		}
	}
	events, err := db.History(t.Context(), store.HistoryQuery{Limit: 50, Search: "horse"})
	if err != nil || len(events) > 0 {
		t.Errorf("the history has the secret: %v, %v", events, err)
	}

	readOnly = true
	if run := finish(t, engine, apply(t, engine, restart("photos")).ID); !strings.Contains(run.Summary, "only looks") || stopped != 1 {
		t.Errorf("a check ends with %q, and %d containers are stopped", run.Summary, stopped)
	}
}

// TestPlaybookCannotDoForGood checks that a run does not start another one that nobody can take back,
// because it may go on while nobody is there. Somebody can do it at any time.
func TestPlaybookCannotDoForGood(t *testing.T) {
	engine, _ := newEngine(t)
	done := 0
	engine.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		one := &Plan{Title: "Look", Steps: []Step{{Title: "Look", Do: func(context.Context, *Run) error { return nil }}}}
		return Merge(one, &Plan{Title: "Erase", Final: true, Steps: []Step{{Title: "Erase", Do: func(context.Context, *Run) error {
			done++
			return nil
		}}}}), nil
	})
	handle(engine, func() *Plan {
		return &Plan{Title: "Run", Steps: []Step{{Title: "Run", Do: func(ctx context.Context, run *Run) error {
			plan, err := engine.Plan(ctx, alex, stop("photos"))
			if err != nil {
				return err
			}
			if !plan.GetFinal() {
				t.Error("the plan does not say that nothing takes it back")
			}
			_, err = engine.Apply(ctx, alex, plan.GetId(), run)
			return err
		}}}}
	})
	if run := finish(t, engine, apply(t, engine, restart("photos")).ID); run.Status != store.RunFailed || !strings.Contains(run.Summary, "a playbook may not do it") || done != 0 {
		t.Errorf("the run ends with %s: %s, and it has happened %d times", run.Status, run.Summary, done)
	}
	if run := finish(t, engine, apply(t, engine, stop("photos")).ID); run.Status != store.RunSucceeded || done != 1 {
		t.Errorf("the run ends with %s: %s, and it has happened %d times", run.Status, run.Summary, done)
	}
}

// TestTakesBack checks that Nodekeep only promises to take back what it does take back.
func TestTakesBack(t *testing.T) {
	nothing := func(context.Context, *Run) error { return nil }
	back := []Step{{Title: "Do", Do: nothing, Undo: nothing}}
	for name, test := range map[string]struct {
		plan Plan
		want bool
	}{
		"a step that goes back":     {Plan{Steps: back}, true},
		"no way back":               {Plan{Steps: []Step{{Title: "Do", Do: nothing}}}, false},
		"only a look":               {Plan{Steps: back, ReadOnly: true}, false},
		"for good":                  {Plan{Steps: back, Final: true}, false},
		"a part of it stays":        {Plan{Steps: back, Stays: true}, false},
		"several, and one for good": {*Merge(&Plan{Steps: back}, &Plan{Steps: back, Final: true}), false},
	} {
		if got := test.plan.takesBack(); got != test.want {
			t.Errorf("%s: takesBack() = %t", name, got)
		}
	}
}

// TestTakeBackWhileBusy checks that a run takes its children back also when another one is in
// the way, and when the agent stops.
func TestTakeBackWhileBusy(t *testing.T) {
	engine, _ := newEngine(t)
	stopped, locks := true, []string{"apps"}
	engine.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Title: "Stop", Locks: locks, Undo: start("photos"), Steps: []Step{{Title: "Stop", Do: func(context.Context, *Run) error { return nil }}}}, nil
	})
	engine.Handle("start", func(_ context.Context, user store.User, _ *nodekeepv1.Change) (*Plan, error) {
		if user.Subject != Recoverer {
			t.Errorf("%s would have to answer questions", user.Subject)
		}
		return &Plan{Title: "Start", Locks: locks, Steps: []Step{{Title: "Start", Do: func(ctx context.Context, _ *Run) error {
			stopped = false
			return ctx.Err()
		}}}}, nil
	})
	release := make(chan struct{})
	engine.Handle("remove_app", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Title: "Remove", Locks: locks, Steps: []Step{{Title: "Remove", Do: func(context.Context, *Run) error {
			<-release
			return nil
		}}}}, nil
	})
	remove := &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{}}}
	child := func(run *Run, change *nodekeepv1.Change) error {
		plan, err := engine.Plan(t.Context(), alex, change)
		if err == nil {
			var started store.Run
			if started, err = engine.Apply(t.Context(), alex, plan.GetId(), run); err == nil {
				_, err = engine.Wait(t.Context(), started.ID)
			}
		}
		return err
	}
	closed := make(chan struct{})
	handle(engine, func() *Plan {
		return &Plan{Title: "Run", Steps: []Step{{Title: "Run", Do: func(ctx context.Context, run *Run) error {
			if err := child(run, stop("photos")); err != nil {
				t.Error(err)
			}
			apply(t, engine, remove)
			go func() {
				canceled, cancel := context.WithCancel(t.Context())
				cancel()
				engine.Close(canceled)
				close(closed)
			}()
			<-ctx.Done()
			return ctx.Err()
		}, Undo: func(ctx context.Context, run *Run) error {
			time.AfterFunc(100*time.Millisecond, func() { close(release) })
			return run.TakeBackChildren(ctx)
		}}}}
	})
	run := apply(t, engine, restart("photos"))
	<-closed
	if run = finish(t, engine, run.ID); stopped || strings.Contains(run.Summary, "completely") {
		t.Errorf("the run ends with %q, and the app is stopped: %t", run.Summary, stopped)
	}
}

func start(name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Container: name}}}
}

// TestParts checks that a run shows what goes on within a step, and what of it goes back.
func TestParts(t *testing.T) {
	engine, _ := newEngine(t)
	fails := true
	handle(engine, func() *Plan {
		return &Plan{Title: "Run", Steps: []Step{
			{Title: "Prepare", Do: func(context.Context, *Run) error { return nil }, Undo: func(context.Context, *Run) error { return nil }},
			{Title: "All", Parts: []Part{{Title: "One"}, {Title: "Two", Lasts: true}, {Title: "Left out"}, {Title: "Three"}, {Title: "Four"}}, Do: func(_ context.Context, run *Run) error {
				for _, part := range []int{0, 1, 3} {
					run.Part(part)
				}
				if fails {
					return errors.New("it does not work")
				}
				return nil
			}, Undo: func(context.Context, *Run) error { return nil }},
		}}
	})
	statuses := func(run store.Run) string {
		var list []string
		for _, step := range run.Steps {
			list = append(list, step.Title+" "+step.Status)
		}
		return strings.Join(list, ", ")
	}
	if got := statuses(finish(t, engine, apply(t, engine, restart("photos")).ID)); got != "Prepare undone, One undone, Two done, Left out pending, Three failed, Four pending, Go back done" {
		t.Errorf("steps = %s", got)
	}
	fails = false
	if got := statuses(finish(t, engine, apply(t, engine, restart("photos")).ID)); got != "Prepare done, One done, Two done, Left out pending, Three done, Four pending" {
		t.Errorf("steps = %s", got)
	}
}
