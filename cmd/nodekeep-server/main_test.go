package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/store"
)

func TestVerifyAudit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodekeep.db")
	var out strings.Builder
	if err := verifyAudit(t.Context(), path, &out); err == nil {
		t.Error("verifyAudit() of a missing database succeeds")
	}

	// The server may be running, so the database stays open.
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for range 2 {
		if err := db.AppendAudit(t.Context(), store.AuditRecord{Actor: "alex", Action: "git.sync", Target: "git", Outcome: store.OutcomeSuccess}); err != nil {
			t.Fatal(err)
		}
	}
	if err := verifyAudit(t.Context(), path, &out); err != nil || out.String() != "The audit log is intact (2 events)\n" {
		t.Errorf("verifyAudit() = %q, %v", &out, err)
	}
}

func TestVerifyAuditNeedsNoOtherSettings(t *testing.T) {
	t.Setenv("NODEKEEP_VERIFY_AUDIT", "nonsense") // not a setting
	if cfg, err := parseConfig([]string{"--verify-audit"}); err != nil || !cfg.verifyAudit || cfg.database != defaultDatabase {
		t.Errorf("config = %+v, %v", cfg, err)
	}
}

// TestWatchAudit checks that a change to the audit log is noticed while the
// server runs, and not only when it starts.
func TestWatchAudit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodekeep.db")
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for range 3 {
		if err := db.AppendAudit(t.Context(), store.AuditRecord{Actor: "alex", Action: "git.sync", Target: "git", Outcome: store.OutcomeSuccess}); err != nil {
			t.Fatal(err)
		}
	}
	if !checkAudit(t.Context(), db) {
		t.Fatal("checkAudit() of an intact log reports a problem")
	}
	if check, ok := db.LastAuditCheck(); !ok || check.Err != nil || check.Events != 3 {
		t.Fatalf("LastAuditCheck() = %+v, %t", check, ok)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchAudit(ctx, db, 10*time.Millisecond)
	}()

	// Someone with access to the file removes the latest event.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`DROP TRIGGER audit_events_no_delete; DELETE FROM audit_events WHERE sequence = 3`); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		check, _ := db.LastAuditCheck()
		if check.Err != nil {
			if !strings.Contains(check.Err.Error(), "event 3 is gone") {
				t.Errorf("check = %v, want event 3 gone", check.Err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the missing event was not noticed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if checkAudit(t.Context(), db) {
		t.Error("checkAudit() of a log that was cut reports no problem")
	}
}
