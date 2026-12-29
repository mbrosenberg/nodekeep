package main

import (
	"path/filepath"
	"strings"
	"testing"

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
