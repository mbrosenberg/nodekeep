// Package firewall reads the firewall of the host, which is UFW, compares it
// with the file firewall.yaml of the configuration repository, and brings the
// host to what the file says.
//
// The file looks like this:
//
//	version: 1
//	default_incoming: deny    # allow, deny, or reject; deny if it is missing
//	default_outgoing: allow   # allow, deny, or reject; allow if it is missing
//	rules:
//	  - port: "443"           # a port, a range "8000:8100", or a list "80,443"
//	    proto: tcp            # tcp or udp; both if it is missing
//	    action: allow         # allow, deny, reject, or limit
//	    direction: in         # in or out; in if it is missing
//	    source: 192.0.2.0/24  # an address or a network; every address if it is missing
//	    interface: eth0       # every interface if it is missing
//	    comment: HTTPS
//
// A range or a list of ports needs a protocol, and every rule needs a port, a
// source, or an interface. The rules are a set: UFW decides about their order,
// and Nodekeep does not manage it. The file cannot turn the firewall off.
//
// # SSH
//
// A firewall that is wrong by one line locks its administrator out, so some
// things never happen, whatever the file says:
//
//   - A rule of the host that permits incoming connections to a port of the SSH
//     server is never removed. It is not even a difference to the file.
//   - A rule that blocks incoming connections to such a port is never added. A
//     file with such a rule is refused as a whole.
//   - The firewall is turned on, or made to block what no rule names, only if a
//     rule permits SSH from every address by then.
//   - A rule of the host in a form that this package does not model, such as a
//     rule for forwarded packets, is shown and left alone.
//
// The ports of the SSH server are 22 and those that "sshd -T" prints. If the
// server cannot be asked, every rule that permits incoming TCP connections
// counts as one for SSH, and nothing that could block them is done.
package firewall

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// readTimeout bounds a command that reads the state of the host, and
	// changeTimeout one that changes it. UFW loads all its rules again for each
	// change.
	readTimeout   = 10 * time.Second
	changeTimeout = time.Minute
	// applyTimeout bounds a whole run.
	applyTimeout = 10 * time.Minute
	// maxReadBytes bounds what a command that reads the state may print.
	maxReadBytes = 256 << 10
	// sshPort is the port of the SSH server unless its configuration names others.
	// It is always protected.
	sshPort = 22
)

// ErrNotInstalled means that the host has no UFW.
var ErrNotInstalled = errors.New("ufw is not installed")

// Action is what the firewall does with a connection. The empty action is not
// known.
type Action string

// Actions of a rule. A default can be one of the first three.
const (
	Allow  Action = "allow"
	Deny   Action = "deny"
	Reject Action = "reject"
	// Limit allows, but refuses an address that connects too often.
	Limit Action = "limit"
)

// Direction tells which connections a rule is about.
type Direction string

// Directions of a rule.
const (
	In  Direction = "in"
	Out Direction = "out"
)

// Rule is one rule of UFW, or of firewall.yaml.
type Rule struct {
	// Port is in the notation of UFW: "443", "8000:8100", or "80,443". It is empty
	// for every port.
	Port string
	// Protocol is "tcp", "udp", or empty for both.
	Protocol  string
	Direction Direction
	// Source is an address or a network. It is empty for every address.
	Source  string
	Action  Action
	Comment string
	// Interface is empty for every interface.
	Interface string
	// Protected is set for rules of the host that permit incoming connections to
	// a port of the SSH server.
	Protected bool
	// Spec is the rule as "ufw show added" prints it, without the leading "ufw".
	// Only rules of the host have it.
	Spec string
	// Managed is false for a rule of the host in a form that this package does not
	// model: a rule for forwarded packets, for an application profile, or for an
	// address of the host. Such a rule is shown, never removed, and never part of
	// a difference. Of its fields, only Spec is set.
	Managed bool
}

