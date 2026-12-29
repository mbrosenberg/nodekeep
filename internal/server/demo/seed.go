package demo

import (
	"context"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/operations"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// pastRun is a run in the synthetic history.
type pastRun struct {
	kind, title, target, status, commit, summary string
	ago, took                                    time.Duration
	log                                          []string
}

// Commits that exist only in the history.
const (
	photosSHA  = "2f90c6ab41e7d8350c9be1f7a4d26385e0b7c91a"
	recipesSHA = "e15b7d02c38f4a96b0d1e7725c4f9a80d3b6e214"
)

var history = []pastRun{
	{
		kind: runs.KindGitSync, title: "Sync configuration", target: "git", status: runs.StatusSucceeded, commit: photosSHA,
		summary: "Updated to 2f90c6a with 1 commit", ago: 50 * time.Hour, took: 3 * time.Second,
		log: []string{"Fetching main from nodekeep-config", "New commit 2f90c6a Update Photos to 2.4.1", "Current commit is now 2f90c6a"},
	},
	{
		kind: runs.KindStackApply, title: "Apply photos", target: "photos", status: runs.StatusSucceeded, commit: photosSHA,
		summary: "In sync with 2f90c6a, 2 of 2 containers running", ago: 49 * time.Hour, took: 48 * time.Second,
		log: []string{
			"Applying photos at commit 2f90c6a", "Image demo/photos:2.4.1 Pulling", "Image demo/photos:2.4.1 Pulled",
			"Container photos-web Recreated", "Container photos-worker Recreated", "Container photos-web Started",
			"Container photos-worker Started", "All services match the configuration",
		},
	},
	{
		kind: runs.KindGitSync, title: "Sync configuration", target: "git", status: runs.StatusFailed,
		summary: "fatal: unable to access the remote: connection timed out", ago: 31 * time.Hour, took: 2 * time.Minute,
		log: []string{"Fetching main from nodekeep-config"},
	},
	{
		kind: runs.KindStackApply, title: "Apply recipes", target: "recipes", status: runs.StatusFailed, commit: recipesSHA,
		summary: "manifest for demo/recipes:0.9.7 not found", ago: 29 * time.Hour, took: 6 * time.Second,
		log: []string{"Applying recipes at commit e15b7d0", "Image demo/recipes:0.9.7 Pulling"},
	},
	{
		kind: runs.KindGitSync, title: "Sync configuration", target: "git", status: runs.StatusSucceeded, commit: previousSHA,
		summary: "Updated to 7b21d9e with 1 commit", ago: 28 * time.Hour, took: 2 * time.Second,
		log: []string{"Fetching main from nodekeep-config", "New commit 7b21d9e Return Recipes to 0.9.6", "Current commit is now 7b21d9e"},
	},
	{
		kind: runs.KindBaselineApply, title: "Apply host baseline", target: runs.TargetHost, status: runs.StatusSucceeded,
		summary: baselineSummary(false), ago: baselineApplyAgo + baselineTook, took: baselineTook,
		log: playbookLog(true, false),
	},
	{
		kind: runs.KindSecurityScan, title: "Scan images for vulnerabilities", target: runs.TargetImages, status: runs.StatusSucceeded,
		summary: "Found 9 vulnerabilities in 11 images, 0 critical and 2 high", ago: scanAgo + 94*time.Second, took: 94 * time.Second,
		log: []string{"Scanning demo/budget:1.4.2 (1 of 11)", "Scanning demo/docs:1.8.0 (3 of 11)", "Scanning demo/photos:2.4.1 (7 of 11)", "demo/photos:2.4.1: 0 critical, 1 high, 0 medium, 0 low", "Scanning host (11 of 11)"},
	},
	{
		kind: runs.KindBackup, title: "Back up the host", target: runs.TargetBackups, status: runs.StatusSucceeded,
		summary: "Backed up 1284 files with 2.1 GiB, 24.8 MiB new", ago: backupAgo + 52*time.Second, took: 52 * time.Second,
		log: []string{"Backing up /srv/stacks to rest:https://backup.example.net/node", "61% done", "100% done"},
	},
	{
		kind: runs.KindRestoreTest, title: "Test a restore", target: runs.TargetBackups, status: runs.StatusSucceeded,
		summary: "Restored and verified 1284 files", ago: testAgo + testTook, took: testTook,
		log: []string{"Restoring the latest snapshot with 2.1 GiB to a temporary directory", "100% done", "Verified the content of 1284 files", "Deleted the restored files"},
	},
	{
		kind: runs.KindContainerRestart, title: "Restart docs-web", target: "docs-web", status: runs.StatusSucceeded,
		summary: "Restarted docs-web", ago: 3 * time.Hour, took: 4 * time.Second,
		log: []string{"Restarting docs-web", "The engine has started docs-web again"},
	},
	{
		kind: runs.KindBaselineCheck, title: "Check host baseline", target: runs.TargetHost, status: runs.StatusSucceeded,
		summary: baselineSummary(true), ago: baselineCheckAgo + baselineTook, took: baselineTook,
		log: playbookLog(false, true),
	},
	{
		kind: runs.KindGitSync, title: "Sync configuration", target: "git", status: runs.StatusSucceeded, commit: headSHA,
		summary: "Updated to c4e8a17 with 1 commit", ago: 14 * time.Minute, took: 2 * time.Second,
		log: []string{"Fetching main from nodekeep-config", "New commit c4e8a17 Update Docs to 1.8.1 and raise its memory limit", "Current commit is now c4e8a17"},
	},
}

// Seed fills an empty store with synthetic history.
func Seed(ctx context.Context, db *store.Store) error {
	now := time.Now()
	admin, member := Identity(rbac.Admin).Actor(), Identity(rbac.Member).Actor()
	audit := func(ago time.Duration, actor, action, target, outcome, detail string) error {
		return db.AppendAudit(ctx, store.AuditRecord{OccurredAt: now.Add(-ago), Actor: actor, Action: action, Target: target, Outcome: outcome, Detail: detail})
	}

	if err := audit(50*time.Hour+5*time.Minute, admin, "session.login", "nodekeep", store.OutcomeSuccess, "signed in with a passkey"); err != nil {
		return err
	}
	for _, past := range history {
		// Someone without permission tried in between.
		if past.target == "recipes" {
			if err := audit(30*time.Hour, member, "session.login", "nodekeep", store.OutcomeSuccess, "signed in with a passkey"); err != nil {
				return err
			}
			if err := audit(30*time.Hour-time.Minute, member, "access.denied", "/api/v1/admin/host", store.OutcomeDenied, "requires the admin role"); err != nil {
				return err
			}
		}
		if err := past.add(ctx, db, now, admin); err != nil {
			return err
		}
	}
	// The host agent knows only the last run, which was a check.
	applied := now.Add(-baselineApplyAgo).UTC().Truncate(time.Second)
	return db.SaveBaseline(ctx, store.BaselineResult{FinishedAt: applied, Status: telemetry.OutcomeSucceeded, CheckedAt: &applied, AppliedAt: &applied})
}

func (p pastRun) add(ctx context.Context, db *store.Store, now time.Time, actor string) error {
	started := now.Add(-p.ago)
	finished := started.Add(p.took)
	run, err := db.Runs.Add(ctx, runs.Run{
		Kind: p.kind, Title: p.title, Target: p.target, Actor: actor, Status: p.status,
		StartedAt: started, FinishedAt: &finished, Summary: p.summary, CommitSHA: p.commit,
	})
	if err != nil {
		return err
	}
	lines := make([]runs.LogLine, 0, len(p.log)+1)
	for i, message := range p.log {
		at := started.Add(p.took * time.Duration(i) / time.Duration(len(p.log)))
		lines = append(lines, runs.LogLine{Sequence: i + 1, Timestamp: at, Level: runs.LevelInfo, Message: message})
	}
	if p.status == runs.StatusFailed {
		lines = append(lines, runs.LogLine{Sequence: len(lines) + 1, Timestamp: finished, Level: runs.LevelError, Message: p.summary})
	}
	if err := db.Runs.AppendLogs(ctx, run.ID, lines); err != nil {
		return err
	}

	requested, ended := operations.RequestedEvent(run), operations.FinishedEvent(run)
	requested.OccurredAt, ended.OccurredAt = started, finished
	if err := db.AppendAudit(ctx, requested); err != nil {
		return err
	}
	return db.AppendAudit(ctx, ended)
}
