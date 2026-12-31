package change

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func repairOf(app string, data bool) *nodekeepv1.Change {
	repair := &nodekeepv1.RepairWorkload{Workload: app}
	if data {
		repair.Data = &nodekeepv1.BackupPath{Id: "1"}
	}
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RepairWorkload{RepairWorkload: repair}}
}

func guardedBy(change *nodekeepv1.Change) func(context.Context) (*nodekeepv1.Change, error) {
	return func(context.Context) (*nodekeepv1.Change, error) { return change, nil }
}

// handleRepair plans what plan returns for the repair of an app. One with data holds the app.
func handleRepair(engine *Engine, plan func(*nodekeepv1.RepairWorkload) (*Plan, error)) {
	engine.HandleRepair("repair_workload", func(_ context.Context, _ store.User, change *nodekeepv1.Change) (*Plan, error) {
		made, err := plan(change.GetRepairWorkload())
		if made != nil {
			made.Locks = []string{change.GetRepairWorkload().GetWorkload()}
			for _, owed := range engine.Owed() {
				if owed.Change == change {
					made.Repairs = &owed
				}
			}
		}
		return made, err
	}, func(change *nodekeepv1.Change) Scope {
		data := change.GetRepairWorkload().GetData() != nil
		return Scope{Locks: []string{change.GetRepairWorkload().GetWorkload()}, Holds: data, Unsafe: data}
	})
}

// interrupted is an engine after the agent has ended during runs that need these repairs. The
// ID of each run is the name of its app.
func interrupted(t *testing.T, repairs ...*nodekeepv1.Change) (*Engine, *store.Store) {
	t.Helper()
	engine, db := newEngine(t)
	for _, repair := range repairs {
		recovery, err := encode(repair)
		if err != nil {
			t.Fatal(err)
		}
		app := repair.GetRepairWorkload().GetWorkload()
		if err := db.AddRun(t.Context(), store.Run{ID: app, Title: "Restore " + app, Status: store.RunFailed, StartedAt: time.Now().Add(-48 * time.Hour), Recovery: recovery}); err != nil {
			t.Fatal(err)
		}
	}
	return engine, db
}

// retry makes the repairs that are due, and waits for them.
func retry(t *testing.T, engine *Engine) {
	t.Helper()
	if err := engine.Retry(t.Context()); err != nil {
		t.Fatal(err)
	}
	engine.jobs.Wait()
}

func does(do func() error) []Step {
	return []Step{{Title: "Repair", Do: func(context.Context, *Run) error { return do() }}}
}

// TestRepairIsTriedAgain has pauses that grow.
func TestRepairIsTriedAgain(t *testing.T) {
	engine, db := interrupted(t, repairOf("photos", true))
	now := time.Now()
	engine.now = func() time.Time { return now }
	attempts, begins, works := 0, false, false
	handleRepair(engine, func(*nodekeepv1.RepairWorkload) (*Plan, error) {
		attempts++
		if !begins {
			return nil, errors.New("the disk is not there")
		}
		return &Plan{Title: "Repair photos", Steps: does(func() error {
			if !works {
				return errors.New("restic has failed")
			}
			return nil
		})}, nil
	})
	if err := engine.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	pause := func() time.Duration {
		t.Helper()
		retry(t, engine)
		owed := engine.Owed()
		if len(owed) != 1 {
			t.Fatalf("owed = %+v", owed)
		}
		pause := owed[0].Next.Sub(now)
		now = owed[0].Next
		return pause
	}
	if got := []time.Duration{pause(), pause(), pause()}; !slices.Equal(got, []time.Duration{engine.Pause, 2 * engine.Pause, 4 * engine.Pause}) {
		t.Errorf("pauses = %v", got)
	}
	for range 10 {
		pause()
	}
	if got := pause(); got != shortPause {
		t.Errorf("the longest pause before a repair can begin is %v", got)
	}
	if !engine.Claimed(func(lock string) bool { return lock == "photos" }) || engine.Claimed(func(lock string) bool { return lock == "notes" }) {
		t.Error("the app has no lock between two attempts, or another one has")
	}
	if owed := engine.Owed()[0]; owed.Run != "photos" || owed.Problem != "The disk is not there." || !owed.Holds {
		t.Errorf("owed = %+v", owed)
	}
	begins = true
	for range 10 {
		pause()
	}
	if got := pause(); got != longPause {
		t.Errorf("the longest pause is %v", got)
	}
	now = now.Add(-time.Second)
	before := attempts
	if retry(t, engine); attempts != before {
		t.Error("the engine does not wait")
	}
	now, works = now.Add(time.Second), true
	retry(t, engine)
	if run, err := db.Run(t.Context(), "photos"); err != nil || run.Recovery != "" || run.UndoneBy == "" || len(engine.Owed()) != 0 {
		t.Errorf("run = %+v, %v, and owed = %v", run, err, engine.Owed())
	}
}

