package stack

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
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

func (b *browser) checkHardening() *nodekeepv1.Run {
	b.Helper()
	return b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_CheckHardening{CheckHardening: &nodekeepv1.CheckHardening{}}})
}

func fixHardening(ids ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_FixHardening{FixHardening: &nodekeepv1.FixHardening{RuleIds: ids}}}
}

func acceptHardening(reason string, ids ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptHardening{AcceptHardening: &nodekeepv1.AcceptHardening{RuleIds: ids, Accepted: reason != "", Reason: reason}}}
}

// withoutAnswer lets the questions of runs end soon while it does something. Everywhere else
// they have the time of a real node, so that no answer comes too late on a busy computer.
func (s *Stack) withoutAnswer(t *testing.T, do func()) {
	t.Helper()
	usual := s.trial
	s.trial = time.Second
	s.restart(t)
	do()
	s.trial = usual
	s.restart(t)
}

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
	var run *nodekeepv1.Run
	var lines []string
	s.withoutAnswer(t, func() { run, lines = b.apply(fixHardening("umask", "sudo-log")) })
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
	s.withoutAnswer(t, func() { run, _ = b.apply(fixHardening("sudo-log")) })
	if run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || there(access) {
		t.Errorf("run = %v, access = %v", run, there(access))
	}
}

