package demo

import (
	"context"
	"fmt"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// How long ago the baseline was applied and checked the last time when the demo
// starts. The history contains these runs. In between, someone has changed the
// configuration of Docker.
const (
	baselineApplyAgo = 27 * time.Hour
	baselineCheckAgo = 2 * time.Hour
	baselineTook     = 38 * time.Second
)

// driftedControl is the control that differs until the baseline is applied.
const driftedControl = "docker-log-rotation"

// baselineControl is a control with the task that examines it.
type baselineControl struct {
	id, name, category string
	role, task         string
	summary            string
}

// baselineControls are those of deploy/ansible/controls.yml.
var baselineControls = []baselineControl{
	{"ssh-root-login", "SSH root login disabled", "Access", "ssh_and_users", "Install the SSH server settings", "PermitRootLogin and password authentication are off."},
	{"ansible-user", "Dedicated ansible service user", "Access", "ssh_and_users", "Create the service user", "The user ansible exists and signs in with a key only."},
	{"ufw-default-deny", "UFW default-deny firewall", "Network", "firewall", "Compare the firewall with the rules", "Only SSH, HTTP, and HTTPS accept connections."},
	{"zram-swap", "zram compressed swap active", "Memory", "zram", "Expect an active zram device", "/dev/zram0 is in use as swap."},
	{driftedControl, "Docker daemon log rotation", "Containers", "docker_host", "Configure the Docker daemon", "Container logs are limited to 3 files of 10 MB."},
	{"agent-socket", "Agent Unix socket 0660", "Nodekeep", "nodekeep_agent", "Expect a private socket", "Only root and the group nodekeep can connect."},
	{"server-hardening", "Server non-root read-only rootfs", "Nodekeep", "nodekeep_agent", "Expect a hardened server container", "The container runs as user 65532 and cannot change its files."},
	{"openbao-auto-unseal", "OpenBao auto-unseal configured", "Secrets", "nodekeep_agent", "Expect OpenBao to unseal itself", "OpenBao is unsealed and uses a static key."},
	{"restic-timer", "Nightly restic backup timer", "Backups", "nodekeep_agent", "Expect an active backup timer", "The timer nodekeep-backup is active."},
	{"audit-chain", "Audit hash chain verified", "Audit", "nodekeep_agent", "Verify the audit log", "Every event matches the hash of its predecessor."},
}

// baseline is the state of the host baseline.
type baseline struct {
	drifted   bool
	runID     string
	applied   bool // whether the last run was an apply
	checkedAt time.Time
}

func initialBaseline(now time.Time) baseline {
	return baseline{drifted: true, checkedAt: now.Add(-baselineCheckAgo).UTC().Truncate(time.Second)}
}

// Baseline implements telemetry.MaintenanceSource.
func (s *Source) Baseline(context.Context) (telemetry.Baseline, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.baseline
	result := telemetry.Baseline{
		Playbook: "site.yml", Runner: telemetry.ToolStatus{Status: telemetry.ToolReady},
		LastCheckedAt: &state.checkedAt,
		LastResult:    &telemetry.BaselineResult{AgentRunID: state.runID, FinishedAt: state.checkedAt, Applied: state.applied, Status: telemetry.OutcomeSucceeded},
	}
	controls := make([]telemetry.BaselineControl, 0, len(baselineControls))
	for _, item := range baselineControls {
		control := telemetry.BaselineControl{ID: item.id, Name: item.name, Category: item.category, Status: telemetry.BaselinePass, Summary: item.summary}
		if item.id == driftedControl && state.drifted {
			control.Status, control.Summary = telemetry.BaselineDrifted, "Differs from the playbook: "+item.task+"."
		}
		controls = append(controls, control)
	}
	result.SetControls(controls)
	return result, nil
}

// StartBaselineCheck implements operations.Executor.
func (s *Source) StartBaselineCheck(_ context.Context, actor string) (runs.Run, error) {
	return s.startBaseline(runs.KindBaselineCheck, actor)
}

// StartBaselineApply implements operations.Executor.
func (s *Source) StartBaselineApply(_ context.Context, actor string) (runs.Run, error) {
	return s.startBaseline(runs.KindBaselineApply, actor)
}

func (s *Source) startBaseline(kind, actor string) (runs.Run, error) {
	apply := kind == runs.KindBaselineApply
	return s.start(runs.Run{Kind: kind, Target: runs.TargetHost, Actor: actor}, func(id string, step func(string, ...any)) string {
		s.mu.Lock()
		drifted := s.baseline.drifted
		s.mu.Unlock()
		for _, line := range playbookLog(apply, drifted) {
			step("%s", line)
		}
		drifted = drifted && !apply
		// The store keeps microseconds.
		now := time.Now().UTC().Truncate(time.Microsecond)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.baseline.drifted, s.baseline.runID, s.baseline.applied, s.baseline.checkedAt = drifted, id, apply, now
		return baselineSummary(drifted)
	})
}

// playbookLog returns the log of a run. It is shorter than that of Ansible.
func playbookLog(apply, drifted bool) []string {
	log := []string{"Comparing the host with site.yml. This changes nothing"}
	if apply {
		log[0] = "Applying site.yml"
	}
	for _, item := range baselineControls {
		task := fmt.Sprintf("TASK [%s : %s | %s]", item.role, item.id, item.task)
		switch {
		case item.id != driftedControl || !drifted:
			log = append(log, task+" ok")
		case apply:
			log = append(log, task+" changed", "RUNNING HANDLER [docker_host : Restart Docker] changed")
		default:
			log = append(log, task+" changed", "--- before: /etc/docker/daemon.json", "+++ after: /etc/docker/daemon.json",
				`+  "log-opts": {"max-file": "3", "max-size": "10m"}`)
		}
	}
	return log
}

func baselineSummary(drifted bool) string {
	total := len(baselineControls)
	if drifted {
		return fmt.Sprintf("%d of %d controls pass, 1 drifted", total-1, total)
	}
	return fmt.Sprintf("%d of %d controls pass", total, total)
}
