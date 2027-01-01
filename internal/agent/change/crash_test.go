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
		return &Plan{Title: "Update Photos", Back: "Go back to 2.4.0", Restored: "Photos runs with 2.4.0 again.", Steps: []Step{recorder(log, "save", nil), recorder(log, "start", errCrash)}}
	}
}

func TestExplainsBeforeGoingBack(t *testing.T) {
	engine, db := newEngine(t)
	var log []string
	handle(engine, crashes(&log))
	crash := store.Crash{Container: "web", Workload: "photos", Reason: "web did not start: DB_PASSWORD is missing", Missing: "DB_PASSWORD"}
	engine.Examine = func(_ context.Context, _ time.Time, err error) []store.Crash {
		if !errors.Is(err, errCrash) {
			t.Errorf("error = %v", err)
		}
		log = append(log, "examine")
		return []store.Crash{crash}
	}
	id := apply(t, engine, restart("photos")).ID
	run := finish(t, engine, id)
	if want := []string{"save", "start", "examine", "undo start", "undo save"}; !slices.Equal(log, want) {
		t.Errorf("order = %q, want %q", log, want)
	}
	if run.Status != store.RunFailed || run.Summary != crash.Reason+"." {
		t.Errorf("run = %+v", run)
	}
	if last := run.Steps[len(run.Steps)-1]; last.Title != "Go back to 2.4.0" || last.Result != "Photos runs with 2.4.0 again." || !last.GoesBack || last.Status != store.StepDone {
		t.Errorf("last step = %+v", last)
	}
	if got, err := db.Crashes(t.Context(), id); err != nil || len(got) != 1 || got[0].Missing != "DB_PASSWORD" {
		t.Errorf("Crashes() = %+v, %v", got, err)
	}
	if lines, err := db.Lines(t.Context(), id, 0); err != nil || !slices.ContainsFunc(lines, func(line store.Line) bool { return line.Text == "The container web does not work." }) {
		t.Errorf("the log does not have the error itself: %+v, %v", lines, err)
	}
}

// Nothing says that something works again if the way back has failed.
func TestExplainsWithoutGoingBack(t *testing.T) {
	engine, _ := newEngine(t)
	var log []string
	handle(engine, func() *Plan {
		plan := crashes(&log)()
		plan.Steps[0].Undo = func(context.Context, *Run) error { return errors.New("no space left") }
		return plan
	})
	run := finish(t, engine, apply(t, engine, restart("photos")).ID)
	if last := run.Steps[len(run.Steps)-1]; !last.GoesBack || last.Status != store.StepFailed || last.Result != "" {
		t.Errorf("last step = %+v", last)
	}
}

// Whatever goes wrong while somebody looks for the reason, the run goes back and says what it knows.
func TestExplainsNothing(t *testing.T) {
	for name, examine := range map[string]func(context.Context, time.Time, error) []store.Crash{
		"not about containers": func(context.Context, time.Time, error) []store.Crash { return nil },
		"panic":                func(context.Context, time.Time, error) []store.Crash { panic("bug") },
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
			if !engine.CanRetry(run.ID) || len(engine.Missed()) > 0 {
				t.Errorf("CanRetry() = %t, Missed() = %v", engine.CanRetry(run.ID), engine.Missed())
			}
		})
	}
}

// tries is a change that fails until it works, and that asks for another variable each time.
type tries struct {
	engine *Engine
	works  bool
	asks   string
	// known is what the planner has learned last.
	known []Missed
}

func newTries(t *testing.T) *tries {
	engine, _ := newEngine(t)
	r := &tries{engine: engine, asks: "DB_PASSWORD"}
	engine.Handle("restart", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*Plan, error) {
		r.known = Retried(ctx)
		var log []string
		plan := crashes(&log)()
		if r.works {
			plan.Steps = plan.Steps[:1]
		}
		plan.Title = "Restart " + c.GetRestart().GetContainer()
		return plan, nil
	})
	engine.Examine = func(context.Context, time.Time, error) []store.Crash {
		return []store.Crash{{Workload: "photos", Service: "web", Container: "photos-web", Reason: "no", Missing: r.asks}}
	}
	return r
}

