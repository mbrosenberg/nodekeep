package demo

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

func TestIdentitiesMapToTheirRoles(t *testing.T) {
	mapper := rbac.Mapper{AdminGroup: rbac.DefaultAdminGroup}
	for role, name := range map[rbac.Role]string{rbac.Admin: "Alex", rbac.Member: "Sam"} {
		identity := Identity(role)
		if got := mapper.RoleFor(identity.Groups); got != role || identity.DisplayName != name {
			t.Errorf("identity for %s = %+v with role %s", role, identity, got)
		}
	}
}

func TestSourceMatchesLauncher(t *testing.T) {
	source := NewSource()
	list, err := source.Containers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for id, status := range Launcher().Statuses(list) {
		want := launcher.StatusRunning
		if id == "docs" {
			want = launcher.StatusStopped
		}
		if status != want {
			t.Errorf("%s is %s, want %s", id, status, want)
		}
	}
	for _, container := range list.Containers {
		lines, err := source.Logs(t.Context(), container.ID, 20)
		if err != nil || len(lines) != 20 {
			t.Errorf("Logs(%s) = %d lines, %v", container.Name, len(lines), err)
		}
	}
	if _, err := source.Logs(t.Context(), "ffffffffffff", 1); !errors.Is(err, telemetry.ErrNotFound) {
		t.Errorf("Logs() of an unknown container = %v, want ErrNotFound", err)
	}
}

func TestSeed(t *testing.T) {
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Seed(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if count, err := db.VerifyAudit(t.Context()); err != nil || count == 0 {
		t.Errorf("VerifyAudit() = %d, %v", count, err)
	}
	list, err := db.Runs.List(t.Context(), store.RunFilter{Limit: 100})
	if err != nil || len(list) != len(history) {
		t.Fatalf("%d runs, %v; want %d", len(list), err, len(history))
	}
	for _, run := range list {
		if lines, err := db.Runs.Logs(t.Context(), run.ID, 0); err != nil || len(lines) == 0 {
			t.Errorf("%s has %d log lines, %v", run.Title, len(lines), err)
		}
	}
}

// finished waits until a simulated run has ended.
func finished(t *testing.T, source *Source, run runs.Run, err error) runs.Run {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute)
	if run, err = source.Run(t.Context(), run.ID); err != nil || run.Status != runs.StatusSucceeded {
		t.Errorf("run = %+v, %v; want success", run, err)
	}
	if lines, err := source.RunLogs(t.Context(), run.ID, 0); err != nil || len(lines) == 0 {
		t.Errorf("the run has %d log lines, %v", len(lines), err)
	}
	return run
}

func TestApplyRemovesDrift(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		drift := func() (drifted []string) {
			t.Helper()
			list, err := source.Stacks(t.Context())
			if err != nil || len(list.Stacks) != 10 {
				t.Fatalf("Stacks() = %+v, %v; want 10 stacks", list, err)
			}
			if !slices.IsSortedFunc(list.Stacks, func(a, b telemetry.Stack) int { return strings.Compare(a.Name, b.Name) }) {
				t.Errorf("the stacks are not sorted by name")
			}
			for _, stack := range list.Stacks {
				if *stack.Drift != telemetry.DriftInSync {
					drifted = append(drifted, stack.Name+" "+*stack.Drift)
				}
			}
			git, err := source.Git(t.Context())
			if err != nil || *git.DriftCount != len(drifted) || git.StackCount != 10 || git.Repository != "nodekeep-config" || git.Branch != "main" {
				t.Errorf("Git() = %+v, %v; want %d drifted stacks", git, err, len(drifted))
			}
			return drifted
		}
		if got := drift(); !slices.Equal(got, []string{"docs drifted"}) {
			t.Errorf("drift at the start = %q", got)
		}
		diff, err := source.StackDiff(t.Context(), "docs")
		if err != nil {
			t.Fatal(err)
		}
		var changed []string
		for _, field := range diff.Services[0].Fields {
			if field.Changed {
				changed = append(changed, field.Field)
			}
		}
		if want := []string{telemetry.FieldImage, telemetry.FieldMemoryLimit}; !slices.Equal(changed, want) || diff.Stack.ChangeCount != 2 {
			t.Errorf("changed fields = %q, want %q", changed, want)
		}

		var conflict *telemetry.ConflictError
		if _, err := source.StartApply(t.Context(), "docs", previousSHA, "alex"); !errors.As(err, &conflict) {
			t.Errorf("apply of another commit = %v, want a conflict", err)
		}
		if _, err := source.StartApply(t.Context(), "unknown", "", "alex"); !errors.Is(err, telemetry.ErrNoStack) {
			t.Errorf("apply of an unknown stack = %v, want ErrNoStack", err)
		}
		run, err := source.StartApply(t.Context(), "docs", diff.CommitSHA, "alex")
		if _, again := source.StartApply(t.Context(), "docs", "", "alex"); !errors.As(again, &conflict) {
			t.Errorf("second apply = %v, want a conflict", again)
		}
		finished(t, source, run, err)
		if got := drift(); len(got) != 0 {
			t.Errorf("drift after the apply = %q", got)
		}
		list, err := source.Containers(t.Context())
		if err != nil || Launcher().Statuses(list)["docs"] != launcher.StatusRunning {
			t.Errorf("docs does not run after the apply: %v", err)
		}
		run, err = source.StartApply(t.Context(), "docs", "", "alex")
		finished(t, source, run, err)
	})
}

func TestSyncAndRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		before, _ := source.Git(t.Context())
		run, err := source.StartSync(t.Context(), "alex")
		if during, _ := source.Git(t.Context()); during.SyncState != telemetry.SyncSyncing {
			t.Errorf("state during a sync = %s", during.SyncState)
		}
		finished(t, source, run, err)
		if after, _ := source.Git(t.Context()); after.SyncState != telemetry.SyncSynced || !after.SyncedAt.After(*before.SyncedAt) {
			t.Errorf("state after a sync = %+v", after)
		}

		list, _ := source.Containers(t.Context())
		container := list.Containers[0]
		run, err = source.StartRestart(t.Context(), container.ID, "alex")
		if run = finished(t, source, run, err); run.Target != container.Name {
			t.Errorf("target = %s, want %s", run.Target, container.Name)
		}
		list, _ = source.Containers(t.Context())
		if got := list.Containers[0]; got.ID != container.ID || !strings.Contains(got.Status, "seconds") {
			t.Errorf("container after the restart = %+v", got)
		}
		if _, err := source.StartRestart(t.Context(), "ffffffffffff", "alex"); !errors.Is(err, telemetry.ErrNotFound) {
			t.Errorf("restart of an unknown container = %v, want ErrNotFound", err)
		}
	})
}

func TestSecretsMatchStacks(t *testing.T) {
	source := NewSource()
	list, err := source.Secrets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, secret := range list.Secrets {
		paths = append(paths, secret.Path)
		if err := (secrets.Path{Scope: secret.Scope, Target: secret.Target, Topic: secret.Topic}).Check(); err != nil {
			t.Errorf("%s: %v", secret.Path, err)
		}
		// The containers of the stack must know the keys.
		for _, stack := range secret.ReferencedBy {
			for _, key := range secret.Keys {
				if source.find(func(c *container) bool { return c.stack == stack && slices.Contains(c.env, key) }) == nil {
					t.Errorf("no container of %s uses %s of %s", stack, key, secret.Path)
				}
			}
		}
	}
	want := []string{
		"secret/apps/budget/db", "secret/apps/docs/oidc", "secret/apps/photos/db", "secret/apps/recipes/oidc",
		"secret/platform/pocket-id/encryption", "secret/platform/traefik/cloudflare",
	}
	if !slices.Equal(paths, want) {
		t.Errorf("secrets = %q, want %q", paths, want)
	}
}

func TestSecretChanges(t *testing.T) {
	source, path := NewSource(), secrets.Path{Scope: "apps", Target: "notes", Topic: "smtp"}
	count := func() int {
		status, err := source.SecretsStatus(t.Context())
		if err != nil || !status.Configured || !status.Reachable || !status.Initialized || status.Sealed || status.Version != "2.7.4" || status.Mount != "secret" {
			t.Errorf("SecretsStatus() = %+v, %v", status, err)
		}
		return *status.SecretCount
	}
	if got := count(); got != 6 {
		t.Errorf("%d secrets at the start, want 6", got)
	}
	values, zero := map[string]string{"SMTP_USER": "a", "SMTP_PASSWORD": "b"}, 0
	created, err := source.PutSecret(t.Context(), path, values, &zero, "alex")
	if err != nil || created.Version != 1 || !slices.Equal(created.Keys, []string{"SMTP_PASSWORD", "SMTP_USER"}) || created.ReferencedBy == nil || count() != 7 {
		t.Errorf("PutSecret() = %+v, %v", created, err)
	}
	var conflict *telemetry.ConflictError
	if _, err := source.PutSecret(t.Context(), path, values, &zero, "alex"); !errors.As(err, &conflict) {
		t.Errorf("creating it again = %v, want a conflict", err)
	}
	if updated, err := source.PutSecret(t.Context(), path, values, nil, "alex"); err != nil || updated.Version != 2 {
		t.Errorf("update = %+v, %v", updated, err)
	}
	if err := source.DeleteSecret(t.Context(), path, "alex"); err != nil || count() != 6 {
		t.Errorf("DeleteSecret() = %v", err)
	}
	if err := source.DeleteSecret(t.Context(), path, "alex"); !errors.Is(err, telemetry.ErrNoSecret) {
		t.Errorf("deleting it again = %v, want ErrNoSecret", err)
	}
}