// String describes the rule in few words, for logs and messages.
func (r Rule) String() string {
	if r.Action == "" {
		return r.Spec
	}
	text := string(r.Action)
	if r.Direction == Out {
		text += " out"
	}
	switch {
	case r.Port != "" && r.Protocol != "":
		text += " " + r.Port + "/" + r.Protocol
	case r.Port != "":
		text += " " + r.Port
	case r.Protocol != "":
		text += " every " + r.Protocol + " port"
	default:
		text += " every port"
	}
	if r.Source != "" {
		text += " from " + r.Source
	}
	if r.Interface != "" {
		text += " on " + r.Interface
	}
	return text
}

// match identifies the connections that the rule is about. UFW keeps one rule
// for each of them: a new rule with another action replaces the old one.
func (r Rule) match() string {
	return strings.Join([]string{string(r.Direction), r.Interface, r.Source, r.Protocol, r.Port}, "|")
}

// key identifies the rule. The comment is not a part of it.
func (r Rule) key() string { return string(r.Action) + "|" + r.match() }

// incomingTCP reports whether the rule is about incoming TCP connections.
func (r Rule) incomingTCP() bool {
	return r.Direction == In && (r.Protocol == "" || r.Protocol == "tcp")
}

// covers reports whether the rule is about the port.
func (r Rule) covers(port uint16) bool {
	if r.Port == "" {
		return true
	}
	ranges, err := parsePorts(r.Port)
	return err == nil && slices.ContainsFunc(ranges, func(ports portRange) bool { return ports.first <= port && port <= ports.last })
}

// Desired is the content of firewall.yaml.
type Desired struct {
	// DefaultIncoming and DefaultOutgoing tell what happens to connections that no
	// rule names.
	DefaultIncoming, DefaultOutgoing Action
	// Rules are in the order of the file.
	Rules []Rule
}

// Live is the state of the firewall of the host.
type Live struct {
	Enabled bool
	// DefaultIncoming and DefaultOutgoing are empty while the firewall is off: UFW
	// does not tell them then.
	DefaultIncoming, DefaultOutgoing Action
	// Rules are in the order of UFW. A rule for IPv4 and IPv6 is one rule.
	Rules []Rule
	// SSHPorts are the TCP ports of the SSH server: 22, and those that the server
	// listens on. They are sorted.
	SSHPorts []uint16
	// SSHUnknown tells that the SSH server is installed, but did not tell its
	// ports. Every rule that permits incoming TCP connections is protected then.
	SSHUnknown bool
}

// ssh describes the SSH server of a host, as far as the firewall matters to it.
type ssh struct {
	ports   []uint16
	unknown bool
}

// server returns the SSH server of the host. Its ports always contain 22.
func (l Live) server() ssh {
	ports := append([]uint16{sshPort}, l.SSHPorts...)
	slices.Sort(ports)
	return ssh{ports: slices.Compact(ports), unknown: l.SSHUnknown}
}

// reaches returns a port of the server that the rule is about, if it is about
// incoming TCP connections. If the ports are not known, every such rule counts,
// and the port is zero.
func (s ssh) reaches(rule Rule) (port uint16, ok bool) {
	if !rule.incomingTCP() {
		return 0, false
	}
	if s.unknown {
		return 0, true
	}
	for _, port := range s.ports {
		if rule.covers(port) {
			return port, true
		}
	}
	return 0, false
}

// permits reports whether the rule lets somebody connect to the server.
func (s ssh) permits(rule Rule) bool {
	_, reached := s.reaches(rule)
	return reached && (rule.Action == Allow || rule.Action == Limit)
}

// blocks reports whether the rule keeps somebody from connecting to the server.
func (s ssh) blocks(rule Rule) bool {
	_, reached := s.reaches(rule)
	return reached && (rule.Action == Deny || rule.Action == Reject)
}

// Config names the programs to run.
type Config struct {
	// Command is the program of UFW, by default "ufw", and SSHDCommand that of the
	// SSH server, by default "sshd".
	Command, SSHDCommand string
}

// Firewall reads and changes UFW. It is safe for concurrent use.
type Firewall struct {
	config  Config
	tracker *runs.Tracker
	// sshUnknown tells that the SSH server did not tell its ports the last time.
	sshUnknown atomic.Bool
}

