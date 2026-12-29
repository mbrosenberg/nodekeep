package runs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"
)

// start begins a run that the tracker must accept.
func start(t *testing.T, tracker *Tracker, run Run, timeout time.Duration, job Job) Run {
	t.Helper()
	run, err := tracker.Start(run, timeout, job)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestTracker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tracker := NewTracker()
		started := start(t, tracker, Run{Kind: KindGitSync, Actor: "alex@example.com", CommitSHA: "old"}, time.Minute, func(_ context.Context, log *Log) (Result, error) {
			log.Info("one")
			time.Sleep(time.Second)
			log.Warn("two")
			return Result{Summary: "done", CommitSHA: "new"}, nil
		})
		if started.Status != StatusRunning || started.ID == "" || started.StartedAt.IsZero() || started.FinishedAt != nil {
			t.Errorf("started run = %+v", started)
		}
		synctest.Wait()
		if lines, err := tracker.Logs(started.ID, 0); err != nil || len(lines) != 1 {
			t.Errorf("log of a run in progress = %+v, %v", lines, err)
		}
		time.Sleep(2 * time.Second)

		run, err := tracker.Get(started.ID)
		if err != nil || run.Status != StatusSucceeded || run.Summary != "done" || run.CommitSHA != "new" || run.FinishedAt == nil || run.FinishedAt.Sub(run.StartedAt) != time.Second {
			t.Errorf("finished run = %+v, %v", run, err)
		}
		if lines, err := tracker.Logs(started.ID, 1); err != nil || len(lines) != 1 || lines[0].Sequence != 2 || lines[0].Level != LevelWarn || lines[0].Message != "two" {
			t.Errorf("new lines = %+v, %v", lines, err)
		}
		if lines, err := tracker.Logs(started.ID, 99); err != nil || len(lines) != 0 {
			t.Errorf("lines after the end = %+v, %v", lines, err)
		}
		if _, err := tracker.Get("other"); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get() of an unknown run = %v", err)
		}
		if _, err := tracker.Logs("other", 0); !errors.Is(err, ErrNotFound) {
			t.Errorf("Logs() of an unknown run = %v", err)
		}
	})
}

func TestTrackerRefusesSecondRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tracker := NewTracker()
		pause := func(context.Context, *Log) (Result, error) { time.Sleep(time.Second); return Result{}, nil }
		docs := Run{Kind: KindStackApply, Target: "docs"}
		start(t, tracker, docs, time.Minute, pause)
		if _, err := tracker.Start(docs, time.Minute, pause); !errors.Is(err, ErrBusy) {
			t.Errorf("second run on the same target = %v, want ErrBusy", err)
		}
		if got := len(tracker.List(10)); got != 1 {
			t.Errorf("%d runs are remembered, want only the accepted one", got)
		}
		start(t, tracker, Run{Kind: KindStackApply, Target: "notes"}, time.Minute, pause)
		start(t, tracker, Run{Kind: KindContainerRestart, Target: "docs"}, time.Minute, pause)
		if !tracker.Running(docs.Kind, docs.Target) {
			t.Error("Running() = false during the run")
		}
		time.Sleep(2 * time.Second)
		if tracker.Running(docs.Kind, docs.Target) {
			t.Error("Running() = true after the run")
		}
		start(t, tracker, docs, time.Minute, pause)
		time.Sleep(2 * time.Second)
	})
}

func TestHeavyJobsTakeTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tracker := NewTracker()
		job := func(ctx context.Context, log *Log) (Result, error) {
			log.Info("working")
			select {
			case <-time.After(50 * time.Second):
				return Result{Summary: log.Run()}, nil
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		}
		var started []Run
		for _, kind := range []string{KindBackup, KindSecurityScan, KindRestoreTest} {
			run, err := tracker.StartHeavy(Run{Kind: kind}, time.Minute, job)
			if err != nil {
				t.Fatal(err)
			}
			started = append(started, run)
			synctest.Wait()
		}
		if light := start(t, tracker, Run{Kind: KindGitSync}, time.Minute, func(context.Context, *Log) (Result, error) { return Result{}, nil }); light.Status != StatusRunning {
			t.Errorf("light run = %+v", light)
		}

		// The second one would exceed its timeout if waiting counted.
		time.Sleep(101 * time.Second)
		for i, want := range []string{StatusSucceeded, StatusSucceeded, StatusRunning} {
			run, err := tracker.Get(started[i].ID)
			if err != nil || run.Status != want || (want == StatusSucceeded && run.Summary != run.ID) {
				t.Errorf("run %d = %+v, %v, want %s", i, run, err, want)
			}
		}
		if lines, err := tracker.Logs(started[1].ID, 0); err != nil || len(lines) != 2 || !strings.HasPrefix(lines[0].Message, "Waiting") {
			t.Errorf("log of the second run = %+v, %v", lines, err)
		}

		waiting, err := tracker.StartHeavy(Run{Kind: KindBackup}, time.Minute, job)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		tracker.Close(t.Context())
		if run, err := tracker.Get(waiting.ID); err != nil || run.Status != StatusCanceled {
			t.Errorf("waiting run after Close() = %+v, %v", run, err)
		}
	})
}

func TestTrackerFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tracker := NewTracker()
		wait := func(ctx context.Context, _ *Log) (Result, error) {
			<-ctx.Done()
			return Result{}, ctx.Err()
		}
		// The job has made a commit before it failed.
		failed := start(t, tracker, Run{Target: "failed", CommitSHA: "old"}, time.Minute, func(context.Context, *Log) (Result, error) {
			return Result{CommitSHA: "new"}, errors.New("no such image")
		})
		slow := start(t, tracker, Run{Target: "slow"}, time.Minute, wait)
		time.Sleep(2 * time.Minute)
		interrupted := start(t, tracker, Run{}, time.Minute, wait)
		tracker.Close(t.Context())
		late := start(t, tracker, Run{}, time.Minute, func(context.Context, *Log) (Result, error) {
			t.Error("a closed tracker performed a run")
			return Result{}, nil
		})
		for id, want := range map[string][2]string{
			failed.ID:      {StatusFailed, "no such image"},
			slow.ID:        {StatusFailed, "Stopped after 1m0s"},
			interrupted.ID: {StatusCanceled, "Interrupted because the agent was shut down"},
			late.ID:        {StatusCanceled, "The agent is shutting down"},
		} {
			if run, err := tracker.Get(id); err != nil || run.Status != want[0] || run.Summary != want[1] || run.FinishedAt == nil {
				t.Errorf("run = %+v, %v; want %q", run, err, want)
			}
		}
		if run, err := tracker.Get(failed.ID); err != nil || run.CommitSHA != "new" {
			t.Errorf("failed run = %+v, %v; want the commit that it made", run, err)
		}
	})
}

func TestTrackerIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tracker := NewTracker()
		release := make(chan struct{})
		running := start(t, tracker, Run{Target: "running"}, time.Hour, func(context.Context, *Log) (Result, error) { <-release; return Result{}, nil })
		var last Run
		for range trackerCapacity + 5 {
			last = start(t, tracker, Run{}, time.Hour, func(context.Context, *Log) (Result, error) { return Result{}, nil })
			synctest.Wait()
		}
		list := tracker.List(1000)
		if len(list) != trackerCapacity || list[0].ID != last.ID || list[len(list)-1].ID != running.ID {
			t.Errorf("%d runs are remembered, want %d including the one in progress", len(list), trackerCapacity)
		}
		if got := tracker.List(3); len(got) != 3 {
			t.Errorf("List(3) returned %d runs", len(got))
		}
		close(release)
	})
}

func TestLogIsBounded(t *testing.T) {
	var log Log
	for i := range 2 * MaxLogLines {
		log.Info("line %d", i)
	}
	log.Error("the reason")
	lines := log.since(0)
	if len(lines) > MaxLogLines || lines[len(lines)-1].Message != "the reason" || lines[len(lines)-2].Message != "Further output was discarded" {
		t.Errorf("the log has %d lines and ends with %+v", len(lines), lines[len(lines)-2:])
	}
	for i, line := range lines {
		if line.Sequence != i+1 {
			t.Fatalf("line %d has number %d", i+1, line.Sequence)
		}
	}
	for range 2 * MaxLogLines {
		log.Error("again")
	}
	if got := len(log.since(0)); got != MaxLogLines {
		t.Errorf("the log has %d lines, want %d", got, MaxLogLines)
	}
}

func TestSentence(t *testing.T) {
	for text, want := range map[string]string{
		"no such stack":       "No such stack.",
		"Already a sentence.": "Already a sentence.",
		"two\nlines":          "Two lines.",
		"éxito":               "Éxito.",
		"… and more":          "… and more.",
		"":                    "",
		".":                   "",
	} {
		if got := Sentence(text); got != want {
			t.Errorf("Sentence(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestCleanText(t *testing.T) {
	for text, want := range map[string]string{
		" plain ":                        "plain",
		"\x1b[32mgreen\x1b[0m":           "green",
		"two\nlines\tand\x00more":        "two lines and more",
		"broken \xff byte":               "broken \uFFFD byte",
		"\x1b[2K\r":                      "",
		strings.Repeat("a", 2000):        strings.Repeat("a", MaxMessageBytes-3) + "…",
		strings.Repeat("é", 2000)[:3000]: strings.Repeat("é", (MaxMessageBytes-3)/2) + "…",
	} {
		if got := CleanText(text); got != want || len(got) > MaxMessageBytes || !utf8.ValidString(got) {
			t.Errorf("CleanText(%.20q) = %.40q, want %.40q", text, got, want)
		}
	}
}
