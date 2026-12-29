package hardening_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func newNode(t *testing.T) (*hardening.Node, *fake.Host) {
	t.Helper()
	host := &fake.Host{Root: t.TempDir()}
	if err := host.MakeNode(); err != nil {
		t.Fatal(err)
	}
	return &hardening.Node{
		Root: host.Root, Runner: host, Packages: debian.Packages{Runner: host},
		Containers: func(context.Context) ([]hardening.Container, error) { return nil, nil },
	}, host
}

func check(t *testing.T, node *hardening.Node, ids ...string) map[string]hardening.Finding {
	t.Helper()
	rules := hardening.Rules
	if len(ids) > 0 {
		rules = nil
		for _, id := range ids {
			rule, ok := hardening.Find(id)
			if !ok {
				t.Fatalf("there is no rule %s", id)
			}
			rules = append(rules, rule)
		}
	}
	list, err := node.Check(t.Context(), rules)
	if err != nil {
		t.Fatal(err)
	}
	findings := map[string]hardening.Finding{}
	for _, finding := range list {
		findings[finding.Rule.ID] = finding
	}
	return findings
}

// files returns all files with their rights and content.
func files(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		found[strings.TrimPrefix(path, root)] = info.Mode().String() + " " + string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func put(t *testing.T, root, name, content string) {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRulesAreComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, rule := range hardening.Rules {
		if seen[rule.ID] || rule.ID == "" || rule.Title == "" || rule.Why == "" || rule.Group == "" {
			t.Errorf("rule = %+v", rule)
		}
		seen[rule.ID] = true
	}
}

// What a check finds is what a fix does, and what an undo takes back.
func TestFixAndUndo(t *testing.T) {
	node, host := newNode(t)
	before := files(t, host.Root)
	var changes []hardening.Change
	var fixed []string
	for id, finding := range check(t, node) {
		if finding.Fixable() && finding.Rule.Except == "" {
			fixed = append(fixed, id)
		}
	}
	slices.Sort(fixed)
	for _, id := range []string{"ssh-root", "ssh-keys", "ssh-users", "lock", "password-empty", "su", "sudo-log", "send-redirects", "sharing", "clients", "shared-memory", "apparmor", "docker-restart", "docker-group"} {
		if !slices.Contains(fixed, id) {
			t.Errorf("%s is not open on a new Debian", id)
		}
	}
	findings := check(t, node)
	for _, id := range fixed {
		changes = append(changes, findings[id].Changes...)
	}
	changes = hardening.Unique(changes)

	// They have to survive a restart of the agent.
	dir := t.TempDir()
	if err := hardening.Save(dir, changes); err != nil {
		t.Fatal(err)
	}
	saved, err := hardening.Saved(dir)
	if err != nil || !reflect.DeepEqual(saved, changes) {
		t.Fatalf("Saved() = %v, and the changes are not the same", err)
	}

	log := func(string) {}
	add, remove := hardening.Packages(changes)
	if len(add) > 0 {
		if err := node.Packages.Add(t.Context(), log, add); err != nil {
			t.Fatal(err)
		}
	}
	if err := node.Packages.Remove(t.Context(), log, remove); err != nil {
		t.Fatal(err)
	}
	if err := node.Apply(t.Context(), changes, log); err != nil {
		t.Fatal(err)
	}
	after := check(t, node)
	for _, id := range fixed {
		if finding := after[id]; !finding.Holds() && !finding.Restart {
			t.Errorf("%s is still open: %+v", id, finding)
		}
	}
	if err := node.Revert(t.Context(), saved, log); err != nil {
		t.Fatal(err)
	}
	now := files(t, host.Root)
	for name := range now {
		if _, ok := before[name]; !ok {
			t.Errorf("%s is left over", name)
		}
	}
	for name, content := range before {
		if now[name] != content {
			t.Errorf("%s is not as before:\n%s\nbut:\n%s", name, content, now[name])
		}
	}
}

// What decides who can sign in must change on trial.
func TestSignInChangesOnTrial(t *testing.T) {
	node, _ := newNode(t)
	for id, finding := range check(t, node) {
		for _, change := range finding.Changes {
			for _, path := range []string{"/etc/ssh/", "/etc/sudoers", "/etc/pam.d/", "/usr/share/pam-configs/"} {
				if strings.HasPrefix(change.Path, path) && change.Rights == nil && !finding.Rule.SignIn {
					t.Errorf("%s changes %s, and is not on trial", id, change.Path)
				}
			}
		}
	}
}

func TestFindingsGrowOld(t *testing.T) {
	node, host := newNode(t)
	for _, name := range []string{"srv/fixed", "srv/open", "srv/gone"} {
		put(t, host.Root, name, "")
		if err := os.Chmod(filepath.Join(host.Root, name), 0o666); err != nil { //nolint:gosec // It has to be wrong.
			t.Fatal(err)
		}
	}
	finding := check(t, node, "everyone")["everyone"]
	if err := errors.Join(os.Remove(filepath.Join(host.Root, "srv/gone")), os.Chmod(filepath.Join(host.Root, "srv/fixed"), 0o600)); err != nil {
		t.Fatal(err)
	}
	left := node.Left(finding)
	if len(finding.Changes) != 3 || len(left.Changes) != 1 || left.Changes[0].Path != "/srv/open" {
		t.Errorf("found %d, left = %+v", len(finding.Changes), left.Changes)
	}
	// The older finding does no harm either.
	if err := node.Apply(t.Context(), finding.Changes, func(string) {}); err != nil {
		t.Error(err)
	}
	if left := node.Left(finding); !left.Holds() {
		t.Errorf("left = %+v", left)
	}
}

func TestNobodyIsLockedOut(t *testing.T) {
	for name, test := range map[string]struct {
		change  func(t *testing.T, root string)
		blocked []string
	}{
		"nobody has a key": {func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "home/alex/.ssh/authorized_keys", "# none yet\n")
		}, []string{"ssh-root", "ssh-keys", "ssh-users"}},
		"nobody may use sudo": {func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "etc/group", "root:x:0:\nsudo:x:27:\nalex:x:1000:\n")
		}, []string{"ssh-root", "su"}},
	} {
		t.Run(name, func(t *testing.T) {
			node, host := newNode(t)
			test.change(t, host.Root)
			for id, finding := range check(t, node, test.blocked...) {
				if finding.Blocked == "" || finding.Fixable() {
					t.Errorf("%s could lock out everybody: %+v", id, finding)
				}
			}
		})
	}
}