// New returns a firewall that records its runs with tracker.
func New(config Config, tracker *runs.Tracker) *Firewall {
	config.Command = cmp.Or(config.Command, "ufw")
	config.SSHDCommand = cmp.Or(config.SSHDCommand, "sshd")
	return &Firewall{config: config, tracker: tracker}
}

// Installed tells whether the host has UFW.
func (f *Firewall) Installed() bool { return command.Installed(f.config.Command) }

// read runs UFW with arguments that change nothing, and returns what it prints.
func (f *Firewall) read(ctx context.Context, arguments ...string) (string, error) {
	return command.Command{
		Env: command.Environment(), Timeout: readTimeout, MaxOutput: maxReadBytes,
		Args: append([]string{f.config.Command}, arguments...),
	}.Output(ctx)
}

// Live returns the state of the firewall. It returns ErrNotInstalled if the host
// has no UFW, and otherwise errors that are fit for users.
func (f *Firewall) Live(ctx context.Context) (Live, error) {
	if !f.Installed() {
		return Live{}, ErrNotInstalled
	}
	status, err := f.read(ctx, "status", "verbose")
	if err != nil {
		return Live{}, fmt.Errorf("cannot read the state of the firewall: %w", err)
	}
	var live Live
	if live.Enabled, live.DefaultIncoming, live.DefaultOutgoing, err = parseStatus(status); err != nil {
		return Live{}, err
	}
	// The status lists the rules only while the firewall is on, and in a form for
	// readers. This is the list of what was added, in the notation of the commands.
	added, err := f.read(ctx, "show", "added")
	if err != nil {
		return Live{}, fmt.Errorf("cannot read the rules of the firewall: %w", err)
	}
	if live.Rules, err = parseAdded(added); err != nil {
		return Live{}, err
	}
	live.SSHPorts, live.SSHUnknown = f.sshPorts(ctx)
	server := live.server()
	for i, rule := range live.Rules {
		live.Rules[i].Protected = rule.Managed && server.permits(rule)
	}
	return live, nil
}

// sshPorts returns the ports of the SSH server, and whether the server is there
// but did not tell them. A host without the server has nobody to lock out on
// another port than 22.
func (f *Firewall) sshPorts(ctx context.Context) (ports []uint16, unknown bool) {
	ports = []uint16{sshPort}
	if !command.Installed(f.config.SSHDCommand) {
		return ports, false
	}
	// Prints the settings that are in effect, which takes the keys of the host.
	output, err := command.Command{
		Env: command.Environment(), Timeout: readTimeout, MaxOutput: maxReadBytes,
		Args: []string{f.config.SSHDCommand, "-T"},
	}.Output(ctx)
	var configured []uint16
	if err == nil {
		configured = parseSSHPorts(output)
	}
	unknown = len(configured) == 0
	// Log changes only, because the state of the firewall is polled. A request
	// that was given up says nothing about the server.
	if ctx.Err() == nil && f.sshUnknown.Swap(unknown) != unknown {
		if unknown {
			slog.Warn("the SSH server does not tell its ports, so every rule that permits incoming TCP connections counts as one for SSH", "error", err)
		} else {
			slog.Info("the SSH server tells its ports again")
		}
	}
	if unknown {
		return ports, true
	}
	ports = append(ports, configured...)
	slices.Sort(ports)
	return slices.Compact(ports), false
}

// Apply starts a run that brings the firewall to the desired state. The run
// reads the state of the host again, and changes nothing if the plan is blocked.
// It never turns the firewall off and never resets it. It returns
// ErrNotInstalled if the host has no UFW, and runs.ErrBusy if such a run is in
// progress.
func (f *Firewall) Apply(actor, revision string, desired Desired) (runs.Run, error) {
	if !f.Installed() {
		return runs.Run{}, ErrNotInstalled
	}
	run := runs.Run{Kind: runs.KindFirewallApply, Target: runs.TargetHost, Actor: actor, CommitSHA: revision}
	return f.tracker.Start(run, applyTimeout, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		summary, err := f.apply(ctx, log, desired)
		return runs.Result{Summary: summary}, err
	})
}