func TestBaseline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		state := func() telemetry.Baseline {
			t.Helper()
			baseline, err := source.Baseline(t.Context())
			if err != nil || len(baseline.Controls) != 10 {
				t.Fatalf("Baseline() = %+v, %v", baseline, err)
			}
			return baseline
		}
		drifted := func(baseline telemetry.Baseline) (names []string) {
			for _, control := range baseline.Controls {
				if control.Status != telemetry.BaselinePass {
					names = append(names, control.Name+" "+control.Status)
				}
			}
			return names
		}
		before, want := state(), []string{"Docker daemon log rotation drifted"}
		if got := drifted(before); before.Status != telemetry.BaselineDrifted || !slices.Equal(got, want) {
			t.Errorf("status = %s, %q, want %q", before.Status, got, want)
		}

		run, err := source.StartBaselineCheck(t.Context(), "alex@example.com")
		if run = finished(t, source, run, err); run.Summary != "9 of 10 controls pass, 1 drifted" {
			t.Errorf("run = %+v", run)
		}
		if checked := state(); !slices.Equal(drifted(checked), want) || !checked.LastCheckedAt.After(*before.LastCheckedAt) || checked.LastResult.Applied || checked.LastResult.AgentRunID != run.ID {
			t.Errorf("Baseline() after a check = %+v", checked)
		}

		run, err = source.StartBaselineApply(t.Context(), "alex@example.com")
		if run = finished(t, source, run, err); run.Summary != "10 of 10 controls pass" {
			t.Errorf("run = %+v", run)
		}
		if applied := state(); applied.Status != telemetry.BaselinePass || !applied.LastResult.Applied || !applied.LastCheckedAt.Equal(applied.LastResult.FinishedAt) {
			t.Errorf("Baseline() after an apply = %+v", applied)
		}
	})
}

// TestBaselineMatchesPlaybook checks that the demo shows the controls that the
// baseline in this repository has.
func TestBaselineMatchesPlaybook(t *testing.T) {
	content, err := os.ReadFile("../../../deploy/ansible/controls.yml")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Controls []struct{ ID, Name, Category string }
	}
	if err := yaml.Unmarshal(content, &list); err != nil {
		t.Fatal(err)
	}
	var got, want []string
	for _, control := range list.Controls {
		want = append(want, control.ID+", "+control.Name+", "+control.Category)
	}
	for _, control := range baselineControls {
		got = append(got, control.id+", "+control.name+", "+control.category)
	}
	if !slices.Equal(got, want) {
		t.Errorf("controls of the demo = %q, want %q", got, want)
	}
}

func TestMaintenance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		for i := range vulnerabilities {
			if target := vulnerabilities[i].Target; target != telemetry.HostTarget && !slices.Contains(images(containers), target) {
				t.Errorf("no container uses the image %s", target)
			}
		}
		posture, err := source.Posture(t.Context())
		if err != nil || posture.LastScan.Counts != (telemetry.SeverityCounts{High: 2, Medium: 6, Low: 1}) || *posture.Certificate.DaysRemaining != 61 {
			t.Errorf("Posture() = %+v, %v", posture, err)
		}

		run, err := source.StartScan(t.Context(), telemetry.ScanFilter{}, "alex@example.com")
		run = finished(t, source, run, err)
		if posture, err := source.Posture(t.Context()); err != nil || posture.LastScan.AgentRunID != run.ID || posture.LastScan.TargetCount != 11 {
			t.Errorf("Posture() after a scan = %+v, %v", posture.LastScan, err)
		}

		before, err := source.Backups(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		run, err = source.StartBackup(t.Context(), "alex@example.com")
		backup := finished(t, source, run, err)
		run, err = source.StartRestoreTest(t.Context(), "alex@example.com")
		test := finished(t, source, run, err)
		after, err := source.Backups(t.Context())
		if err != nil || after.SnapshotCount != before.SnapshotCount+1 || after.LastBackup.AgentRunID != backup.ID || after.LastRestoreTest.AgentRunID != test.ID ||
			after.LastRestoreTest.SnapshotID != after.Snapshots[0].ID || after.LastBackup.SnapshotID != after.Snapshots[0].ID {
			t.Errorf("Backups() = %+v, %v", after, err)
		}
		if !slices.IsSortedFunc(after.Snapshots, func(a, b telemetry.Snapshot) int { return b.CreatedAt.Compare(a.CreatedAt) }) {
			t.Error("the snapshots are not sorted")
		}

		if updates, err := source.Updates(t.Context()); err != nil || updates.SecurityCount != 3 || !updates.RebootRequired {
			t.Errorf("Updates() = %+v, %v", updates, err)
		}
		for _, summary := range []string{"Updated 3 packages; a reboot is required", "All packages are up to date; a reboot is required"} {
			run, err = source.StartUpdate(t.Context(), "alex@example.com")
			if run = finished(t, source, run, err); run.Summary != summary {
				t.Errorf("summary = %q, want %q", run.Summary, summary)
			}
		}
		if updates, err := source.Updates(t.Context()); err != nil || updates.TotalCount != 0 || updates.Updates == nil {
			t.Errorf("Updates() afterwards = %+v, %v", updates, err)
		}
	})
}
