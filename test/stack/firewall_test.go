package stack

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func (b *browser) firewall() *nodekeepv1.GetFirewallResponse {
	b.Helper()
	response, err := b.api.GetFirewall(b.Context(), connect.NewRequest(&nodekeepv1.GetFirewallRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func (b *browser) open(port uint32) *nodekeepv1.OpenPort {
	b.Helper()
	for _, open := range b.firewall().GetPorts() {
		if open.GetPort() == port {
			return open
		}
	}
	b.Errorf("nothing waits at port %d", port)
	return nil
}

func (b *browser) allowedBy(port uint32) []string {
	b.Helper()
	return b.open(port).GetAllowedBy()
}

func setFirewall(on bool) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetFirewall{SetFirewall: &nodekeepv1.SetFirewall{On: on}}}
}

func saveRule(rule *nodekeepv1.FirewallRule) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveFirewallRule{SaveFirewallRule: &nodekeepv1.SaveFirewallRule{Rule: rule}}}
}

func TestFirewall(t *testing.T) {
	s, b := admin(t)
	if b.firewall().GetOn() || s.Host.Rules() != "" {
		t.Fatal("the firewall is on")
	}
	if got := b.allowedBy(443); !slices.Equal(got, []string{"Nodekeep and your apps"}) {
		t.Errorf("port 443 is allowed by %v", got)
	}

	plan := b.plan(setFirewall(true))
	if !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool { return strings.Contains(warning, "port 8088 of wiki") }) {
		t.Errorf("warnings = %v", plan.GetWarnings())
	}
	// Nobody presses Keep.
	var run *nodekeepv1.Run
	s.withoutAnswer(t, func() { run, _ = b.apply(setFirewall(true)) })
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || s.Host.Rules() != "" || b.firewall().GetOn() {
		t.Errorf("without an answer, the firewall stays: %v", run)
	}

	if run, _ := b.keep(b.begin(b.plan(setFirewall(true)))); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v", run)
	}
	state := b.firewall()
	if !state.GetOn() || len(state.GetRefused()) != 2 || !strings.Contains(s.Host.Rules(), "ct original proto-dst { 22 }") {
		t.Errorf("firewall = %v", state)
	}

	if got := b.open(8088).GetReach(); got != nodekeepv1.Reach_REACH_CONTAINERS {
		t.Errorf("port 8088 can be reached from %v", got)
	}

	added := b.must(saveRule(&nodekeepv1.FirewallRule{Title: "Old wiki", Ports: "8088", Protocol: nodekeepv1.PortProtocol_PORT_PROTOCOL_TCP, Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_HOME, EndTime: timestamppb.New(time.Now().Add(time.Hour))}))
	if got := b.allowedBy(8088); !slices.Equal(got, []string{"Old wiki"}) || !strings.Contains(s.Host.Rules(), "{ 8088 }") {
		t.Errorf("port 8088 is allowed by %v", got)
	}
	if got := b.open(8088).GetReach(); got != nodekeepv1.Reach_REACH_HOME {
		t.Errorf("port 8088 can be reached from %v", got)
	}
	rules := b.firewall().GetRules()
	rule := rules[len(rules)-1]
	rule.Source, rule.Address = nodekeepv1.FirewallSource_FIREWALL_SOURCE_ADDRESS, "192.168.1.44"
	changed := b.must(saveRule(rule))
	if !strings.Contains(s.Host.Rules(), "ip saddr 192.168.1.44 meta l4proto tcp ct original proto-dst { 8088 }") {
		t.Errorf("rules = %s", s.Host.Rules())
	}
	b.undo(changed)
	b.undo(added)
	if strings.Contains(s.Host.Rules(), "8088") {
		t.Error("the rule is still there")
	}

	for want, change := range map[string]*nodekeepv1.Change{
		"Nobody would reach": saveRule(&nodekeepv1.FirewallRule{Title: "Web", Block: true, Ports: "443", Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_HOME}),
		"is not a port":      saveRule(&nodekeepv1.FirewallRule{Title: "Web", Ports: "http", Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_HOME}),
		"Choose who":         saveRule(&nodekeepv1.FirewallRule{Title: "Web", Ports: "90"}),
		"no such rule":       saveRule(&nodekeepv1.FirewallRule{Id: "ssh", Title: "SSH", Ports: "22", Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_EVERYONE}),
		"Nothing would":      setFirewall(true),
	} {
		if got := b.refused(change); !strings.Contains(got, want) {
			t.Errorf("refused with %q, want %q", got, want)
		}
	}

	// A rule that keeps somebody out could be about the user.
	block := saveRule(&nodekeepv1.FirewallRule{Title: "Camera", Block: true, Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_ADDRESS, Address: "192.168.1.60"})
	if run, _ := b.keep(b.begin(b.plan(block))); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(s.Host.Rules(), "ip saddr 192.168.1.60 counter name rule_") {
		t.Errorf("run = %v, rules = %s", run, s.Host.Rules())
	}

	b.must(setFirewall(false))
	if s.Host.Rules() != "" {
		t.Error("the rules stay")
	}
}