func TestChecksFollowTheNode(t *testing.T) {
	for name, test := range map[string]struct {
		files map[string]string
		rule  string
		holds bool
	}{
		"the first setting of SSH counts": {map[string]string{"etc/ssh/sshd_config.d/10-own.conf": "PermitRootLogin no\n"}, "ssh-root", true},
		"names are chosen already":        {map[string]string{"etc/ssh/sshd_config.d/10-own.conf": "AllowGroups staff\n"}, "ssh-users", true},
		"sudo keeps a log elsewhere":      {map[string]string{"etc/sudoers.d/own": "Defaults logfile=/var/log/own.log\n"}, "sudo-log", true},
		"sudo asks nobody":                {map[string]string{"etc/sudoers.d/own": "Defaults !authenticate\n"}, "sudo-password", false},
		"two accounts are root":           {map[string]string{"etc/passwd": "root:x:0:0::/root:/bin/bash\ntoor:x:0:0::/root:/bin/bash\n"}, "accounts", false},
		"Docker listens":                  {map[string]string{"etc/docker/daemon.json": `{"hosts": ["tcp://0.0.0.0:2375"]}`}, "docker-network", false},
		"a mail server listens":           {map[string]string{"proc/net/tcp": "  sl  local_address rem_address   st\n   0: 00000000:0019 00000000:0000 0A 0\n"}, "mail", false},
		"mail stays here":                 {map[string]string{"proc/net/tcp": "  sl  local_address rem_address   st\n   0: 0100007F:0019 00000000:0000 0A 0\n"}, "mail", true},
	} {
		t.Run(name, func(t *testing.T) {
			node, host := newNode(t)
			for file, content := range test.files {
				put(t, host.Root, file, content)
			}
			if finding := check(t, node, test.rule)[test.rule]; finding.Holds() != test.holds {
				t.Errorf("finding = %+v", finding)
			}
		})
	}
}
