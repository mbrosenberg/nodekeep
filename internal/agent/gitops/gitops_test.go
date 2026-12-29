package gitops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// fakeDocker is an engine whose containers a test can change.
type fakeDocker struct {
	mu         sync.Mutex
	containers map[string]docker.Detail // by stack; each has a single service "web"
	err        error
}

func (d *fakeDocker) set(stack string, detail docker.Detail) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.containers == nil {
		d.containers = map[string]docker.Detail{}
	}
	d.containers[stack] = detail
}

func (d *fakeDocker) List(context.Context) ([]docker.Container, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := []docker.Container{{ID: "other", Name: "without-stack"}}
	for stack := range d.containers {
		list = append(list, docker.Container{ID: stack, Name: stack + "-web-1", Stack: stack, Service: "web"})
	}
	return list, d.err
}

func (d *fakeDocker) Inspect(_ context.Context, id string) (docker.Detail, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	detail, ok := d.containers[id]
	if !ok {
		return docker.Detail{}, docker.ErrNotFound
	}
	return detail, nil
}

// repository is a configuration repository and a remote that others push to.
type repository struct {
	t *testing.T
	// other is somebody else's clone, and local that of the agent.
	other, local string
}

func git(t *testing.T, directory string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Alex", "-c", "user.email=alex@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = directory
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func compose(version string) string {
	return "services:\n  web:\n    image: demo/app:" + version + "\n    environment: {API_TOKEN: \"${TOKEN:-secret-value}\"}\n"
}

func newRepository(t *testing.T) *repository {
	t.Helper()
	base := t.TempDir()
	r := &repository{t: t, other: filepath.Join(base, "other"), local: filepath.Join(base, "nodekeep-config")}
	remote := filepath.Join(base, "remote.git")
	git(t, base, "init", "--quiet", "--bare", "--initial-branch=main", remote)
	git(t, base, "init", "--quiet", "--initial-branch=main", r.other)
	git(t, r.other, "remote", "add", "origin", remote)
	r.push("Add stacks", map[string]string{"stacks/docs/compose.yaml": compose("1.8.0"), "stacks/notes/compose.yaml": compose("3.1.0")})
	git(t, base, "clone", "--quiet", remote, r.local)
	return r
}

// push commits files and pushes them to the remote. It returns the commit.
func (r *repository) push(message string, files map[string]string) string {
	r.t.Helper()
	return r.commit(r.other, message, files, "push", "--quiet", "origin", "main")
}

func (r *repository) commit(directory, message string, files map[string]string, then ...string) string {
	r.t.Helper()
	writeFiles(r.t, directory, files)
	git(r.t, directory, "add", "--all")
	git(r.t, directory, "commit", "--quiet", "--message="+message)
	if len(then) > 0 {
		git(r.t, directory, then...)
	}
	return git(r.t, directory, "rev-parse", "HEAD")
}

func (r *repository) engine(engine Docker, dockerCommand string) (*Engine, *runs.Tracker) {
	r.t.Helper()
	tracker := runs.NewTracker()
	r.t.Cleanup(func() { tracker.Close(context.Background()) })
	e, err := New(Config{Directory: r.local, Branch: "main", DockerSocket: "/run/fake.sock", DockerCommand: dockerCommand}, engine, tracker)
	if err != nil {
		r.t.Fatal(err)
	}
	e.settleTime = 0
	return e, tracker
}

// finished waits until a run has ended, and returns it with its log.
func finished(t *testing.T, tracker *runs.Tracker, run runs.Run, err error) (runs.Run, string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if run, err = tracker.Get(run.ID); err != nil {
			t.Fatal(err)
		}
		if run.Status != runs.StatusRunning {
			lines, _ := tracker.Logs(run.ID, 0)
			var log strings.Builder
			for _, line := range lines {
				fmt.Fprintln(&log, line.Level, line.Message)
			}
			return run, log.String()
		}
	}
	t.Fatal("the run did not end")
	return runs.Run{}, ""
}

