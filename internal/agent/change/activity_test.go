package change

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// titles returns what Activity has, with "*" at a run in progress.
func titles(engine *Engine) (list []string) {
	for _, run := range engine.Activity() {
		title := run.Title
		if run.Running != nil {
			title += "*"
		}
		list = append(list, title)
	}
	return list
}

// waits is a plan that goes on until the channel is closed.
func waits(title string, until <-chan struct{}, err error) *Plan {
	return &Plan{Title: title, Undo: stop("photos"), Steps: []Step{{Title: "Wait", Do: func(ctx context.Context, _ *Run) error {
		select {
		case <-until:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}, Undo: func(context.Context, *Run) error { return nil }}}}
}

func isClosed(changed <-chan struct{}) bool {
	select {
	case <-changed:
		return true
	default:
		return false
	}
}

func TestActivity(t *testing.T) {
	engine, _ := newEngine(t)
	engine.Subjects = func(change *nodekeepv1.Change, _ *Plan) []store.Subject {
		if name := change.GetRestart().GetContainer(); name != "" {
			return []store.Subject{Subject(nodekeepv1.SubjectKind_SUBJECT_KIND_CONTAINER, name)}
		}
		return nil
	}
	until := map[string]chan struct{}{"one": make(chan struct{}), "two": make(chan struct{})}
	engine.Handle("restart", func(_ context.Context, _ store.User, c *nodekeepv1.Change) (*Plan, error) {
		name := c.GetRestart().GetContainer()
		return waits(name, until[name], nil), nil
	})
	changed := engine.Changed()
	if isClosed(changed) || len(engine.Activity()) > 0 {
		t.Fatal("there is something before the first run")
	}
	one := apply(t, engine, restart("one"))
	if !isClosed(changed) {
		t.Error("nobody hears of the beginning")
	}
	two := apply(t, engine, restart("two"))
	if got := titles(engine); !slices.Equal(got, []string{"one*", "two*"}) {
		t.Errorf("runs = %q", got)
	}
	for engine.Activity()[0].Steps[0].Status != store.StepRunning || engine.Activity()[1].Steps[0].Status != store.StepRunning {
		time.Sleep(time.Millisecond)
	}
	if step := engine.Activity()[0].Steps[0]; step.Started.IsZero() {
		t.Errorf("step = %+v", step)
	}

	// The lines of a log are not worth a message to everyone.
	changed = engine.Changed()
	engine.Running(one.ID).Log("a line")
	for range maxWaiting {
		engine.Running(one.ID).Log("many lines")
	}
	if isClosed(changed) {
		t.Error("each line of a log wakes up whoever watches the runs")
	}

	close(until["one"])
	finish(t, engine, one.ID)
	if got := titles(engine); !isClosed(changed) || !slices.Equal(got, []string{"one", "two*"}) {
		t.Errorf("runs = %q", got)
	}
	first := engine.Activity()[0]
	if first.Status != store.RunSucceeded || !CanUndo(first.Run) || !slices.Equal(first.About, []store.Subject{{Kind: "SUBJECT_KIND_CONTAINER", Name: "one"}}) {
		t.Errorf("run = %+v", first.Run)
	}

	// Once it is undone, nobody can undo it again.
	handled := false
	engine.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return &Plan{Title: "stop", Steps: []Step{{Title: "Stop", Do: func(context.Context, *Run) error { handled = true; return nil }}}}, nil
	})
	finish(t, engine, apply(t, engine, undoOf(one.ID)).ID)
	if first := engine.Activity()[0]; !handled || first.UndoneBy == "" || CanUndo(first.Run) {
		t.Errorf("run = %+v", first.Run)
	}
	close(until["two"])
	finish(t, engine, two.ID)
}

func undoOf(id string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: id}}}
}

// TestActivityForgets has more runs than anybody wants to see at once, and old ones. After a new
// start, the store knows the same ones.
func TestActivityForgets(t *testing.T) {
	engine, db := newEngine(t)
	now := time.Now()
	engine.now = func() time.Time { return now }
	number := 0
	handle(engine, func() *Plan {
		number++
		return &Plan{Title: fmt.Sprint(number), Steps: []Step{{Title: "Do", Do: func(context.Context, *Run) error { return nil }}}}
	})
	for range maxEnded + 2 {
		now = now.Add(time.Minute)
		finish(t, engine, apply(t, engine, restart("photos")).ID)
	}
	got := titles(engine)
	if len(got) != maxEnded || got[0] != "3" || got[maxEnded-1] != "22" {
		t.Errorf("runs = %q", got)
	}
	next, err := NewEngine(t.Context(), db, &events.Bus{}, "first")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close(context.Background())
	next.now = engine.now
	if again := titles(next); !slices.Equal(again, got) {
		t.Errorf("runs after a new start = %q, want %q", again, got)
	}
	now = now.Add(endedLifetime - 90*time.Second)
	if got := titles(engine); !slices.Equal(got, []string{"21", "22"}) {
		t.Errorf("runs half a day later = %q", got)
	}
}