// TestFirewallCounts checks that the node knows what there was today, also if the counters of nftables
// begin anew.
func TestFirewallCounts(t *testing.T) {
	s, b := admin(t)
	count := func() {
		t.Helper()
		if err := s.Agent.CountFirewall(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want uint64) {
		t.Helper()
		state := b.firewall()
		var hours uint64
		for _, hour := range state.GetBlockedHours() {
			hours += hour.GetConnections()
		}
		// The numbers of today begin at midnight, which can be in the middle of the test.
		if hours != want || state.GetBlockedToday() > want || state.GetRules()[0].GetConnectionsToday() != state.GetBlockedToday() {
			t.Errorf("%d in all hours, %d today, %d of a rule, want %d", hours, state.GetBlockedToday(), state.GetRules()[0].GetConnectionsToday(), want)
		}
	}
	count()
	check(0)
	b.keep(b.begin(b.plan(setFirewall(true))))
	s.Host.Count(5)
	check(5)
	count()
	check(5)
	b.must(setFirewall(false))
	check(5)
	count()
	b.keep(b.begin(b.plan(setFirewall(true))))
	s.Host.Count(7)
	check(12)

	// Nothing is written each minute, but the agent does it before it stops.
	count()
	if stored, err := store.OptionalFact[firewall.Tally](t.Context(), s.Store, "firewall-tally", "@node"); err != nil || !stored.Since.IsZero() {
		t.Errorf("stored = %v, %v", stored, err)
	}
	if err := s.Agent.SaveCounts(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.restart(t)
	check(12)
	s.Host.Count(3)
	check(15)

	// Many look while the agent counts, and nobody takes older counters for new ones.
	var work sync.WaitGroup
	for range 8 {
		work.Go(func() {
			s.Host.Count(1)
			_ = s.Agent.CountFirewall(t.Context())
		})
		work.Go(func() { b.firewall() })
	}
	work.Wait()
	check(23)
}

// TestFirewallFollowsAddresses checks that the internet reaches the node only if an address
// is for it.
func TestFirewallFollowsAddresses(t *testing.T) {
	s, b := admin(t)
	b.must(b.settings("", func(settings *nodekeepv1.Settings) { settings.Certificate.Method = "own" }))
	b.keep(b.begin(b.plan(setFirewall(true))))
	const home = "ip saddr @home4 meta l4proto tcp ct original proto-dst { 80, 443 }"
	if !strings.Contains(s.Host.Rules(), home) {
		t.Errorf("rules = %s", s.Host.Rules())
	}
	run := b.must(setRoute("photos.home.example.dev", &nodekeepv1.Route{Host: "photos.home.example.dev", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_GROUPS, Groups: []string{"family"}, Internet: true}))
	if strings.Contains(s.Host.Rules(), home) {
		t.Error("the internet does not reach the address")
	}
	b.undo(run)
	if !strings.Contains(s.Host.Rules(), home) {
		t.Error("the internet still reaches the node")
	}
}

// TestFirewallWithoutSSHSettings checks that nothing depends on whether the files of the SSH
// server are fine.
func TestFirewallWithoutSSHSettings(t *testing.T) {
	s, b := admin(t)
	settings := filepath.Join(s.Host.Root, "etc/ssh/sshd_config")
	if err := os.WriteFile(settings, []byte("Port 2222\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.keep(b.begin(b.plan(setFirewall(true))))
	if !strings.Contains(s.Host.Rules(), "{ 2222 }") {
		t.Errorf("rules = %s", s.Host.Rules())
	}
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	b.must(setRoute("photos.home.example.dev", &nodekeepv1.Route{Host: "photos.home.example.dev", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_GROUPS, Groups: []string{"family"}, Internet: true}))
	// The server still runs with its old settings.
	if !strings.Contains(s.Host.Rules(), "{ 22 }") {
		t.Errorf("rules = %s", s.Host.Rules())
	}
}

// TestFirewallAndTheReach checks from where the vulnerabilities of a container can be used
// if it is in the network of the node.
func TestFirewallAndTheReach(t *testing.T) {
	s, b := admin(t)
	wiki := s.Engine.Find("wiki")
	wiki.HostNetwork, wiki.Ports = true, nil
	reach := func() nodekeepv1.Reach {
		t.Helper()
		for _, target := range b.security().GetTargets() {
			if target.GetId() == wiki.Image {
				return target.GetReach()
			}
		}
		t.Fatal("the scan forgets the wiki")
		return 0
	}
	b.keep(b.begin(b.plan(setFirewall(true))))
	if got := reach(); got != nodekeepv1.Reach_REACH_HOME {
		t.Errorf("reach = %v", got)
	}
	b.must(saveRule(&nodekeepv1.FirewallRule{Title: "Files", Ports: "445", Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_EVERYONE}))
	if got := reach(); got != nodekeepv1.Reach_REACH_INTERNET {
		t.Errorf("with a rule for everyone, reach = %v", got)
	}
}

// TestAttackers checks that whoever attacks an app from the internet is kept out, unless the
// user trusts them or does not want that.
func TestAttackers(t *testing.T) {
	s, b := admin(t)
	b.must(setRoute("photos.home.example.dev", &nodekeepv1.Route{Host: "photos.home.example.dev", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_PUBLIC, Internet: true}))
	go func() { _ = s.Agent.WatchVisitors(t.Context()) }()
	guessAt := func(at time.Time, address string) {
		for i := range 20 {
			s.Engine.Say("traefik", at.Add(time.Duration(i)), `{"ClientAddr":"`+address+`:51234","DownstreamStatus":401,"RequestHost":"photos.home.example.dev","RequestMethod":"POST","RequestPath":"/api/auth/login"}`)
		}
	}
	guess := func(address string) { guessAt(time.Now(), address) }
	probe := func(address string) {
		for range 3 {
			s.Engine.Say("traefik", time.Now(), `{"ClientAddr":"`+address+`:51234","DownstreamStatus":404,"RequestHost":"198.51.100.4","RequestMethod":"GET","RequestPath":"/.env"}`)
		}
	}
	attackers := func() map[string]*nodekeepv1.Attacker {
		found := map[string]*nodekeepv1.Attacker{}
		for _, attacker := range b.firewall().GetAttackers() {
			found[attacker.GetAddress()] = attacker
		}
		return found
	}
	// The agent reads the log in order, so everyone before this one was looked at.
	last := 100
	settle := func() {
		t.Helper()
		last++
		address := fmt.Sprintf("192.0.2.%d", last)
		probe(address)
		for deadline := time.Now().Add(5 * time.Second); attackers()[address] == nil; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s is not blocked", address)
			}
		}
	}

	// Devices at home come from there if they use the address of the router.
	if err := s.Store.SaveFact(t.Context(), "public-record", "record", platform.PublicRecord{Address: "203.0.113.5"}); err != nil {
		t.Fatal(err)
	}
	guess("203.0.113.1") // The firewall is off.
	b.keep(b.begin(b.plan(setFirewall(true))))
	b.must(saveRule(&nodekeepv1.FirewallRule{Title: "Office", Ports: "8088", Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_ADDRESS, Address: "198.51.100.0/24"}))
	guess("203.0.113.2")
	guess("198.51.100.7")
	guess("192.168.1.20")
	guess("203.0.113.5")
	guessAt(time.Now().Add(-time.Minute), "203.0.113.4") // The agent has started since then.
	settle()
	found := attackers()
	if got := found["203.0.113.2"]; got.GetKind() != nodekeepv1.AttackKind_ATTACK_KIND_GUESS || got.GetHost() != "photos.home.example.dev" {
		t.Errorf("attacker = %v", got)
	}
	if got := found["192.0.2.101"]; got.GetKind() != nodekeepv1.AttackKind_ATTACK_KIND_PROBE || got.GetHost() != "" {
		t.Errorf("attacker = %v", got)
	}
	for _, address := range []string{"203.0.113.1", "198.51.100.7", "192.168.1.20", "203.0.113.4", "203.0.113.5"} {
		if found[address] != nil {
			t.Errorf("%s is blocked", address)
		}
	}

	unblock := &nodekeepv1.Change{Change: &nodekeepv1.Change_UnblockAttacker{UnblockAttacker: &nodekeepv1.UnblockAttacker{Address: "203.0.113.2"}}}
	unblocked := b.must(unblock)
	if attackers()["203.0.113.2"] != nil {
		t.Error("the attacker is still blocked")
	}
	b.refused(unblock)
	b.undo(unblocked)
	if got := attackers()["203.0.113.2"]; got.GetKind() != nodekeepv1.AttackKind_ATTACK_KIND_GUESS || got.GetHost() != "photos.home.example.dev" {
		t.Errorf("after the undo, the attacker is %v", got)
	}
	b.must(unblock)
	block := func(address string, left time.Duration) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_BlockAttacker{BlockAttacker: &nodekeepv1.BlockAttacker{Address: address, Kind: nodekeepv1.AttackKind_ATTACK_KIND_GUESS, EndTime: timestamppb.New(time.Now().Add(left))}}}
	}
	for want, change := range map[string]*nodekeepv1.Change{
		"is not on the internet": block("192.168.1.20", time.Hour),
		"address of your router": block("203.0.113.5", time.Hour),
		"rule of yours allows":   block("198.51.100.7", time.Hour),
		"time of 203.0.113.2":    block("203.0.113.2", -time.Minute),
		"for a day at most":      block("203.0.113.2", 48*time.Hour),
		"is not an address":      block("example.com", time.Hour),
	} {
		if got := b.refused(change); !strings.Contains(got, want) {
			t.Errorf("refused with %q, want %q", got, want)
		}
	}
	b.must(saveRule(&nodekeepv1.FirewallRule{Title: "Hotel", Ports: "443", Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_ADDRESS, Address: "192.0.2.101"}))
	if attackers()["192.0.2.101"] != nil {
		t.Error("an address that a rule allows is still blocked")
	}

	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SetAttackerBlocking{SetAttackerBlocking: &nodekeepv1.SetAttackerBlocking{}}})
	guess("203.0.113.3")
	if got := b.firewall(); got.GetBlocksAttackers() || len(got.GetAttackers()) != 0 {
		t.Errorf("firewall = %v", got)
	}
	b.undo(run)
	settle()
	if !b.firewall().GetBlocksAttackers() {
		t.Error("attackers are not blocked again")
	}
}
