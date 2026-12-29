package firewall

import (
	"slices"
	"strings"
	"testing"
)

// in returns a rule for incoming connections, as the host and the file have it.
func in(action Action, port, protocol string) Rule {
	return Rule{Managed: true, Action: action, Direction: In, Port: port, Protocol: protocol}
}

func from(rule Rule, source string) Rule {
	rule.Source = source
	return rule
}

func on(rule Rule, name string) Rule {
	rule.Interface = name
	return rule
}

func out(rule Rule) Rule {
	rule.Direction = Out
	return rule
}

// unread returns a rule of the host that is only shown.
func unread(spec string) Rule { return Rule{Spec: spec} }

var (
	ssh22 = in(Allow, "22", "tcp")
	web   = in(Allow, "80,443", "tcp")
)

// active returns a firewall that is on and blocks what no rule names.
func active(rules ...Rule) Live {
	return Live{Enabled: true, DefaultIncoming: Deny, DefaultOutgoing: Allow, Rules: rules, SSHPorts: []uint16{22}}
}

// inactive returns a firewall that is off.
func inactive(rules ...Rule) Live { return Live{Rules: rules, SSHPorts: []uint16{22}} }

func file(rules ...Rule) Desired {
	return Desired{DefaultIncoming: Deny, DefaultOutgoing: Allow, Rules: rules}
}

// describe returns the changes of a plan in words.
func describe(plan Plan) []string {
	var steps []string
	for _, change := range plan.Changes {
		switch change.Kind {
		case AddRule:
			steps = append(steps, "add "+change.Rule.String())
		case RemoveRule:
			steps = append(steps, "remove "+change.Rule.String())
		case SetDefaultIncoming:
			steps = append(steps, "incoming "+string(change.Policy))
		case SetDefaultOutgoing:
			steps = append(steps, "outgoing "+string(change.Policy))
		case Enable:
			steps = append(steps, "enable")
		default:
			steps = append(steps, "unknown")
		}
	}
	return steps
}

func TestNewPlan(t *testing.T) {
	t.Parallel()
	commented := ssh22
	commented.Comment = "SSH"
	tests := []struct {
		name    string
		live    Live
		desired Desired
		state   SyncState
		changes []string
	}{
		{"synced", active(ssh22, web), file(web, ssh22), Synced, nil},
		{"nothing at all", active(), file(), Synced, nil},
		{"comments do not count", active(ssh22, web), file(commented, web), Synced, nil},
		{"a rule that is only shown", active(ssh22, unread("route allow in on eth0 out on docker0")), file(ssh22), Synced, nil},
		{"a rule that is missing", active(ssh22), file(ssh22, web), Pending, []string{"add allow 80,443/tcp"}},
		{"a rule too many", active(ssh22, web, in(Allow, "9000", "tcp")), file(ssh22, web), Drifted, []string{"remove allow 9000/tcp"}},
		{
			"both", active(ssh22, in(Allow, "9000", "tcp"), out(in(Deny, "25", "tcp"))), file(ssh22, web, from(in(Allow, "5432", "tcp"), "192.0.2.0/24")), Drifted,
			[]string{"add allow 80,443/tcp", "add allow 5432/tcp from 192.0.2.0/24", "remove allow 9000/tcp", "remove deny out 25/tcp"},
		},
		{"another action", active(ssh22, in(Allow, "8080", "tcp")), file(ssh22, in(Deny, "8080", "tcp")), Drifted, []string{"add deny 8080/tcp", "remove allow 8080/tcp"}},
		{"another protocol", active(ssh22, in(Allow, "53", "")), file(ssh22, in(Allow, "53", "udp")), Drifted, []string{"add allow 53/udp", "remove allow 53"}},
		{"another source", active(ssh22, in(Allow, "5432", "tcp")), file(ssh22, from(in(Allow, "5432", "tcp"), "192.0.2.0/24")), Drifted, []string{"add allow 5432/tcp from 192.0.2.0/24", "remove allow 5432/tcp"}},
		{"another direction", active(ssh22, in(Deny, "25", "tcp")), file(ssh22, out(in(Deny, "25", "tcp"))), Drifted, []string{"add deny out 25/tcp", "remove deny 25/tcp"}},
		{"another interface", active(ssh22, on(in(Allow, "53", ""), "eth0")), file(ssh22, on(in(Allow, "53", ""), "eth1")), Drifted, []string{"add allow 53 on eth1", "remove allow 53 on eth0"}},
		{
			"other defaults", Live{Enabled: true, DefaultIncoming: Reject, DefaultOutgoing: Allow, Rules: []Rule{ssh22}, SSHPorts: []uint16{22}},
			Desired{DefaultIncoming: Deny, DefaultOutgoing: Reject, Rules: []Rule{ssh22}}, Pending, []string{"incoming deny", "outgoing reject"},
		},
		{"twice on the host", active(ssh22, web, in(Allow, "9000", "tcp"), in(Allow, "9000", "tcp")), file(ssh22, web), Drifted, []string{"remove allow 9000/tcp"}},
		{"twice in the file", active(ssh22), file(ssh22, web, web), Pending, []string{"add allow 80,443/tcp"}},
		{
			"off", inactive(), file(web, in(Allow, "53", "udp"), ssh22), Pending,
			[]string{"add allow 22/tcp", "add allow 80,443/tcp", "add allow 53/udp", "incoming deny", "outgoing allow", "enable"},
		},
		{"off with every rule", inactive(ssh22, web), file(ssh22, web), Pending, []string{"incoming deny", "outgoing allow", "enable"}},
		{
			"off with a rule too many", inactive(ssh22, in(Allow, "9000", "tcp")), file(ssh22), Drifted,
			[]string{"incoming deny", "outgoing allow", "enable", "remove allow 9000/tcp"},
		},
	}
	for _, test := range tests {
		plan := NewPlan(test.live, test.desired)
		if plan.State != test.state || !slices.Equal(describe(plan), test.changes) || plan.Blocked != "" {
			t.Errorf("%s: NewPlan() = state %d, %q, blocked %q, want state %d, %q", test.name, plan.State, describe(plan), plan.Blocked, test.state, test.changes)
		}
	}
}