// TestActivityAfterTheEnd has a run that the end of the agent has interrupted.
func TestActivityAfterTheEnd(t *testing.T) {
	engine, db := newEngine(t)
	if err := db.AddRun(t.Context(), store.Run{ID: "interrupted", Title: "Update", Status: store.RunRunning, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	next, err := NewEngine(t.Context(), db, engine.events, "first")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close(context.Background())
	if got := next.Activity(); len(got) != 1 || got[0].Status != store.RunFailed || !strings.Contains(got[0].Summary, "was restarted") {
		t.Errorf("runs = %+v", got)
	}
}

func TestActivityOfChildren(t *testing.T) {
	engine, _ := newEngine(t)
	until := make(chan struct{})
	engine.Handle("restart", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return waits("parent", until, nil), nil
	})
	engine.Handle("stop", func(context.Context, store.User, *nodekeepv1.Change) (*Plan, error) {
		return waits("child", until, nil), nil
	})
	parent := apply(t, engine, restart("photos"))
	plan, err := engine.Plan(t.Context(), alex, stop("photos"))
	if err != nil {
		t.Fatal(err)
	}
	child, err := engine.Apply(t.Context(), alex, plan.GetId(), false, engine.Running(parent.ID))
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(engine); !slices.Equal(got, []string{"parent*", "child*"}) {
		t.Errorf("runs = %q", got)
	}
	close(until)
	finish(t, engine, child.ID)
	finish(t, engine, parent.ID)
	if got := titles(engine); !slices.Equal(got, []string{"parent"}) {
		t.Errorf("runs = %q", got)
	}
}

func TestCanCancel(t *testing.T) {
	engine, _ := newEngine(t)
	until, back := make(chan struct{}), make(chan struct{})
	handle(engine, func() *Plan {
		plan := waits("photos", until, errors.New("no space left"))
		plan.Steps[0].Undo = func(context.Context, *Run) error { <-back; return nil }
		return plan
	})
	run := engine.Running(apply(t, engine, restart("photos")).ID)
	if !run.CanCancel() {
		t.Error("a run that has just begun cannot be canceled")
	}
	close(until)
	for !slices.ContainsFunc(run.State().Steps, func(step store.Step) bool { return step.GoesBack }) {
		time.Sleep(time.Millisecond)
	}
	if run.CanCancel() {
		t.Error("a run that goes back can be canceled")
	}
	close(back)
	finish(t, engine, run.ID())
	if run.CanCancel() {
		t.Error("a run that has ended can be canceled")
	}

	until, back = make(chan struct{}), make(chan struct{})
	run = engine.Running(apply(t, engine, restart("photos")).ID)
	changed := engine.Changed()
	if err := engine.Cancel(run.ID()); err != nil {
		t.Fatal(err)
	}
	if run.CanCancel() || !isClosed(changed) {
		t.Error("a run can be canceled twice, or nobody hears of it")
	}
	close(back)
	finish(t, engine, run.ID())
	// Somebody may have found it just before its end.
	run.Notify()
}

func TestKeepsNoLongFailures(t *testing.T) {
	engine, _ := newEngine(t)
	handle(engine, func() *Plan {
		return &Plan{Steps: []Step{{Title: "Do", Do: func(context.Context, *Run) error { return errors.New("no space left") }}}}
	})
	for size, want := range map[int]bool{100: true, maxFailedSize: false} {
		if id := finish(t, engine, apply(t, engine, restart(strings.Repeat("x", size))).ID).ID; engine.CanRetry(id) != want {
			t.Errorf("CanRetry() of a change with %d bytes = %t", size, !want)
		}
	}
	id := finish(t, engine, apply(t, engine, restart("photos")).ID).ID
	if _, err := engine.PlanAgain(t.Context(), alex, id); err != nil {
		t.Errorf("PlanAgain() = %v", err)
	}
}
