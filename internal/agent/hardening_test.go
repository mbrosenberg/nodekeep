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
func TestRulesAfterRestart(t *testing.T) {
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
	if err := s.checkRulesAfterRestart(t.Context()); err != nil {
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
	expect := func(when string, users, mail nodekeepv1.HardeningState) {
		t.Helper()
		response, err := s.ListHardening(t.Context(), connect.NewRequest(&nodekeepv1.ListHardeningRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		states := map[string]nodekeepv1.HardeningState{}
		for _, rule := range response.Msg.GetRules() {
			states[rule.GetId()] = rule.GetState()
		}
		if states["audit-users"] != users || states["audit-sudo"] != nodekeepv1.HardeningState_HARDENING_STATE_ACCEPTED || states["mail"] != mail {
			t.Errorf("%s: users = %v, sudo = %v, mail = %v", when, states["audit-users"], states["audit-sudo"], states["mail"])
		}
	}
	const impossible, open, holds = nodekeepv1.HardeningState_HARDENING_STATE_IMPOSSIBLE, nodekeepv1.HardeningState_HARDENING_STATE_OPEN, nodekeepv1.HardeningState_HARDENING_STATE_FULFILLED
	expect("without an audit log", impossible, holds)
	// A mail server has started with it, so that a rule does not hold any more.
	for name, content := range map[string]string{"proc/self/loginuid": "", "proc/net/tcp": "   0: 00000000:0019 00000000:0000 0A 0\n"} {
		file := filepath.Join(host.Root, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.checkRulesAfterRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect("with an audit log", open, open)
}
