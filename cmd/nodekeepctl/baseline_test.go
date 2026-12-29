package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/baseline"
	"github.com/mbrosenberg/nodekeep/internal/agent/baseline/baselinetest"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

func serveBaseline(t *testing.T, create func(*testing.T, *runs.Tracker) *baseline.Baseline) string {
	t.Helper()
	tracker := runs.NewTracker()
	state := create(t, tracker)
	return serveAgent(t, fakeEngine{}, uint32(os.Getuid()), func(opts *agent.Options) { opts.Runs, opts.Baseline = tracker, state })
}

func TestBaselineCheck(t *testing.T) {
	socket := serveBaseline(t, baselinetest.New)
	var out bytes.Buffer
	err := run([]string{"baseline", "check", "--socket", socket}, &out, io.Discard)
	if err == nil || err.Error() != "the host differs from its baseline" {
		t.Errorf("baseline check = %v, want a difference", err)
	}
	for _, want := range []string{
		"STATUS   CONTROL", "pass     SSH root login disabled", "drifted  Docker daemon log rotation", "Differs from the playbook: Configure the Docker daemon.", "\n1 of 2 controls pass, 1 drifted\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := run([]string{"baseline", "check", "--socket", socket, "--json"}, &out, io.Discard); err == nil {
		t.Error("baseline check --json succeeds, want a difference")
	}
	var report struct {
		Run      struct{ Kind, Status, Initiator string }
		Baseline struct{ Controls []struct{ ID, State string } }
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("%v in %s", err, out.String())
	}
	if report.Run.Kind != "RUN_KIND_BASELINE_CHECK" || report.Run.Initiator != "nodekeepctl" || len(report.Baseline.Controls) != 2 || report.Baseline.Controls[1].State != "BASELINE_CONTROL_STATE_DRIFTED" {
		t.Errorf("report = %+v", report)
	}
}

func TestBaselineCheckSucceeds(t *testing.T) {
	socket := serveBaseline(t, baselinetest.New)
	faketool.Install(t, "ansible-playbook", `echo "TASK [ssh_and_users : ssh-root-login | Refuse root login] ***"; echo "ok: [localhost]"`)
	if err := run([]string{"baseline", "check", "--socket", socket}, io.Discard, io.Discard); err != nil {
		t.Errorf("baseline check = %v, want success", err)
	}
	faketool.Install(t, "ansible-playbook", `echo "[ERROR]: the playbook is broken"; exit 4`)
	if err := run([]string{"baseline", "check", "--socket", socket}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "the playbook is broken") {
		t.Errorf("baseline check = %v, want the reason", err)
	}
}

func TestBaselineErrors(t *testing.T) {
	for _, args := range [][]string{{"baseline"}, {"baseline", "apply"}, {"baseline", "check", "extra"}, {"baseline", "check", "--playbook", "other.yml"}} {
		if err := run(args, io.Discard, io.Discard); !errors.Is(err, errUsage) {
			t.Errorf("%q = %v, want a usage error", args, err)
		}
	}
	socket := serveBaseline(t, func(_ *testing.T, tracker *runs.Tracker) *baseline.Baseline {
		return baseline.New(baseline.Config{}, tracker)
	})
	if err := run([]string{"baseline", "check", "--socket", socket}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "no baseline is set up on this host") {
		t.Errorf("baseline check without a baseline = %v", err)
	}
}
