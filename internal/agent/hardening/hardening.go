// Package hardening makes Debian harder to break into. Its rules follow the CIS Benchmark
// for Debian 13, Level 1 Server. A rule says how something should be, and finds what is
// different. The same difference is what the user sees, what a fix changes, and what an
// undo takes back, so the three cannot contradict each other.
package hardening

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// Groups of rules, in the order in which users see them.
const (
	Logins   = "SSH and logins"
	Kernel   = "Kernel and network"
	Audit    = "Audit log"
	Services = "Services and packages"
	Files    = "Files and rights"
	Boot     = "Boot and disk"
	Docker   = "Docker"
)

// Rule says how one thing should be.
type Rule struct {
	// ID never changes, because acceptances refer to it.
	ID, Group string
	// Title is what holds once the rule is fulfilled, and Why what that is good for.
	Title, Why string
	// Except is why the rule is accepted unless the user decides otherwise.
	Except string
	// Warning is what the user has to know before the fix.
	Warning string
	// SignIn tells that a mistake could lock out the user. The fix stays only if the user
	// confirms that signing in still works.
	SignIn bool
	// Slow rules read the whole disk.
	Slow bool
	// check compares the node with the rule.
	check func(n *Node, d *Draft) error
}

// Finding is what one rule has found.
type Finding struct {
	Rule Rule `json:"-"`
	// Changes are what a fix does. If there are none, nothing is left to do for Nodekeep.
	Changes []Change `json:"changes,omitempty"`
	// Details are what the user has to look at, in words.
	Details []string `json:"details,omitempty"`
	// Blocked is why Nodekeep cannot fix it.
	Blocked string `json:"blocked,omitempty"`
	// Terminal tells that the user has to do something on the node itself.
	Terminal bool `json:"terminal,omitempty"`
	// Impossible tells that the node cannot fulfill the rule as it is, whatever the user does.
	// Blocked says why.
	Impossible bool `json:"impossible,omitempty"`
	// Restart tells that it holds after the next restart of the node.
	Restart bool `json:"restart,omitempty"`
	// Failed tells that nobody knows whether it holds, because the check did not work.
	Failed bool `json:"-"`
}

// Holds reports whether the rule is fulfilled.
func (f Finding) Holds() bool {
	return len(f.Changes) == 0 && len(f.Details) == 0 && f.Blocked == "" && !f.Restart
}

// Fixable reports whether Nodekeep can do something.
func (f Finding) Fixable() bool { return len(f.Changes) > 0 && f.Blocked == "" }

// Notes are what the user has to know before a fix, whatever it changes.
func (r Rule) Notes() []string {
	var notes []string
	if r.Warning != "" {
		notes = append(notes, r.Warning)
	}
	if r.SignIn {
		notes = append(notes, "It goes back by itself unless you press Keep.")
	}
	return notes
}

// Effects says what a fix does besides its changes, in short sentences.
func (n *Node) Effects(changes []Change, restart bool) []string {
	var effects []string
	install, remove := Packages(changes)
	if len(install) > 0 {
		effects = append(effects, "It installs "+strings.Join(install, ", ")+".")
	}
	if len(remove) > 0 {
		effects = append(effects, "It removes "+strings.Join(remove, ", ")+".")
	}
	return append(effects, n.Restarts(changes, restart)...)
}

// Restarts says what has to restart for changes, and when. restart tells that they need one of
// the node.
func (n *Node) Restarts(changes []Change, restart bool) []string {
	var sentences []string
	if slices.ContainsFunc(changes, Change.RestartsDocker) {
		// Without this setting, a restart would stop all containers, so there is none.
		keys, err := n.dockerKeys()
		if err == nil && string(keys[liveRestore]) == "true" || slices.ContainsFunc(changes, func(c Change) bool { return c.Key == liveRestore }) {
			sentences = append(sentences, "Docker restarts, while the containers go on.")
		} else {
			sentences = append(sentences, "Docker uses it after its next restart, or at once together with “Containers go on while Docker restarts”.")
		}
	}
	if restart {
		sentences = append(sentences, "It holds after the next restart of the node.")
	}
	return sentences
}

// Find returns the rule with an ID.
func Find(id string) (Rule, bool) {
	i := slices.IndexFunc(Rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return Rule{}, false
	}
	return Rules[i], true
}

