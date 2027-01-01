package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var start = time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	// The name has characters that are special in URIs.
	path := filepath.Join(t.TempDir(), "node keep?#%.db")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, path
}

func TestOpenConfiguresDatabase(t *testing.T) {
	store, path := open(t)
	for pragma, want := range map[string]string{"journal_mode": "wal", "foreign_keys": "1", "busy_timeout": "5000"} {
		var got string
		if err := store.db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", pragma, got, err, want)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("database mode = %o, want 600", got)
	}
}

func TestMigrationsRunOnce(t *testing.T) {
	store, path := open(t)
	if err := store.AddRun(t.Context(), Run{ID: "run-1", Status: RunSucceeded, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	again, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, err := again.Run(t.Context(), "run-1"); err != nil {
		t.Errorf("run after reopening: %v", err)
	}

	if _, err := again.db.Exec(`INSERT INTO schema_migrations VALUES (999, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), path); err == nil {
		t.Error("Open() accepted a database with a newer schema")
	}
}

// The undo of a run from before the second migration has to work later.
func TestOlderAcceptance(t *testing.T) {
	store, path := open(t)
	undos := map[string]string{
		`{"accept_hardening": {"rule_id": "umask"}}`:                                         `{"accept_hardening":{"rule_ids":["umask"]}}`,
		`{"accept_hardening":{"rule_id":"umask", "accepted":true, "reason":"It \"must\"."}}`: `{"accept_hardening":{"accepted":true,"reason":"It \"must\".","rule_ids":["umask"]}}`,
		`{"undo_run":{"run_id":"rule_id"}}`:                                                  `{"undo_run":{"run_id":"rule_id"}}`,
		"":                                                                                   "",
	}
	for undo := range undos {
		if err := store.AddRun(t.Context(), Run{ID: "run " + undo, Status: RunSucceeded, StartedAt: time.Now(), Undo: undo}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(withoutDevices + `; DROP TABLE crashes; DELETE FROM schema_migrations WHERE version >= 2`); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	again, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	for undo, want := range undos {
		if run, err := again.Run(t.Context(), "run "+undo); err != nil || run.Undo != want {
			t.Errorf("undo = %s, %v, want %s", run.Undo, err, want)
		}
	}
}

func TestSessions(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	want := Session{ID: "hash", Host: "photos.example.dev", User: User{Subject: "user-1", Name: "Alex", Username: "alex", Email: "alex@example.com", Groups: []string{"family"}}, IdleAt: start.Add(time.Second), ExpiresAt: start.Add(time.Hour)}
	device, err := store.CreateSession(ctx, want, Device{Token: "browser"}, start)
	if err != nil {
		t.Fatal(err)
	}
	want.Device = device.ID
	if got, err := store.Session(ctx, "hash"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Session() = %+v, %v; want %+v", got, err, want)
	}
	if err := store.TouchSession(ctx, "hash", start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Session(ctx, "hash"); err != nil || !got.IdleAt.Equal(start.Add(time.Minute)) {
		t.Errorf("Session() after its use = %+v, %v", got, err)
	}
	changed := User{Subject: "user-1", Name: "Alexandra", Username: "alex", Email: "alexandra@example.com", Groups: []string{"friends"}}
	if err := store.UpdateUsers(ctx, []User{changed, {Subject: "stranger"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Session(ctx, "hash"); err != nil || !reflect.DeepEqual(got.User, changed) {
		t.Errorf("Session() after the user has changed = %+v, %v", got, err)
	}
	if err := store.DeleteSession(ctx, "hash"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Session(ctx, "hash"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Session() after the sign-out = %v, want ErrNotFound", err)
	}
}

// TestCreateSessionPrunes checks that a sign-in removes what has ended, and the oldest
// sessions of the same user at the same address only.
func TestCreateSessionPrunes(t *testing.T) {
	store, _ := open(t)
	add := func(id, subject, host string, idle, expires time.Duration) {
		t.Helper()
		session := Session{ID: id, Host: host, User: User{Subject: subject}, IdleAt: start.Add(idle), ExpiresAt: start.Add(expires)}
		if _, err := store.CreateSession(t.Context(), session, Device{Token: "browser"}, start); err != nil {
			t.Fatal(err)
		}
	}
	add("expired", "user-1", "", time.Hour, 0)
	add("idle", "user-1", "", 0, time.Hour)
	add("other", "user-2", "", time.Second, time.Hour)
	add("visit", "user-1", "photos.example.dev", time.Second, time.Hour)
	for i := range maxSessionsPerUser + 2 {
		add(fmt.Sprintf("session-%d", i), "user-1", "", time.Minute+time.Duration(i)*time.Second, time.Hour)
	}
	for id, exists := range map[string]bool{"expired": false, "idle": false, "other": true, "visit": true, "session-0": false, "session-1": false, "session-2": true, "session-11": true} {
		if _, err := store.Session(t.Context(), id); (err == nil) != exists {
			t.Errorf("session %s: %v, want it to exist: %t", id, err, exists)
		}
	}
	if ids, err := store.DeleteSessionsOf(t.Context(), "user-1"); err != nil || len(ids) != maxSessionsPerUser+1 {
		t.Fatalf("DeleteSessionsOf() = %q, %v", ids, err)
	}
	if _, err := store.Session(t.Context(), "session-11"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Session() after the user was signed out everywhere = %v", err)
	}
	if _, err := store.Session(t.Context(), "other"); err != nil {
		t.Errorf("Session() of someone else = %v", err)
	}
}

func TestRuns(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	run := Run{ID: "run-1", Title: "Restart photos", Actor: "alex", Status: RunRunning, StartedAt: start, Steps: []Step{{Title: "Restart", Status: StepRunning, Started: start.UTC()}, {Title: "Test", Status: StepPending}}, About: []Subject{{"WORKLOAD", "photos"}, {Kind: "NODE"}}, Differences: []Difference{{"photos", "2.4.0", "2.4.1"}, {Label: "New"}}}
	if err := store.AddRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if list, err := store.UnfinishedRuns(ctx); err != nil || len(list) != 1 || !reflect.DeepEqual(list[0], run) {
		t.Errorf("UnfinishedRuns() = %+v, %v; want %+v", list, err, run)
	}
	for i, text := range []string{"one", "two", "three"} {
		if err := store.AppendLines(ctx, run.ID, i, []Line{{Time: start, Level: LevelInfo, Text: text}}); err != nil {
			t.Fatal(err)
		}
	}
	if lines, err := store.Lines(ctx, run.ID, 1); err != nil || len(lines) != 2 || lines[0].Text != "two" || lines[1].Text != "three" {
		t.Errorf("Lines() after the first = %+v, %v", lines, err)
	}
	finished := start.Add(time.Second)
	run.Status, run.FinishedAt, run.Summary, run.Undo, run.Steps[0].Status, run.Steps[0].Took = RunSucceeded, &finished, "Done.", "{}", StepDone, time.Second
	if err := store.UpdateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Run(ctx, run.ID); err != nil || !reflect.DeepEqual(got, run) {
		t.Errorf("Run() = %+v, %v; want %+v", got, err, run)
	}
	if err := store.UpdateRun(ctx, Run{ID: "unknown", Status: RunFailed}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateRun() of an unknown run = %v", err)
	}
}

// TestEndedRuns checks what an agent that has just started knows about the runs before.
func TestEndedRuns(t *testing.T) {
	store, _ := open(t)
	add := func(id string, ended time.Duration, change func(*Run)) {
		at := start.Add(ended)
		run := Run{ID: id, Status: RunSucceeded, StartedAt: start, FinishedAt: &at}
		if change != nil {
			change(&run)
		}
		if err := store.AddRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
	}
	add("long", 5*time.Hour, nil) // It began first, and ended last.
	add("old", time.Hour, nil)
	add("first", 2*time.Hour, nil)
	add("of a playbook", 3*time.Hour, func(run *Run) { run.Parent = "first" })
	add("failed", 4*time.Hour, func(run *Run) { run.Status = RunFailed })
	add("in progress", 0, func(run *Run) { run.Status, run.FinishedAt = RunRunning, nil })
	for limit, want := range map[int][]string{10: {"first", "failed", "long"}, 2: {"failed", "long"}} {
		runs, err := store.EndedRuns(t.Context(), start.Add(2*time.Hour), limit)
		var ids []string
		for _, run := range runs {
			ids = append(ids, run.ID)
		}
		if err != nil || !slices.Equal(ids, want) {
			t.Errorf("EndedRuns(%d) = %q, %v; want %q", limit, ids, err, want)
		}
	}
}

func TestHistory(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	if err := store.AddRun(ctx, Run{ID: "run-1", Status: RunRunning, StartedAt: start, About: []Subject{{"WORKLOAD", "photos"}, {Kind: "NODE"}}}); err != nil {
		t.Fatal(err)
	}
	for _, record := range []AuditRecord{
		{Actor: "alex", Action: "session", Target: "Signed in"},
		{Actor: "alex", Action: ActionRunStart, Target: "Restart photos", RunID: "run-1"},
		{Actor: "alex", Action: ActionRunEnd, Target: "Restart photos", RunID: "run-1"},
		{Actor: "sam", Action: ActionRunStart, Target: "Restart budget", RunID: "gone"},
	} {
		record.Outcome = OutcomeSuccess
		if err := store.AppendAudit(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	titles := func(before int64, limit int, search string) string {
		t.Helper()
		events, err := store.History(ctx, HistoryQuery{Before: before, Limit: limit, Search: search})
		if err != nil {
			t.Fatal(err)
		}
		var list []string
		for _, event := range events {
			list = append(list, fmt.Sprintf("%d %s %s", event.Sequence, event.Target, event.RunID))
		}
		return strings.Join(list, ", ")
	}
	for about, want := range map[Subject]string{{"WORKLOAD", "photos"}: "2 Restart photos run-1", {"NODE", ""}: "2 Restart photos run-1", {"WORKLOAD", ""}: "", {"CONTAINER", "photos"}: ""} {
		events, err := store.History(ctx, HistoryQuery{Limit: 10, About: &about})
		var list []string
		for _, event := range events {
			list = append(list, fmt.Sprintf("%d %s %s", event.Sequence, event.Target, event.RunID))
		}
		if got := strings.Join(list, ", "); err != nil || got != want {
			t.Errorf("History() about %v = %q, %v; want %q", about, got, err, want)
		}
	}
	for _, test := range []struct {
		before int64
		limit  int
		search string
		want   string
	}{
		{0, 10, "", "4 Restart budget gone, 2 Restart photos run-1, 1 Signed in "},
		{4, 1, "", "2 Restart photos run-1"},
		{0, 10, "PHOTOS", "2 Restart photos run-1"},
		{0, 10, "sam", "4 Restart budget gone"},
	} {
		if got := titles(test.before, test.limit, test.search); got != test.want {
			t.Errorf("History(%d, %d, %q) = %q, want %q", test.before, test.limit, test.search, got, test.want)
		}
	}
}

// TestNothingNewFromBefore checks that the update recognizes runs that had found nothing.
func TestNothingNewFromBefore(t *testing.T) {
	store, path := open(t)
	ctx := t.Context()
	for id, run := range map[string]Run{
		"none":     {Kind: "scan", Summary: "There is nothing newer."},
		"found":    {Kind: "scan", Summary: "There is something newer: Photos 2.4.1."},
		"playbook": {Kind: "run_playbook", Summary: "doorbell had nothing to change."},
	} {
		run.ID, run.Status, run.StartedAt = id, RunSucceeded, start
		if err := store.AddRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.ExecContext(ctx, `DROP INDEX audit_events_by_time; DROP INDEX audit_events_by_actor; DROP INDEX runs_of_jobs_by_time; ALTER TABLE runs DROP COLUMN nothing_new; DELETE FROM schema_migrations WHERE version >= 7`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	for id, want := range map[string]bool{"none": true, "found": false, "playbook": true} {
		if run, err := again.Run(ctx, id); err != nil || run.NothingNew != want {
			t.Errorf("%s has found nothing new: %t, %v; want %t", id, run.NothingNew, err, want)
		}
	}
}

// TestJobRuns checks that the list of all jobs reads only the runs of the time that it shows.
func TestJobRuns(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	for id, run := range map[string]Run{
		"old":    {Job: "scan", StartedAt: start.Add(-time.Hour)},
		"second": {Job: "scan", StartedAt: start.Add(time.Hour), NothingNew: true},
		"first":  {Job: "backup", StartedAt: start},
		"other":  {StartedAt: start},
	} {
		run.ID, run.Status = id, RunSucceeded
		if err := store.AddRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := store.JobRuns(ctx, start)
	if err != nil || len(runs) != 2 || runs[0].ID != "first" || !runs[0].StartedAt.Equal(start) || runs[1].Job != "scan" || !runs[1].NothingNew {
		t.Errorf("JobRuns() = %+v, %v", runs, err)
	}
	var id, parent, unused int
	var plan string
	if err := store.db.QueryRowContext(ctx, "EXPLAIN QUERY PLAN "+jobRuns, 0).Scan(&id, &parent, &unused, &plan); err != nil || !strings.Contains(plan, "runs_of_jobs_by_time") {
		t.Errorf("the plan is %q, %v", plan, err)
	}
}

func TestHistoryByKind(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	for _, run := range []Run{
		{ID: "stop", Kind: "stop", Status: RunSucceeded},
		{ID: "failed", Kind: "scan", Job: "versions", Status: RunFailed},
		{ID: "quiet", Kind: "scan", Job: "versions", Status: RunSucceeded, NothingNew: true},
		{ID: "asked", Kind: "scan", Job: "versions", Status: RunSucceeded, NothingNew: true},
		{ID: "secret", Kind: "show_secret", Status: RunSucceeded},
		{ID: "key", Kind: "show_recovery_key", Status: RunSucceeded},
		{ID: "gone wrong", Kind: "show_secret", Status: RunFailed},
		{ID: "shell", Kind: "open_terminal", Status: RunRunning},
	} {
		run.StartedAt = start
		if err := store.AddRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	for i, record := range []AuditRecord{
		{Actor: "alex", Action: ActionSession, Target: "Signed in"},
		{Actor: "sam", Action: ActionAccess, Target: "photos", Outcome: OutcomeDenied},
		{Actor: "alex", Action: ActionRunStart, Target: "Stop", RunID: "stop"},
		{Actor: "alex", Action: ActionRunEnd, Target: "Stop", RunID: "stop"},
		{Actor: Scheduler, Action: ActionRunStart, Target: "Failed", RunID: "failed"},
		{Actor: Scheduler, Action: ActionRunStart, Target: "Quiet", RunID: "quiet"},
		{Actor: "alex", Action: ActionRunStart, Target: "Asked", RunID: "asked"},
		{Actor: "alex", Action: ActionRunStart, Target: "Secret", RunID: "secret"},
		{Actor: "alex", Action: ActionRunStart, Target: "Shell", RunID: "shell"},
		{Actor: "alex", Action: ActionTerminal, Target: "Used the terminal"},
		{Actor: "alex", Action: ActionRunStart, Target: "Forgotten", RunID: "gone"},
	} {
		record.Outcome, record.OccurredAt = cmp.Or(record.Outcome, OutcomeSuccess), start.Add(time.Duration(i)*time.Minute)
		if err := store.AppendAudit(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	for want, query := range map[string]HistoryQuery{
		"Forgotten, Stop":              {Kind: HistoryChange},
		"Asked, Quiet, Failed":         {Kind: HistoryJob},
		"photos, Signed in":            {Kind: HistorySignIn},
		"Secret":                       {Kind: HistorySecretRead},
		"Used the terminal, Shell":     {Kind: HistoryTerminal},
		"photos":                       {Actor: "sam"},
		"Forgotten, Used the terminal": {Since: start.Add(9 * time.Minute)},
		"Quiet, Failed":                {Actor: Scheduler, Kind: HistoryJob},
		"Asked, Failed":                {Kind: HistoryJob, OnlyNews: true},
	} {
		query.Limit = 20
		events, err := store.History(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		var titles []string
		for _, event := range events {
			titles = append(titles, event.Target)
			if query.Kind != "" && event.Kind != query.Kind {
				t.Errorf("%s has the kind %s, want %s", event.Target, event.Kind, query.Kind)
			}
		}
		if got := strings.Join(titles, ", "); got != want {
			t.Errorf("History(%+v) = %q, want %q", query, got, want)
		}
	}

	// The list of secret reads has the ones of this kind that have shown something.
	if reads, err := store.SecretReads(ctx, 10); err != nil || len(reads) != 2 || reads[0].ID != "key" || reads[1].ID != "secret" {
		t.Errorf("SecretReads() = %v, %v", reads, err)
	}

	marks, err := store.Marks(ctx, start, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, mark := range marks {
		got = append(got, fmt.Sprintf("%s %s %d", mark.Kind, mark.Outcome, mark.Count))
	}
	slices.Sort(got)
	want := []string{"change done 2", "job done 1", "job failed 1", "job nothing-new 1", "secret-read done 1", "sign-in done 1", "sign-in failed 1", "terminal done 1", "terminal running 1"}
	if !slices.Equal(got, want) {
		t.Errorf("Marks() = %q, want %q", got, want)
	}
	if marks, err := store.Marks(ctx, start.Add(time.Hour), time.Hour); err != nil || len(marks) != 0 {
		t.Errorf("Marks() of later = %v, %v", marks, err)
	}
	if actors, err := store.Actors(ctx); err != nil || !slices.Equal(actors, []string{"alex", "sam", Scheduler}) {
		t.Errorf("Actors() = %q, %v", actors, err)
	}
}

func TestDocuments(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	save := func(content string, removed bool, want int) {
		t.Helper()
		if version, err := store.SaveDocument(ctx, Document{Kind: "app", Name: "photos", Actor: "alex", Content: content, Removed: removed}); err != nil || version != want {
			t.Errorf("SaveDocument(%q) = %d, %v; want %d", content, version, err, want)
		}
	}
	save("one", false, 1)
	save("one", false, 1)
	save("two", false, 2)
	if document, err := store.Document(ctx, "app", "photos", 0); err != nil || document.Content != "two" {
		t.Errorf("latest = %+v, %v", document, err)
	}
	if document, err := store.Document(ctx, "app", "photos", 1); err != nil || document.Content != "one" {
		t.Errorf("version 1 = %+v, %v", document, err)
	}
	if list, err := store.Documents(ctx, "app"); err != nil || len(list) != 1 || list[0].Version != 2 {
		t.Errorf("Documents() = %+v, %v", list, err)
	}
	save("", true, 3)
	for number, want := range []string{"one", "two", ""} {
		version, err := scanDocument(store.db.QueryRowContext(ctx, `SELECT `+documentColumns+` FROM documents WHERE version = ?`, number+1).Scan)
		if err != nil {
			t.Fatal(err)
		}
		if document, err := store.DocumentAt(ctx, "app", "photos", version.CreatedAt); document.Content != want || errors.Is(err, ErrNotFound) != (want == "") {
			t.Errorf("at %s = %+v, %v", version.CreatedAt, document, err)
		}
		if number == 0 {
			if _, err := store.DocumentAt(ctx, "app", "photos", version.CreatedAt.Add(-time.Microsecond)); !errors.Is(err, ErrNotFound) {
				t.Errorf("before the first version = %v", err)
			}
		}
	}
	if _, err := store.Document(ctx, "app", "photos", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("Document() after its removal = %v", err)
	}
	if list, err := store.Documents(ctx, "app"); err != nil || len(list) != 0 {
		t.Errorf("Documents() after the removal = %+v, %v", list, err)
	}
	if list, err := store.Versions(ctx, "app", "photos", 10); err != nil || len(list) != 0 {
		t.Errorf("Versions() after the removal = %+v, %v", list, err)
	}
	save("three", false, 4)
	save("four", false, 5)
	if list, err := store.Versions(ctx, "app", "photos", 10); err != nil || len(list) != 2 || list[0].Version != 5 {
		t.Errorf("Versions() of the new life = %+v, %v", list, err)
	}
}

// TestFactsOfDocuments checks that what is known about a document is that of its version.
func TestFactsOfDocuments(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	fact := func(name string) string {
		t.Helper()
		value, err := OptionalFact[string](ctx, store, "seen", name)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	save := func(text string) error {
		return SaveWith(ctx, store, "Alex", "playbook", "release", text, func(version int) []Finding {
			return []Finding{{"seen", "release", fmt.Sprintf("%s %d", text, version)}}
		})
	}
	if err := save("one"); err != nil || fact("release") != "one 1" {
		t.Errorf("SaveWith() = %v, fact %q", err, fact("release"))
	}
	first, err := store.Document(ctx, "playbook", "release", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveFactOf(ctx, first, "seen", "looked"); err != nil || fact("release") != "looked" {
		t.Errorf("SaveFactOf() = %v, fact %q", err, fact("release"))
	}

	// It saves either both or nothing.
	if _, err := store.db.Exec("CREATE TRIGGER full BEFORE UPDATE ON facts BEGIN SELECT RAISE(ABORT, 'disk full'); END"); err != nil {
		t.Fatal(err)
	}
	if err := save("two"); err == nil {
		t.Error("SaveWith() works although the disk is full")
	}
	if _, err := store.db.Exec("DROP TRIGGER full"); err != nil {
		t.Fatal(err)
	}
	if text, version, err := Load[string](ctx, store, "playbook", "release"); err != nil || text != "one" || version != 1 || fact("release") != "looked" {
		t.Errorf("Load() = %q, %d, %v, fact %q", text, version, err, fact("release"))
	}

	// Who has looked at an older version comes too late.
	if err := errors.Join(save("two"), store.SaveFactOf(ctx, first, "seen", "late")); err != nil || fact("release") != "two 2" {
		t.Errorf("fact = %q, %v", fact("release"), err)
	}
	second, err := store.Document(ctx, "playbook", "release", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(Remove(ctx, store, "Alex", "playbook", "release"), store.SaveFactOf(ctx, second, "seen", "late")); err != nil || fact("release") != "two 2" {
		t.Errorf("fact of a removed document = %q, %v", fact("release"), err)
	}
}

func TestAuditChain(t *testing.T) {
	store, _ := open(t)
	if count, err := store.VerifyAudit(t.Context()); count != 0 || err != nil {
		t.Errorf("empty chain: VerifyAudit() = %d, %v", count, err)
	}

	// Concurrent writers must not fork the chain.
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if err := store.AppendAudit(t.Context(), AuditRecord{Actor: fmt.Sprintf("user-%d", i), Action: "session.login", Outcome: OutcomeSuccess}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if count, err := store.VerifyAudit(t.Context()); count != 20 || err != nil {
		t.Errorf("VerifyAudit() = %d, %v; want 20 events", count, err)
	}
}

func TestAuditEventsAreAppendOnly(t *testing.T) {
	for _, statement := range []string{`UPDATE audit_events SET actor = 'sam' WHERE sequence = 2`, `DELETE FROM audit_events WHERE sequence = 2`} {
		store, _ := open(t)
		for range 3 {
			if err := store.AppendAudit(t.Context(), AuditRecord{Actor: "alex", Outcome: OutcomeSuccess}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := store.db.Exec(statement); err == nil {
			t.Errorf("%s succeeded", statement)
		}
		// Someone with access to the file can drop the triggers, but not hide the change.
		if _, err := store.db.Exec(`DROP TRIGGER audit_events_no_update; DROP TRIGGER audit_events_no_delete; ` + statement); err != nil {
			t.Fatal(err)
		}
		if _, err := store.VerifyAudit(t.Context()); err == nil {
			t.Errorf("VerifyAudit() did not notice: %s", statement)
		}
	}
}

func TestAuditIgnoresCancellation(t *testing.T) {
	store, _ := open(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := store.AppendAudit(ctx, AuditRecord{Actor: "sam", Action: "access.denied", Outcome: OutcomeDenied}); err != nil {
		t.Errorf("AppendAudit() for a client that left = %v", err)
	}
	if events, err := store.History(t.Context(), HistoryQuery{Limit: 1, Search: ""}); err != nil || len(events) != 1 {
		t.Errorf("History() = %v, %v; want one event", events, err)
	}
}

func TestAuditTextIsBounded(t *testing.T) {
	store, _ := open(t)
	for target, want := range map[string]string{
		"/api":                     "/api",
		"/a\xff\xfeb":              "/a?b",
		strings.Repeat("a", 1<<20): strings.Repeat("a", maxAuditText-3) + "…",
		strings.Repeat("é", 1000):  strings.Repeat("é", (maxAuditText-3)/2) + "…",
	} {
		if err := store.AppendAudit(t.Context(), AuditRecord{Target: target, Outcome: OutcomeDenied}); err != nil {
			t.Fatal(err)
		}
		events, err := store.History(t.Context(), HistoryQuery{Limit: 1, Search: ""})
		if err != nil || events[0].Target != want {
			t.Errorf("target %.20q was recorded as %.20q (%d bytes), %v", target, events[0].Target, len(events[0].Target), err)
		}
	}
	if _, err := store.VerifyAudit(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestActorContainsSubject(t *testing.T) {
	for want, identity := range map[string]User{
		"user-1":                               {Subject: "user-1"},
		"Alex Example (user-1)":                {Subject: "user-1", Name: "Alex Example", Email: "alex@example.com"},
		"root":                                 {Subject: "root", Name: "root"},
		strings.Repeat("ä", 100) + " (user-2)": {Subject: "user-2", Name: strings.Repeat("ä", 600)},
	} {
		if got := identity.Actor(); got != want {
			t.Errorf("Actor() = %q, want %q", got, want)
		}
	}
}

// TestImport brings the documents and the history of one node to another one.
func TestImport(t *testing.T) {
	old, _ := open(t)
	store, _ := open(t)
	ctx := t.Context()
	for name, s := range map[string]*Store{"old": old, "new": store} {
		_, err := s.SaveDocument(ctx, Document{Kind: "app", Name: name, Actor: "alex", Content: name})
		if err := errors.Join(err,
			s.AddRun(ctx, Run{ID: "run-" + name, Status: RunSucceeded, StartedAt: start, Recovery: "{}"}), s.AddRun(ctx, Run{ID: "open-" + name, Status: RunRunning, StartedAt: start}),
			s.SaveCrashes(ctx, "run-"+name, []Crash{{Container: name}}), s.SaveCrashes(ctx, "open-"+name, []Crash{{Container: name}}),
			s.AppendAudit(ctx, AuditRecord{Actor: name, Action: "one", Outcome: OutcomeSuccess}), s.AppendAudit(ctx, AuditRecord{Actor: name, Action: "two", Outcome: OutcomeSuccess}),
		); err != nil {
			t.Fatal(err)
		}
	}
	for s, app := range map[*Store]string{old: "wiki", store: "photos"} {
		if _, err := s.BeginEmail(ctx, app, 1, 0, start); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.EndEmails(ctx, "interrupted"); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckAudit(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "copy.db")
	if err := old.CopyTo(ctx, path); err != nil {
		t.Fatal(err)
	}
	if err := store.Import(ctx, path); err != nil {
		t.Fatal(err)
	}
	if list, err := store.Documents(ctx, "app"); err != nil || len(list) != 1 || list[0].Name != "old" {
		t.Errorf("Documents() = %+v, %v", list, err)
	}
	for id, want := range map[string]bool{"run-old": true, "run-new": true, "open-new": true, "open-old": false} {
		if _, err := store.Run(ctx, id); (err == nil) != want {
			t.Errorf("Run(%s) = %v", id, err)
		}
		if crashes, err := store.Crashes(ctx, id); err != nil || (len(crashes) == 1) != want {
			t.Errorf("Crashes(%s) = %+v, %v", id, crashes, err)
		}
	}
	if emails, err := store.LastEmails(ctx); err != nil || len(emails) != 2 {
		t.Errorf("LastEmails() = %+v, %v", emails, err)
	}
	// What the other node had to repair is not on this one.
	if runs, err := store.RunsToRecover(ctx); err != nil || len(runs) != 1 || runs[0].ID != "run-new" {
		t.Errorf("RunsToRecover() = %+v, %v", runs, err)
	}
	if err := store.CheckAudit(ctx); err != nil {
		t.Errorf("CheckAudit() = %v", err)
	}
	if count, err := store.VerifyAudit(ctx); err != nil || count != 4 {
		t.Errorf("VerifyAudit() = %d, %v", count, err)
	}
	if _, err := store.db.Exec(`DELETE FROM audit_events`); err == nil {
		t.Error("the history is not protected any more")
	}
	// Import names every table of the database, except for facts, and for users with their sessions and devices, which begin anew.
	tables, err := query(ctx, store.db, scanID,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if want := []string{"audit_events", "crashes", "devices", "documents", "emails", "facts", "provider_sessions", "run_lines", "runs", "schema_migrations", "sessions", "strangers", "users"}; err != nil || !slices.Equal(tables, want) {
		t.Errorf("tables = %q, %v; does Import() bring them all?", tables, err)
	}
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Import(ctx, path); err == nil {
		t.Error("Import() accepts a damaged copy")
	}
}
