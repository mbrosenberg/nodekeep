// Package operations starts runs on the host and records their history. Each run
// is performed by nodekeep-agent; this package follows it, stores its log, and
// tells users about its progress.
package operations

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	// startTimeout bounds the call that starts a run.
	startTimeout = 30 * time.Second
	// fastPolls is how many times a run is polled at the short interval. Most
	// runs end soon, and a long one can be followed with less effort.
	fastPolls    = 20
	fastInterval = 300 * time.Millisecond
	slowInterval = time.Second
	// lostAfter is how long the agent may be unreachable before a run counts as
	// failed. An update of the agent takes less time.
	lostAfter = 2 * time.Minute
)

// Executor performs runs. Starting one returns at once.
type Executor interface {
	StartSync(ctx context.Context, actor string) (runs.Run, error)
	StartApply(ctx context.Context, stack, commit, actor string) (runs.Run, error)
	StartRestart(ctx context.Context, containerID, actor string) (runs.Run, error)
	// StartScan scans the images of all containers, or of those that the filter
	// names. It returns telemetry.ErrNoTarget if the filter names none.
	StartScan(ctx context.Context, filter telemetry.ScanFilter, actor string) (runs.Run, error)
	StartBackup(ctx context.Context, actor string) (runs.Run, error)
	StartRestoreTest(ctx context.Context, actor string) (runs.Run, error)
	StartUpdate(ctx context.Context, actor string) (runs.Run, error)
	StartBaselineCheck(ctx context.Context, actor string) (runs.Run, error)
	StartBaselineApply(ctx context.Context, actor string) (runs.Run, error)
	// StartImageUpdate changes the tag of the image of a service in the
	// configuration repository, and applies the stack. The commit is the one of
	// the review.
	StartImageUpdate(ctx context.Context, stack, service, tag, commit, actor string) (runs.Run, error)
	// StartFirewallApply brings the firewall of the host to the state in
	// firewall.yaml. The commit is the one of the review, or empty.
	StartFirewallApply(ctx context.Context, commit, actor string) (runs.Run, error)
	// StartSelfUpgrade upgrades Nodekeep on the host to a version like "v1.2.3".
	StartSelfUpgrade(ctx context.Context, version, actor string) (runs.Run, error)
	// Upgrade returns the state of the upgrade of Nodekeep that a run has
	// started. Unlike the run, the executor remembers it after a restart. It
	// returns runs.ErrNotFound if the run has not begun an upgrade.
	Upgrade(ctx context.Context, id string) (runs.Run, error)
	// Run and RunLogs return runs.ErrNotFound for runs that the executor does not
	// know, for example because it was restarted.
	Run(ctx context.Context, id string) (runs.Run, error)
	RunLogs(ctx context.Context, id string, after int) ([]runs.LogLine, error)
}

// Manager is safe for concurrent use.
type Manager struct {
	store    *store.Store
	executor Executor
	events   *sse.Broker
	// changed is called after a run has ended.
	changed func(context.Context, runs.Run)

	ctx       context.Context
	cancel    context.CancelFunc
	followers sync.WaitGroup

	mu     sync.Mutex
	active map[string]bool // by kind and target
}

// NewManager returns a manager. It calls changed with each run that has ended,
// because the state of the host is probably different then.
func NewManager(store *store.Store, executor Executor, events *sse.Broker, changed func(context.Context, runs.Run)) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{store: store, executor: executor, events: events, changed: changed, ctx: ctx, cancel: cancel, active: map[string]bool{}}
}

// Stop ends the wait for runs, without waiting itself. Runs continue on the host,
// and Resume finds them again.
func (m *Manager) Stop() { m.cancel() }

// Close is like Stop, but returns when no run is followed any more.
func (m *Manager) Close() {
	m.Stop()
	m.followers.Wait()
}

// Sync updates the configuration repository. The channel is closed when the run
// has ended.
func (m *Manager) Sync(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindGitSync, Title: "Sync configuration", Target: "git", Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartSync(ctx, actor) })
}

// Apply brings a stack to the state in the given commit.
func (m *Manager) Apply(ctx context.Context, stack, commit, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindStackApply, Title: "Apply " + stack, Target: stack, Actor: actor, CommitSHA: commit}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartApply(ctx, stack, commit, actor) })
}