// Check compares the node with rules.
func (n *Node) Check(ctx context.Context, rules []Rule) ([]Finding, error) {
	n = n.now(ctx)
	findings := make([]Finding, 0, len(rules))
	for _, rule := range rules {
		draft := &Draft{node: n, Finding: Finding{Rule: rule}}
		if err := rule.check(n, draft); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var public *fault.Error
			if !errors.As(err, &public) {
				err = fmt.Errorf("this cannot be checked: %w", err)
			}
			// The other rules are worth it.
			draft.Finding = Finding{Rule: rule, Blocked: err.Error(), Failed: true}
		}
		findings = append(findings, draft.Finding)
	}
	return findings, nil
}

// Left returns what is still left of a finding, without reading the whole disk again.
func (n *Node) Left(finding Finding) Finding {
	finding.Changes = slices.DeleteFunc(slices.Clone(finding.Changes), func(c Change) bool {
		if c.Kind != kindRights {
			return false
		}
		now, exists, err := n.rights(c.Path)
		return err == nil && (!exists || now != *c.Rights)
	})
	return finding
}

// Draft collects how the node differs from a rule.
type Draft struct {
	Finding
	node *Node
}

func (d *Draft) add(changes ...Change) { d.Changes = append(d.Changes, changes...) }

// found adds something that only the user can repair, on the node itself.
func (d *Draft) found(format string, args ...any) {
	d.Details, d.Terminal = append(d.Details, fmt.Sprintf(format, args...)), true
}

// byHand says why Nodekeep cannot fix it, but the user can, on the node itself.
func (d *Draft) byHand(why string) { d.Blocked, d.Terminal = why, true }

// impossible says why the node cannot fulfill the rule as it is.
func (d *Draft) impossible(why string) { d.Blocked, d.Impossible = why, true }

// own asks for a file that belongs to Nodekeep alone. Each rule has files of its own, so
// that taking one back leaves the others alone.
func (d *Draft) own(path string, lines ...string) error {
	mode := uint32(0o644)
	switch {
	case strings.HasPrefix(path, "/etc/sudoers.d/"):
		mode = 0o440
	case strings.HasPrefix(path, "/etc/ssh/"):
		mode = 0o600
	}
	return d.write(path, "# Made by Nodekeep: "+d.Rule.Title+".\n"+strings.Join(lines, "\n")+"\n", mode)
}

// override asks for a file of its own that puts settings in force. If the file is there
// already, another one has the last word, and only the user can change that.
func (d *Draft) override(path string, lines ...string) error {
	before := len(d.Changes)
	err := d.own(path, lines...)
	if err == nil && len(d.Changes) == before {
		d.found("%s has no effect, because another file sets something else. Remove it there: %s", path, strings.Join(lines, ", "))
	}
	return err
}

// write asks for a whole file.
func (d *Draft) write(path, content string, mode uint32) error {
	now, exists, err := d.node.read(path)
	if err != nil {
		return err
	}
	if exists && now == content {
		return nil
	}
	d.add(Change{Kind: kindFile, Path: path, After: content, Mode: mode, New: !exists, Before: now})
	return nil
}

// line asks for a line in a file that Nodekeep shares with others. matches finds the
// lines that say something about the same thing.
func (d *Draft) line(path, line string, matches func(string) bool) error {
	content, _, err := d.node.read(path)
	if err != nil {
		return err
	}
	seen := false
	for old := range strings.Lines(content) {
		old = strings.TrimRight(old, "\n")
		if !matches(old) {
			continue
		}
		switch {
		case old == line && !seen:
			seen = true
		case !seen:
			d.add(Change{Kind: kindLine, Path: path, Before: old, After: line})
			seen = true
		default: // A second one would contradict the first.
			d.add(Change{Kind: kindLine, Path: path, Before: old, After: "# " + old})
		}
	}
	if !seen {
		d.add(Change{Kind: kindLine, Path: path, After: line, New: true})
	}
	return nil
}

// setting asks for "key separator value" in a file.
func (d *Draft) setting(path, key, separator, value string) error {
	first := len(d.Changes)
	err := d.line(path, key+separator+value, func(line string) bool { return isSetting(line, key) })
	for i := range d.Changes[first:] {
		d.Changes[first+i].Key = key
	}
	return err
}

func isSetting(line, key string) bool {
	name, _, ok := cutSetting(line)
	return ok && strings.EqualFold(name, key)
}

// cutSetting splits "key value", "key = value", and "key=value".
func cutSetting(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return line, "", true
	}
	return line[:end], strings.Trim(line[end:], " \t="), true
}

