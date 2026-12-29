// Package baseline compares the host with an Ansible playbook, and applies it. The
// playbook, its variables, and all arguments are fixed by the configuration of the
// agent.
package baseline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	program = "ansible-playbook"
	// A check only reads. An apply may download and install packages.
	checkTimeout = 15 * time.Minute
	applyTimeout = time.Hour
)

var (
	// ErrNotInstalled means that Ansible is missing.
	ErrNotInstalled = errors.New("ansible-playbook is not installed on this host")
	// ErrNotConfigured means that the agent has no baseline directory.
	ErrNotConfigured = errors.New("no baseline is set up on this host")
)

// State is the state of a control.
type State int

// States of a control. It is unknown until a run has reached it.
const (
	Unknown State = iota
	Pass
	Drifted
	Failed
)

// Control is one requirement of the baseline.
type Control struct {
	ID, Name, Category string
	State              State
	// Summary describes the state in one sentence.
	Summary string
}

// Result describes the last run.
type Result struct {
	Run string
	// Kind is runs.KindBaselineCheck or runs.KindBaselineApply.
	Kind       string
	FinishedAt time.Time
	// Problem is empty if the playbook ran to its end.
	Problem string
}

// Status describes the baseline.
type Status struct {
	State posture.ToolState
	// Problem explains a state that needs attention.
	Problem string
	// Playbook is empty if no baseline is set up.
	Playbook string
	Controls []Control
	// Last is nil if there was no run since the agent started.
	Last *Result
}

// Config tells where the baseline is.
type Config struct {
	// Dir is empty if no baseline is set up.
	Dir string
	// Playbook is a path in Dir.
	Playbook string
}

// Baseline is safe for concurrent use.
type Baseline struct {
	config  Config
	tracker *runs.Tracker

	mu       sync.Mutex
	last     *Result
	controls []Control // as the last run left them
}

// New returns the baseline that config describes.
func New(config Config, tracker *runs.Tracker) *Baseline {
	return &Baseline{config: config, tracker: tracker}
}

// files are the verified parts of the baseline.
type files struct {
	root, playbook string
	controls       []Control
}

func (b *Baseline) files() (files, error) {
	if b.config.Dir == "" {
		return files{}, ErrNotConfigured
	}
	root, err := checkRoot(b.config.Dir)
	if err != nil {
		return files{}, err
	}
	playbook, err := checkPlaybook(root, b.config.Playbook)
	if err != nil {
		return files{}, err
	}
	controls, err := readControls(root)
	if err != nil {
		return files{}, err
	}
	return files{root: root, playbook: playbook, controls: controls}, nil
}

