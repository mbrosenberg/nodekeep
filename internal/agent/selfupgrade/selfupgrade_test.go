package selfupgrade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
)

const (
	upgradeScript = "#!/usr/bin/env bash\necho \"upgrade $*\"\n"
	// waits stands for an upgrade script that is at work until something ends it.
	waits = `echo "==> Upgrade Nodekeep 0.3.0 to 0.3.1" >>"$log"
sleep 60`
	// fails stands for an upgrade script that gives up before it changes anything.
	fails = `echo "==> Fetch and verify Nodekeep 0.3.1" >>"$log"
echo "Error: The checksum of nodekeep_0.3.1_linux_arm64.tar.gz is wrong. Nothing was installed." >>"$log"
echo "Warning: The upgrade failed before anything was changed." >>"$log"
exit 1`
)

// host is a host with an installation of Nodekeep, and with programs of systemd
// that do what the test says.
type host struct {
	t *testing.T
	// state is the state directory of the agent, and script the upgrade script of
	// the installation.
	state, script string
	// calls contains the arguments that systemd-run got, one per line.
	calls string
	// active exists while systemd says that the upgrade is at work.
	active  string
	tracker *runs.Tracker
}

// newHost returns a host on which systemd-run records its arguments and then
// does what behavior says, a shell script that finds the path for the output of
// the unit in $log.
func newHost(t *testing.T, behavior string) *host {
	t.Helper()
	root := t.TempDir()
	h := &host{
		t: t, state: filepath.Join(root, "state"), script: filepath.Join(root, "share", "upgrade.sh"),
		calls: filepath.Join(root, "calls"), active: filepath.Join(root, "active"), tracker: runs.NewTracker(),
	}
	if err := os.Mkdir(filepath.Dir(h.script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.script, []byte(upgradeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	faketool.Install(t, "systemd-run", `
for argument; do
  printf '%s\n' "$argument" >>`+h.calls+`
  case $argument in --property=StandardOutput=file:*) log=${argument#--property=StandardOutput=file:} ;; esac
done
`+behavior+"\n")
	faketool.Install(t, "systemctl", `
[ "$1 $2 $3" = "is-active --quiet nodekeep-self-upgrade.service" ] || exit 1
[ -e `+h.active+` ] && exit 0
exit 3
`)
	t.Cleanup(func() { h.stop() })
	return h
}

// stop ends the agent of the host, as its restart does.
func (h *host) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	h.tracker.Close(ctx)
}

// agent returns an upgrader for an agent of the given version.
func (h *host) agent(version string) *Upgrader {
	u := New(Config{Version: version, Script: h.script, StateDir: h.state}, h.tracker)
	u.tailInterval = 2 * time.Millisecond
	return u
}

// restart replaces the agent of the host by one of the given version.
func (h *host) restart(version string) *Upgrader {
	h.stop()
	h.tracker = runs.NewTracker()
	return h.agent(version)
}

// arguments returns what systemd-run was called with, or nil if it was not.
func (h *host) arguments() []string {
	content, err := os.ReadFile(h.calls)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

// waitFor waits until condition holds.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !condition(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// logged tells whether the log of a run contains text.
func (h *host) logged(run runs.Run, text string) bool {
	lines, err := h.tracker.Logs(run.ID, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return slices.ContainsFunc(lines, func(line runs.LogLine) bool { return strings.Contains(line.Message, text) })
}

func TestUpgradeSucceedsAfterRestart(t *testing.T) {
	h := newHost(t, waits)
	old := h.agent("0.3.0")
	if status := old.Status(t.Context()); !status.Available || status.Current != "v0.3.0" || status.Last != nil ||
		status.Message != "The search for a newer release is switched off." || status.Latest != "" || status.UpdateAvailable {
		t.Fatalf("status before = %+v", status)
	}

	run, err := old.Start("v0.3.1", "alex@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if run.Kind != runs.KindSelfUpgrade || run.Target != runs.TargetHost || run.Actor != "alex@example.com" || run.Status != runs.StatusRunning {
		t.Errorf("run = %+v", run)
	}
	// The run copies what the script prints into its log.
	waitFor(t, "the output of the script", func() bool { return h.logged(run, "==> Upgrade Nodekeep 0.3.0 to 0.3.1") })

	output, script := filepath.Join(h.state, "upgrade.log"), filepath.Join(h.state, "upgrade.sh")
	want := []string{
		"--unit=nodekeep-self-upgrade", "--description=Nodekeep upgrade to v0.3.1",
		"--collect", "--wait", "--quiet",
		"--property=StandardOutput=file:" + output, "--property=StandardError=inherit",
		"--setenv=HOME=/root",
		"--", "/bin/bash", script, "--version", "v0.3.1",
	}
	arguments := h.arguments()
	if !slices.Equal(arguments, want) {
		t.Errorf("systemd-run was called with\n%q, want\n%q", arguments, want)
	}
	// The version is a single argument, and the last one.
	if count := len(slices.DeleteFunc(slices.Clone(arguments), func(argument string) bool { return argument != "v0.3.1" })); count != 1 ||
		arguments[len(arguments)-2] != "--version" || arguments[len(arguments)-1] != "v0.3.1" {
		t.Errorf("the version is not exactly the argument after --version: %q", arguments)
	}

	// The script runs from a private copy, next to a private record.
	for path, mode := range map[string]os.FileMode{h.state: os.ModeDir | 0o700, script: 0o700, filepath.Join(h.state, "state.json"): 0o600} {
		if info, err := os.Lstat(path); err != nil || info.Mode() != mode {
			t.Errorf("%s: %v, %v, want mode %v", path, info, err, mode)
		}
	}
	if content, err := os.ReadFile(script); err != nil || string(content) != upgradeScript {
		t.Errorf("copy of the script = %q, %v", content, err)
	}
	last := old.Status(t.Context()).Last
	if last == nil || last.State != StateRunning || last.RunID != run.ID || last.Target != "v0.3.1" || last.Previous != "v0.3.0" ||
		last.Initiator != "alex@example.com" || last.StartedAt.IsZero() || !last.FinishedAt.IsZero() || last.Message != "" {
		t.Fatalf("upgrade in progress = %+v", last)
	}
	if _, err := old.Start("v0.3.1", "sam@example.com"); !errors.Is(err, runs.ErrBusy) {
		t.Errorf("a second upgrade: %v, want %v", err, runs.ErrBusy)
	}

	// The script restarts the agent, and goes on.
	if err := os.WriteFile(h.active, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tracker := h.tracker
	next := h.restart("0.3.1")
	if canceled, err := tracker.Get(run.ID); err != nil || canceled.Status != runs.StatusCanceled {
		t.Errorf("run of the old agent = %+v, %v", canceled, err)
	}
	if last := next.Status(t.Context()).Last; last == nil || last.State != StateRunning || last.RunID != run.ID || !last.FinishedAt.IsZero() {
		t.Fatalf("upgrade while the script is at work = %+v", last)
	}
	if _, err := next.Start("v0.3.2", "alex@example.com"); !errors.Is(err, runs.ErrBusy) {
		t.Errorf("an upgrade during another: %v, want %v", err, runs.ErrBusy)
	}

	// The script has ended.
	if err := os.Remove(h.active); err != nil {
		t.Fatal(err)
	}
	status := next.Status(t.Context())
	last = status.Last
	if status.Current != "v0.3.1" || last == nil || last.State != StateSucceeded || last.Message != "Nodekeep v0.3.1 is running." ||
		last.FinishedAt.IsZero() || last.RunID != run.ID || last.Target != "v0.3.1" || last.Previous != "v0.3.0" || last.Initiator != "alex@example.com" {
		t.Fatalf("upgrade afterwards = %+v", last)
	}
	// The end is recorded, so every later look agrees, also that of another agent.
	if again := h.restart("0.3.1").Status(t.Context()).Last; again == nil || *again != *last {
		t.Errorf("upgrade at a second look = %+v, want %+v", again, last)
	}
}

func TestUpgradeDoesNotTakeEffect(t *testing.T) {
	h := newHost(t, `echo "==> Restart Nodekeep" >>"$log"
echo "Error: The agent does not answer. See: journalctl -u nodekeep-agent" >>"$log"
echo "==> The upgrade failed, so restore Nodekeep 0.3.0" >>"$log"
sleep 60`)
	run, err := h.agent("0.3.0").Start("v0.3.1", "alex@example.com")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the output of the script", func() bool { return h.logged(run, "restore Nodekeep 0.3.0") })

	// The script has restored the old version, whose agent starts.
	last := h.restart("0.3.0").Status(t.Context()).Last
	want := "The upgrade to v0.3.1 did not take effect: The agent does not answer. See: journalctl -u nodekeep-agent. " +
		"Nodekeep v0.3.0 is running; see journalctl -u nodekeep-self-upgrade and " + filepath.Join(h.state, "upgrade.log") + "."
	if last == nil || last.State != StateFailed || last.Message != want || last.FinishedAt.IsZero() || last.RunID != run.ID {
		t.Fatalf("upgrade = %+v, want the message %q", last, want)
	}
	if again := h.restart("0.3.0").Status(t.Context()).Last; again == nil || *again != *last {
		t.Errorf("upgrade at a second look = %+v, want %+v", again, last)
	}
	// Another upgrade can follow.
	if _, err := h.agent("0.3.0").Start("v0.3.2", "alex@example.com"); err != nil {
		t.Errorf("the next upgrade: %v", err)
	}
}

func TestUpgradeFails(t *testing.T) {
	h := newHost(t, fails)
	u := h.agent("v0.3.0")
	started, err := u.Start("v0.3.1", "alex@example.com")
	run, log := runstest.Finished(t, h.tracker, started, err)
	const reason = "The checksum of nodekeep_0.3.1_linux_arm64.tar.gz is wrong. Nothing was installed."
	if run.Status != runs.StatusFailed || run.Summary != "the upgrade to v0.3.1 failed: "+reason {
		t.Errorf("run = %+v\n%s", run, log)
	}
	for _, line := range []string{
		"info Upgrading Nodekeep from v0.3.0 to v0.3.1", "info ==> Fetch and verify Nodekeep 0.3.1", "info Error: " + reason,
		"info Warning: The upgrade failed before anything was changed.", "error the upgrade to v0.3.1 failed: " + reason,
	} {
		if !strings.Contains(log, line+"\n") {
			t.Errorf("the log lacks %q:\n%s", line, log)
		}
	}
	last := u.Status(t.Context()).Last
	if last == nil || last.State != StateFailed || last.Message != "The upgrade to v0.3.1 failed: "+reason || last.FinishedAt.IsZero() ||
		last.RunID != run.ID || last.Target != "v0.3.1" || last.Previous != "v0.3.0" {
		t.Errorf("upgrade = %+v", last)
	}
	if again := h.restart("0.3.0").Status(t.Context()).Last; again == nil || last == nil || *again != *last {
		t.Errorf("upgrade for the next agent = %+v, want %+v", again, last)
	}
}

func TestUpgradeCannotStart(t *testing.T) {
	h := newHost(t, `echo "Failed to start transient service unit: Unit nodekeep-self-upgrade.service was already loaded." >&2
exit 1`)
	// What an earlier upgrade has printed says nothing about this one.
	if err := os.Mkdir(h.state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.state, "upgrade.log"), []byte("Error: The disk is full.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u := h.agent("0.3.0")
	started, err := u.Start("v0.3.1", "alex@example.com")
	run, log := runstest.Finished(t, h.tracker, started, err)
	if run.Status != runs.StatusFailed || !strings.HasPrefix(run.Summary, "the upgrade to v0.3.1 failed: Failed to start transient service unit: Unit nodekeep-self-upgrade.service was already loaded.") ||
		strings.Contains(log, "disk is full") {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if last := u.Status(t.Context()).Last; last == nil || last.State != StateFailed || strings.Contains(last.Message, "disk is full") {
		t.Errorf("upgrade = %+v", last)
	}
}

// A script that ends without an error has restarted the agent. If the agent is
// still there, nothing was installed.
func TestScriptEndsWithoutRestart(t *testing.T) {
	h := newHost(t, `echo "Nodekeep 0.3.1 is installed already." >>"$log"`)
	u := h.agent("0.3.0")
	started, err := u.Start("v0.3.1", "alex@example.com")
	run, log := runstest.Finished(t, h.tracker, started, err)
	const want = "the upgrade script has ended, but Nodekeep v0.3.0 is still running: Nodekeep 0.3.1 is installed already."
	if run.Status != runs.StatusFailed || run.Summary != want {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if last := u.Status(t.Context()).Last; last == nil || last.State != StateFailed || !strings.HasPrefix(last.Message, "The upgrade script has ended, but Nodekeep v0.3.0 is still running") {
		t.Errorf("upgrade = %+v", last)
	}
}

func TestStartRejectsInvalidVersions(t *testing.T) {
	h := newHost(t, "exit 0")
	u := h.agent("0.3.0")
	for _, version := range invalidVersions {
		if run, err := u.Start(version, "alex@example.com"); !errors.Is(err, ErrInvalidVersion) || run.ID != "" {
			t.Errorf("Start(%q) = %+v, %v, want %v", version, run, err, ErrInvalidVersion)
		}
	}
	// Nothing was started, and nothing was written.
	if arguments := h.arguments(); arguments != nil {
		t.Errorf("systemd-run was called with %q", arguments)
	}
	if _, err := os.Lstat(h.state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the state directory: %v, want none", err)
	}
	if list := h.tracker.List(10); len(list) != 0 {
		t.Errorf("runs = %+v", list)
	}
}

func TestStartRejectsOlderVersions(t *testing.T) {
	h := newHost(t, "exit 0")
	u := h.agent("1.4.2")
	for _, version := range []string{"v1.4.2", "v1.4.1", "v1.3.9", "v0.9.9", "v0.0.0"} {
		if _, err := u.Start(version, "alex@example.com"); !errors.Is(err, ErrNotNewer) {
			t.Errorf("Start(%q): %v, want %v", version, err, ErrNotNewer)
		}
	}
	// A development build does not know what is newer.
	for _, current := range []string{"dev", "", "1.4.3-next"} {
		build := h.agent(current)
		if _, err := build.Start("v9.9.9", "alex@example.com"); !errors.Is(err, ErrNotNewer) {
			t.Errorf("Start() of the build %q: %v, want %v", current, err, ErrNotNewer)
		}
		if status := build.Status(t.Context()); status.Available || status.Current != "" || !strings.Contains(status.Message, "development build") {
			t.Errorf("status of the build %q = %+v", current, status)
		}
	}
	if arguments := h.arguments(); arguments != nil {
		t.Errorf("systemd-run was called with %q", arguments)
	}
	if _, err := os.Lstat(h.state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the state directory: %v, want none", err)
	}
}

func TestUntrustedScript(t *testing.T) {
	tests := map[string]struct {
		change func(t *testing.T, h *host)
		want   string
	}{
		"writable by the group": {
			func(t *testing.T, h *host) { chmod(t, h.script, 0o775) },
			"must not be writable by its group or by others",
		},
		"writable by others": {
			func(t *testing.T, h *host) { chmod(t, h.script, 0o757) },
			"must not be writable by its group or by others",
		},
		"in a directory that others can write to": {
			func(t *testing.T, h *host) { chmod(t, filepath.Dir(h.script), 0o777) },
			"must not be writable by its group or by others",
		},
		"a symbolic link": {
			func(t *testing.T, h *host) {
				target := filepath.Join(t.TempDir(), "upgrade.sh")
				if err := os.WriteFile(target, []byte(upgradeScript), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(h.script); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, h.script); err != nil {
					t.Fatal(err)
				}
			},
			"must be a regular file, not a symbolic link",
		},
		"a directory": {
			func(t *testing.T, h *host) {
				if err := os.Remove(h.script); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(h.script, 0o755); err != nil {
					t.Fatal(err)
				}
			},
			"must be a regular file",
		},
		"empty": {
			func(t *testing.T, h *host) {
				if err := os.Truncate(h.script, 0); err != nil {
					t.Fatal(err)
				}
			},
			"is empty or too large",
		},
		"missing": {
			func(t *testing.T, h *host) {
				if err := os.Remove(h.script); err != nil {
					t.Fatal(err)
				}
			},
			"does not exist",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			h := newHost(t, "exit 0")
			test.change(t, h)
			u := h.agent("0.3.0")
			var unavailable *UnavailableError
			if _, err := u.Start("v0.3.1", "alex@example.com"); !errors.As(err, &unavailable) || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Start(): %v, want an error with %q", err, test.want)
			}
			if status := u.Status(t.Context()); status.Available || !strings.Contains(status.Message, test.want) {
				t.Errorf("status = %+v", status)
			}
			if arguments := h.arguments(); arguments != nil {
				t.Errorf("systemd-run was called with %q", arguments)
			}
		})
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestUnavailable(t *testing.T) {
	h := newHost(t, "exit 0")
	tests := map[string]struct {
		config Config
		want   string
	}{
		"no script":             {Config{Version: "0.3.0", StateDir: h.state}, "without the upgrade script"},
		"relative script":       {Config{Version: "0.3.0", StateDir: h.state, Script: "upgrade.sh"}, "is not absolute"},
		"no state directory":    {Config{Version: "0.3.0", Script: h.script}, "no state directory"},
		"relative directory":    {Config{Version: "0.3.0", Script: h.script, StateDir: "state"}, "no state directory"},
		"directory with spaces": {Config{Version: "0.3.0", Script: h.script, StateDir: "/var/lib/nodekeep agent"}, "no state directory"},
		"directory with a specifier": {
			Config{Version: "0.3.0", Script: h.script, StateDir: "/var/lib/%n"}, "no state directory",
		},
		"no systemd-run": {
			Config{Version: "0.3.0", Script: h.script, StateDir: h.state, SystemdRunCommand: "systemd-run-is-missing"},
			"because systemd-run-is-missing is not installed",
		},
	}
	for name, test := range tests {
		u := New(test.config, h.tracker)
		var unavailable *UnavailableError
		if _, err := u.Start("v0.3.1", "alex@example.com"); !errors.As(err, &unavailable) || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: Start(): %v, want an error with %q", name, err, test.want)
		}
		if status := u.Status(t.Context()); status.Available || !strings.Contains(status.Message, test.want) || status.Current != "v0.3.0" {
			t.Errorf("%s: status = %+v", name, status)
		}
	}
	if arguments := h.arguments(); arguments != nil {
		t.Errorf("systemd-run was called with %q", arguments)
	}
}

func TestStateDirectoryOfOthers(t *testing.T) {
	h := newHost(t, "exit 0")
	if err := os.Mkdir(h.state, 0o755); err != nil {
		t.Fatal(err)
	}
	var unavailable *UnavailableError
	if _, err := h.agent("0.3.0").Start("v0.3.1", "alex@example.com"); !errors.As(err, &unavailable) || !strings.Contains(err.Error(), "nobody else may have access") {
		t.Errorf("Start(): %v", err)
	}
	if arguments := h.arguments(); arguments != nil {
		t.Errorf("systemd-run was called with %q", arguments)
	}
}

// pending writes the record of an upgrade that was in progress when the agent
// was restarted.
func (h *host) pending(started time.Time) {
	h.t.Helper()
	u := h.agent("0.3.0")
	if err := u.openStateDir(); err != nil {
		h.t.Fatal(err)
	}
	if err := u.save(record{RunID: "abc234", State: StateRunning, Target: "v0.3.1", Previous: "v0.3.0", Initiator: "alex@example.com", StartedAt: started}); err != nil {
		h.t.Fatal(err)
	}
}

func TestHostWithoutSystemd(t *testing.T) {
	h := newHost(t, "exit 0")
	h.pending(time.Now())
	faketool.Hide(t)
	status := h.agent("0.3.1").Status(t.Context())
	if status.Available || !strings.Contains(status.Message, "because systemd-run is not installed") {
		t.Errorf("status = %+v", status)
	}
	// Without systemctl, no unit can be at work.
	if status.Last == nil || status.Last.State != StateSucceeded {
		t.Errorf("upgrade = %+v", status.Last)
	}
}

func TestSystemdDoesNotAnswer(t *testing.T) {
	h := newHost(t, "exit 0")
	faketool.Install(t, "systemctl", `echo "Failed to connect to bus: No such file or directory" >&2; exit 1`)
	h.pending(time.Now().Add(-time.Minute))
	// The upgrade may still be at work, so nothing is concluded.
	for range 2 {
		if last := h.agent("0.3.0").Status(t.Context()).Last; last == nil || last.State != StateRunning || !last.FinishedAt.IsZero() {
			t.Fatalf("upgrade = %+v", last)
		}
	}
	// But no upgrade takes that long.
	h.pending(time.Now().Add(-staleAfter - time.Minute))
	if last := h.agent("0.3.0").Status(t.Context()).Last; last == nil || last.State != StateFailed || !strings.Contains(last.Message, "did not take effect. Nodekeep v0.3.0 is running") {
		t.Errorf("old upgrade = %+v", last)
	}
}

// While systemd does not tell whether the upgrade script is at work, the record
// of an upgrade in progress keeps another one from starting, and from removing
// what the first one has printed.
func TestStartWhileSystemdDoesNotAnswer(t *testing.T) {
	h := newHost(t, "exit 0")
	faketool.Install(t, "systemctl", `echo "Failed to connect to bus: No such file or directory" >&2; exit 1`)
	h.pending(time.Now().Add(-time.Minute))
	output := filepath.Join(h.state, "upgrade.log")
	if err := os.WriteFile(output, []byte("==> Install Nodekeep 0.3.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u := h.agent("0.3.0")
	if _, err := u.Start("v0.3.1", "sam@example.com"); !errors.Is(err, runs.ErrBusy) {
		t.Fatalf("Start() = %v, want ErrBusy", err)
	}
	if h.arguments() != nil {
		t.Errorf("systemd-run was called with %q", h.arguments())
	}
	if _, err := os.Stat(output); err != nil {
		t.Errorf("the output of the upgrade in progress: %v", err)
	}
	if last := u.Status(t.Context()).Last; last == nil || last.State != StateRunning || last.RunID != "abc234" || last.Initiator != "alex@example.com" {
		t.Errorf("upgrade = %+v", last)
	}

	// An upgrade that is over, or that no unit can still perform, is in nobody's
	// way.
	h.pending(time.Now().Add(-staleAfter - time.Minute))
	started, err := u.Start("v0.3.1", "sam@example.com")
	if run, log := runstest.Finished(t, h.tracker, started, err); run.Kind != runs.KindSelfUpgrade || h.arguments() == nil {
		t.Errorf("run after a stale upgrade = %+v\n%s", run, log)
	}
}

func TestUnreadableState(t *testing.T) {
	h := newHost(t, "exit 0")
	valid := `{"run_id":"abc234","state":"succeeded","target":"v0.3.1","previous":"v0.3.0","initiator":"alex@example.com","started_at":"2026-05-04T03:02:01Z"}`
	write := func(content string, mode os.FileMode) func(t *testing.T) {
		return func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(h.state, "state.json"), []byte(content), mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Mkdir(h.state, 0o700); err != nil {
		t.Fatal(err)
	}
	u := h.agent("0.3.1")
	write(valid, 0o600)(t)
	if last := u.Status(t.Context()).Last; last == nil || last.State != StateSucceeded || last.Target != "v0.3.1" || last.StartedAt.IsZero() {
		t.Fatalf("upgrade of a valid record = %+v", last)
	}

	tests := map[string]func(t *testing.T){
		"empty":            write("", 0o600),
		"not JSON":         write("upgrade", 0o600),
		"another type":     write(`["v0.3.1"]`, 0o600),
		"cut":              write(valid[:len(valid)/2], 0o600),
		"no fields":        write(`{}`, 0o600),
		"unknown state":    write(strings.Replace(valid, "succeeded", "done", 1), 0o600),
		"invalid target":   write(strings.Replace(valid, "v0.3.1", "v0.3.1; reboot", 1), 0o600),
		"invalid previous": write(strings.Replace(valid, "v0.3.0", "dev", 1), 0o600),
		"invalid run":      write(strings.Replace(valid, "abc234", "../abc", 1), 0o600),
		"no start":         write(strings.Replace(valid, `,"started_at":"2026-05-04T03:02:01Z"`, "", 1), 0o600),
		"too large":        write(strings.Replace(valid, "alex@example.com", strings.Repeat("a", maxStateBytes), 1), 0o600),
		"readable by all":  write(valid, 0o644),
		"a symbolic link": func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "state.json")
			if err := os.WriteFile(target, []byte(valid), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(h.state, "state.json")); err != nil {
				t.Fatal(err)
			}
		},
		"a directory": func(t *testing.T) {
			if err := os.Mkdir(filepath.Join(h.state, "state.json"), 0o700); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, prepare := range tests {
		t.Run(name, func(t *testing.T) {
			if err := os.RemoveAll(filepath.Join(h.state, "state.json")); err != nil {
				t.Fatal(err)
			}
			prepare(t)
			if last := u.Status(t.Context()).Last; last != nil {
				t.Errorf("upgrade = %+v, want none", last)
			}
		})
	}
}

func TestRecordIsCleaned(t *testing.T) {
	h := newHost(t, "exit 0")
	if err := os.Mkdir(h.state, 0o700); err != nil {
		t.Fatal(err)
	}
	content := `{"run_id":"abc234","state":"failed","target":"v0.3.1","previous":"v0.3.0","initiator":"` + strings.Repeat("a", 1000) +
		`","started_at":"2026-05-04T03:02:01Z","message":"first\nsecond\u202e\u001b[31m"}`
	if err := os.WriteFile(filepath.Join(h.state, "state.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	last := h.agent("0.3.0").Status(t.Context()).Last
	if last == nil || len(last.Initiator) > maxInitiatorBytes || last.Message != "first second" {
		t.Errorf("upgrade = %+v", last)
	}
}

// A look that has found an upgrade in progress must not record its end over
// the record of the next one.
func TestConcludeKeepsNewerRecord(t *testing.T) {
	h := newHost(t, "exit 0")
	h.pending(time.Now())
	u := h.agent("0.3.0")
	seen, ok := u.load()
	if !ok {
		t.Fatal("no record")
	}
	next := record{RunID: "xyz567", State: StateRunning, Target: "v0.3.2", Previous: "v0.3.0", StartedAt: time.Now().UTC().Truncate(time.Microsecond)}
	if err := u.save(next); err != nil {
		t.Fatal(err)
	}
	seen.finish(StateFailed, "The upgrade to v0.3.1 did not take effect.")
	if got := u.conclude(seen); got.RunID != next.RunID || got.State != StateRunning {
		t.Errorf("conclude() = %+v, want the record of the next upgrade", got)
	}
	if kept, ok := u.load(); !ok || kept.RunID != next.RunID || kept.State != StateRunning || kept.Target != "v0.3.2" {
		t.Errorf("record = %+v, %v", kept, ok)
	}
	// And an end that is recorded stays as it is.
	next.finish(StateSucceeded, "Nodekeep v0.3.2 is running.")
	if err := u.save(next); err != nil {
		t.Fatal(err)
	}
	late := next
	late.finish(StateFailed, "The upgrade to v0.3.2 did not take effect.")
	if got := u.conclude(late); got.State != StateSucceeded {
		t.Errorf("conclude() after the end = %+v", got)
	}
}

func TestTail(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "upgrade.log")
	var lines []string
	output := &tail{path: path, yield: func(line string) { lines = append(lines, line) }}
	if output.poll() {
		t.Error("poll() without a file found something")
	}
	write := func(text string) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err := file.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	write("==> Fetch\n\n  10%\r  100%\r\nGet https://alex:hunter2@archive.example.net/release\nhalf a ")
	if !output.poll() {
		t.Error("poll() found nothing")
	}
	write("line\n" + strings.Repeat("x", 3*maxLineBytes) + "\nError: The download failed.\nWarning: Nothing was changed.")
	stop := output.follow(time.Millisecond)
	stop()
	want := []string{"==> Fetch", "10%", "100%", "Get https://archive.example.net/release", "half a line", "", "Error: The download failed.", "Warning: Nothing was changed."}
	if len(lines) != len(want) {
		t.Fatalf("lines = %q", lines)
	}
	for i, line := range lines {
		if i == 5 {
			// A long line is cut, twice: where it is read, and where it is kept.
			if len(line) > runs.MaxMessageBytes || !strings.HasPrefix(line, "xxx") {
				t.Errorf("long line has %d bytes", len(line))
			}
		} else if line != want[i] {
			t.Errorf("line %d = %q, want %q", i, line, want[i])
		}
	}
	if reason := output.reason(); reason != "The download failed." {
		t.Errorf("reason() = %q", reason)
	}
	if reason := lastReason(path); reason != "The download failed." {
		t.Errorf("lastReason() = %q", reason)
	}

	// Only the end of a large file is read.
	large := filepath.Join(t.TempDir(), "upgrade.log")
	content := "Error: An early problem.\n" + strings.Repeat("progress\n", maxTailBytes/4) + "Error: The last problem.\ndone\n"
	if err := os.WriteFile(large, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if reason := lastReason(large); reason != "The last problem." {
		t.Errorf("lastReason() of a large file = %q", reason)
	}
	early := "Error: An early problem.\n" + strings.Repeat("progress\n", maxTailBytes/4)
	if err := os.WriteFile(large, []byte(early), 0o600); err != nil {
		t.Fatal(err)
	}
	if reason := lastReason(large); reason != "" {
		t.Errorf("lastReason() far from the problem = %q", reason)
	}
	if reason := lastReason(filepath.Join(t.TempDir(), "missing")); reason != "" {
		t.Errorf("lastReason() without a file = %q", reason)
	}
}
