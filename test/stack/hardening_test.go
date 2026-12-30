package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func (b *browser) rule(id string) *nodekeepv1.HardeningRule {
	b.Helper()
	response, err := b.api.ListHardening(b.Context(), connect.NewRequest(&nodekeepv1.ListHardeningRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, rule := range response.Msg.GetRules() {
		if rule.GetId() == id {
			return rule
		}
	}
	b.Fatalf("there is no rule %s", id)
	return nil
}

// look performs a change that only looks at something, without a passkey.
func (b *browser) look(change *nodekeepv1.Change) (*nodekeepv1.Run, []string) {
	b.Helper()
	response, err := b.api.ApplyPlan(b.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: b.plan(change).GetId()}))
	if err != nil {
		b.Fatal(err)
	}
	run, lines := b.follow(response.Msg.GetRun().GetId())
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		b.Fatalf("run = %v, log:\n%s", run, strings.Join(lines, "\n"))
	}
	return run, lines
}

func (b *browser) checkHardening() {
	b.Helper()
	b.look(&nodekeepv1.Change{Change: &nodekeepv1.Change_CheckHardening{CheckHardening: &nodekeepv1.CheckHardening{}}})
}

func fixHardening(ids ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_FixHardening{FixHardening: &nodekeepv1.FixHardening{RuleIds: ids}}}
}

// Nobody waits for minutes in a test.
func init() { trial = time.Second }

func undo(run *nodekeepv1.Run) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: run.GetId()}}}
}

func TestHardening(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	b.checkHardening()
	if rule := b.rule("forwarding"); rule.GetState() != nodekeepv1.HardeningState_HARDENING_STATE_ACCEPTED || !strings.Contains(rule.GetReason(), "Docker") {
		t.Errorf("IP forwarding = %v", rule)
	}
	if rule := b.rule("sudo-log"); rule.GetState() != nodekeepv1.HardeningState_HARDENING_STATE_OPEN || !rule.GetCanFix() {
		t.Errorf("the log of sudo = %v", rule)
	}

	// The change of how people sign in goes back, because nobody presses Keep. The other
	// one stays.
	const settings, access = "etc/profile.d/nodekeep-umask.sh", "etc/sudoers.d/nodekeep-sudo-log"
	there := func(name string) bool {
		_, err := os.Stat(filepath.Join(s.Host.Root, name))
		return err == nil
	}
	run, lines := b.apply(fixHardening("umask", "sudo-log"))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !there(settings) || there(access) {
		t.Fatalf("run = %v, settings = %v, access = %v, log:\n%s", run, there(settings), there(access), strings.Join(lines, "\n"))
	}
	if b.rule("umask").GetState() != nodekeepv1.HardeningState_HARDENING_STATE_FULFILLED || b.rule("sudo-log").GetState() != nodekeepv1.HardeningState_HARDENING_STATE_OPEN {
		t.Errorf("umask = %v, the log of sudo = %v", b.rule("umask"), b.rule("sudo-log"))
	}
	if run, lines = b.apply(undo(run)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || there(settings) {
		t.Errorf("undo = %v, settings = %v, log:\n%s", run, there(settings), strings.Join(lines, "\n"))
	}

	// Alone, it fails.
	if run, _ = b.apply(fixHardening("sudo-log")); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || there(access) {
		t.Errorf("run = %v, access = %v", run, there(access))
	}
}

// Reading the whole disk again takes too long, and still an undo opens the rule again.
func TestUndoOfASlowRule(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	file := filepath.Join(s.Host.Root, "home/alex/open")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o666); err != nil { //nolint:gosec // It has to be wrong.
		t.Fatal(err)
	}
	b.checkHardening()
	run, _ := b.apply(fixHardening("everyone"))
	if rule := b.rule("everyone"); rule.GetState() != nodekeepv1.HardeningState_HARDENING_STATE_FULFILLED {
		t.Fatalf("after the fix: %v", rule)
	}
	b.apply(undo(run))
	if rule := b.rule("everyone"); rule.GetState() != nodekeepv1.HardeningState_HARDENING_STATE_OPEN || !rule.GetCanFix() {
		t.Errorf("after the undo: %v", rule)
	}
}