// atMost takes rights away from a file, a directory, or a socket, if it exists. mode are
// the rights that it may have, and owners those that it may belong to, the best first.
func (d *Draft) atMost(path string, mode uint32, owners ...Owner) error {
	now, exists, err := d.node.rights(path)
	if err != nil || !exists {
		return err
	}
	want := now
	want.Mode &= mode
	if len(owners) > 0 && d.node.Root == "" && !slices.ContainsFunc(owners, func(o Owner) bool { return o.fits(now.Owner) }) {
		want.Owner = owners[0].over(now.Owner)
	}
	if want != now {
		d.add(Change{Kind: kindRights, Path: path, Rights: &now, Wanted: &want})
	}
	return nil
}

// off asks that services neither run nor start.
func (d *Draft) off(units ...string) error {
	states, err := d.node.units(units...)
	if err != nil {
		return err
	}
	for _, unit := range units {
		state := states[unit]
		if state.exists() && (state.Active || state.File != "masked" && state.File != "disabled" && state.File != "static" && state.File != "indirect") {
			d.add(Change{Kind: kindUnit, Path: unit, Before: state.String(), After: unitOff})
		}
	}
	return nil
}

// on asks that a service runs, and starts with the node.
func (d *Draft) on(unit string) error {
	states, err := d.node.units(unit)
	if err != nil {
		return err
	}
	if state := states[unit]; !state.Active && !state.Refused || state.File != "enabled" && state.File != "static" {
		d.add(Change{Kind: kindUnit, Path: unit, Before: state.String(), After: unitOn})
	}
	return nil
}

// installed asks for packages.
func (d *Draft) installed(names ...string) error { return d.packages(names, true) }

// without asks that packages are gone.
func (d *Draft) without(names ...string) error { return d.packages(names, false) }

func (d *Draft) packages(names []string, want bool) error {
	have, err := d.node.packages()
	if err != nil {
		return err
	}
	for _, name := range names {
		if have[name] == want {
			continue
		}
		d.add(Change{Kind: kindPackage, Path: name, New: want})
	}
	return nil
}

// kernel asks for a value of the kernel, now and after a restart. A name can have a star
// for all interfaces.
func (d *Draft) kernel(settings ...string) error {
	var lines, seen []string
	stored := true
	for _, setting := range settings {
		name, want, _ := strings.Cut(setting, "=")
		names, err := d.node.kernelNames(name)
		if err != nil {
			return err
		}
		if len(names) == 0 { // This kernel does not know it.
			continue
		}
		value := want
		for _, item := range names {
			if slices.Contains(seen, item) {
				continue
			}
			seen = append(seen, item)
			now, exists, err := d.node.read("/proc/sys/" + item)
			if err != nil {
				return err
			}
			if now = strings.TrimSpace(now); exists && !kernelFits(name, now, want) {
				d.add(Change{Kind: kindValue, Path: item, Before: now, After: want})
			} else if exists {
				value = now
			}
		}
		after, err := d.node.storedKernelValue(name)
		if err != nil {
			return err
		}
		if kernelFits(name, after, want) {
			value = after
		} else {
			stored = false
		}
		lines = append(lines, name+" = "+value)
	}
	if stored || len(lines) == 0 {
		return nil
	}
	return d.override("/etc/sysctl.d/99-nodekeep-"+d.Rule.ID+".conf", lines...)
}

// ssh asks for settings of the SSH server.
func (d *Draft) ssh(settings ...string) error {
	now, err := d.node.ssh()
	if err != nil || now == nil { // There is no SSH server.
		return err
	}
	written, err := d.node.sshWritten()
	if err != nil {
		return err
	}
	fits := true
	lines := slices.Clone(settings)
	for i, setting := range settings {
		name, want, _ := strings.Cut(setting, " ")
		key := strings.ToLower(name)
		switch {
		case !sshFits(key, now[key], want):
			fits = false
			continue
		case !strings.EqualFold(now[key], want):
			lines[i] = name + " " + now[key]
		}
		// A default can change with the next version, so it has to be written down.
		fits = fits && written[key]
	}
	if fits {
		return nil
	}
	// The first value counts, and this file is the first one.
	return d.override("/etc/ssh/sshd_config.d/00-nodekeep-"+d.Rule.ID+".conf", lines...)
}

// do asks for a command of Debian, which another one takes back.
func (d *Draft) do(text string, do, undo []string) {
	d.add(Change{Kind: kindCommand, Path: text, Do: do, Undo: undo})
}
