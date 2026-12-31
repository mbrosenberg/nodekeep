package change

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

var errCrash = errors.New("the container web does not work")

// crashes returns a plan whose last step fails, and writes down what happens.
func crashes(log *[]string) func() *Plan {
	return func() *Plan {
		return &Plan{Title: "Update Photos", Back: "Go back to 2.4.0", Steps: []Step{recorder(log, "save", nil), recorder(log, "start", errCrash)}}
	}
}

func TestExplainsBeforeGoingBack(t *testing.T) {
	engine, db := newEngine(t)
	var log []string
	handle(engine, crashes(&log))
	crash := store.Crash{Container: "web", Workload: "photos", Reason: "web did not start: DB_PASSWORD is missing", Missing: "DB_PASSWORD"}
	engine.Examine = func(_ context.Context, _ time.Time, err error) Describe {
		if !errors.Is(err, errCrash) {
			t.Errorf("error = %v", err)
		}
		log = append(log, "examine")
		tries := 0
		return func(context.Context) ([]store.Crash, error) {
			log = append(log, "describe")
			if tries++; tries == 1 {
				return []store.Crash{{Container: "web", Reason: "web did not start"}}, errors.New("OpenBao does not answer")
			}
			return []store.Crash{crash}, nil
		}
	}
	id := apply(t, engine, restart("photos")).ID
	run := finish(t, engine, id)
	if want := []string{"save", "start", "examine", "describe", "undo start", "undo save", "describe"}; !slices.Equal(log, want) {
		t.Errorf("order = %q, want %q", log, want)
	}
	if run.Status != store.RunFailed || run.Summary != crash.Reason+"." {
		t.Errorf("run = %+v", run)
	}
	if last := run.Steps[len(run.Steps)-1]; last.Title != "Go back to 2.4.0" || !last.GoesBack || last.Status != store.StepDone {
		t.Errorf("last step = %+v", last)
	}
	if got, err := db.Crashes(t.Context(), id); err != nil || len(got) != 1 || got[0].Missing != "DB_PASSWORD" {
		t.Errorf("Crashes() = %+v, %v", got, err)
	}
	if lines, err := db.Lines(t.Context(), id, 0); err != nil || !slices.ContainsFunc(lines, func(line store.Line) bool { return line.Text == "The container web does not work." }) {
		t.Errorf("the log does not have the error itself: %+v, %v", lines, err)
	}
}

// Whatever goes wrong while somebody looks for the reason, the run goes back and says what it knows.
func TestExplainsNothing(t *testing.T) {
	for name, examine := range map[string]func(context.Context, time.Time, error) Describe{
		"not about containers": func(context.Context, time.Time, error) Describe { return nil },
		"panic":                func(context.Context, time.Time, error) Describe { panic("bug") },
		"nothing is there any more": func(context.Context, time.Time, error) Describe {
			return func(context.Context) ([]store.Crash, error) { return nil, errors.New("Docker does not answer") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			engine, _ := newEngine(t)
			var log []string
			handle(engine, crashes(&log))
			engine.Examine = examine
			run := finish(t, engine, apply(t, engine, restart("photos")).ID)
			if run.Status != store.RunFailed || run.Summary != "The container web does not work." || !slices.Contains(log, "undo save") {
				t.Errorf("run = %+v, steps = %q", run, log)
			}
			if engine.CanRetry(run.ID) {
				t.Error("CanRetry() = true")
			}
		})
	}
}