// TestRepairHoldsOneApp lets nobody change something of which half may be missing.
func TestRepairHoldsOneApp(t *testing.T) {
	engine, db := interrupted(t, repairOf("photos", true), repairOf("wiki", false), repairOf("notes", true))
	handleRepair(engine, func(repair *nodekeepv1.RepairWorkload) (*Plan, error) { return nil, errors.New("not now") })
	if err := engine.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	replaces, whole, spares := false, false, false
	engine.Handle("restart", func(_ context.Context, _ store.User, change *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Locks: []string{change.GetRestart().GetContainer()}, Replaces: replaces, Whole: whole, Spares: spares, Steps: does(func() error { return nil })}, nil
	})
	if _, err := engine.Plan(t.Context(), alex, restart("photos")); err == nil || !strings.Contains(err.Error(), "“Restore photos” did not finish") {
		t.Errorf("a change of an app that waits for its repair: %v", err)
	}
	spares = true
	if run := finish(t, engine, apply(t, engine, restart("photos")).ID); run.Status != store.RunSucceeded || len(engine.Owed()) != 3 {
		t.Errorf("run = %+v, owed = %+v", run, engine.Owed())
	}
	spares = false
	for _, app := range []string{"recipes", "wiki"} {
		if run := finish(t, engine, apply(t, engine, restart(app)).ID); run.Status != store.RunSucceeded {
			t.Errorf("run = %+v", run)
		}
	}
	if owed := engine.Owed(); len(owed) != 3 {
		t.Errorf("a change of a part has ended a repair: owed = %+v", owed)
	}
	whole = true
	finish(t, engine, apply(t, engine, restart("wiki")).ID)
	if owed := engine.Owed(); len(owed) != 2 {
		t.Errorf("owed = %+v", owed)
	}
	replaces = true
	finish(t, engine, apply(t, engine, restart("photos")).ID)
	if owed := engine.Owed(); len(owed) != 1 || owed[0].Run != "notes" {
		t.Errorf("owed = %+v", owed)
	}
	if run, err := db.Run(t.Context(), "photos"); err != nil || run.Recovery != "" || run.UndoneBy != "" {
		t.Errorf("run = %+v, %v", run, err)
	}
}

// TestRepairsDoNotWaitForEachOther has one that takes long.
func TestRepairsDoNotWaitForEachOther(t *testing.T) {
	engine, _ := interrupted(t, repairOf("photos", true), repairOf("wiki", true))
	release, repaired := make(chan struct{}), make(chan struct{})
	handleRepair(engine, func(repair *nodekeepv1.RepairWorkload) (*Plan, error) {
		if repair.GetWorkload() == "photos" {
			<-release
			return nil, ErrNothing
		}
		return &Plan{Steps: does(func() error { close(repaired); return nil })}, nil
	})
	if err := errors.Join(engine.Recover(t.Context()), engine.Retry(t.Context()), engine.Retry(t.Context())); err != nil {
		t.Fatal(err)
	}
	select {
	case <-repaired:
	case <-time.After(10 * time.Second):
		t.Error("the second repair waits for the first one")
	}
	close(release)
	engine.jobs.Wait()
	if owed := engine.Owed(); len(owed) != 0 {
		t.Errorf("owed = %+v", owed)
	}
}

