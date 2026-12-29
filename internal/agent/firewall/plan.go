package firewall

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// SyncState relates the firewall of the host to firewall.yaml.
type SyncState int

// States of the firewall.
const (
	// Synced means that the host has every rule of the file, and no other that
	// Nodekeep would remove.
	Synced SyncState = iota
	// Pending means that the file has rules or settings that the host lacks.
	Pending
	// Drifted means that the host has rules that are not in the file.
	Drifted
)

// ChangeKind is the type of a step of an apply.
type ChangeKind int

// Kinds of changes.
const (
	AddRule ChangeKind = iota + 1
	RemoveRule
	SetDefaultIncoming
	SetDefaultOutgoing
	// Enable turns the firewall on.
	Enable
)

// Change is one difference between firewall.yaml and the host.
type Change struct {
	Kind ChangeKind
	// Rule is the rule to add or remove.
	Rule Rule
	// Policy is the new default.
	Policy Action
}

// Plan is what an apply would do.
type Plan struct {
	State SyncState
	// Changes are in the order in which an apply performs them: it adds rules,
	// those for SSH first, sets the defaults, turns the firewall on, and removes
	// rules.
	Changes []Change
	// Blocked tells in a sentence for users why an apply refuses the file. It is
	// empty if the file can be applied.
	Blocked string
}

// NewPlan compares the firewall of the host with the desired one, and decides
// whether the difference can be applied without the risk of locking somebody out.
// It runs nothing.
//
// Rules are compared as a set, without their comments. A rule of the host that
// permits SSH is never removed, and neither is one that Nodekeep does not manage.
func NewPlan(live Live, desired Desired) Plan {
	server := live.server()
	present, wanted := map[string]bool{}, map[string]bool{}
	for _, rule := range live.Rules {
		if rule.Managed {
			present[rule.key()] = true
		}
	}

	// Only a rule of the host is protected, has a text of UFW, or is not managed.
	desired.Rules = slices.Clone(desired.Rules)
	for i, rule := range desired.Rules {
		rule.Managed, rule.Protected, rule.Spec, rule.Direction = true, false, "", cmp.Or(rule.Direction, In)
		desired.Rules[i] = rule
	}

	var plan Plan
	var others []Change
	for _, rule := range desired.Rules {
		key := rule.key()
		if wanted[key] {
			continue
		}
		wanted[key] = true
		if present[key] {
			continue
		}
		// First, so that an apply which fails halfway has not shut SSH out.
		if change := (Change{Kind: AddRule, Rule: rule}); server.permits(rule) {
			plan.Changes = append(plan.Changes, change)
		} else {
			others = append(others, change)
		}
	}
	plan.Changes = append(plan.Changes, others...)
	// While the firewall is off, UFW does not tell the defaults, so they are set.
	tightens := false
	if desired.DefaultIncoming != "" && live.DefaultIncoming != desired.DefaultIncoming {
		plan.Changes = append(plan.Changes, Change{Kind: SetDefaultIncoming, Policy: desired.DefaultIncoming})
		// Between two defaults that block, nobody loses access.
		tightens = desired.DefaultIncoming != Allow && (live.DefaultIncoming == Allow || live.DefaultIncoming == "")
	}
	if desired.DefaultOutgoing != "" && live.DefaultOutgoing != desired.DefaultOutgoing {
		plan.Changes = append(plan.Changes, Change{Kind: SetDefaultOutgoing, Policy: desired.DefaultOutgoing})
	}
	if !live.Enabled {
		plan.Changes = append(plan.Changes, Change{Kind: Enable})
	}
	if len(plan.Changes) > 0 {
		plan.State = Pending
	}
	removed := map[string]bool{}
	for _, rule := range live.Rules {
		if !rule.Managed || wanted[rule.key()] || removed[rule.key()] || server.permits(rule) {
			continue
		}
		removed[rule.key()] = true
		plan.Changes = append(plan.Changes, Change{Kind: RemoveRule, Rule: rule})
		plan.State = Drifted
	}

	plan.Blocked = blocked(live, desired, server, tightens)
	return plan
}

// blocked returns why the desired firewall must not be applied, or an empty
// text. tightens tells that an apply would make the firewall block incoming
// connections that no rule names, which it lets pass so far.
func blocked(live Live, desired Desired, server ssh, tightens bool) string {
	const refusal = " Nodekeep applies no firewall that can lock you out."
	for i, rule := range desired.Rules {
		if !server.blocks(rule) {
			continue
		}
		if port, _ := server.reaches(rule); port != 0 {
			return fmt.Sprintf("Rule %d of firewall.yaml blocks incoming connections to port %d, on which the SSH server listens.", i+1, port) + refusal
		}
		return fmt.Sprintf("Rule %d of firewall.yaml blocks incoming TCP connections, and the SSH server did not tell its ports.", i+1) + refusal
	}
	if live.Enabled && !tightens {
		return ""
	}

	// From here on, the apply shuts a door that is open so far.
	action := "turn the firewall on"
	if live.Enabled {
		action = "change the default for incoming connections to " + string(desired.DefaultIncoming)
	}
	if !live.Enabled {
		// Rules that were added while the firewall was off start to work now.
		for _, rule := range live.Rules {
			shown := cmp.Or(rule.Spec, rule.String())
			if rule.Managed && server.blocks(rule) {
				return fmt.Sprintf("The host has the rule %q, which blocks SSH as soon as the firewall is on. Remove the rule on the host, and apply again.", shown)
			}
			if word, _, _ := strings.Cut(rule.Spec, " "); !rule.Managed && (word == string(Deny) || word == string(Reject)) {
				return fmt.Sprintf("The host has the rule %q, which Nodekeep cannot read, and which may block SSH as soon as the firewall is on. Remove the rule on the host, or turn the firewall on there.", shown)
			}
		}
	}
	if desired.DefaultIncoming == Allow {
		return ""
	}
	if server.unknown {
		return "The SSH server did not tell its ports, so Nodekeep does not " + action + ". Check that \"sshd -T\" works on the host."
	}
	// A rule of the host that Nodekeep cannot read permits nothing here.
	rules := slices.Concat(live.Rules, desired.Rules)
	for _, port := range server.ports {
		open := slices.ContainsFunc(rules, func(rule Rule) bool {
			return rule.Source == "" && rule.Interface == "" && rule.covers(port) && server.permits(rule)
		})
		if !open {
			return fmt.Sprintf("Nothing permits SSH from every address on port %d, so Nodekeep does not %s. Add a rule to firewall.yaml that allows port %d/tcp without a source and an interface.", port, action, port)
		}
	}
	return ""
}