// Status returns the state of the controls when they were last examined. It runs
// nothing.
func (b *Baseline) Status() Status {
	found, err := b.files()
	if err != nil {
		status := Status{State: posture.Unavailable, Problem: err.Error()}
		if b.config.Dir != "" {
			status.Playbook = b.config.Playbook
		}
		return status
	}
	status := Status{Playbook: b.config.Playbook, Controls: found.controls}
	if !command.Installed(program) {
		status.State, status.Problem = posture.Unavailable, ErrNotInstalled.Error()
		for i := range status.Controls {
			status.Controls[i].Summary = "Unknown, because Ansible is not installed on this host."
		}
		return status
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range status.Controls {
		control := &status.Controls[i]
		control.Summary = "Not checked yet."
		// The list may have changed since the last run.
		if known := slices.IndexFunc(b.controls, func(old Control) bool { return old.ID == control.ID }); known >= 0 {
			control.State, control.Summary = b.controls[known].State, b.controls[known].Summary
		}
	}
	if b.last != nil {
		last := *b.last
		status.Last = &last
		if last.Problem != "" {
			verb := "check"
			if last.Kind == runs.KindBaselineApply {
				verb = "apply"
			}
			status.State, status.Problem = posture.Degraded, fmt.Sprintf("the last %s failed: %s", verb, last.Problem)
		}
	}
	return status
}

// Check begins a run that compares the host with the playbook. It changes
// nothing.
func (b *Baseline) Check(actor string) (runs.Run, error) {
	return b.start(runs.KindBaselineCheck, actor, checkTimeout)
}

// Apply begins a run that brings the host to the state in the playbook. Repeating
// an interrupted run is safe.
func (b *Baseline) Apply(actor string) (runs.Run, error) {
	return b.start(runs.KindBaselineApply, actor, applyTimeout)
}

func (b *Baseline) start(kind, actor string, timeout time.Duration) (runs.Run, error) {
	if _, err := b.files(); err != nil {
		return runs.Run{}, err
	}
	if !command.Installed(program) {
		return runs.Run{}, ErrNotInstalled
	}
	run := runs.Run{Kind: kind, Target: runs.TargetHost, Actor: actor}
	return b.tracker.StartHeavy(run, timeout, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		controls, err := b.play(ctx, kind == runs.KindBaselineApply, timeout, log)
		last := &Result{Run: log.Run(), Kind: kind, FinishedAt: time.Now().UTC().Truncate(time.Microsecond)}
		if err != nil {
			last.Problem = err.Error()
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		b.last = last
		if controls != nil {
			b.controls = controls
		}
		return runs.Result{Summary: summarize(controls)}, err
	})
}

// play runs the playbook. It returns the controls also after a failure, unless the
// playbook could not start.
func (b *Baseline) play(ctx context.Context, apply bool, timeout time.Duration, log *runs.Log) ([]Control, error) {
	// Again, because the run may have waited for others.
	found, err := b.files()
	if err != nil {
		return nil, err
	}
	home, err := os.MkdirTemp("", "nodekeep-baseline-")
	if err != nil {
		return nil, errors.New("cannot create a temporary directory")
	}
	defer func() { _ = os.RemoveAll(home) }()
	config, err := ansibleConfig(found.root, home)
	if err != nil {
		return nil, err
	}

	args := []string{program,
		// Only this host, whatever inventories exist.
		"--inventory", "localhost,", "--connection", "local",
		// The agent is root already, and the host may lack sudo. The other variable
		// tells the playbook that a restart of the agent would end it.
		"--extra-vars", `{"ansible_become": false, "nodekeep_managed_run": true}`,
	}
	if apply {
		log.Info("Applying %s", b.config.Playbook)
	} else {
		log.Info("Comparing the host with %s. This changes nothing", b.config.Playbook)
		args = append(args, "--check", "--diff")
	}
	var output report
	err = command.Command{
		Dir: found.root, Env: environment(home, config), Timeout: timeout, Args: append(args, found.playbook),
	}.Stream(ctx, func(line string) string {
		line = command.WithoutCredentials(line)
		if header.MatchString(line) {
			line = strings.TrimRight(line, "* ")
		}
		if output.add(line) == runs.LevelWarn {
			log.Warn("%s", line)
		} else {
			log.Info("%s", line)
		}
		return line
	})
	output.evaluate(found.controls, apply, err == nil)
	if err != nil && ctx.Err() == nil {
		if reason := output.failure(); reason != "" {
			err = errors.New(runs.CleanText(reason))
		}
	}
	return found.controls, err
}

// ansibleConfig returns the configuration of the baseline, or an empty file.
// Otherwise, Ansible would look for one in other directories.
func ansibleConfig(root, home string) (string, error) {
	if _, err := os.Lstat(filepath.Join(root, configFile)); err == nil {
		return resolve(root, configFile)
	}
	path := filepath.Join(home, configFile)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return "", errors.New("cannot write to the temporary directory")
	}
	return path, nil
}

// environment returns the environment of Ansible. It overrides ansible.cfg, so that
// the output has the format that report expects.
func environment(home, config string) []string {
	return command.Environment(
		"LC_ALL=C.UTF-8", // Ansible refuses other encodings.
		// The playbook installs packages. If needrestart is installed, it only lists
		// services. Otherwise, it could restart the agent, and so end the playbook and
		// the package manager.
		"NEEDRESTART_MODE=l",
		"ANSIBLE_CONFIG="+config,
		"ANSIBLE_HOME="+home,
		"ANSIBLE_LOCAL_TEMP="+filepath.Join(home, "local"),
		"ANSIBLE_REMOTE_TEMP="+filepath.Join(home, "remote"),
		"ANSIBLE_STDOUT_CALLBACK=default",
		"ANSIBLE_CALLBACK_RESULT_FORMAT=json",
		"ANSIBLE_CHECK_MODE_MARKERS=false",
		"ANSIBLE_DISPLAY_OK_HOSTS=true",
		"ANSIBLE_DISPLAY_SKIPPED_HOSTS=true",
		"ANSIBLE_DISPLAY_FAILED_STDERR=false",
		"ANSIBLE_NOCOLOR=true",
		"ANSIBLE_FORCE_COLOR=false",
		"ANSIBLE_NOCOWS=true",
		"ANSIBLE_RETRY_FILES_ENABLED=false",
		"PYTHONDONTWRITEBYTECODE=1",
	)
}

// summarize counts the controls by state.
func summarize(controls []Control) string {
	counts := map[State]int{}
	for _, control := range controls {
		counts[control.State]++
	}
	parts := []string{fmt.Sprintf("%d of %s", counts[Pass], runs.Count(len(controls), "control passes", "controls pass"))}
	for _, item := range []struct {
		state State
		label string
	}{{Drifted, "drifted"}, {Failed, "failed"}, {Unknown, "unknown"}} {
		if count := counts[item.state]; count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count, item.label))
		}
	}
	return strings.Join(parts, ", ")
}