// TestRepairGetsSmaller stores what is left of a repair before each of its steps.
func TestRepairGetsSmaller(t *testing.T) {
	engine, db := interrupted(t, repairOf("photos", true))
	var left atomic.Pointer[store.Run]
	handleRepair(engine, func(*nodekeepv1.RepairWorkload) (*Plan, error) {
		return &Plan{Steps: []Step{
			{Title: "Data", Do: func(context.Context, *Run) error { return nil }},
			{Title: "Start", Guard: guardedBy(repairOf("photos", false)), Do: func(ctx context.Context, _ *Run) error {
				run, err := db.Run(ctx, "photos")
				left.Store(&run)
				return errors.Join(err, errors.New("Docker does not answer"))
			}},
		}}, nil
	})
	if err := engine.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	retry(t, engine)
	if recovery := left.Load().Recovery; !strings.Contains(recovery, "photos") || strings.Contains(recovery, "data") {
		t.Errorf("the repair that is left = %s", recovery)
	}
	if owed := engine.Owed(); len(owed) != 1 || owed[0].Holds || owed[0].Problem == "" {
		t.Errorf("owed = %+v", owed)
	}
}

// TestGuards stores the repair before a step, and forgets it when the change stays.
func TestGuards(t *testing.T) {
	engine, db := newEngine(t)
	handleRepair(engine, func(*nodekeepv1.RepairWorkload) (*Plan, error) { return nil, ErrNothing })
	var stored []string
	look := func(title string, settles, extra bool, guarded *nodekeepv1.Change, err error) Step {
		step := Step{Title: title, Settles: settles, Extra: extra, Do: func(ctx context.Context, run *Run) error {
			state, failed := db.Run(ctx, run.ID())
			stored = append(stored, title+": "+state.Recovery)
			return errors.Join(err, failed)
		}}
		if guarded != nil {
			step.Guard = guardedBy(guarded)
		}
		return step
	}
	handle(engine, func() *Plan {
		return &Plan{Undo: stop("photos"), Steps: []Step{
			look("prepare", false, false, nil, nil), look("change", false, false, repairOf("photos", true), nil), look("save", true, false, nil, nil),
			look("list", false, true, nil, errors.New("no answer")),
		}}
	})
	run := finish(t, engine, apply(t, engine, restart("photos")).ID)
	if run.Status != store.RunSucceeded || run.Recovery != "" || !CanUndo(run) {
		t.Errorf("run = %+v", run)
	}
	if len(stored) != 4 || stored[0] != "prepare: " || !strings.Contains(stored[1], "photos") || !strings.Contains(stored[2], "photos") || stored[3] != "list: " {
		t.Errorf("stored = %q", stored)
	}
}

// TestInterruptedAfterTheEnd counts a run as succeeded that has settled.
func TestInterruptedAfterTheEnd(t *testing.T) {
	_, db := newEngine(t)
	if err := db.AddRun(t.Context(), store.Run{ID: "old", Status: store.RunRunning, StartedAt: time.Now(), Undo: "{}", Summary: "It works."}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewEngine(t.Context(), db, &events.Bus{}, "first"); err != nil {
		t.Fatal(err)
	}
	if run, err := db.Run(t.Context(), "old"); err != nil || run.Status != store.RunSucceeded || !CanUndo(run) {
		t.Errorf("run = %+v, %v", run, err)
	}
}

// TestTakeBackThatFailsIsRepaired leaves the rest to a repair, and does not start an app with
// half of its data.
func TestTakeBackThatFailsIsRepaired(t *testing.T) {
	engine, _ := newEngine(t)
	handleRepair(engine, func(*nodekeepv1.RepairWorkload) (*Plan, error) {
		return &Plan{Steps: does(func() error { return nil })}, nil
	})
	var log []string
	stopped, data := recorder(&log, "stop", nil), recorder(&log, "data", errors.New("no space left"))
	stopped.Guard, data.Guard = guardedBy(repairOf("photos", false)), guardedBy(repairOf("photos", true))
	data.Undo = func(context.Context, *Run) error { return errors.New("the disk is gone") }
	handle(engine, func() *Plan { return &Plan{Title: "Restore photos", Steps: []Step{stopped, data}} })
	run := finish(t, engine, apply(t, engine, restart("photos")).ID)
	if run.Status != store.RunFailed || run.Recovery == "" || !strings.Contains(run.Summary, "Another run repairs what is left.") || slices.Contains(log, "undo stop") {
		t.Errorf("run = %+v, steps = %v", run, log)
	}
	if owed := engine.Owed(); len(owed) != 1 || !owed[0].Holds || !strings.Contains(owed[0].Problem, "disk is gone") {
		t.Errorf("owed = %+v", owed)
	}
	engine.now = func() time.Time { return time.Now().Add(time.Hour) }
	if retry(t, engine); len(engine.Owed()) != 0 {
		t.Errorf("owed = %+v", engine.Owed())
	}
}

// TestStoreThatFails has a disk that is full. A step does not begin if its guard is not stored,
// and the end of a repair is stored later, so that the next start does not make it again.
func TestStoreThatFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodekeep.db")
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	engine, err := NewEngine(t.Context(), db, &events.Bus{}, "first")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close(context.Background())
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	execute := func(statement string) {
		t.Helper()
		if _, err := raw.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	handleRepair(engine, func(*nodekeepv1.RepairWorkload) (*Plan, error) { return nil, ErrNothing })
	begun := false
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{Title: "Data", Guard: guardedBy(repairOf("photos", true)), Do: func(context.Context, *Run) error { begun = true; return nil }}}}
	})
	const full = "CREATE TRIGGER full BEFORE UPDATE OF recovery ON runs WHEN NEW.recovery <> OLD.recovery BEGIN SELECT RAISE(ABORT, 'disk full'); END"
	execute(full)
	if run := finish(t, engine, apply(t, engine, restart("photos")).ID); begun || run.Status == store.RunSucceeded {
		t.Errorf("the step has begun without its guard: run = %+v", run)
	}
	execute("DROP TRIGGER full")
	recovery, err := encode(repairOf("wiki", true))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddRun(t.Context(), store.Run{ID: "wiki", Status: store.RunFailed, StartedAt: time.Now(), Recovery: recovery}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	execute(full)
	retry(t, engine)
	if len(engine.Owed()) != 0 {
		t.Errorf("owed = %+v", engine.Owed())
	}
	execute("DROP TRIGGER full")
	retry(t, engine)
	if run, err := db.Run(t.Context(), "wiki"); err != nil || run.Recovery != "" {
		t.Errorf("run = %+v, %v", run, err)
	}
}