// What the node cannot fulfill is neither open nor accepted, and nobody can fix it.
func TestImpossibleRules(t *testing.T) {
	s, b := admin(t)
	run := b.checkHardening()
	response, err := b.api.ListHardening(t.Context(), connect.NewRequest(&nodekeepv1.ListHardeningRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	open := 0
	for _, rule := range response.Msg.GetRules() {
		if rule.GetState() == nodekeepv1.HardeningState_HARDENING_STATE_OPEN {
			open++
		}
	}
	if want := fmt.Sprintf("%d rules are open.", open); run.GetSummary() != want {
		t.Errorf("summary = %q, want %q", run.GetSummary(), want)
	}
	rule := b.rule("audit-users")
	if rule.GetState() != nodekeepv1.HardeningState_HARDENING_STATE_IMPOSSIBLE || rule.GetCanFix() || len(rule.GetProblems()) != 1 {
		t.Errorf("without an audit log: %v", rule)
	}
	b.refused(fixHardening("audit-users"))

	// The kernel of the next start has one.
	if err := os.MkdirAll(filepath.Join(s.Host.Root, "proc/self"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Host.Root, "proc/self/loginuid"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.checkHardening()
	if rule := b.rule("audit-users"); rule.GetState() != nodekeepv1.HardeningState_HARDENING_STATE_OPEN || !rule.GetCanFix() {
		t.Errorf("with an audit log: %v", rule)
	}
}

func TestFixChosenRules(t *testing.T) {
	_, b := admin(t)
	b.checkHardening()
	if rule := b.rule("umask"); !slices.Contains(rule.GetLines(), "+umask 027") || len(rule.GetEffects()) != 0 {
		t.Errorf("umask = %v", rule)
	}
	if rule := b.rule("ssh-hosts"); len(rule.GetEffects()) != 1 {
		t.Errorf("no word about the trial: %v", rule)
	}
	if rule := b.rule("send-redirects"); len(rule.GetLines()) == 0 || !strings.HasPrefix(rule.GetLines()[0], "/etc/sysctl.d/") {
		t.Errorf("the file that lasts does not come first: %q", rule.GetLines())
	}
	// One that comes twice counts once.
	run := b.must(fixHardening("umask", "clients", "umask"))
	if run.GetTitle() != "Fix 2 rules" {
		t.Errorf("title = %q", run.GetTitle())
	}
	for id, want := range map[string]nodekeepv1.HardeningState{
		"umask": nodekeepv1.HardeningState_HARDENING_STATE_FULFILLED, "clients": nodekeepv1.HardeningState_HARDENING_STATE_FULFILLED,
		"docker-group": nodekeepv1.HardeningState_HARDENING_STATE_OPEN, "sharing": nodekeepv1.HardeningState_HARDENING_STATE_OPEN,
	} {
		if rule := b.rule(id); rule.GetState() != want || want == nodekeepv1.HardeningState_HARDENING_STATE_FULFILLED && len(rule.GetLines()) > 0 {
			t.Errorf("%s = %v, want %s", id, rule, want)
		}
	}

	b.refused(fixHardening("docker-group", "unknown"))
	b.refused(fixHardening("umask"))
	// Without IP forwarding, no container has a network.
	b.refused(fixHardening("docker-group", "forwarding"))
	// The others are fixed all the same.
	if run := b.must(fixHardening("umask", "docker-group")); run.GetTitle() != "Fix: Nobody uses Docker without sudo" {
		t.Errorf("title = %q", run.GetTitle())
	}
}

// An update does not check the rules again, and the user can fix them all the same.
func TestRulesFromOlderVersion(t *testing.T) {
	s, b := admin(t)
	older := map[string]any{"at": time.Now(), "rules": map[string]any{"ssh-hosts": map[string]any{"fixable": true}, "docker-logs": map[string]any{"fixable": true}, "umask": map[string]any{"fixable": true}}}
	if err := s.Store.SaveFact(t.Context(), "hardening", "@node", older); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"ssh-hosts": 1, "docker-logs": 1, "umask": 0} {
		if rule := b.rule(id); !rule.GetCanFix() || len(rule.GetEffects()) != want {
			t.Errorf("%s = %v", id, rule)
		}
	}
}

func TestAcceptRules(t *testing.T) {
	s, b := admin(t)
	b.checkHardening()
	const older, newer = "The television needs it.", "Not at home."
	b.must(acceptHardening(older, "sharing"))
	accepted := func(want map[string]string) {
		t.Helper()
		for id, reason := range want {
			if rule := b.rule(id); (rule.GetState() == nodekeepv1.HardeningState_HARDENING_STATE_ACCEPTED) != (reason != "") || rule.GetReason() != reason {
				t.Errorf("%s = %v, want the reason %q", id, rule, reason)
			}
		}
	}
	docker := b.rule("forwarding").GetReason()

	run := b.must(acceptHardening(newer, "sharing", "clients", "umask", "forwarding"))
	accepted(map[string]string{"sharing": newer, "clients": newer, "umask": newer, "forwarding": newer, "docker-group": ""})
	b.undo(run)
	accepted(map[string]string{"sharing": older, "clients": "", "umask": "", "forwarding": docker})

	run = b.must(acceptHardening("", "sharing", "forwarding", "clients"))
	if run.GetTitle() != "End the acceptance of 2 rules" {
		t.Errorf("title = %q", run.GetTitle())
	}
	accepted(map[string]string{"sharing": "", "forwarding": "", "clients": ""})
	b.undo(run)
	accepted(map[string]string{"sharing": older, "forwarding": docker, "clients": ""})

	// One that ends by itself is open again after that, and a day of the past ends nothing.
	until := func(at time.Time) *nodekeepv1.Change {
		change := acceptHardening(newer, "umask")
		change.GetAcceptHardening().UntilTime = timestamppb.New(at)
		return change
	}
	b.refused(until(time.Now().AddDate(0, 0, -1)))
	b.refused(until(time.Now().AddDate(2, 0, 0)))
	end := time.Now().Add(time.Hour)
	b.must(until(end))
	if got := b.rule("umask").GetUntilTime(); !got.AsTime().Equal(end) {
		t.Errorf("until = %v", got)
	}
	run = b.must(acceptHardening("", "umask"))
	b.undo(run)
	if got := b.rule("umask").GetUntilTime(); !got.AsTime().Equal(end) {
		t.Errorf("after the undo, until = %v", got)
	}
	over := map[string]any{"accepted": true, "reason": newer, "until": time.Now().Add(-time.Hour)}
	for _, id := range []string{"umask", "forwarding"} {
		if err := store.Save(t.Context(), s.Store, "Alex", "hardening", id, over); err != nil {
			t.Fatal(err)
		}
	}
	// Nodekeep does not accept one itself after the user has, and does not do so any more.
	accepted(map[string]string{"umask": "", "forwarding": ""})

	// What an undo brings back can be over by then. That does not keep the others back.
	soon := time.Now().Add(2 * time.Second)
	b.must(until(soon))
	run = b.must(acceptHardening(older, "umask", "clients", "sharing"))
	if run.GetTitle() != "Accept 2 rules" {
		t.Errorf("title = %q", run.GetTitle())
	}
	time.Sleep(time.Until(soon))
	b.undo(run)
	accepted(map[string]string{"umask": "", "clients": "", "sharing": older})

	b.refused(acceptHardening(newer, "umask", "unknown"))
	b.refused(acceptHardening(newer))
	b.refused(acceptHardening(older, "sharing"))
	b.refused(acceptHardening("", "umask"))
}

// TestContainersAfterTheCheck checks that a new app with power over the node shows at once, without
// another check.
func TestContainersAfterTheCheck(t *testing.T) {
	_, b := admin(t)
	powerful := func() (names []string) {
		t.Helper()
		response, err := b.api.ListHardening(t.Context(), connect.NewRequest(&nodekeepv1.ListHardeningRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if len(response.Msg.GetContainers()) == 0 {
			t.Error("there is no container")
		}
		for _, container := range response.Msg.GetContainers() {
			if len(container.GetPowers()) > 0 {
				names = append(names, container.GetName())
			}
			if strings.HasPrefix(container.GetName(), "nodekeep") || strings.HasPrefix(container.GetName(), "traefik") {
				t.Errorf("%s belongs to Nodekeep", container.GetName())
			}
		}
		return names
	}
	before := powerful()
	b.checkHardening()
	problems := len(b.rule("docker-power").GetProblems())
	b.must(addApp(&nodekeepv1.AddApp{Name: "links", Compose: "services: {web: {image: 'ghcr.io/example/photos:2.4.1', privileged: true}}"}))
	if after := powerful(); len(after) != len(before)+1 || !slices.Contains(after, "links-web") {
		t.Errorf("containers with power = %v, before %v", after, before)
	}
	if rule := b.rule("docker-power"); rule.GetState() != nodekeepv1.HardeningState_HARDENING_STATE_OPEN || len(rule.GetProblems()) <= problems {
		t.Errorf("rule = %v", rule)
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