// Restart restarts a container.
func (m *Manager) Restart(ctx context.Context, container telemetry.Container, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindContainerRestart, Title: "Restart " + container.Name, Target: container.Name, Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartRestart(ctx, container.ID, actor) })
}

// Scan looks for vulnerabilities in the images of the containers: of all of
// them, or of those that the filter names.
func (m *Manager) Scan(ctx context.Context, filter telemetry.ScanFilter, actor string) (runs.Run, <-chan struct{}, error) {
	title := "Scan images for vulnerabilities"
	switch {
	case filter.Image != "":
		title = "Scan the image " + filter.Image
	case filter.Container != "":
		title = "Scan the image of " + filter.Container
	case filter.Stack != "":
		title = "Scan the images of " + filter.Stack
	}
	// One scan at a time, whatever it covers: the target is the same.
	run := runs.Run{Kind: runs.KindSecurityScan, Title: title, Target: runs.TargetImages, Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartScan(ctx, filter, actor) })
}

// Backup backs up the host.
func (m *Manager) Backup(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindBackup, Title: "Back up the host", Target: runs.TargetBackups, Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartBackup(ctx, actor) })
}

// RestoreTest checks whether the latest backup can be restored.
func (m *Manager) RestoreTest(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindRestoreTest, Title: "Test a restore", Target: runs.TargetBackups, Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartRestoreTest(ctx, actor) })
}

// Update installs the updates of the operating system.
func (m *Manager) Update(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindHostUpdates, Title: "Apply host updates", Target: runs.TargetHost, Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartUpdate(ctx, actor) })
}

// CheckBaseline compares the host with its Ansible playbook.
func (m *Manager) CheckBaseline(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindBaselineCheck, Title: "Check host baseline", Target: runs.TargetHost, Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartBaselineCheck(ctx, actor) })
}

// ApplyBaseline brings the host to the state in its Ansible playbook.
func (m *Manager) ApplyBaseline(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindBaselineApply, Title: "Apply host baseline", Target: runs.TargetHost, Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartBaselineApply(ctx, actor) })
}

// UpdateImage changes the tag of the image of a service in the configuration
// repository, and applies the stack.
func (m *Manager) UpdateImage(ctx context.Context, stack, service, tag, commit, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindImageUpdate, Title: fmt.Sprintf("Update %s of %s to %s", service, stack, tag), Target: stack, Actor: actor, CommitSHA: commit}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) {
		return m.executor.StartImageUpdate(ctx, stack, service, tag, commit, actor)
	})
}

// ApplyFirewall brings the firewall of the host to the state in firewall.yaml.
func (m *Manager) ApplyFirewall(ctx context.Context, commit, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindFirewallApply, Title: "Apply firewall rules", Target: runs.TargetHost, Actor: actor, CommitSHA: commit}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartFirewallApply(ctx, commit, actor) })
}

// SelfUpgrade upgrades Nodekeep on the host to the given version.
func (m *Manager) SelfUpgrade(ctx context.Context, version, actor string) (runs.Run, <-chan struct{}, error) {
	run := runs.Run{Kind: runs.KindSelfUpgrade, Title: "Upgrade Nodekeep to " + version, Target: runs.TargetHost, Actor: actor}
	return m.start(ctx, run, func(ctx context.Context) (runs.Run, error) { return m.executor.StartSelfUpgrade(ctx, version, actor) })
}

// claim reserves the target for a run and returns a function that releases it, or
// nil if another run of the same kind has it.
func (m *Manager) claim(run runs.Run) (release func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := run.Kind + " " + run.Target
	if m.active[key] {
		return nil
	}
	m.active[key] = true
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.active, key)
	}
}