func TestPlanAgain(t *testing.T) {
	engine, _ := newEngine(t)
	now := time.Now()
	engine.now = func() time.Time { return now }
	var log []string
	works := false
	var known []store.Crash
	engine.Handle("restart", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*Plan, error) {
		known = Retried(ctx)
		plan := crashes(&log)()
		if works {
			plan.Steps = plan.Steps[:1]
		}
		plan.Title = "Restart " + c.GetRestart().GetContainer()
		return plan, nil
	})
	engine.Examine = func(context.Context, time.Time, error) Describe {
		return func(context.Context) ([]store.Crash, error) {
			return []store.Crash{{Workload: "photos", Reason: "no", Missing: "DB_PASSWORD"}}, nil
		}
	}
	first := finish(t, engine, apply(t, engine, restart("photos")).ID).ID
	if known != nil || !engine.CanRetry(first) || !engine.Misses("photos", "DB_PASSWORD") || engine.Misses("photos", "OTHER") {
		t.Errorf("known = %+v, CanRetry() = %t", known, engine.CanRetry(first))
	}
	// Another administrator can go on.
	again := func() string {
		t.Helper()
		sam := store.User{Subject: "sam", Name: "Sam"}
		plan, err := engine.PlanAgain(t.Context(), sam, first)
		if err != nil {
			t.Fatal(err)
		}
		if plan.GetTitle() != "Restart photos" || len(known) != 1 || known[0].Missing != "DB_PASSWORD" {
			t.Errorf("plan = %+v, known = %+v", plan, known)
		}
		run, err := engine.Apply(t.Context(), sam, plan.GetId(), false, nil)
		if err != nil {
			t.Fatal(err)
		}
		return finish(t, engine, run.ID).ID
	}
	if second := again(); !engine.CanRetry(first) || !engine.CanRetry(second) {
		t.Error("a change that has failed twice cannot be tried again")
	}
	works = true
	if again(); engine.CanRetry(first) {
		t.Error("a change that has worked can be tried again")
	}
	if _, err := engine.PlanAgain(t.Context(), alex, first); !errors.Is(err, ErrNoRetry) {
		t.Errorf("PlanAgain() = %v", err)
	}

	works = false
	var ids []string
	for i := range maxFailed + 1 {
		now = now.Add(time.Minute)
		ids = append(ids, finish(t, engine, apply(t, engine, restart(fmt.Sprint(i))).ID).ID)
	}
	if engine.CanRetry(ids[0]) || !engine.CanRetry(ids[1]) {
		t.Error("the engine does not forget the oldest change")
	}
	if now = now.Add(failedLifetime + time.Minute); engine.CanRetry(ids[1]) || engine.Misses("photos", "DB_PASSWORD") {
		t.Error("a change can be tried again for ever")
	}
}

func TestCanceledRunIsNotExplained(t *testing.T) {
	engine, _ := newEngine(t)
	started := make(chan struct{})
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{Title: "wait", Do: func(ctx context.Context, _ *Run) error { close(started); <-ctx.Done(); return errCrash }}}}
	})
	engine.Examine = func(context.Context, time.Time, error) Describe {
		t.Error("somebody looks at the containers")
		return nil
	}
	id := apply(t, engine, restart("photos")).ID
	<-started
	if err := engine.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if run := finish(t, engine, id); run.Status != store.RunCanceled || !strings.Contains(run.Summary, "canceled") {
		t.Errorf("run = %+v", run)
	}
}

// A node that has restarted must not go on with a run that was going back.
func TestInterruptedWhileGoingBack(t *testing.T) {
	engine, db := newEngine(t)
	state := store.Run{ID: NewID(), Title: "Update", Status: store.RunRunning, StartedAt: time.Now(), Boot: "zero", Recovery: `{"restart":{"container":"node"}}`, Steps: []store.Step{
		{Title: "Restart", Status: store.StepFailed}, {Title: "Go back", Status: store.StepRunning, GoesBack: true},
	}}
	if err := db.AddRun(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	next, err := NewEngine(t.Context(), db, engine.events, "second")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close(t.Context())
	handle(next, func() *Plan { return &Plan{Steps: []Step{{Title: "Restart", Restarts: true}, {Title: "Next"}}} })
	if err := next.Resume(t.Context()); err == nil {
		t.Error("Resume() goes on")
	}
	if run, err := db.Run(t.Context(), state.ID); err != nil || run.Status != store.RunFailed {
		t.Errorf("run = %+v, %v", run, err)
	}
}
