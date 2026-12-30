package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// The node of the test starts with a kernel that has no audit log, and later with one that has it.
func TestAnotherKernelMakesRulesPossible(t *testing.T) {
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	host := &fake.Host{Root: t.TempDir()}
	if err := host.MakeNode(); err != nil {
		t.Fatal(err)
	}
	node := &hardening.Node{
		Root: host.Root, Runner: host, Packages: debian.Packages{Runner: host},
		Containers: func(context.Context) ([]hardening.Container, error) { return nil, nil },
	}
	s := &service{Options: Options{Store: db, Hardening: node}}

	// Nobody has checked yet, and a restart must not look like a check.
	if err := s.checkMissingRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	if response, err := s.ListHardening(t.Context(), connect.NewRequest(&nodekeepv1.ListHardeningRequest{})); err != nil || response.Msg.GetCheckTime() != nil {
		t.Fatalf("a restart has checked the node: %v, %v", response, err)
	}

	accepted := store.Save(t.Context(), db, "test", kindHardening, "audit-sudo", hardeningDecision{Accepted: true, Reason: "No audit log."})
	_, err = s.checkHardening(t.Context(), hardening.Rules)
	if err := errors.Join(accepted, err); err != nil {
		t.Fatal(err)
	}
	expect := func(when string, want nodekeepv1.HardeningState) {
		t.Helper()
		response, err := s.ListHardening(t.Context(), connect.NewRequest(&nodekeepv1.ListHardeningRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		states := map[string]nodekeepv1.HardeningState{}
		for _, rule := range response.Msg.GetRules() {
			states[rule.GetId()] = rule.GetState()
		}
		if states["audit-users"] != want || states["audit-sudo"] != nodekeepv1.HardeningState_HARDENING_STATE_ACCEPTED || states["umask"] != nodekeepv1.HardeningState_HARDENING_STATE_OPEN {
			t.Errorf("%s: users = %v, sudo = %v, umask = %v", when, states["audit-users"], states["audit-sudo"], states["umask"])
		}
	}
	expect("without an audit log", nodekeepv1.HardeningState_HARDENING_STATE_IMPOSSIBLE)
	if err := errors.Join(os.MkdirAll(filepath.Join(host.Root, "proc/self"), 0o700), os.WriteFile(filepath.Join(host.Root, "proc/self/loginuid"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := s.checkMissingRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect("with an audit log", nodekeepv1.HardeningState_HARDENING_STATE_OPEN)
}