func TestNewRejectsInvalidSettings(t *testing.T) {
	for _, config := range []Config{
		{Directory: "nodekeep-config", Branch: "main"},
		{Directory: "/srv/config", Branch: ""},
		{Directory: "/srv/config", Branch: "--upload-pack=x"},
		{Directory: "/srv/config", Branch: "main..other"},
		{Directory: "/srv/config", Branch: "main:other"},
	} {
		if _, err := New(config, &fakeDocker{}, runs.NewTracker()); err == nil {
			t.Errorf("New(%+v) = nil error", config)
		}
	}
}

func TestSync(t *testing.T) {
	r := newRepository(t)
	e, tracker := r.engine(&fakeDocker{}, "")
	sync := func() (runs.Run, string) {
		t.Helper()
		run, err := e.Sync("alex@example.com")
		return finished(t, tracker, run, err)
	}
	status := func() Status {
		t.Helper()
		status, err := e.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return status
	}

	if got := status(); got.State != SyncNever || got.Stacks != 2 || got.Drifted == nil || *got.Drifted != 2 || got.Head.Author != "Alex" || got.Head.Subject != "Add stacks" {
		t.Errorf("first status = %+v", got)
	}
	if run, _ := sync(); run.Status != runs.StatusSucceeded || !strings.HasPrefix(run.Summary, "Already up to date") {
		t.Errorf("sync without changes = %+v", run)
	}

	commit := r.push("Update Docs", map[string]string{"stacks/docs/compose.yaml": compose("1.8.1")})
	run, log := sync()
	if run.Status != runs.StatusSucceeded || run.CommitSHA != commit || !strings.Contains(run.Summary, "with 1 commit") || !strings.Contains(log, "Update Docs") {
		t.Errorf("sync = %+v\n%s", run, log)
	}
	if got := status(); got.State != SyncDone || got.Head.SHA != commit || got.SyncedAt.IsZero() {
		t.Errorf("status after the sync = %+v", got)
	}

	// Local changes are never lost.
	path := filepath.Join(r.local, "stacks/docs/compose.yaml")
	writeFiles(t, r.local, map[string]string{"stacks/docs/compose.yaml": compose("9")})
	r.push("Update Docs again", map[string]string{"stacks/docs/compose.yaml": compose("1.8.2")})
	if run, _ := sync(); run.Status != runs.StatusFailed || !strings.Contains(run.Summary, "not committed") {
		t.Errorf("sync with local changes = %+v", run)
	}
	if got := status(); got.State != SyncDirty || got.Message == "" {
		t.Errorf("status with local changes = %+v", got)
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != compose("9") {
		t.Errorf("the local change is gone: %s, %v", content, err)
	}
	local := r.commit(r.local, "Local change", nil)
	if run, _ := sync(); run.Status != runs.StatusFailed || !strings.Contains(run.Summary, "diverged") {
		t.Errorf("sync of a diverged copy = %+v", run)
	}
	if got := status(); got.State != SyncFailed || got.Head.SHA != local {
		t.Errorf("status of a diverged copy = %+v", got)
	}

	git(t, r.local, "checkout", "--quiet", "-b", "other")
	if run, _ := sync(); run.Status != runs.StatusFailed || !strings.Contains(run.Summary, "on branch other instead of main") {
		t.Errorf("sync on another branch = %+v", run)
	}
}

func TestSyncHidesCredentials(t *testing.T) {
	r := newRepository(t)
	git(t, r.local, "remote", "set-url", "origin", "https://alex:hunter2@127.0.0.1:1/config.git")
	e, tracker := r.engine(&fakeDocker{}, "")
	run, err := e.Sync("")
	run, log := finished(t, tracker, run, err)
	status, err := e.Status(t.Context())
	if err != nil || run.Status != runs.StatusFailed || status.Repository != "https://127.0.0.1:1/config.git" {
		t.Errorf("run = %+v, status = %+v, %v", run, status, err)
	}
	if text := run.Summary + log + status.Message; strings.Contains(text, "hunter2") {
		t.Errorf("the password is visible: %s", text)
	}
}

// TestHooksAreIgnored checks that nothing in the repository's settings is run.
func TestHooksAreIgnored(t *testing.T) {
	r := newRepository(t)
	marker := filepath.Join(t.TempDir(), "marker")
	script := "#!/bin/sh\ntouch " + marker + "\n"
	for _, hook := range []string{"post-merge", "reference-transaction", "fsmonitor"} {
		path := filepath.Join(r.local, ".git", "hooks", hook)
		writeFiles(t, r.local, map[string]string{".git/hooks/" + hook: script})
		if err := os.Chmod(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	git(t, r.local, "config", "core.fsmonitor", filepath.Join(r.local, ".git", "hooks", "fsmonitor"))
	r.push("Update", map[string]string{"README.md": "x"})
	e, tracker := r.engine(&fakeDocker{}, "")
	run, err := e.Sync("")
	if run, _ = finished(t, tracker, run, err); run.Status != runs.StatusSucceeded {
		t.Errorf("sync = %+v", run)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a hook was run")
	}
}

func TestStatusOfBrokenRepository(t *testing.T) {
	directory := t.TempDir()
	e, err := New(Config{Directory: directory, Branch: "main"}, &fakeDocker{}, runs.NewTracker())
	if err != nil {
		t.Fatal(err)
	}
	status, err := e.Status(t.Context())
	if err != nil || status.State != SyncFailed || status.Head != nil || status.Message == "" {
		t.Errorf("Status() = %+v, %v; want a failure with an explanation", status, err)
	}
	if _, err := e.Stacks(t.Context()); err == nil {
		t.Error("Stacks() = nil error")
	}
}

func TestStacks(t *testing.T) {
	r := newRepository(t)
	r.commit(r.local, "Break Notes", map[string]string{"stacks/notes/compose.yaml": "include: [x.yaml]\n"})
	engine := &fakeDocker{}
	engine.set("docs", docker.Detail{Image: "demo/app:1.8.0", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"})
	e, _ := r.engine(engine, "")

	list, err := e.Stacks(t.Context())
	if err != nil || !list.DockerAvailable || len(list.Stacks) != 2 {
		t.Fatalf("Stacks() = %+v, %v", list, err)
	}
	if docs, notes := list.Stacks[0], list.Stacks[1]; docs.Drift != DriftInSync || docs.Running != 1 || notes.Drift != DriftFailed || !strings.Contains(notes.Message, "include") {
		t.Errorf("stacks = %+v", list.Stacks)
	}

	// Nobody can tell what an invalid stack needs, so it is not in sync.
	if status, err := e.Status(t.Context()); err != nil || status.Drifted == nil || *status.Drifted != 1 {
		t.Errorf("Status() with an invalid stack = %+v, %v; want one that is not in sync", status, err)
	}

	diff, err := e.Diff(t.Context(), "notes")
	if err != nil || diff.Stack.Drift != DriftFailed || len(diff.Services) != 0 {
		t.Errorf("Diff() of an invalid stack = %+v, %v", diff, err)
	}
	if _, err := e.Diff(t.Context(), "photos"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Diff() of an unknown stack = %v, want ErrNotFound", err)
	}
	if _, err := e.Diff(t.Context(), "../docs"); !errors.Is(err, ErrInvalidName) {
		t.Errorf("Diff() of an invalid name = %v, want ErrInvalidName", err)
	}

	engine.err = docker.ErrUnavailable
	if list, err := e.Stacks(t.Context()); err != nil || list.DockerAvailable || list.Stacks[0].Drift != DriftUnknown || list.Stacks[1].Drift != DriftFailed {
		t.Errorf("Stacks() without Docker = %+v, %v", list, err)
	}
	if _, err := e.Diff(t.Context(), "docs"); !errors.Is(err, docker.ErrUnavailable) {
		t.Errorf("Diff() without Docker = %v, want ErrUnavailable", err)
	}
	if status, err := e.Status(t.Context()); err != nil || status.Drifted != nil {
		t.Errorf("Status() without Docker = %+v, %v; want an unknown number of drifted stacks", status, err)
	}
}

// dockerScript writes a program that takes the place of docker. It records its
// arguments, one per line, and its environment, and then runs body.
func dockerScript(t *testing.T, body string) (command, record string) {
	t.Helper()
	directory := t.TempDir()
	command, record = filepath.Join(directory, "docker"), filepath.Join(directory, "record")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + record + "\nenv > " + record + ".env\npwd > " + record + ".pwd\n" + body
	if err := os.WriteFile(command, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return command, record
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(content))
}

func TestApply(t *testing.T) {
	t.Setenv("TOKEN", "from-the-agent")
	r := newRepository(t)
	engine := &fakeDocker{}
	engine.set("docs", docker.Detail{Image: "demo/app:1.8.0", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"})
	command, record := dockerScript(t, "echo 'Container docs-web-1 Started'\necho 'using secret-value' >&2\n")
	e, tracker := r.engine(engine, command)
	commit := git(t, r.local, "rev-parse", "HEAD")

	run, err := e.Apply(t.Context(), "docs", commit, "alex@example.com")
	run, log := finished(t, tracker, run, err)
	if run.Status != runs.StatusSucceeded || run.Target != "docs" || run.CommitSHA != commit || !strings.Contains(run.Summary, "1 of 1 containers running") {
		t.Errorf("apply = %+v\n%s", run, log)
	}
	if !strings.Contains(log, "Container docs-web-1 Started") || !strings.Contains(log, "using [redacted]") || strings.Contains(log, "secret-value") {
		t.Errorf("log = %s", log)
	}
	root, err := filepath.EvalSymlinks(r.local)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, "stacks", "docs")
	want := []string{
		"compose", "--ansi", "never", "--progress", "plain", "--project-name", "docs", "--project-directory", directory,
		"--file", filepath.Join(directory, "compose.yaml"), "up", "--detach", "--no-build", "--remove-orphans", "--",
	}
	if got := strings.Split(readFile(t, record), "\n"); !slices.Equal(got, want) {
		t.Errorf("arguments = %q, want %q", got, want)
	}
	if env := readFile(t, record+".env"); !strings.Contains(env, "DOCKER_HOST=unix:///run/fake.sock") || strings.Contains(env, "from-the-agent") {
		t.Errorf("environment = %s", env)
	}
	if got := readFile(t, record+".pwd"); got != directory {
		t.Errorf("working directory = %s, want %s", got, directory)
	}

	// Applying again is harmless.
	run, err = e.Apply(t.Context(), "docs", "", "")
	if run, _ = finished(t, tracker, run, err); run.Status != runs.StatusSucceeded {
		t.Errorf("second apply = %+v", run)
	}
}

func TestApplyFailures(t *testing.T) {
	running := docker.Detail{Image: "demo/app:1.8.0", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"}
	crashed, old := running, running
	crashed.State, crashed.ExitCode, old.Image = "exited", 1, "demo/app:1.7.0"
	for name, tt := range map[string]struct {
		body   string
		detail docker.Detail
		want   string
	}{
		"compose fails":     {"echo 'pulling'\necho 'manifest for secret-value not found' >&2\nexit 18\n", running, "manifest for [redacted] not found: exit status 18"},
		"container crashes": {"", crashed, "docs-web-1 has exited with code 1"},
		"nothing changed":   {"", old, "the containers still differ from the configuration"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepository(t)
			engine := &fakeDocker{}
			engine.set("docs", tt.detail)
			command, _ := dockerScript(t, tt.body)
			e, tracker := r.engine(engine, command)
			run, err := e.Apply(t.Context(), "docs", "", "")
			if run, log := finished(t, tracker, run, err); run.Status != runs.StatusFailed || run.Summary != tt.want {
				t.Errorf("apply = %+v\n%s", run, log)
			}
		})
	}

	r := newRepository(t)
	e, tracker := r.engine(&fakeDocker{}, "nodekeep-test-no-such-program")
	run, err := e.Apply(t.Context(), "docs", "", "")
	if run, _ := finished(t, tracker, run, err); run.Summary != "nodekeep-test-no-such-program is not installed" {
		t.Errorf("apply without Docker CLI = %+v", run)
	}
}

func TestApplyIsRefused(t *testing.T) {
	r := newRepository(t)
	command, record := dockerScript(t, "")
	e, tracker := r.engine(&fakeDocker{}, command)
	refused := func(name, stack, expected, want string) {
		t.Helper()
		_, err := e.Apply(t.Context(), stack, expected, "")
		var blocked *BlockedError
		if !errors.As(err, &blocked) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	old := git(t, r.local, "rev-parse", "HEAD")
	r.commit(r.local, "Break Notes", map[string]string{"stacks/notes/compose.yaml": "services: {}\n"})
	refused("reviewed another commit", "docs", old, "Review the changes again")
	refused("invalid definition", "notes", "", "defines no services")
	writeFiles(t, r.local, map[string]string{"stacks/docs/compose.yaml": compose("9")})
	refused("local changes", "docs", "", "not committed")
	if _, err := e.Apply(t.Context(), "photos", "", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown stack: %v, want ErrNotFound", err)
	}
	if _, err := e.Apply(t.Context(), "docs/../notes", "", ""); !errors.Is(err, ErrInvalidName) {
		t.Errorf("invalid name: %v, want ErrInvalidName", err)
	}
	if list := tracker.List(10); len(list) != 0 {
		t.Errorf("runs = %+v, want none", list)
	}
	if _, err := os.Stat(record); err == nil {
		t.Error("docker was called")
	}
}

func TestOneRunPerTarget(t *testing.T) {
	r := newRepository(t)
	engine := &fakeDocker{}
	detail := docker.Detail{Image: "demo/app:1.8.0", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"}
	engine.set("docs", detail)
	detail.Image = "demo/app:3.1.0"
	engine.set("notes", detail)
	gate := filepath.Join(t.TempDir(), "gate")
	command, _ := dockerScript(t, "while [ ! -e "+gate+" ]; do sleep 0.01; done\n")
	e, tracker := r.engine(engine, command)

	docs, err := e.Apply(t.Context(), "docs", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(t.Context(), "docs", "", ""); !errors.Is(err, runs.ErrBusy) {
		t.Errorf("second apply of the same stack = %v, want ErrBusy", err)
	}
	notes, err := e.Apply(t.Context(), "notes", "", "")
	if err != nil {
		t.Errorf("apply of another stack = %v", err)
	}
	sync, err := e.Sync("")
	if err != nil {
		t.Errorf("sync during an apply = %v", err)
	}
	if _, err := e.Sync(""); !errors.Is(err, runs.ErrBusy) {
		t.Errorf("second sync = %v, want ErrBusy", err)
	}
	if status, err := e.Status(t.Context()); err != nil || status.State != SyncRunning {
		t.Errorf("Status() = %+v, %v; want a sync in progress", status, err)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, run := range []runs.Run{docs, notes, sync} {
		if run, log := finished(t, tracker, run, nil); run.Status != runs.StatusSucceeded {
			t.Errorf("run = %+v\n%s", run, log)
		}
	}
	if again, err := e.Apply(t.Context(), "docs", "", ""); err != nil {
		t.Errorf("apply after the first has ended = %v", err)
	} else {
		finished(t, tracker, again, nil)
	}
}

func TestCommandTimeout(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	// The child would outlive a shell that is killed alone.
	cmd := command{timeout: 100 * time.Millisecond, env: environment(), argv: []string{"sh", "-c", "(sleep 1; touch " + marker + ") & wait"}}
	start := time.Now()
	_, err := cmd.output(t.Context())
	if err == nil || !strings.Contains(err.Error(), "did not finish within 100ms") || time.Since(start) > 900*time.Millisecond {
		t.Errorf("output() = %v after %s", err, time.Since(start))
	}
	time.Sleep(time.Until(start.Add(1200 * time.Millisecond)))
	if _, err := os.Stat(marker); err == nil {
		t.Error("a child process continued after the timeout")
	}
}

func TestCommandOutputIsBounded(t *testing.T) {
	cmd := command{timeout: 10 * time.Second, env: environment(), argv: []string{"head", "-c", "2000000", "/dev/zero"}}
	if _, err := cmd.output(t.Context()); err == nil || !strings.Contains(err.Error(), "too much output") {
		t.Errorf("output() = %v, want too much output", err)
	}
	longest := 0
	if err := cmd.stream(t.Context(), func(line string) string { longest = max(longest, len(line)); return line }); err != nil || longest != maxOutputLine {
		t.Errorf("stream() = %v with a line of %d bytes, want %d", err, longest, maxOutputLine)
	}
}

// TestStubbornChildIsKilled checks that nothing continues after a run, even if it
// ignores the request to end.
func TestStubbornChildIsKilled(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	script := "(trap '' TERM; sleep 1; touch " + marker + ") >/dev/null 2>&1 & wait"
	cmd := command{timeout: 200 * time.Millisecond, env: environment(), argv: []string{"sh", "-c", script}}
	start := time.Now()
	if _, err := cmd.output(t.Context()); err == nil {
		t.Error("output() = nil error, want a timeout")
	}
	time.Sleep(time.Until(start.Add(1500 * time.Millisecond)))
	if _, err := os.Stat(marker); err == nil {
		t.Error("a child process that ignores SIGTERM continued after the timeout")
	}
}

func TestWithoutCredentials(t *testing.T) {
	for text, want := range map[string]string{
		"https://alex:hunter2@git.example.net/a.git": "https://git.example.net/a.git",
		"https://alex:p@ss@git.example.net/a.git":    "https://git.example.net/a.git",
		"https://git.example.net/a@b.git":            "https://git.example.net/a@b.git",
		"git@git.example.net:a.git":                  "git@git.example.net:a.git",
	} {
		if got := withoutCredentials(text); got != want {
			t.Errorf("withoutCredentials(%q) = %q, want %q", text, got, want)
		}
	}
}

// TestCheckWaitsForSync checks that files that a sync is replacing do not count as
// local changes.
func TestCheckWaitsForSync(t *testing.T) {
	r := newRepository(t)
	e, _ := r.engine(&fakeDocker{}, "")
	e.files.Lock()
	writeFiles(t, r.local, map[string]string{"stacks/docs/compose.yaml": compose("9")})
	result := make(chan error, 1)
	go func() { result <- e.check(t.Context()) }()
	select {
	case err := <-result:
		t.Errorf("check() during a sync = %v, want it to wait", err)
		result <- nil
	case <-time.After(200 * time.Millisecond):
	}
	writeFiles(t, r.local, map[string]string{"stacks/docs/compose.yaml": compose("1.8.0")})
	e.files.Unlock()
	if err := <-result; err != nil {
		t.Errorf("check() after a sync = %v", err)
	}
}

// TestApplyObservesContainers checks that containers that fail shortly after they
// were started do not count as a success.
func TestApplyObservesContainers(t *testing.T) {
	running := docker.Detail{Image: "demo/app:1.8.0", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"}
	starting, crashed, unhealthy, healthy := running, running, running, running
	starting.Health, unhealthy.Health, healthy.Health = "starting", "unhealthy", "healthy"
	crashed.State, crashed.ExitCode = "exited", 1
	for name, tt := range map[string]struct {
		first, then docker.Detail
		status      string
		summary     string
	}{
		"crash":     {running, crashed, runs.StatusFailed, "exited with code 1"},
		"unhealthy": {starting, unhealthy, runs.StatusFailed, "is unhealthy"},
		"healthy":   {starting, healthy, runs.StatusSucceeded, "1 of 1 containers running"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepository(t)
			engine := &fakeDocker{}
			engine.set("docs", tt.first)
			command, _ := dockerScript(t, "")
			e, tracker := r.engine(engine, command)
			if tt.first.Health == "" {
				e.settleTime = 1500 * time.Millisecond
			}
			run, err := e.Apply(t.Context(), "docs", "", "")
			time.AfterFunc(700*time.Millisecond, func() { engine.set("docs", tt.then) })
			if run, log := finished(t, tracker, run, err); run.Status != tt.status || !strings.Contains(run.Summary, tt.summary) {
				t.Errorf("apply = %+v\n%s", run, log)
			}
		})
	}
}

func TestPassedProxies(t *testing.T) {
	t.Setenv("http_proxy", "http://proxy.example.net:3128")
	if env := environment(); !slices.Contains(env, "http_proxy=http://proxy.example.net:3128") {
		t.Errorf("environment() = %q, want the proxy", env)
	}
}
