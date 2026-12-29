package baseline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
)

const controlList = `controls:
  - {id: ssh-root-login, name: SSH root login disabled, category: Access}
  - {id: docker-log-rotation, name: Docker daemon log rotation, category: Containers}
  - {id: openbao-auto-unseal, name: OpenBao auto-unseal configured, category: Secrets}
  - {id: zram-swap, name: zram compressed swap active, category: Memory}
`

// checkOutput is what ansible-playbook 2.22 prints, except that it is shorter.
const checkOutput = `
PLAY [Host baseline] ***********************************************************

TASK [ssh_and_users : ssh-root-login | Refuse root login] **********************
[WARNING]: Host 'localhost' is using the discovered Python interpreter at '/usr/bin/python3.13'.
ok: [localhost]

TASK [docker_host : docker-log-rotation | Configure the Docker daemon] *********
--- before: /etc/docker/daemon.json
+++ after: /etc/docker/daemon.json
@@ -1 +1,4 @@
 {
+  "log-driver": "json-file",
+  "msg": "fatal: [localhost]: a line of a file is no result"

changed: [localhost]

TASK [docker_host : docker-log-rotation | Create directories] ******************
ok: [localhost] => (item=a)
changed: [localhost] => (item=b)

TASK [nodekeep_agent : openbao-auto-unseal | Expect an automatic seal] *********
[ERROR]: Task failed: Action failed: It's "sealed"
Origin: /etc/nodekeep/baseline/roles/nodekeep_agent/tasks/main.yml:8:3

fatal: [localhost]: FAILED! => {
    "assertion": false,
    "msg": "It's \"sealed\""
}
...ignoring

TASK [zram : zram-swap | Enable zram] ******************************************
skipping: [localhost]

RUNNING HANDLER [docker_host : Restart Docker] *********************************
changed: [localhost]

PLAY RECAP *********************************************************************
localhost                  : ok=3    changed=3    unreachable=0    failed=0    skipped=1    rescued=0    ignored=1
`

// newDirectory returns a directory with a baseline.
func newDirectory(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "baseline")
	if err := os.MkdirAll(filepath.Join(dir, "roles"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "site.yml"), "- hosts: all\n")
	write(t, filepath.Join(dir, controlsFile), controlList)
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newBaseline returns a baseline on a host where ansible-playbook does what script
// says.
func newBaseline(t *testing.T, script string) (*Baseline, *runs.Tracker) {
	t.Helper()
	faketool.Install(t, program, script)
	tracker := runs.NewTracker()
	return New(Config{Dir: newDirectory(t), Playbook: "site.yml"}, tracker), tracker
}

func states(controls []Control) string {
	var list []string
	for _, control := range controls {
		list = append(list, [...]string{"unknown", "pass", "drifted", "failed"}[control.State])
	}
	return strings.Join(list, " ")
}

