package hardening

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Kinds of changes, in the order in which they happen.
const (
	kindPackage = "package"
	kindCommand = "command"
	kindFile    = "file"
	kindLine    = "line"
	kindKey     = "key"
	kindWord    = "word"
	kindRights  = "rights"
	kindUnit    = "unit"
	kindValue   = "value"
)

// Change is one difference between the node and a rule. It has all that is needed to take
// it back.
type Change struct {
	Kind string `json:"kind"`
	// Path is the file, the package, the service, the setting of the kernel, or the text of
	// a command.
	Path   string `json:"path"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// New tells that there was nothing before.
	New bool `json:"new,omitempty"`
	// Mode are the rights of a whole file.
	Mode uint32 `json:"mode,omitempty"`
	// Key is the setting that a line or a JSON file has, or the module of PAM that a word
	// belongs to.
	Key string `json:"key,omitempty"`
	// Rights are those of today, and Wanted those that the rule asks for.
	Rights *Rights `json:"rights,omitempty"`
	Wanted *Rights `json:"wanted,omitempty"`
	// Do is a command, and Undo another one that takes it back.
	Do   []string `json:"do,omitempty"`
	Undo []string `json:"undo,omitempty"`

	reversed bool
}

// Package returns the package that the change installs or removes, or an empty string.
func (c Change) Package() (name string, install bool) {
	if c.Kind != kindPackage {
		return "", false
	}
	return c.Path, c.New
}

// Describe says what the change does, for the comparison in a plan. Those in files have
// lines instead.
func (c Change) Describe() (label, before, after string) {
	switch c.Kind {
	case kindPackage:
		if c.New {
			return c.Path, "not installed", "installed"
		}
		return c.Path, "installed", "removed"
	case kindRights:
		return c.Path, c.Rights.describe(*c.Wanted), c.Wanted.describe(*c.Rights)
	case kindValue:
		return strings.ReplaceAll(c.Path, "/", "."), c.Before, c.After
	case kindUnit:
		return c.Path, c.Before, c.After
	case kindCommand:
		return text.Capitalize(c.Path), "no", "yes"
	}
	return "", "", ""
}

// describe names the owner only if it is another one afterwards.
func (r Rights) describe(other Rights) string {
	mode := fmt.Sprintf("%04o", r.Mode)
	if r.Owner == other.Owner {
		return mode
	}
	return fmt.Sprintf("%s, user %d, group %d", mode, r.User, r.Group)
}

// RestartsDocker reports whether the change makes Docker restart.
func (c Change) RestartsDocker() bool { return c.Kind == kindKey && c.Path == dockerConfig }

// Reverse returns the change the other way round, to describe it.
func (c Change) Reverse() Change {
	c.Before, c.After = c.After, c.Before
	c.reversed = !c.reversed
	return c
}

// Lines returns the lines of a file that differ, or none.
func (c Change) Lines() []string {
	var before, after string
	switch c.Kind {
	case kindFile, kindLine:
		before, after = c.Before, c.After
	case kindWord:
		before, after = c.Key+" "+c.Before, c.Key
		if c.reversed {
			before, after = c.Key, c.Key+" "+c.After
		}
	case kindKey:
		if c.Before != "" {
			before = fmt.Sprintf("%q: %s", c.Key, c.Before)
		}
		if c.After != "" {
			after = fmt.Sprintf("%q: %s", c.Key, c.After)
		}
	default:
		return nil
	}
	lines := []string{c.Path}
	for _, part := range []struct{ sign, content string }{{"-", before}, {"+", after}} {
		for line := range strings.Lines(part.content) {
			lines = append(lines, part.sign+strings.TrimRight(line, "\n"))
		}
	}
	return lines
}

// settingKinds are the changes that programs have to be told about.
var settingKinds = []string{kindCommand, kindFile, kindLine, kindKey, kindWord, kindRights}

const (
	changesFile  = "hardening.json"
	pamProfiles  = "/usr/share/pam-configs/"
	dockerConfig = "/etc/docker/daemon.json"
	// effectTimeout is long, because one of the commands reads the whole disk.
	effectTimeout = 30 * time.Minute
)

// Save stores changes in a directory, before they are made.
func Save(dir string, changes []Change) error {
	data, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	return errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, changesFile), data, 0o600))
}

// ErrNothingKept means that nobody knows any more how the node was before.
var ErrNothingKept = fault.New("nobody knows any more how it was before")

// Saved returns the changes that Save has stored.
func Saved(dir string) ([]Change, error) {
	data, err := os.ReadFile(filepath.Join(dir, changesFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNothingKept
	}
	if err != nil {
		return nil, err
	}
	var changes []Change
	return changes, json.Unmarshal(data, &changes)
}

// PlanPackages plans the packages that changes install and remove. It refuses to remove what
// no rule has named.
func (n *Node) PlanPackages(ctx context.Context, changes []Change) ([]debian.Upgrade, error) {
	var install, remove []string
	for _, change := range changes {
		if name, isNew := change.Package(); name != "" && isNew {
			install = append(install, name)
		} else if name != "" {
			remove = append(remove, name)
		}
	}
	var all []debian.Upgrade
	if len(install) > 0 {
		added, err := n.Packages.NeededFor(ctx, install)
		if err != nil {
			return nil, err
		}
		all = append(all, added...)
	}
	if len(remove) > 0 {
		gone, err := n.Packages.RemovedWith(ctx, remove)
		if err != nil {
			return nil, err
		}
		for _, item := range gone {
			if !slices.Contains(remove, item.Package) {
				return nil, fault.Newf("%s needs %s. Remove it yourself, or accept the rule.", item.Package, strings.Join(remove, " or "))
			}
		}
		all = append(all, gone...)
	}
	return all, nil
}

// Unique returns changes without those that another rule asks for too.
func Unique(changes []Change) []Change {
	var unique []Change
	for _, change := range changes {
		if !slices.ContainsFunc(unique, func(c Change) bool { return reflect.DeepEqual(c, change) }) {
			unique = append(unique, change)
		}
	}
	return unique
}

func byKind(changes []Change, kinds ...string) []Change {
	var found []Change
	for _, kind := range kinds {
		for _, change := range changes {
			if change.Kind == kind {
				found = append(found, change)
			}
		}
	}
	return found
}

// Apply makes changes, except those of packages.
func (n *Node) Apply(ctx context.Context, changes []Change, log func(string)) error {
	n.forget(ctx)
	settings := byKind(changes, settingKinds...)
	for _, change := range settings {
		if err := n.apply(change, log); err != nil {
			return explain(change, err)
		}
	}
	if err := n.takeEffect(settings, log); err != nil {
		return err
	}
	for _, change := range byKind(changes, kindUnit, kindValue) {
		if err := n.apply(change, log); err != nil {
			return explain(change, err)
		}
	}
	return nil
}

// Revert takes changes back, except those of packages. Those that were not made yet are
// left out. It goes on after an error, because each step brings the node closer to its old
// state.
func (n *Node) Revert(ctx context.Context, changes []Change, log func(string)) error {
	n.forget(ctx)
	var problems []error
	revert := func(changes []Change) {
		for _, change := range slices.Backward(changes) {
			if err := n.revert(change, log); err != nil {
				problems = append(problems, explain(change, err))
			}
		}
	}
	// One of them can need another one, so none is locked when the first one starts.
	for _, change := range byKind(changes, kindUnit) {
		if change.After == unitOff && change.Before != unitLocked {
			if err := n.run("systemctl", "unmask", change.Path); err != nil {
				problems = append(problems, explain(change, err))
			}
		}
	}
	revert(byKind(changes, kindUnit, kindValue))
	settings := byKind(changes, settingKinds...)
	revert(settings)
	return errors.Join(append(problems, n.takeEffect(settings, log))...)
}

func explain(change Change, err error) error {
	return fmt.Errorf("%s: %w", change.Path, err)
}

func (n *Node) run(args ...string) error {
	_, err := n.Runner.Output(n.ctx, command.Command{Args: args, Env: []string{"DEBIAN_FRONTEND=noninteractive"}, Timeout: effectTimeout})
	return err
}

func (n *Node) apply(c Change, log func(string)) error {
	switch c.Kind {
	case kindCommand:
		log(text.Capitalize(c.Path))
		return n.run(c.Do...)
	case kindFile:
		log("Write " + c.Path)
		return n.replace(c.Path, c.After, c.Mode)
	case kindLine:
		log("Change " + c.Path)
		if c.New && c.Key != "" { // The file may have come with a package only now.
			content, _, err := n.read(c.Path)
			if err != nil {
				return err
			}
			for line := range strings.Lines(content) {
				if line = strings.TrimRight(line, "\n"); isSetting(line, c.Key) {
					return n.swap(c.Path, line, c.After, false)
				}
			}
		}
		return n.swap(c.Path, c.Before, c.After, c.New)
	case kindKey:
		log("Change " + c.Path)
		return n.setKey(c.Path, c.Key, c.After)
	case kindWord:
		log("Change " + c.Path)
		return n.word(c, false)
	case kindRights:
		log(fmt.Sprintf("Set the rights of %s to %04o", c.Path, c.Wanted.Mode))
		return n.setRights(c.Path, *c.Wanted)
	case kindValue:
		log(fmt.Sprintf("Set %s to %s", strings.ReplaceAll(c.Path, "/", "."), c.After))
		return os.WriteFile(n.path("/proc/sys/"+c.Path), []byte(c.After), 0o644) //nolint:gosec // The kernel decides about the rights.
	case kindUnit:
		if c.After == unitOn {
			log("Start " + c.Path)
			return errors.Join(n.run("systemctl", "unmask", c.Path), n.run("systemctl", "enable", "--now", c.Path))
		}
		log("Turn off " + c.Path)
		return errors.Join(n.run("systemctl", "disable", "--now", c.Path), n.run("systemctl", "mask", c.Path))
	}
	return nil
}

func (n *Node) revert(c Change, log func(string)) error {
	switch c.Kind {
	case kindCommand:
		if len(c.Undo) == 0 {
			return nil
		}
		log("Take back: " + c.Path)
		return n.run(c.Undo...)
	case kindFile:
		now, exists, err := n.read(c.Path)
		switch {
		case err != nil:
			return err
		case !exists && c.New, exists && !c.New && now == c.Before:
			return nil
		case exists && now != c.After:
			return fault.New("somebody has changed it since, so it stays")
		case !c.New:
			log("Write " + c.Path)
			return n.replace(c.Path, c.Before, c.Mode)
		}
		if profile, ok := strings.CutPrefix(c.Path, pamProfiles); ok {
			if err := n.run("pam-auth-update", "--package", "--remove", profile); err != nil {
				return err
			}
		}
		log("Remove " + c.Path)
		return os.Remove(n.path(c.Path))
	case kindLine:
		content, _, err := n.read(c.Path)
		if err != nil || !slices.Contains(strings.Split(content, "\n"), c.After) {
			return err
		}
		log("Change " + c.Path)
		if c.New {
			return n.drop(c.Path, c.After)
		}
		return n.swap(c.Path, c.After, c.Before, false)
	case kindKey:
		log("Change " + c.Path)
		return n.setKey(c.Path, c.Key, c.Before)
	case kindWord:
		log("Change " + c.Path)
		return n.word(c, true)
	case kindRights:
		now, exists, err := n.rights(c.Path)
		if err != nil || !exists || now != *c.Wanted {
			return err
		}
		log(fmt.Sprintf("Set the rights of %s to %04o", c.Path, c.Rights.Mode))
		return n.setRights(c.Path, *c.Rights)
	case kindValue:
		log(fmt.Sprintf("Set %s to %s", strings.ReplaceAll(c.Path, "/", "."), c.Before))
		return os.WriteFile(n.path("/proc/sys/"+c.Path), []byte(c.Before), 0o644) //nolint:gosec // The kernel decides about the rights.
	case kindUnit:
		return n.restoreUnit(c, log)
	}
	return nil
}

func (n *Node) restoreUnit(c Change, log func(string)) error {
	log(c.Path + ": " + c.Before)
	switch {
	case c.Before == unitOff && c.After == unitOn:
		return n.run("systemctl", "disable", "--now", c.Path)
	case c.Before == unitLocked:
		return errors.Join(n.run("systemctl", "disable", "--now", c.Path), n.run("systemctl", "mask", c.Path))
	}
	var err error
	if c.Before == unitOn || c.Before == startsOnly {
		err = n.run("systemctl", "enable", c.Path)
	}
	if c.Before == unitOn || c.Before == runsOnly {
		err = errors.Join(err, n.run("systemctl", "start", c.Path))
	}
	return err
}

// replace writes a file in one step, so that nobody ever reads half of it. Without a mode,
// it keeps that of today.
func (n *Node) replace(name, content string, mode uint32) error {
	path := n.path(name)
	before, exists, err := n.rights(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // Directories in /etc are public.
		return err
	}
	want := Rights{Mode: mode}
	if exists {
		want.Owner = before.Owner
	}
	if mode == 0 {
		want.Mode = 0o644
		if exists {
			want.Mode = before.Mode
		}
	}
	// A program that reads all files of the directory must not see it.
	temporary := filepath.Join(filepath.Dir(path), ".nodekeep-"+filepath.Base(path))
	defer os.Remove(temporary)
	return errors.Join(
		os.WriteFile(temporary, []byte(content), 0o600), os.Chmod(temporary, fs.FileMode(want.Mode)),
		owner.Set(temporary, want.User, want.Group), os.Rename(temporary, path),
	)
}

// swap puts one line in the place of another one, or at the end.
func (n *Node) swap(name, before, after string, atEnd bool) error {
	content, _, err := n.read(name)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	if content == "" {
		lines = nil
	}
	if atEnd {
		lines = append(lines, after)
	} else {
		i := slices.Index(lines, before)
		if i < 0 {
			return fault.New("it has changed in the meantime")
		}
		lines[i] = after
	}
	return n.replace(name, strings.Join(lines, "\n")+"\n", 0)
}

// word removes a word from the lines about a module of PAM, or adds it again. The rest of
// such a line depends on the other modules, so it can have changed in between.
func (n *Node) word(c Change, add bool) error {
	content, _, err := n.read(c.Path)
	if err != nil {
		return err
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		before, after, ok := strings.Cut(line, c.Key)
		if !ok || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		words := slices.DeleteFunc(strings.Fields(after), func(word string) bool { return word == c.Before })
		if add {
			words = append([]string{c.Before}, words...)
		}
		lines[i] = strings.TrimRight(before+c.Key+" "+strings.Join(words, " "), " ")
	}
	return n.replace(c.Path, strings.Join(lines, "\n"), 0)
}

func (n *Node) drop(name, line string) error {
	content, _, err := n.read(name)
	if err != nil {
		return err
	}
	lines := strings.Split(content, "\n")
	i := slices.Index(lines, line)
	return n.replace(name, strings.Join(slices.Delete(lines, i, i+1), "\n"), 0)
}

func (n *Node) keys(name string) (map[string]json.RawMessage, error) {
	content, _, err := n.read(name)
	if err != nil {
		return nil, err
	}
	keys := map[string]json.RawMessage{}
	if strings.TrimSpace(content) == "" {
		return keys, nil
	}
	if err := json.Unmarshal([]byte(content), &keys); err != nil {
		return nil, fault.Newf("%s is not valid JSON.", name)
	}
	return keys, nil
}

// setKey sets a setting in a JSON file, or removes it if the value is empty.
func (n *Node) setKey(name, key, value string) error {
	keys, err := n.keys(name)
	if err != nil {
		return err
	}
	delete(keys, key)
	if value != "" {
		keys[key] = json.RawMessage(value)
	}
	if len(keys) == 0 { // Nobody had one before.
		return os.Remove(n.path(name))
	}
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}
	return n.replace(name, string(data)+"\n", 0)
}

// key asks for a setting in a JSON file.
func (d *Draft) key(path, key string, value any) error {
	keys, err := d.node.keys(path)
	if err != nil {
		return err
	}
	want, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var now bytes.Buffer
	if raw, ok := keys[key]; ok {
		if err := json.Compact(&now, raw); err != nil {
			return err
		}
	}
	if now.String() != string(want) {
		d.add(Change{Kind: kindKey, Path: path, Key: key, Before: now.String(), After: string(want)})
	}
	return nil
}

func (n *Node) setRights(name string, want Rights) error {
	path := n.path(name)
	// A new owner takes away the special rights, so they come last.
	return errors.Join(owner.Set(path, want.User, want.Group), os.Chmod(path, modeOf(want.Mode)))
}

// modeOf turns the bits of chmod into those of Go.
func modeOf(bits uint32) fs.FileMode {
	mode := fs.FileMode(bits & 0o777)
	for bit, flag := range map[uint32]fs.FileMode{0o4000: fs.ModeSetuid, 0o2000: fs.ModeSetgid, 0o1000: fs.ModeSticky} {
		if bits&bit != 0 {
			mode |= flag
		}
	}
	return mode
}

// takeEffect tells the programs whose files have changed.
func (n *Node) takeEffect(changes []Change, log func(string)) error {
	touches := func(prefix string) bool {
		return slices.ContainsFunc(changes, func(c Change) bool {
			return (c.Kind == kindFile || c.Kind == kindLine || c.Kind == kindKey) && strings.HasPrefix(c.Path, prefix)
		})
	}
	var problems []error
	run := func(args ...string) bool {
		err := n.run(args...)
		if err != nil {
			problems = append(problems, err)
		}
		return err == nil
	}
	var profiles []string
	for _, change := range changes {
		if name, ok := strings.CutPrefix(change.Path, pamProfiles); ok && change.Kind == kindFile && n.exists(change.Path) {
			profiles = append(profiles, name)
		}
	}
	if len(profiles) > 0 {
		log("Use the new rules for passwords")
		run(append([]string{"pam-auth-update", "--package", "--enable"}, profiles...)...)
	}
	if touches("/etc/sudoers") {
		run("visudo", "--check", "--quiet")
	}
	if touches("/etc/ssh/") {
		log("Load the settings of the SSH server")
		if run("sshd", "-t") {
			run("systemctl", "try-reload-or-restart", "ssh.service")
		}
	}
	if touches("/etc/systemd/system/") || touches("/etc/fstab") {
		run("systemctl", "daemon-reload")
	}
	if touches("/etc/systemd/journald.conf.d/") {
		log("Load the settings of the journal")
		run("systemctl", "restart", "systemd-journald.service")
	}
	if touches("/etc/systemd/timesyncd.conf.d/") {
		run("systemctl", "try-restart", "systemd-timesyncd.service")
	}
	if touches("/etc/audit/") {
		log("Load the rules of the audit log")
		run("augenrules", "--load")
		run("systemctl", "kill", "--signal", "HUP", "auditd.service")
	}
	if touches("/etc/default/grub.d/") {
		log("Write the settings for the start of the node")
		run("update-grub")
	}
	if touches(dockerConfig) && (!n.exists(dockerConfig) || run("dockerd", "--validate", "--config-file", dockerConfig)) {
		// The containers go on during a restart only if Docker knows about it before.
		keys, err := n.keys(dockerConfig)
		switch reloaded := run("systemctl", "reload", "docker.service"); {
		case err != nil:
			problems = append(problems, err)
		case reloaded && string(keys["live-restore"]) == "true":
			log("Restart Docker, while the containers go on")
			run("systemctl", "restart", "docker.service")
		default:
			log("Docker uses the settings after its next restart")
		}
	}
	return errors.Join(problems...)
}
