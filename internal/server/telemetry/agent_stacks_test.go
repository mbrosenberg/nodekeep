package telemetry

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// newGitSource returns a source whose agent has a repository with the stack
// budget.
func newGitSource(t *testing.T) *AgentSource {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "nodekeep-config")
	stack := filepath.Join(directory, "stacks", "budget")
	compose := "services:\n  web:\n    image: demo/budget:1.4.3\n    mem_limit: 128m\n"
	if err := errors.Join(os.MkdirAll(stack, 0o755), os.WriteFile(filepath.Join(stack, "compose.yaml"), []byte(compose), 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main"},
		{"add", "--all"},
		{"-c", "user.name=Alex", "-c", "user.email=alex@example.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "--message=Update Budget"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = directory
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	tracker := runs.NewTracker()
	config, err := gitops.New(gitops.Config{Directory: directory, Branch: "main", DockerCommand: "true"}, fakeEngine{}, tracker)
	if err != nil {
		t.Fatal(err)
	}
	return serve(t, agent.Options{Runs: tracker, GitOps: config})
}

func TestStacksOfAgent(t *testing.T) {
	source := newGitSource(t)
	git, err := source.Git(t.Context())
	if err != nil || git.SyncState != SyncNotSynced || git.Branch != "main" || git.Repository != "nodekeep-config" || git.Commit == nil || git.Commit.Message != "Update Budget" || git.Commit.Author != "Alex" || git.SyncedAt != nil || git.DriftCount == nil || *git.DriftCount != 1 {
		t.Fatalf("Git() = %+v, %v", git, err)
	}

	list, err := source.Stacks(t.Context())
	drifted := DriftDrifted
	want := Stack{
		Name: "budget", Path: "stacks/budget/compose.yaml", Drift: &drifted, Services: []string{"web"}, Images: []string{"demo/budget:1.4.3"},
		ChangeCount: 2, RunningContainers: 1, TotalContainers: 1, Scope: ScopeApp, Role: "app",
	}
	if err != nil || !list.DockerAvailable || list.CommitSHA != git.Commit.SHA || !reflect.DeepEqual(list.Stacks, []Stack{want}) {
		t.Errorf("Stacks() = %+v, %v; want %+v", list, err, want)
	}

	diff, err := source.StackDiff(t.Context(), "budget")
	wantFields := []FieldDiff{
		{FieldImage, true, []string{"demo/budget:1.4.3"}, []string{"demo/budget:1.4.2"}},
		{FieldPorts, false, []string{}, []string{}},
		{FieldMemoryLimit, true, []string{"128 MiB"}, []string{}},
		{FieldCPULimit, false, []string{}, []string{}},
		{FieldEnvKeys, false, []string{}, []string{}},
	}
	if err != nil || diff.CommitSHA != git.Commit.SHA || len(diff.Services) != 1 || diff.Services[0].State != ServiceDrifted || !reflect.DeepEqual(diff.Services[0].Fields, wantFields) {
		t.Errorf("StackDiff() = %+v, %v; want %+v", diff, err, wantFields)
	}
	if _, err := source.StackDiff(t.Context(), "photos"); !errors.Is(err, ErrNoStack) {
		t.Errorf("StackDiff() of an unknown stack = %v, want ErrNoStack", err)
	}
}

func TestRunsOfAgent(t *testing.T) {
	source := newGitSource(t)
	wait := func(run runs.Run, err error) (runs.Run, []runs.LogLine) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); run.Status == runs.StatusRunning && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if run, err = source.Run(t.Context(), run.ID); err != nil {
				t.Fatal(err)
			}
		}
		lines, err := source.RunLogs(t.Context(), run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		return run, lines
	}
	const actor = "alex@example.com (6f1d2c0e-user)"
	run, lines := wait(source.StartSync(t.Context(), actor))
	if run.Status != runs.StatusSucceeded || run.Actor != actor || run.CommitSHA == "" || run.FinishedAt == nil || len(lines) == 0 {
		t.Errorf("sync = %+v with log %+v", run, lines)
	}
	if git, err := source.Git(t.Context()); err != nil || git.SyncState != SyncSynced || git.SyncedAt == nil {
		t.Errorf("Git() after the sync = %+v, %v", git, err)
	}
	if run, _ := wait(source.StartRestart(t.Context(), testID, actor)); run.Status != runs.StatusSucceeded || run.Target != "budget-web" {
		t.Errorf("restart = %+v", run)
	}
	// The fake engine keeps its old container.
	if run, lines := wait(source.StartApply(t.Context(), "budget", run.CommitSHA, actor)); run.Status != runs.StatusFailed || lines[len(lines)-1].Level != runs.LevelError {
		t.Errorf("apply = %+v with log %+v", run, lines)
	}

	var conflict *ConflictError
	if _, err := source.StartApply(t.Context(), "budget", strings.Repeat("a", 40), actor); !errors.As(err, &conflict) || !strings.HasSuffix(conflict.Reason, "Review the changes again.") {
		t.Errorf("apply of another commit = %v, want a conflict", err)
	}
	if _, err := source.StartApply(t.Context(), "photos", "", actor); !errors.Is(err, ErrNoStack) {
		t.Errorf("apply of an unknown stack = %v, want ErrNoStack", err)
	}
	if _, err := source.StartRestart(t.Context(), "ffffffffffff", actor); !errors.Is(err, ErrNotFound) {
		t.Errorf("restart of an unknown container = %v, want ErrNotFound", err)
	}
	if _, err := source.Run(t.Context(), "unknown"); !errors.Is(err, runs.ErrNotFound) {
		t.Errorf("Run() of an unknown run = %v, want ErrNotFound", err)
	}
}

func TestAgentWithoutRepository(t *testing.T) {
	source := newAgentSource(t)
	if git, err := source.Git(t.Context()); err != nil || git.SyncState != SyncNotConfigured || git.Commit != nil {
		t.Errorf("Git() = %+v, %v; want not configured", git, err)
	}
	if list, err := source.Stacks(t.Context()); err != nil || list.Stacks == nil || len(list.Stacks) != 0 {
		t.Errorf("Stacks() = %+v, %v; want an empty list", list, err)
	}
	if _, err := source.StartSync(t.Context(), ""); !errors.As(err, new(*ConflictError)) {
		t.Errorf("StartSync() = %v, want a conflict", err)
	}
	missing := NewAgentSource(agentclient.New(filepath.Join(t.TempDir(), "none.sock")), groupOf)
	if _, err := missing.StartSync(t.Context(), ""); !errors.Is(err, ErrUnavailable) {
		t.Errorf("StartSync() without an agent = %v, want ErrUnavailable", err)
	}
}

func TestInvalidate(t *testing.T) {
	source := &countingSource{}
	cache := NewCache(source, time.Hour)
	for range 2 {
		if _, err := cache.Git(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if source.git != 1 {
		t.Errorf("source was called %d times, want once", source.git)
	}
	cache.Invalidate()
	if _, err := cache.Git(t.Context()); err != nil || source.git != 2 {
		t.Errorf("source was called %d times after Invalidate(), want twice; %v", source.git, err)
	}
}