// TestPlanMarksNothingOfTheFile checks that what the file says about a rule of the
// host stays out of the plan.
func TestPlanMarksNothingOfTheFile(t *testing.T) {
	t.Parallel()
	odd := Rule{Action: Allow, Port: "443", Protocol: "tcp", Protected: true, Spec: "allow 443/tcp"}
	plan := NewPlan(active(ssh22), file(odd))
	if want := in(Allow, "443", "tcp"); len(plan.Changes) != 1 || plan.Changes[0].Rule != want {
		t.Errorf("NewPlan() = %+v, want the rule %+v", plan.Changes, want)
	}
}

// TestPlanKeepsSSH checks that no rule which lets somebody reach the SSH server is
// removed, whether or not the file has it.
func TestPlanKeepsSSH(t *testing.T) {
	t.Parallel()
	custom := active()
	custom.SSHPorts = []uint16{22, 2222}
	unknown := active()
	unknown.SSHUnknown = true
	none := active()
	none.SSHPorts = nil
	tests := []struct {
		name    string
		host    Live
		rule    Rule
		removed bool
	}{
		{"the port", active(), ssh22, false},
		{"both protocols", active(), in(Allow, "22", ""), false},
		{"limited", active(), in(Limit, "22", "tcp"), false},
		{"from one network", active(), from(ssh22, "192.0.2.0/24"), false},
		{"on one interface", active(), on(ssh22, "eth0"), false},
		{"every port of an interface", active(), on(in(Allow, "", ""), "wg0"), false},
		{"every port from an address", active(), from(in(Allow, "", ""), "192.0.2.7"), false},
		{"every TCP port from an address", active(), from(in(Allow, "", "tcp"), "192.0.2.7"), false},
		{"a range", active(), in(Allow, "20:25", "tcp"), false},
		{"a list", active(), in(Allow, "22,80", "tcp"), false},
		{"a list of ranges", active(), in(Allow, "1:10,20:30", "tcp"), false},
		{"another port of the server", custom, in(Allow, "2222", "tcp"), false},
		{"port 22 with another port of the server", custom, ssh22, false},
		{"without known ports", none, ssh22, false},

		{"another port", active(), in(Allow, "2222", "tcp"), true},
		{"a range next to it", active(), in(Allow, "23:30", "tcp"), true},
		{"a list without it", active(), in(Allow, "21,23", "tcp"), true},
		{"UDP", active(), in(Allow, "22", "udp"), true},
		{"every UDP port from an address", active(), from(in(Allow, "", "udp"), "192.0.2.7"), true},
		{"outgoing", active(), out(ssh22), true},
		{"blocking", active(), in(Deny, "22", "tcp"), true},

		// Any port could be the one of the server then.
		{"TCP while the ports are not known", unknown, in(Allow, "8080", "tcp"), false},
		{"both protocols while the ports are not known", unknown, in(Limit, "53", ""), false},
		{"UDP while the ports are not known", unknown, in(Allow, "53", "udp"), true},
		{"outgoing while the ports are not known", unknown, out(in(Allow, "443", "tcp")), true},
		{"blocking while the ports are not known", unknown, in(Reject, "113", "tcp"), true},
	}
	for _, test := range tests {
		test.host.Rules = []Rule{web, test.rule}
		// The file has another rule for SSH, which would stand in for the one of the
		// host if rules of the same kind were swapped.
		plan := NewPlan(test.host, file(web, from(in(Allow, "22", "tcp"), "203.0.113.9")))
		removed := slices.ContainsFunc(plan.Changes, func(change Change) bool { return change.Kind == RemoveRule })
		if removed != test.removed || plan.Blocked != "" {
			t.Errorf("%s: NewPlan() = %q, blocked %q, want removed = %v", test.name, describe(plan), plan.Blocked, test.removed)
		}
		if wantState := map[bool]SyncState{false: Pending, true: Drifted}[test.removed]; plan.State != wantState {
			t.Errorf("%s: state = %d, want %d", test.name, plan.State, wantState)
		}
	}
	// Without anything else to do, a rule for SSH that the file lacks is no
	// difference.
	if plan := NewPlan(active(ssh22, in(Limit, "22", "tcp"), web), file(web)); plan.State != Synced || len(plan.Changes) != 0 || plan.Blocked != "" {
		t.Errorf("NewPlan() = %+v, want no difference", plan)
	}
}

