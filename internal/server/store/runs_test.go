package store

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

func addRun(t *testing.T, history *Runs, run runs.Run) runs.Run {
	t.Helper()
	run, err := history.Add(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestRuns(t *testing.T) {
	store, _ := open(t)
	history := store.Runs
	start := time.Now().UTC().Truncate(time.Microsecond)
	sync := addRun(t, history, runs.Run{Kind: runs.KindGitSync, Title: "Sync configuration", Target: "git", Actor: "alex@example.com", Status: runs.StatusRunning, StartedAt: start})
	apply := addRun(t, history, runs.Run{Kind: runs.KindStackApply, Title: "Apply docs", Target: "docs", Actor: "alex@example.com", Status: runs.StatusRunning, StartedAt: start.Add(time.Second), CommitSHA: "abc"})

	if err := history.SetAgentRunID(t.Context(), apply.ID, "agent-1"); err != nil {
		t.Fatal(err)
	}
	finishedAt := start.Add(time.Minute)
	finished, err := history.Finish(t.Context(), apply.ID, runs.StatusSucceeded, "In\nsync", "", finishedAt)
	want := apply
	want.Status, want.Summary, want.FinishedAt, want.AgentRunID = runs.StatusSucceeded, "In sync", &finishedAt, "agent-1"
	if err != nil || !reflect.DeepEqual(finished, want) {
		t.Errorf("Finish() = %+v, %v; want %+v", finished, err, want)
	}
	// The first result counts.
	if again, err := history.Finish(t.Context(), apply.ID, runs.StatusFailed, "late", "def", finishedAt.Add(time.Hour)); err != nil || !reflect.DeepEqual(again, want) {
		t.Errorf("second Finish() = %+v, %v; want %+v", again, err, want)
	}
	if synced, err := history.Finish(t.Context(), sync.ID, runs.StatusSucceeded, "", "def", finishedAt); err != nil || synced.CommitSHA != "def" {
		t.Errorf("Finish() with a commit = %+v, %v", synced, err)
	}
	if _, err := history.Finish(t.Context(), "999", runs.StatusFailed, "", "", finishedAt); !errors.Is(err, runs.ErrNotFound) {
		t.Errorf("Finish() of an unknown run = %v, want ErrNotFound", err)
	}

	for filter, ids := range map[RunFilter][]string{
		{Limit: 10}:                         {apply.ID, sync.ID},
		{Limit: 1}:                          {apply.ID},
		{Kind: runs.KindGitSync, Limit: 10}: {sync.ID},
		{Status: runs.StatusSucceeded, Limit: 10}:                      {apply.ID, sync.ID},
		{Kind: runs.KindGitSync, Status: runs.StatusFailed, Limit: 10}: {},
	} {
		list, err := history.List(t.Context(), filter)
		got := []string{}
		for _, run := range list {
			got = append(got, run.ID)
		}
		if err != nil || !reflect.DeepEqual(got, ids) {
			t.Errorf("List(%+v) = %v, %v; want %v", filter, got, err, ids)
		}
	}
}

func TestRunLogs(t *testing.T) {
	store, _ := open(t)
	history := store.Runs
	run := addRun(t, history, runs.Run{Status: runs.StatusRunning, StartedAt: time.Now()})
	at := time.Now().UTC().Truncate(time.Microsecond)
	line := func(sequence int, message string) runs.LogLine {
		return runs.LogLine{Sequence: sequence, Timestamp: at, Level: runs.LevelInfo, Message: message}
	}
	for _, lines := range [][]runs.LogLine{
		{line(1, "one"), line(2, "two")},
		{line(2, "repeated"), line(3, "three")},
		{line(0, "invalid"), line(runs.MaxLogLines+1, "too much")},
		nil,
	} {
		if err := history.AppendLogs(t.Context(), run.ID, lines); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := history.Logs(t.Context(), run.ID, 1); err != nil || !reflect.DeepEqual(got, []runs.LogLine{line(2, "two"), line(3, "three")}) {
		t.Errorf("Logs() = %+v, %v", got, err)
	}
	if err := history.AppendLogs(t.Context(), "999", []runs.LogLine{line(1, "x")}); err == nil {
		t.Error("AppendLogs() accepted an unknown run")
	}
}

func TestRunRetention(t *testing.T) {
	store, _ := open(t)
	history := store.Runs
	history.maxRuns, history.maxTotalLines = 3, 1000
	stuck := addRun(t, history, runs.Run{Title: "in progress", Status: runs.StatusRunning, StartedAt: time.Now().AddDate(-1, 0, 0)})
	addRun(t, history, runs.Run{Title: "outdated", Status: runs.StatusSucceeded, StartedAt: time.Now().AddDate(-1, 0, 0)})
	var lines []runs.LogLine
	for i := range 10 {
		lines = append(lines, runs.LogLine{Sequence: i + 1, Timestamp: time.Now(), Level: runs.LevelInfo, Message: "x"})
	}
	var recent []runs.Run
	for range 4 {
		run := addRun(t, history, runs.Run{Title: "recent", Status: runs.StatusSucceeded, StartedAt: time.Now()})
		if err := history.AppendLogs(t.Context(), run.ID, lines); err != nil {
			t.Fatal(err)
		}
		recent = append(recent, run)
	}
	latest := addRun(t, history, runs.Run{Title: "latest", Status: runs.StatusRunning, StartedAt: time.Now()})

	list, err := history.List(t.Context(), RunFilter{Limit: 100})
	var got []string
	for _, run := range list {
		got = append(got, run.ID)
	}
	if want := []string{latest.ID, recent[3].ID, recent[2].ID, stuck.ID}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("remaining runs = %v, %v; want %v", got, err, want)
	}

	// Only one of the two logs fits into 15 lines.
	history.maxRuns, history.maxTotalLines = 100, 15
	addRun(t, history, runs.Run{Status: runs.StatusSucceeded, StartedAt: time.Now()})
	for id, want := range map[string]int{recent[3].ID: 10, recent[2].ID: 0} {
		if lines, err := history.Logs(t.Context(), id, 0); err != nil || len(lines) != want {
			t.Errorf("run %s has %d log lines, %v; want %d", id, len(lines), err, want)
		}
	}
}