// again tries a run again, for another administrator than the one of the run.
func (r *tries) again(t *testing.T, id string) string {
	t.Helper()
	sam := store.User{Subject: "sam", Name: "Sam"}
	plan, err := r.engine.PlanAgain(t.Context(), sam, id)
	if err != nil {
		t.Fatal(err)
	}
	if plan.GetTitle() != "Restart photos" {
		t.Errorf("plan = %+v", plan)
	}
	run, err := r.engine.Apply(t.Context(), sam, plan.GetId(), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	return finish(t, r.engine, run.ID).ID
}

// variables returns what the planner knows from the tries before.
func (r *tries) variables() (names []string) {
	for _, missed := range r.known {
		names = append(names, missed.Variable)
	}
	return names
}

func TestPlanAgain(t *testing.T) {
	r := newTries(t)
	first := finish(t, r.engine, apply(t, r.engine, restart("photos")).ID).ID
	if r.known != nil || !r.engine.CanRetry(first) || !slices.Equal(r.engine.Missed()["photos"], []string{"DB_PASSWORD"}) {
		t.Errorf("known = %+v, CanRetry() = %t", r.known, r.engine.CanRetry(first))
	}
	// Most programs name one variable, and the next one only once they have the first.
	r.asks = "MAIL_HOST"
	second := r.again(t, first)
	if want := (Missed{"photos", "web", "photos-web", "DB_PASSWORD"}); !slices.Equal(r.known, []Missed{want}) {
		t.Errorf("known = %+v", r.known)
	}
	third := r.again(t, second)
	if got := r.variables(); !slices.Equal(got, []string{"DB_PASSWORD", "MAIL_HOST"}) {
		t.Errorf("the third try knows %q", got)
	}
	// The first run has only its own.
	r.again(t, first)
	if got := r.variables(); !slices.Equal(got, []string{"DB_PASSWORD"}) {
		t.Errorf("another second try knows %q", got)
	}

	r.works = true
	r.again(t, third)
	if got := r.variables(); !slices.Equal(got, []string{"DB_PASSWORD", "MAIL_HOST"}) {
		t.Errorf("the last try knows %q", got)
	}
	for _, id := range []string{first, second, third} {
		if _, err := r.engine.PlanAgain(t.Context(), alex, id); r.engine.CanRetry(id) || !errors.Is(err, ErrNoRetry) {
			t.Errorf("a change that has worked can be tried again: %v", err)
		}
	}
	if missed := r.engine.Missed(); len(missed) > 0 {
		t.Errorf("Missed() = %v", missed)
	}
}

// The changes can have secrets, so they do not stay in memory.
func TestForgetsFailures(t *testing.T) {
	r := newTries(t)
	now := time.Now()
	r.engine.now = func() time.Time { return now }
	var ids []string
	for i := range maxFailed + 1 {
		now = now.Add(time.Minute)
		ids = append(ids, finish(t, r.engine, apply(t, r.engine, restart(fmt.Sprint(i))).ID).ID)
	}
	if r.engine.CanRetry(ids[0]) || !r.engine.CanRetry(ids[1]) {
		t.Error("the engine does not forget the oldest change")
	}
	now = now.Add(failedLifetime + time.Minute)
	if len(r.engine.Missed()) > 0 || len(r.engine.failed) > 0 || r.engine.CanRetry(ids[1]) {
		t.Errorf("%d changes stay for ever", len(r.engine.failed))
	}
}

// A job that fails every hour is there once, and does not push out what a person has entered.
func TestForgetsOlderFailuresOfAJob(t *testing.T) {
	engine, _ := newEngine(t)
	job := ""
	handle(engine, func() *Plan {
		return &Plan{Job: job, Steps: []Step{{Title: "Do", Do: func(context.Context, *Run) error { return errCrash }}}}
	})
	fails := func(of string) string {
		job = of
		return finish(t, engine, apply(t, engine, restart("photos")).ID).ID
	}
	own, other := fails(""), fails("backup")
	var ids []string
	for range maxFailed + 1 {
		ids = append(ids, fails("doorbell"))
	}
	if !engine.CanRetry(own) || !engine.CanRetry(other) || !engine.CanRetry(ids[maxFailed]) || engine.CanRetry(ids[maxFailed-1]) {
		t.Errorf("the engine keeps %d changes, and not the right ones", len(engine.failed))
	}
}

func TestCanceledRunIsNotExplained(t *testing.T) {
	engine, _ := newEngine(t)
	started := make(chan struct{})
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{Title: "wait", Do: func(ctx context.Context, _ *Run) error { close(started); <-ctx.Done(); return errCrash }}}}
	})
	engine.Examine = func(context.Context, time.Time, error) []store.Crash {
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