// TestPlanRefusesToBlockSSH checks that a file with a rule against the SSH server is
// refused, wherever the rule would apply.
func TestPlanRefusesToBlockSSH(t *testing.T) {
	t.Parallel()
	custom := active(ssh22, in(Allow, "2222", "tcp"))
	custom.SSHPorts = []uint16{22, 2222}
	unknown := active(ssh22)
	unknown.SSHUnknown = true
	tests := []struct {
		name string
		host Live
		rule Rule
		// want is a part of the refusal, or empty if the file can be applied.
		want string
	}{
		{"deny", active(ssh22), in(Deny, "22", "tcp"), "Rule 2 of firewall.yaml blocks incoming connections to port 22"},
		{"reject", active(ssh22), in(Reject, "22", "tcp"), "port 22"},
		{"both protocols", active(ssh22), in(Deny, "22", ""), "port 22"},
		{"from one address", active(ssh22), from(in(Deny, "22", "tcp"), "203.0.113.9"), "port 22"},
		{"on one interface", active(ssh22), on(in(Reject, "22", "tcp"), "eth0"), "port 22"},
		{"every port from a network", active(ssh22), from(in(Deny, "", ""), "203.0.113.0/24"), "port 22"},
		{"every TCP port of an interface", active(ssh22), on(in(Reject, "", "tcp"), "eth0"), "port 22"},
		{"a range", active(ssh22), in(Deny, "20:25", "tcp"), "port 22"},
		{"a list", active(ssh22), in(Deny, "21,22,23", "tcp"), "port 22"},
		{"another port of the server", custom, in(Deny, "2222", "tcp"), "port 2222"},
		{"a range with another port of the server", custom, in(Reject, "2000:3000", "tcp"), "port 2222"},
		{"a rule that the host has already", active(ssh22, in(Deny, "22", "tcp")), in(Deny, "22", "tcp"), "port 22"},
		{"any TCP port while the ports are not known", unknown, in(Deny, "8080", "tcp"), "the SSH server did not tell its ports"},
		{"every port while the ports are not known", unknown, from(in(Reject, "", ""), "203.0.113.9"), "the SSH server did not tell its ports"},

		{"UDP", active(ssh22), in(Deny, "22", "udp"), ""},
		{"outgoing", active(ssh22), out(in(Deny, "22", "tcp")), ""},
		{"every UDP port from a network", active(ssh22), from(in(Deny, "", "udp"), "203.0.113.0/24"), ""},
		{"another port", active(ssh22), in(Deny, "2222", "tcp"), ""},
		{"a range next to it", active(ssh22), in(Reject, "23:30", "tcp"), ""},
		{"UDP while the ports are not known", unknown, in(Deny, "53", "udp"), ""},
		{"outgoing while the ports are not known", unknown, out(in(Reject, "25", "tcp")), ""},
	}
	for _, test := range tests {
		plan := NewPlan(test.host, file(ssh22, test.rule))
		if (test.want == "") != (plan.Blocked == "") || !strings.Contains(plan.Blocked, test.want) {
			t.Errorf("%s: blocked = %q, want %q", test.name, plan.Blocked, test.want)
		}
		if test.want != "" && !strings.HasSuffix(plan.Blocked, "Nodekeep applies no firewall that can lock you out.") {
			t.Errorf("%s: blocked = %q", test.name, plan.Blocked)
		}
	}
}