// step is one command of an apply.
type step struct {
	// message tells the log what happens, and failure what did not.
	message, failure string
	arguments        []string
}

// steps returns the commands for the changes of a plan. It returns an error, and
// no command, if a part of a rule does not have the form that this package
// produces: nothing else may reach the command line of UFW.
func steps(changes []Change) ([]step, error) {
	var result []step
	// replaced are the connections that a new rule is about. UFW has dropped the
	// old rule for them by the time it would be removed.
	replaced := map[string]bool{}
	for _, change := range changes {
		switch change.Kind {
		case AddRule:
			words, err := change.Rule.addWords()
			if err != nil {
				return nil, err
			}
			replaced[change.Rule.match()] = true
			result = append(result, step{"Adding the rule " + change.Rule.String(), "add the rule " + change.Rule.String(), words})
		case RemoveRule:
			words, err := change.Rule.words()
			if err != nil {
				return nil, err
			}
			if replaced[change.Rule.match()] {
				result = append(result, step{message: "The new rule has replaced " + change.Rule.String()})
				continue
			}
			words = append([]string{"--force", "delete"}, words...)
			result = append(result, step{"Removing the rule " + change.Rule.String(), "remove the rule " + change.Rule.String(), words})
		case SetDefaultIncoming, SetDefaultOutgoing:
			if !validDefault(change.Policy) {
				return nil, errUnsafe
			}
			direction := "incoming"
			if change.Kind == SetDefaultOutgoing {
				direction = "outgoing"
			}
			result = append(result, step{
				fmt.Sprintf("Setting the default for %s connections to %s", direction, change.Policy),
				fmt.Sprintf("set the default for %s connections", direction),
				[]string{"default", string(change.Policy), direction},
			})
		case Enable:
			// Without --force, UFW asks whether it may disrupt SSH connections.
			result = append(result, step{"Turning the firewall on", "turn the firewall on", []string{"--force", "enable"}})
		default:
			return nil, errUnsafe
		}
	}
	return result, nil
}

func (f *Firewall) apply(ctx context.Context, log *runs.Log, desired Desired) (summary string, err error) {
	// The state may have changed since the review.
	live, err := f.Live(ctx)
	if err != nil {
		return "", err
	}
	plan := NewPlan(live, desired)
	if plan.Blocked != "" {
		return "", errors.New(plan.Blocked)
	}
	if len(plan.Changes) == 0 {
		log.Info("The firewall has every rule of firewall.yaml, and no other")
		return "The firewall matches firewall.yaml", nil
	}
	// All of them, before the first one runs.
	commands, err := steps(plan.Changes)
	if err != nil {
		return "", err
	}
	for _, step := range commands {
		log.Info("%s", step.message)
		if step.arguments == nil {
			continue
		}
		err := command.Command{
			Env: command.Environment(), Timeout: changeTimeout,
			Args: append([]string{f.config.Command}, step.arguments...),
		}.Stream(ctx, func(line string) string {
			line = runs.CleanText(line)
			if line != "" {
				log.Info("%s", line)
			}
			return line
		})
		if err != nil {
			return "", fmt.Errorf("could not %s, and stopped there: %w", step.failure, err)
		}
	}
	return plan.summary(), nil
}

// summary tells what an apply of the plan has done.
func (p Plan) summary() string {
	count := map[ChangeKind]int{}
	for _, change := range p.Changes {
		count[change.Kind]++
	}
	var parts []string
	if added := count[AddRule]; added > 0 {
		parts = append(parts, "added "+runs.Count(added, "rule", "rules"))
	}
	if removed := count[RemoveRule]; removed > 0 {
		parts = append(parts, "removed "+runs.Count(removed, "rule", "rules"))
	}
	if defaults := count[SetDefaultIncoming] + count[SetDefaultOutgoing]; defaults > 0 {
		parts = append(parts, "set "+runs.Count(defaults, "default", "defaults"))
	}
	if count[Enable] > 0 {
		parts = append(parts, "turned the firewall on")
	}
	text := strings.Join(parts, ", ")
	return strings.ToUpper(text[:1]) + text[1:]
}
