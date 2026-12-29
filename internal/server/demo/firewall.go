package demo

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// homeNetwork is the synthetic network of the household.
const homeNetwork = "192.168.1.0/24"

// firewall is the state of the firewall of the host.
type firewall struct {
	rules []telemetry.FirewallRule
}

// rule returns a rule that permits incoming connections.
func rule(port, proto, source, comment string) telemetry.FirewallRule {
	return telemetry.FirewallRule{Port: port, Proto: proto, Direction: "in", Source: source, Action: "allow", Comment: comment, Managed: true}
}

// onHost returns a rule as the firewall of the host reports it.
func onHost(rule telemetry.FirewallRule) telemetry.FirewallRule {
	target := rule.Port
	if rule.Proto != "" {
		target += "/" + rule.Proto
	}
	if rule.Source != "" {
		target = "from " + rule.Source + " to any port " + rule.Port
	}
	rule.Spec = fmt.Sprintf("allow %s comment '%s'", target, rule.Comment)
	rule.Protected = rule.Port == "22" && rule.Proto == "tcp"
	return rule
}

// desiredRules are the rules of firewall.yaml.
var desiredRules = []telemetry.FirewallRule{
	rule("22", "tcp", "", "SSH"),
	rule("80", "tcp", "", "HTTP"),
	rule("443", "tcp", "", "HTTPS"),
	rule("443", "udp", "", "HTTP/3"),
	rule("53", "", homeNetwork, "DNS for the home network"),
}

// A rule that somebody has added by hand, and one in a form that Nodekeep shows
// and leaves alone.
var (
	strayRule     = rule("8080", "tcp", "", "Temporary test")
	forwardedRule = telemetry.FirewallRule{Spec: "route allow proto tcp from " + homeNetwork + " to 172.18.0.0/16 port 8443"}
)

// initialFirewall lacks the newest rule of firewall.yaml, and has one that the
// file does not know.
func initialFirewall() firewall {
	var state firewall
	for _, rule := range desiredRules {
		if rule.Proto != "udp" {
			state.rules = append(state.rules, onHost(rule))
		}
	}
	state.rules = append(state.rules, onHost(strayRule), forwardedRule)
	return state
}

// same reports whether two rules are about the same connections. Comments do
// not count.
func same(a, b telemetry.FirewallRule) bool {
	return a.Port == b.Port && a.Proto == b.Proto && a.Direction == b.Direction && a.Source == b.Source && a.Action == b.Action && a.Interface == b.Interface
}

// changes returns what an apply would do: add the rules that the host lacks,
// and then remove those that firewall.yaml does not have. A rule that permits
// SSH stays, and so does one that Nodekeep does not manage.
func (f firewall) changes() []telemetry.FirewallChange {
	changes := []telemetry.FirewallChange{}
	for _, wanted := range desiredRules {
		if !slices.ContainsFunc(f.rules, func(rule telemetry.FirewallRule) bool { return rule.Managed && same(rule, wanted) }) {
			changes = append(changes, telemetry.FirewallChange{Kind: "add_rule", Rule: &wanted})
		}
	}
	for _, present := range f.rules {
		if present.Managed && !present.Protected && !slices.ContainsFunc(desiredRules, func(rule telemetry.FirewallRule) bool { return same(rule, present) }) {
			changes = append(changes, telemetry.FirewallChange{Kind: "remove_rule", Rule: &present})
		}
	}
	return changes
}

// Firewall implements telemetry.Source.
func (s *Source) Firewall(context.Context) (telemetry.Firewall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	deny, allow := "deny", "allow"
	status := telemetry.Firewall{
		ToolStatus: telemetry.ToolStatus{Status: telemetry.ToolReady},
		Enabled:    true, DefaultIncoming: &deny, DefaultOutgoing: &allow,
		Rules: slices.Clone(s.firewall.rules), SSHPorts: []int{22},
		SyncState: telemetry.FirewallSynced,
		Desired:   &telemetry.FirewallDesired{DefaultIncoming: deny, DefaultOutgoing: allow, Rules: slices.Clone(desiredRules)},
		Changes:   s.firewall.changes(), CommitSHA: s.head.sha, ObservedAt: time.Now().UTC(),
	}
	for _, change := range status.Changes {
		// A rule too many weighs more than one that is missing.
		if status.SyncState = telemetry.FirewallPending; change.Kind == "remove_rule" {
			status.SyncState = telemetry.FirewallDrifted
			break
		}
	}
	return status, nil
}

// describe names a rule in few words, as the host agent does.
func describe(rule telemetry.FirewallRule) string {
	text := rule.Action + " " + rule.Port
	if rule.Proto != "" {
		text += "/" + rule.Proto
	}
	if rule.Source != "" {
		text += " from " + rule.Source
	}
	return text
}

// StartFirewallApply implements operations.Executor.
func (s *Source) StartFirewallApply(_ context.Context, reviewed, actor string) (runs.Run, error) {
	head := s.current().sha
	if reviewed != "" && reviewed != head {
		return runs.Run{}, moved(reviewed, head)
	}
	run := runs.Run{Kind: runs.KindFirewallApply, Target: runs.TargetHost, Actor: actor, CommitSHA: head}
	return s.start(run, func(_ string, step func(string, ...any)) string {
		s.mu.Lock()
		changes := s.firewall.changes()
		s.mu.Unlock()
		if len(changes) == 0 {
			step("The firewall has every rule of firewall.yaml, and no other")
			return "The firewall matches firewall.yaml"
		}
		step("Port 22/tcp of the SSH server stays open")
		added, removed := 0, 0
		for _, change := range changes {
			if change.Kind == "add_rule" {
				step("Adding the rule %s", describe(*change.Rule))
				added++
			} else {
				step("Removing the rule %s", describe(*change.Rule))
				removed++
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		// The rules of the file, and those that an apply never touches.
		rules := make([]telemetry.FirewallRule, 0, len(desiredRules)+1)
		for _, rule := range desiredRules {
			rules = append(rules, onHost(rule))
		}
		for _, rule := range s.firewall.rules {
			if !rule.Managed {
				rules = append(rules, rule)
			}
		}
		s.firewall.rules = rules
		summary := "Applied firewall.yaml:"
		if added > 0 {
			summary += " added " + runs.Count(added, "rule", "rules")
		}
		if added > 0 && removed > 0 {
			summary += ","
		}
		if removed > 0 {
			summary += " removed " + runs.Count(removed, "rule", "rules")
		}
		return summary
	})
}