// start records a run and then begins it. Nothing happens on the host unless the
// audit log has an entry for it. A run that the agent refuses stays in the
// history as failed.
func (m *Manager) start(ctx context.Context, run runs.Run, begin func(context.Context) (runs.Run, error)) (runs.Run, <-chan struct{}, error) {
	release := m.claim(run)
	if release == nil {
		return runs.Run{}, nil, &telemetry.ConflictError{Reason: "A run for this target is already in progress."}
	}
	// A client that leaves must not separate the run from its record.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	defer cancel()

	run.Status, run.StartedAt = runs.StatusRunning, time.Now()
	run, err := m.store.Runs.Add(ctx, run)
	if err != nil {
		release()
		return runs.Run{}, nil, err
	}
	if err := m.store.AppendAudit(ctx, RequestedEvent(run)); err != nil {
		m.finish(ctx, run, runs.StatusFailed, "Not started, because the audit log is unavailable", "")
		release()
		return runs.Run{}, nil, err
	}
	m.publish(run)

	started, err := begin(ctx)
	if err != nil {
		m.finish(ctx, run, runs.StatusFailed, reason(err), "")
		release()
		return runs.Run{}, nil, err
	}
	run.AgentRunID = started.ID
	if err := m.store.Runs.SetAgentRunID(ctx, run.ID, started.ID); err != nil {
		slog.Error("cannot store the agent's ID of a run", "run", run.ID, "error", err)
	}
	return run, m.follow(run, 0, release), nil
}

// reason describes why the agent did not start a run.
func reason(err error) string {
	var conflict *telemetry.ConflictError
	switch {
	case errors.As(err, &conflict):
		return conflict.Reason
	case errors.Is(err, context.DeadlineExceeded):
		// The answer is missing, which does not mean that nothing happened.
		return "The host agent did not confirm the run in time. The outcome is unknown"
	case errors.Is(err, telemetry.ErrNotFound), errors.Is(err, telemetry.ErrNoStack), errors.Is(err, telemetry.ErrNoService), errors.Is(err, telemetry.ErrNoTarget):
		return "The target does not exist"
	case errors.Is(err, telemetry.ErrInvalid):
		return "The host agent does not accept the request"
	case errors.Is(err, telemetry.ErrUnavailable):
		return "The host agent is unavailable"
	}
	return "The host agent did not start the run"
}

// Resume continues to follow the runs that were in progress when the server
// stopped.
func (m *Manager) Resume(ctx context.Context) error {
	unfinished, err := m.store.Runs.List(ctx, store.RunFilter{Status: runs.StatusRunning, Limit: 1000})
	if err != nil {
		return err
	}
	for _, run := range unfinished {
		var release func()
		if run.AgentRunID != "" {
			release = m.claim(run)
		}
		if release == nil {
			m.finish(ctx, run, runs.StatusFailed, "The server was stopped before the host agent confirmed the run. The outcome is unknown", "")
			continue
		}
		lines, err := m.store.Runs.Logs(ctx, run.ID, 0)
		if err != nil {
			return err
		}
		last := 0
		if len(lines) > 0 {
			last = lines[len(lines)-1].Sequence
		}
		slog.Info("following a run again", "run", run.ID, "kind", run.Kind, "target", run.Target)
		m.follow(run, last, release)
	}
	return nil
}

// follow copies the progress of a run from the agent until it ends. Then it calls
// release and closes the channel.
func (m *Manager) follow(run runs.Run, lastLine int, release func()) <-chan struct{} {
	done := make(chan struct{})
	m.followers.Go(func() {
		defer close(done)
		defer release()
		reachable := time.Now()
		for polls := 0; ; polls++ {
			interval := fastInterval
			if polls >= fastPolls {
				interval = slowInterval
			}
			select {
			case <-m.ctx.Done():
				return
			case <-time.After(interval):
			}

			state, line, err := m.copyProgress(run, lastLine)
			lastLine = line
			if run.Kind == runs.KindSelfUpgrade {
				state, err = m.upgradeState(run, state, err)
			}
			switch {
			case m.ctx.Err() != nil:
				return
			case err == nil:
				reachable = time.Now()
				if !slices.Contains(runs.Statuses, state.Status) {
					// A newer agent may know more. The history cannot store them.
					state.Status = runs.StatusFailed
				}
				// If the end cannot be recorded, the next round tries again.
				if state.Status != runs.StatusRunning && m.finish(m.ctx, run, state.Status, state.Summary, state.CommitSHA) {
					return
				}
			case errors.Is(err, runs.ErrNotFound):
				if m.finish(m.ctx, run, runs.StatusFailed, "The host agent was restarted during the run. The outcome is unknown", "") {
					return
				}
			case time.Since(reachable) > lostAfter:
				slog.Warn("lost a run", "run", run.ID, "error", err)
				if m.finish(m.ctx, run, runs.StatusFailed, "The host agent stopped responding. The outcome is unknown", "") {
					return
				}
			}
		}
	})
	return done
}

