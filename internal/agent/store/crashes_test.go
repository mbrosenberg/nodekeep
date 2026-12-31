package store

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCrashes(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	crash := Crash{
		ContainerID: "one", StartedAt: start, Restarts: 2, Container: "photos-web", Workload: "photos", Service: "web",
		Reason: "photos-web did not start: DB_PASSWORD is missing", Hint: "Give it a value.", Missing: "DB_PASSWORD",
		Lines: []Line{{Time: start, Level: LevelError, Text: "DB_PASSWORD is missing"}},
	}
	other := Crash{ContainerID: "two", Container: "photos-db", Workload: "photos", Service: "db", Reason: "photos-db did not start"}
	if err := store.SaveCrashes(ctx, "unknown", []Crash{crash}); err == nil {
		t.Error("SaveCrashes() of an unknown run has worked")
	}
	for i := range 2 {
		if err := store.AddRun(ctx, Run{ID: fmt.Sprint("run-", i), Status: RunFailed, StartedAt: start}); err != nil {
			t.Fatal(err)
		}
	}
	// What a run finds out later takes the place of what it knew first.
	for _, crashes := range [][]Crash{{other}, {crash, other}} {
		if err := store.SaveCrashes(ctx, "run-0", crashes); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := store.Crashes(ctx, "run-0"); err != nil || !reflect.DeepEqual(got, []Crash{crash, other}) {
		t.Errorf("Crashes() = %+v, %v", got, err)
	}
	crash.Reason = "photos-web did not start: it ended with code 1"
	if err := store.SaveCrashes(ctx, "run-1", []Crash{crash}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.LastCrash(ctx, "one"); err != nil || got.Reason != crash.Reason {
		t.Errorf("LastCrash() = %+v, %v", got, err)
	}
	if _, err := store.LastCrash(ctx, "three"); !errors.Is(err, ErrNotFound) {
		t.Errorf("LastCrash() of a container without one = %v", err)
	}
}

// A small disk must not fill up with what containers have written.
func TestCrashesAreBounded(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	lines := []Line{{Time: start, Level: LevelInfo, Text: strings.Repeat("x", 3<<20)}}
	for i := range 4 {
		id := fmt.Sprint("run-", i)
		if err := store.AddRun(ctx, Run{ID: id, Status: RunFailed, StartedAt: start.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveCrashes(ctx, id, []Crash{{Container: "photos-web", Lines: lines}}); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []int{0, 0, 1, 1} {
		id := fmt.Sprint("run-", i)
		if crashes, err := store.Crashes(ctx, id); err != nil || len(crashes) != want {
			t.Errorf("%s has %d reports, %v, want %d", id, len(crashes), err, want)
		}
		if _, err := store.Run(ctx, id); err != nil {
			t.Errorf("Run(%s) = %v", id, err)
		}
	}
	// The reports go together with the runs.
	if _, err := store.db.Exec(`DELETE FROM runs`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM crashes`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d reports are left, %v", left, err)
	}
}