// TestPlanOpensSSHFirst checks the changes after which the firewall blocks what
// no rule names: turning it on, and the default for incoming connections. They
// need a rule that lets everybody reach the SSH server.
func TestPlanOpensSSHFirst(t *testing.T) {
	t.Parallel()
	custom := func(live Live) Live {
		live.SSHPorts = []uint16{22, 2222}
		return live
	}
	unknown := func(live Live) Live {
		live.SSHUnknown = true
		return live
	}
	open := func(rules ...Rule) Live {
		return Live{Enabled: true, DefaultIncoming: Allow, DefaultOutgoing: Allow, Rules: rules, SSHPorts: []uint16{22}}
	}
	rejecting := func(rules ...Rule) Live {
		return Live{Enabled: true, DefaultIncoming: Reject, DefaultOutgoing: Allow, Rules: rules, SSHPorts: []uint16{22}}
	}
	permissive := func(rules ...Rule) Desired {
		return Desired{DefaultIncoming: Allow, DefaultOutgoing: Allow, Rules: rules}
	}
	const (
		turnOn  = "so Nodekeep does not turn the firewall on"
		tighten = "so Nodekeep does not change the default for incoming connections to deny"
	)
	tests := []struct {
		name    string
		live    Live
		desired Desired
		// want is a part of the refusal, or empty if the file can be applied.
		want string
	}{
		{"no rule for SSH", inactive(), file(web), "Nothing permits SSH from every address on port 22, " + turnOn},
		{"no rule at all", inactive(), file(), turnOn},
		{"a rule of the file", inactive(), file(web, ssh22), ""},
		{"a rule of the file that limits", inactive(), file(in(Limit, "22", "tcp")), ""},
		{"a rule of the file for both protocols", inactive(), file(in(Allow, "22", "")), ""},
		{"a rule of the file for a range", inactive(), file(in(Allow, "20:25", "tcp")), ""},
		{"a rule of the host", inactive(ssh22), file(web), ""},
		{"a rule of the host that limits", inactive(in(Limit, "22", "tcp")), file(web), ""},
		{"only from one network", inactive(), file(from(ssh22, "192.0.2.0/24")), turnOn},
		{"only on one interface", inactive(), file(on(ssh22, "eth0")), turnOn},
		{"only every port of an interface", inactive(), file(on(in(Allow, "", ""), "wg0")), turnOn},
		{"only from one network on the host", inactive(from(ssh22, "192.0.2.0/24")), file(web), turnOn},
		{"only UDP", inactive(), file(in(Allow, "22", "udp")), turnOn},
		{"only outgoing", inactive(), file(out(ssh22)), turnOn},
		{"only a rule that the host shows", inactive(unread("allow OpenSSH")), file(web), turnOn},
		{"one port of two", custom(inactive()), file(ssh22), "on port 2222, " + turnOn},
		{"the other port of two", custom(inactive()), file(in(Allow, "2222", "tcp")), "on port 22, " + turnOn},
		{"both ports", custom(inactive()), file(ssh22, in(Allow, "2222", "tcp")), ""},
		{"both ports in a list", custom(inactive()), file(in(Allow, "22,2222", "tcp")), ""},
		{"one port each on the host and in the file", custom(inactive(ssh22)), file(in(Allow, "2222", "tcp")), ""},
		{"ports that are not known", unknown(inactive()), file(ssh22), "The SSH server did not tell its ports, " + turnOn},

		// With a default that allows, the firewall blocks nothing by being on.
		{"on and permissive", inactive(), permissive(web), ""},
		{"on and permissive with unknown ports", unknown(inactive()), permissive(web), ""},
		// But the rules of the host start to work.
		{"a block on the host", inactive(ssh22, in(Deny, "22", "tcp")), file(ssh22), `The host has the rule "deny 22/tcp", which blocks SSH`},
		{"a block on the host with a permissive default", inactive(from(in(Reject, "", ""), "203.0.113.0/24")), permissive(web), "which blocks SSH"},
		{"a block that the host shows", inactive(ssh22, unread("deny OpenSSH")), file(ssh22), `The host has the rule "deny OpenSSH", which Nodekeep cannot read`},
		{"a rejection that the host shows", inactive(ssh22, unread("reject log 22/tcp")), file(ssh22), "which Nodekeep cannot read"},
		{"a block of forwarded packets", inactive(ssh22, unread("route deny 22/tcp")), file(ssh22), ""},
		{"a block of something else on the host", inactive(ssh22, in(Deny, "25", "tcp")), file(ssh22), ""},
		// A firewall that is on applies them already.
		{"a block on a host that is on", active(ssh22, unread("deny OpenSSH")), file(ssh22), ""},

		{"a stricter default", open(), file(web), "Nothing permits SSH from every address on port 22, " + tighten},
		{"a stricter default with a rule of the file", open(), file(ssh22), ""},
		{"a stricter default with a rule of the host", open(ssh22), file(web), ""},
		{"a stricter default with a rule for one network", open(from(ssh22, "192.0.2.0/24")), file(web), tighten},
		{"a stricter default with unknown ports", unknown(open(ssh22)), file(ssh22), "The SSH server did not tell its ports, " + tighten},
		{"a default that is not known", Live{Enabled: true, SSHPorts: []uint16{22}}, file(web), tighten},
		// Nobody loses access between two defaults that block, or to a laxer one.
		{"another default that blocks", rejecting(from(ssh22, "192.0.2.0/24")), file(web), ""},
		{"a laxer default", active(), permissive(web), ""},
		{"the same default", active(from(ssh22, "192.0.2.0/24")), file(web), ""},
	}
	for _, test := range tests {
		plan := NewPlan(test.live, test.desired)
		if (test.want == "") != (plan.Blocked == "") || !strings.Contains(plan.Blocked, test.want) {
			t.Errorf("%s: blocked = %q, want %q", test.name, plan.Blocked, test.want)
		}
	}

	// The rule for SSH is added before the others, and all of them before the
	// firewall is on.
	plan := NewPlan(custom(inactive(in(Allow, "9000", "tcp"))), file(web, in(Deny, "25", "tcp"), in(Limit, "2222", "tcp"), ssh22))
	want := []string{"add limit 2222/tcp", "add allow 22/tcp", "add allow 80,443/tcp", "add deny 25/tcp", "incoming deny", "outgoing allow", "enable", "remove allow 9000/tcp"}
	if !slices.Equal(describe(plan), want) || plan.Blocked != "" || plan.State != Drifted {
		t.Errorf("NewPlan() = %q, state %d, blocked %q, want %q", describe(plan), plan.State, plan.Blocked, want)
	}
}