// upgradeState returns the state of an upgrade of Nodekeep, given what the agent
// says about its run. The run does not tell how the upgrade ends: the upgrade
// restarts the agent, which ends the run, and the next agent does not know it.
// The record that the agent keeps of the upgrade does, also after this server
// was restarted too.
func (m *Manager) upgradeState(run, state runs.Run, err error) (runs.Run, error) {
	switch {
	case err == nil && state.Status == runs.StatusRunning:
		// The record ends with the run or after it, so it has nothing to add yet.
		return state, nil
	case err != nil && !errors.Is(err, runs.ErrNotFound):
		return state, err
	}
	recorded, recordErr := m.executor.Upgrade(m.ctx, run.AgentRunID)
	if errors.Is(recordErr, runs.ErrNotFound) {
		// The run has ended before the upgrade began, and tells why, or the agent
		// has lost both.
		return state, err
	}
	return recorded, recordErr
}

// copyProgress stores new log lines of a run. It returns the state of the run
// and the number of the last line.
func (m *Manager) copyProgress(run runs.Run, lastLine int) (runs.Run, int, error) {
	// The state first: once a run has ended, its log is complete.
	state, err := m.executor.Run(m.ctx, run.AgentRunID)
	if err != nil {
		return runs.Run{}, lastLine, err
	}
	lines, err := m.executor.RunLogs(m.ctx, run.AgentRunID, lastLine)
	if err != nil {
		return runs.Run{}, lastLine, err
	}
	if len(lines) == 0 {
		return state, lastLine, nil
	}
	if err := m.store.Runs.AppendLogs(m.ctx, run.ID, lines); err != nil {
		return runs.Run{}, lastLine, err
	}
	m.publish(run)
	return state, lines[len(lines)-1].Sequence, nil
}

// RequestedEvent returns the audit record for the start of a run.
func RequestedEvent(run runs.Run) store.AuditRecord {
	detail := "run " + run.ID + " requested"
	if run.CommitSHA != "" {
		detail += fmt.Sprintf(" at commit %.12s", run.CommitSHA)
	}
	return store.AuditRecord{Actor: run.Actor, Action: run.Kind, Target: run.Target, Outcome: store.OutcomeSuccess, Detail: detail}
}

// FinishedEvent returns the audit record for the end of a run.
func FinishedEvent(run runs.Run) store.AuditRecord {
	outcome := store.OutcomeSuccess
	if run.Status != runs.StatusSucceeded {
		outcome = store.OutcomeFailure
	}
	return store.AuditRecord{
		Actor: run.Actor, Action: "run.finish", Target: run.Target, Outcome: outcome,
		Detail: fmt.Sprintf("run %s %s: %s", run.ID, run.Status, run.Summary),
	}
}

// finish records the end of a run in the history and in the audit log. It reports
// whether the history has it. Otherwise, the run still counts as in progress.
func (m *Manager) finish(ctx context.Context, run runs.Run, status, summary, commit string) bool {
	// Past this point, the end of the run must be recorded even during a shutdown.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	defer cancel()
	finished, err := m.store.Runs.Finish(ctx, run.ID, status, summary, commit, time.Now())
	if err != nil {
		slog.Error("cannot record the end of a run", "run", run.ID, "error", err)
		return false
	}
	if err := m.store.AppendAudit(ctx, FinishedEvent(finished)); err != nil {
		slog.Error("cannot record audit event", "action", "run.finish", "error", err)
	}
	// First, so that nobody who reacts to the event sees the state from before.
	if m.changed != nil {
		m.changed(ctx, finished)
	}
	m.publish(finished)
	return true
}

// publish tells administrators about the state of a run. New subscribers load
// the history instead, so the event is not kept.
func (m *Manager) publish(run runs.Run) {
	if err := m.events.Publish("run.updated", "", true, run); err != nil {
		slog.Error("cannot publish event", "event", "run.updated", "error", err)
	}
}