func TestCheck(t *testing.T) {
	b, tracker := newBaseline(t, "cat <<'END'\n"+checkOutput+"END\n")
	if status := b.Status(); status.State != posture.Ready || status.Problem != "" || status.Playbook != "site.yml" || status.Last != nil ||
		states(status.Controls) != "unknown unknown unknown unknown" || status.Controls[0].Summary != "Not checked yet." {
		t.Errorf("status before the first check = %+v", status)
	}
	started, err := b.Check("alex@example.com")
	run, log := runstest.Finished(t, tracker, started, err)
	if run.Status != runs.StatusSucceeded || run.Kind != runs.KindBaselineCheck || run.Target != runs.TargetHost || run.Actor != "alex@example.com" ||
		run.Summary != "1 of 4 controls pass, 1 drifted, 1 failed, 1 unknown" {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if !strings.Contains(log, "warn fatal: [localhost]: FAILED!") || !strings.Contains(log, `info +  "log-driver"`) {
		t.Errorf("log = %s", log)
	}
	status := b.Status()
	if status.State != posture.Ready || states(status.Controls) != "pass drifted failed unknown" || status.Last == nil || status.Last.Run != run.ID || status.Last.FinishedAt.IsZero() {
		t.Errorf("status = %+v, %+v", status, status.Last)
	}
	for i, want := range []string{
		"Matches the playbook.",
		"Differs from the playbook: Configure the Docker daemon, and 1 other task.",
		`Expect an automatic seal: It's "sealed".`,
		"Skipped on this host.",
	} {
		if got := status.Controls[i].Summary; got != want {
			t.Errorf("summary = %q, want %q", got, want)
		}
	}
}

func TestApply(t *testing.T) {
	b, tracker := newBaseline(t, "cat <<'END'\n"+checkOutput+"END\n")
	started, err := b.Apply("")
	run, log := runstest.Finished(t, tracker, started, err)
	if run.Status != runs.StatusSucceeded || run.Kind != runs.KindBaselineApply {
		t.Errorf("run = %+v\n%s", run, log)
	}
	status := b.Status()
	if states(status.Controls) != "pass pass failed unknown" || status.Controls[1].Summary != "Corrected by the last apply." || status.Last.Kind != runs.KindBaselineApply {
		t.Errorf("status = %+v", status)
	}
}

// TestArguments checks everything that Ansible gets.
func TestArguments(t *testing.T) {
	t.Setenv("ANSIBLE_CONFIG", "/tmp/other.cfg")
	t.Setenv("ANSIBLE_STDOUT_CALLBACK", "other")
	t.Setenv("NEEDRESTART_MODE", "a")
	b, tracker := newBaseline(t, `for argument; do echo "argument: $argument"; done; env; pwd; [ -f "$ANSIBLE_CONFIG" ] && echo config exists`)
	root, err := filepath.EvalSymlinks(b.config.Dir)
	if err != nil {
		t.Fatal(err)
	}
	arguments := func(log string) string {
		var list []string
		for line := range strings.Lines(log) {
			if argument, ok := strings.CutPrefix(line, "info argument: "); ok {
				list = append(list, strings.TrimSpace(argument))
			}
		}
		return strings.Join(list, " ")
	}
	const common = `--inventory localhost, --connection local --extra-vars {"ansible_become": false, "nodekeep_managed_run": true} `

	started, err := b.Apply("$(touch /tmp/injected); --help")
	_, log := runstest.Finished(t, tracker, started, err)
	if got, want := arguments(log), common+filepath.Join(root, "site.yml"); got != want {
		t.Errorf("arguments of an apply = %s, want %s", got, want)
	}
	for _, want := range []string{"info LC_ALL=C.UTF-8\n", "info ANSIBLE_STDOUT_CALLBACK=default\n", "info NEEDRESTART_MODE=l\n", "info " + root + "\n", "info config exists\n"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "other.cfg") {
		t.Errorf("Ansible gets the configuration of the caller:\n%s", log)
	}

	write(t, filepath.Join(b.config.Dir, configFile), "[defaults]\n")
	started, err = b.Check("")
	_, log = runstest.Finished(t, tracker, started, err)
	if got, want := arguments(log), common+"--check --diff "+filepath.Join(root, "site.yml"); got != want {
		t.Errorf("arguments of a check = %s, want %s", got, want)
	}
	if !strings.Contains(log, "ANSIBLE_CONFIG="+filepath.Join(root, configFile)+"\n") {
		t.Errorf("Ansible does not get the configuration of the baseline:\n%s", log)
	}
}

func TestFailedRun(t *testing.T) {
	b, tracker := newBaseline(t, `cat <<'END'
TASK [ssh_and_users : ssh-root-login | Refuse root login] ***
ok: [localhost]
TASK [docker_host : docker-log-rotation | Configure the Docker daemon] ***
fatal: [localhost]: FAILED! => {"changed": false, "msg": "Destination /etc/docker is not writable"}
PLAY RECAP ***
localhost : ok=1 failed=1
END
exit 2`)
	started, err := b.Check("")
	run, log := runstest.Finished(t, tracker, started, err)
	if run.Status != runs.StatusFailed || run.Summary != "Configure the Docker daemon: Destination /etc/docker is not writable" {
		t.Errorf("run = %+v\n%s", run, log)
	}
	status := b.Status()
	if status.State != posture.Degraded || !strings.HasPrefix(status.Problem, "the last check failed: Configure the Docker daemon") || states(status.Controls) != "pass failed unknown unknown" ||
		status.Controls[2].Summary != "The playbook ended before this control." {
		t.Errorf("status = %+v", status)
	}
}

// TestFailedHandler checks that a change does not count as corrected if a service may
// not have loaded it.
func TestFailedHandler(t *testing.T) {
	b, tracker := newBaseline(t, `cat <<'END'
TASK [ssh_and_users : ssh-root-login | Refuse root and passwords] ***
changed: [localhost]
TASK [docker_host : docker-log-rotation | Configure the Docker daemon] ***
ok: [localhost]
RUNNING HANDLER [ssh_and_users : Reload SSH] ***
fatal: [localhost]: FAILED! => {"changed": true, "msg": "non-zero return code", "rc": 255}
PLAY RECAP ***
localhost : ok=2 changed=1 failed=1
END
exit 2`)
	started, err := b.Apply("")
	run, log := runstest.Finished(t, tracker, started, err)
	if run.Status != runs.StatusFailed || run.Summary != "Reload SSH: non-zero return code" {
		t.Errorf("run = %+v\n%s", run, log)
	}
	status := b.Status()
	if states(status.Controls) != "unknown pass unknown unknown" ||
		status.Controls[0].Summary != "Changed by the last apply, which did not finish, so the change may not be in effect." {
		t.Errorf("status = %+v", status)
	}

	// A check reports the difference all the same.
	started, err = b.Check("")
	runstest.Finished(t, tracker, started, err)
	if status := b.Status(); states(status.Controls) != "drifted pass unknown unknown" {
		t.Errorf("status = %+v", status)
	}
}

func TestPlaybookThatDoesNotStart(t *testing.T) {
	b, tracker := newBaseline(t, "echo '[ERROR]: A playbook must be a list of plays'; echo '  ^ column 1'; exit 4")
	started, err := b.Check("")
	if run, log := runstest.Finished(t, tracker, started, err); run.Status != runs.StatusFailed || run.Summary != "A playbook must be a list of plays" {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if status := b.Status(); states(status.Controls) != "unknown unknown unknown unknown" {
		t.Errorf("status = %+v", status)
	}
}

func TestInterruptedRun(t *testing.T) {
	b, tracker := newBaseline(t, "echo started; exec sleep 60")
	run, err := b.Apply("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Apply(""); !errors.Is(err, runs.ErrBusy) {
		t.Errorf("second Apply() = %v, want %v", err, runs.ErrBusy)
	}
	for lines := 0; lines < 2; {
		logs, err := tracker.Logs(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		lines = len(logs)
	}
	tracker.Close(context.Background())
	if run, err := tracker.Get(run.ID); err != nil || run.Status != runs.StatusCanceled {
		t.Errorf("run = %+v, %v", run, err)
	}
}

func TestWithoutAnsible(t *testing.T) {
	b, _ := newBaseline(t, "")
	faketool.Hide(t)
	for _, start := range []func(string) (runs.Run, error){b.Check, b.Apply} {
		if _, err := start(""); !errors.Is(err, ErrNotInstalled) {
			t.Errorf("error = %v, want %v", err, ErrNotInstalled)
		}
	}
	status := b.Status()
	if status.State != posture.Unavailable || status.Problem != ErrNotInstalled.Error() || states(status.Controls) != "unknown unknown unknown unknown" ||
		status.Controls[0].Summary != "Unknown, because Ansible is not installed on this host." {
		t.Errorf("status = %+v", status)
	}
}

func TestNotConfigured(t *testing.T) {
	b := New(Config{Playbook: "site.yml"}, runs.NewTracker())
	if _, err := b.Check(""); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Check() = %v, want %v", err, ErrNotConfigured)
	}
	if status := b.Status(); status.State != posture.Unavailable || status.Problem != ErrNotConfigured.Error() || status.Playbook != "" || len(status.Controls) != 0 {
		t.Errorf("status = %+v", status)
	}
}

// TestUntrustedFiles checks that nothing outside of the directory runs, and nothing
// that others can change.
func TestUntrustedFiles(t *testing.T) {
	link := func(t *testing.T, target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	chmod := func(t *testing.T, path string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	for name, test := range map[string]struct {
		playbook string
		prepare  func(t *testing.T, dir string)
		problem  string // empty if the baseline is accepted
	}{
		"playbook": {playbook: "site.yml"},
		"playbook below": {playbook: "plays/host.yaml", prepare: func(t *testing.T, dir string) {
			_ = os.Mkdir(filepath.Join(dir, "plays"), 0o755)
			write(t, filepath.Join(dir, "plays/host.yaml"), "")
		}},
		"link inside":         {playbook: "link.yml", prepare: func(t *testing.T, dir string) { link(t, "site.yml", filepath.Join(dir, "link.yml")) }},
		"traversal":           {playbook: "../outside.yml", problem: "not a path inside"},
		"hidden traversal":    {playbook: "roles/../../outside.yml", problem: "not a path inside"},
		"absolute path":       {playbook: "/etc/passwd", problem: "not a path inside"},
		"empty name":          {playbook: "", problem: "not a path inside"},
		"option":              {playbook: "--version", problem: "cannot find"},
		"missing":             {playbook: "other.yml", problem: "cannot find"},
		"no YAML":             {playbook: "roles", problem: "not a YAML file"},
		"directory":           {playbook: "dir.yml", prepare: func(t *testing.T, dir string) { _ = os.Mkdir(filepath.Join(dir, "dir.yml"), 0o755) }, problem: "not a regular file"},
		"link to the outside": {playbook: "link.yml", prepare: func(t *testing.T, dir string) { link(t, "../outside.yml", filepath.Join(dir, "link.yml")) }, problem: "leads out of"},
		"link of a role":      {playbook: "site.yml", prepare: func(t *testing.T, dir string) { link(t, filepath.Dir(dir), filepath.Join(dir, "roles/other")) }, problem: "leads out of"},
		"dangling link":       {playbook: "site.yml", prepare: func(t *testing.T, dir string) { link(t, "nothing", filepath.Join(dir, "roles/other")) }, problem: "cannot find"},
		"absolute link inside": {playbook: "link.yml", prepare: func(t *testing.T, dir string) {
			root, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			link(t, filepath.Join(root, "roles/../site.yml"), filepath.Join(dir, "link.yml"))
		}},
		"link upwards inside": {playbook: "roles/link.yml", prepare: func(t *testing.T, dir string) { link(t, "../site.yml", filepath.Join(dir, "roles/link.yml")) }},
		"link through a link": {playbook: "roles/link.yml", prepare: func(t *testing.T, dir string) {
			link(t, "roles", filepath.Join(dir, "tasks"))
			link(t, "../tasks/../site.yml", filepath.Join(dir, "roles/link.yml"))
		}},
		// Whoever owns the part on the outside could send it elsewhere after the check.
		"playbook through the outside": {playbook: "link.yml", prepare: func(t *testing.T, dir string) {
			link(t, filepath.Join(dir, "site.yml"), filepath.Join(filepath.Dir(dir), "hop.yml"))
			link(t, "../hop.yml", filepath.Join(dir, "link.yml"))
		}, problem: "leads out of"},
		"variables through the outside": {playbook: "site.yml", prepare: func(t *testing.T, dir string) {
			link(t, filepath.Join(dir, "site.yml"), filepath.Join(filepath.Dir(dir), "hop"))
			link(t, filepath.Join(filepath.Dir(dir), "hop"), filepath.Join(dir, "roles/all.yml"))
		}, problem: "leads out of"},
		"directory through the outside": {playbook: "site.yml", prepare: func(t *testing.T, dir string) {
			link(t, "../"+filepath.Base(dir)+"/roles", filepath.Join(dir, "tasks"))
		}, problem: "leads out of"},
		"link to a sibling": {playbook: "site.yml", prepare: func(t *testing.T, dir string) {
			_ = os.Mkdir(dir+"-other", 0o755)
			link(t, dir+"-other", filepath.Join(dir, "roles/other"))
		}, problem: "leads out of"},
		"links in a circle": {playbook: "a.yml", prepare: func(t *testing.T, dir string) {
			link(t, "b.yml", filepath.Join(dir, "a.yml"))
			link(t, "a.yml", filepath.Join(dir, "b.yml"))
		}, problem: "too many symbolic links"},
		"writable file":      {playbook: "site.yml", prepare: func(t *testing.T, dir string) { chmod(t, filepath.Join(dir, "site.yml"), 0o664) }, problem: "must not be writable"},
		"writable directory": {playbook: "site.yml", prepare: func(t *testing.T, dir string) { chmod(t, filepath.Join(dir, "roles"), 0o777|os.ModeSticky) }, problem: "must not be writable"},
		"writable parent":    {playbook: "site.yml", prepare: func(t *testing.T, dir string) { chmod(t, filepath.Dir(dir), 0o777) }, problem: "must not be writable"},
		"pipe": {playbook: "site.yml", prepare: func(t *testing.T, dir string) {
			if err := syscall.Mkfifo(filepath.Join(dir, "roles/pipe"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, problem: "neither a file nor a directory"},
	} {
		t.Run(name, func(t *testing.T) {
			faketool.Install(t, program, "exit 0")
			dir := newDirectory(t)
			write(t, filepath.Join(filepath.Dir(dir), "outside.yml"), "- hosts: all\n")
			if test.prepare != nil {
				test.prepare(t, dir)
			}
			tracker := runs.NewTracker()
			b := New(Config{Dir: dir, Playbook: test.playbook}, tracker)
			run, err := b.Apply("")
			if test.problem == "" {
				if run, log := runstest.Finished(t, tracker, run, err); run.Status != runs.StatusSucceeded {
					t.Errorf("run = %+v\n%s", run, log)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.problem) {
				t.Errorf("Apply() = %v, want %q", err, test.problem)
			}
			if status := b.Status(); status.State != posture.Unavailable || !strings.Contains(status.Problem, test.problem) {
				t.Errorf("status = %+v", status)
			}
			if len(tracker.List(1)) != 0 {
				t.Error("a run has started")
			}
		})
	}
}

// TestDirectoryBehindLinks checks every directory on the way to the baseline, and
// not only the parents of where it really is.
func TestDirectoryBehindLinks(t *testing.T) {
	base := t.TempDir()
	mkdir := func(name string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(base, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	link := func(target, path string) string {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	real := filepath.Join(mkdir("real", 0o755), "baseline")
	if err := os.Rename(newDirectory(t), real); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	links, open, shared := mkdir("links", 0o755), mkdir("open", 0o777), mkdir("shared", 0o777|os.ModeSticky)
	write(t, filepath.Join(links, "file"), "")

	for name, test := range map[string]struct{ dir, problem string }{
		"no link":            {dir: real},
		"unclean path":       {dir: filepath.Join(base, "links") + "/../real/./baseline/"},
		"link":               {dir: link(real, filepath.Join(links, "absolute"))},
		"relative link":      {dir: link("../real/baseline", filepath.Join(links, "relative"))},
		"link to a link":     {dir: link("relative", filepath.Join(links, "double"))},
		"link to the parent": {dir: filepath.Join(link("../real", filepath.Join(links, "parent")), "baseline")},
		// The directory is sticky, and the link belongs to the user of the agent.
		"link in a shared directory": {dir: link(real, filepath.Join(shared, "baseline"))},
		// Anyone who can write to the directory can replace the link.
		"link in a writable directory":      {dir: link(real, filepath.Join(open, "baseline")), problem: "open must not be writable"},
		"link through a writable directory": {dir: link(filepath.Join(open, "baseline"), filepath.Join(links, "detour")), problem: "open must not be writable"},
		"path through a writable directory": {dir: open + "/../real/baseline", problem: "open must not be writable"},
		"links in a circle":                 {dir: link("circle", filepath.Join(links, "circle")), problem: "too many symbolic links"},
		"dangling link":                     {dir: link("nothing", filepath.Join(links, "dangling")), problem: "does not exist"},
		"file":                              {dir: filepath.Join(links, "file"), problem: "is not a directory"},
		"below a file":                      {dir: filepath.Join(links, "file", "baseline"), problem: "is not a directory"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := checkRoot(test.dir)
			if test.problem != "" {
				if err == nil || !strings.Contains(err.Error(), test.problem) {
					t.Errorf("checkRoot(%s) = %q, %v; want %q", test.dir, got, err, test.problem)
				}
				return
			}
			if err != nil || got != root {
				t.Errorf("checkRoot(%s) = %q, %v; want %q", test.dir, got, err, root)
			}
		})
	}
}

func TestInvalidDirectory(t *testing.T) {
	for dir, problem := range map[string]string{"baseline": "not an absolute path", filepath.Join(t.TempDir(), "missing"): "does not exist"} {
		b := New(Config{Dir: dir, Playbook: "site.yml"}, runs.NewTracker())
		if _, err := b.Check(""); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("Check() in %s = %v, want %q", dir, err, problem)
		}
	}
}

func TestInvalidControls(t *testing.T) {
	for content, problem := range map[string]string{
		"":              "must list between",
		"controls: []":  "must list between",
		"controls: [1]": "is invalid",
		"tasks: []":     "is invalid",
		"controls: [{id: A, name: a, category: b}]":                                  "must consist of",
		"controls: [{id: a, name: a, category: b}, {id: a, name: a, category: b}]":   "not unique",
		"controls: [{id: a, name: '', category: b}]":                                 "needs a short name",
		"controls: [{id: a, name: a, category: b}]\n#" + strings.Repeat("x", 65<<10): "too large",
	} {
		dir := newDirectory(t)
		write(t, filepath.Join(dir, controlsFile), content)
		b := New(Config{Dir: dir, Playbook: "site.yml"}, runs.NewTracker())
		if _, err := b.Check(""); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("Check() with %.60q = %v, want %q", content, err, problem)
		}
	}
}