// TestPlanOfOldRepair has a plan for a repair of which another attempt has done a part since then.
func TestPlanOfOldRepair(t *testing.T) {
	engine, _ := interrupted(t, repairOf("photos", true))
	handleRepair(engine, func(*nodekeepv1.RepairWorkload) (*Plan, error) { return nil, ErrNothing })
	if err := engine.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := engine.Owed()[0]
	old := now
	old.Change = repairOf("photos", true)
	for repairs, want := range map[*Owed]error{&now: nil, &old: errMoved, {Run: "wiki"}: ErrNothing} {
		if err := engine.waits(&Plan{Repairs: repairs, Locks: []string{"photos"}}); !errors.Is(err, want) {
			t.Errorf("waits(%v) = %v, want %v", repairs, err, want)
		}
	}
}

// TestTwoRepairsOfOneApp makes the older one first. The other one waits for it, and does not
// copy its problem.
func TestTwoRepairsOfOneApp(t *testing.T) {
	engine, db := newEngine(t)
	now := time.Now()
	engine.now = func() time.Time { return now }
	recovery, err := encode(repairOf("photos", true))
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{"first", "second"}
	for _, id := range ids {
		if err := db.AddRun(t.Context(), store.Run{ID: id, Title: "Update photos, " + id, Status: store.RunFailed, StartedAt: now, Recovery: recovery}); err != nil {
			t.Fatal(err)
		}
	}
	var done []string
	works := false
	handleRepair(engine, func(*nodekeepv1.RepairWorkload) (*Plan, error) {
		return &Plan{Title: "Repair photos", Steps: []Step{{Title: "Start", Do: func(_ context.Context, run *Run) error {
			if !works {
				return errors.New("Docker does not answer")
			}
			done = append(done, run.undoes)
			return nil
		}}}}, nil
	})
	if err := engine.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		retry(t, engine)
		now = now.Add(longPause)
	}
	if owed := engine.Owed(); len(owed) != 2 || owed[0].Run != "first" || owed[0].Problem != "Docker does not answer." || owed[1].Problem != "" {
		t.Errorf("owed = %+v", owed)
	}
	works = true
	for range 3 {
		retry(t, engine)
		now = now.Add(engine.Pause)
	}
	if owed := engine.Owed(); len(owed) != 0 || !slices.Equal(done, ids) {
		t.Errorf("owed = %+v, and the repairs are for %q", owed, done)
	}
}
