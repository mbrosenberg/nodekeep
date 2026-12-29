package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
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
	if _, err := store.Runs.Add(t.Context(), runs.Run{Kind: "backup", Status: runs.StatusSucceeded, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	again, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if list, err := again.Runs.List(t.Context(), RunFilter{Limit: 10}); err != nil || len(list) != 1 {
		t.Errorf("runs after reopening = %v, %v; want one run", list, err)
	}

	if _, err := again.db.Exec(`INSERT INTO schema_migrations VALUES (999, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), path); err == nil {
		t.Error("Open() accepted a database with a newer schema")
	}
}

func TestSessions(t *testing.T) {
	store, _ := open(t)
	want := Session{
		ID: "a", CreatedAt: start, LastSeenAt: start, ExpiresAt: start.Add(time.Hour),
		Identity: Identity{Subject: "1", DisplayName: "Alex", Email: "alex@example.com", Groups: []string{"nodekeep-admins"}, Method: "oidc", Passkey: true, AuthenticatedAt: start},
	}
	if err := store.CreateSession(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Session(t.Context(), "a"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Session() = %+v, %v; want %+v", got, err, want)
	}

	want.Identity = Identity{Subject: "2", DisplayName: "Sam", Groups: []string{}, Method: "demo", AuthenticatedAt: start}
	want.LastSeenAt = start.Add(time.Minute)
	if err := errors.Join(store.SetSessionIdentity(t.Context(), "a", want.Identity), store.TouchSession(t.Context(), "a", want.LastSeenAt)); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Session(t.Context(), "a"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Session() after update = %+v, %v; want %+v", got, err, want)
	}

	stepUp := start.Add(2 * time.Minute)
	if err := store.SetSessionStepUp(t.Context(), "a", "1", stepUp); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetSessionStepUp() for another user = %v, want ErrNotFound", err)
	}
	if err := store.SetSessionStepUp(t.Context(), "a", "2", stepUp); err != nil {
		t.Error(err)
	}
	if got, err := store.Session(t.Context(), "a"); err != nil || !got.StepUpAt.Equal(stepUp) {
		t.Errorf("step-up = %v, %v; want %v", got.StepUpAt, err, stepUp)
	}
	if err := store.SetSessionIdentity(t.Context(), "a", want.Identity); err != nil {
		t.Error(err)
	}
	if got, err := store.Session(t.Context(), "a"); err != nil || !got.StepUpAt.IsZero() {
		t.Errorf("step-up after a change of the user = %v, %v; want none", got.StepUpAt, err)
	}

	if err := store.DeleteSession(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Session(t.Context(), "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Session() after deletion = %v, want ErrNotFound", err)
	}
	if err := store.SetSessionIdentity(t.Context(), "a", want.Identity); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetSessionIdentity() after deletion = %v, want ErrNotFound", err)
	}
}

func TestPruneSessions(t *testing.T) {
	store, _ := open(t)
	for id, times := range map[string][2]time.Duration{ // last seen, expiry
		"expired": {0, -time.Minute},
		"idle":    {-2 * time.Hour, time.Hour},
		"oldest":  {-3 * time.Minute, time.Hour},
		"older":   {-2 * time.Minute, time.Hour},
		"recent":  {-time.Minute, time.Hour},
	} {
		if err := store.CreateSession(t.Context(), Session{ID: id, LastSeenAt: start.Add(times[0]), ExpiresAt: start.Add(times[1])}); err != nil {
			t.Fatal(err)
		}
	}
	// The expired session is the most recently used one, so it counts for keep.
	if err := store.PruneSessions(t.Context(), start, start.Add(-time.Hour), 3); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"expired": false, "idle": false, "oldest": false, "older": true, "recent": true} {
		if _, err := store.Session(t.Context(), id); (err == nil) != want {
			t.Errorf("session %q kept = %t, want %t", id, err == nil, want)
		}
	}
}

// TestUpgradeKeepsRuns applies the later migrations to a database of the first
// version that is in use.
func TestUpgradeKeepsRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := migrationFiles.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT;` + string(first) + `
		INSERT INTO schema_migrations VALUES (1, 0);
		INSERT INTO runs (kind, title, status, initiator, started_at, finished_at, summary) VALUES ('backup', 'Nightly', 'succeeded', 'system', 1000000, 2000000, 'done');`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	list, err := store.Runs.List(t.Context(), RunFilter{Limit: 10})
	finished := time.Unix(2, 0).UTC()
	want := []runs.Run{{ID: "1", Kind: "backup", Title: "Nightly", Actor: "system", Status: runs.StatusSucceeded, StartedAt: time.Unix(1, 0).UTC(), FinishedAt: &finished, Summary: "done"}}
	if err != nil || !reflect.DeepEqual(list, want) {
		t.Errorf("runs after the upgrade = %+v, %v; want %+v", list, err, want)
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
	events, err := store.AuditEvents(t.Context(), 5)
	if err != nil || len(events) != 5 || events[0].Sequence != 20 {
		t.Fatalf("AuditEvents() = %+v, %v", events, err)
	}
	if err := VerifyAuditEvents(events); err != nil {
		t.Errorf("VerifyAuditEvents() = %v", err)
	}
	events[2].Actor = "someone else"
	if err := VerifyAuditEvents(events); err == nil || !strings.Contains(err.Error(), "event 18 was altered") {
		t.Errorf("VerifyAuditEvents() = %v, want event 18 altered", err)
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
	if events, err := store.AuditEvents(t.Context(), 1); err != nil || len(events) != 1 {
		t.Errorf("AuditEvents() = %v, %v; want one event", events, err)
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
		events, err := store.AuditEvents(t.Context(), 1)
		if err != nil || events[0].Target != want {
			t.Errorf("target %.20q was recorded as %.20q (%d bytes), %v", target, events[0].Target, len(events[0].Target), err)
		}
	}
	if _, err := store.VerifyAudit(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestActorContainsSubject(t *testing.T) {
	for want, identity := range map[string]Identity{
		"user-1":                    {Subject: "user-1"},
		"alex@example.com (user-1)": {Subject: "user-1", Email: "alex@example.com"},
		"user-2":                    {Subject: "user-2", Email: strings.Repeat("a", 600)},
	} {
		if got := identity.Actor(); got != want {
			t.Errorf("Actor() = %q, want %q", got, want)
		}
	}
}
