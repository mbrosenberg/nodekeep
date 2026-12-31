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

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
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

// Nobody should be surprised by what a fix does.
func effectsOf(node *hardening.Node, found hardening.Finding) []string {
	return slices.Concat(found.Rule.Notes(), node.Effects(found.Changes, found.Restart))
}

func TestEffects(t *testing.T) {
	const later, now = "Docker uses it after its next restart, or at once together with “Containers go on while Docker restarts”.", "Docker restarts, while the containers go on."
	for name, test := range map[string]struct {
		rule, file, content string
		want                []string
	}{
		"nothing special":        {rule: "umask"},
		"on trial":               {rule: "sudo-log", want: []string{"It goes back by itself unless you press Keep."}},
		"a package goes":         {rule: "clients", want: []string{"It removes telnet."}},
		"Docker restarts":        {rule: "docker-restart", want: []string{now}},
		"Docker does not":        {rule: "docker-logs", want: []string{"It holds for each container once it is made again.", later}},
		"Docker restarts for it": {rule: "docker-logs", file: "etc/docker/daemon.json", content: `{"live-restore": true}`, want: []string{"It holds for each container once it is made again.", now}},
		"the node has to restart": {
			rule: "file-systems", file: "proc/modules", content: "hfs 1 0 - Live 0x0\n", want: []string{"It holds after the next restart of the node."},
		},
	} {
		t.Run(name, func(t *testing.T) {
			node, host := newNode(t)
			if test.file != "" {
				put(t, host.Root, test.file, test.content)
			}
			if effects := effectsOf(node, check(t, node, test.rule)[test.rule]); !slices.Equal(effects, test.want) {
				t.Errorf("Effects() = %q, want %q", effects, test.want)
			}
		})
	}
}

func TestPreview(t *testing.T) {
	node, _ := newNode(t)
	for id, want := range map[string][]string{
		"ssh-root":       {"/etc/ssh/sshd_config.d/00-nodekeep-ssh-root.conf", "+# Made by Nodekeep: No SSH for root.", "+PermitRootLogin no"},
		"docker-restart": {"/etc/docker/daemon.json", `+"live-restore": true`},
		"docker-group":   {"Take alex out of the group docker"},
		"logs":           {"/var/log/dpkg.log", "-0644", "+0640"},
		"clients":        nil,
	} {
		var lines []string
		for _, change := range check(t, node, id)[id].Changes {
			lines = append(lines, change.Preview()...)
		}
		if !slices.Equal(lines, want) {
			t.Errorf("%s: Preview() = %q, want %q", id, lines, want)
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

// The files of an app are often for others than the one who owns them.
func TestFilesOfContainers(t *testing.T) {
	node, host := newNode(t)
	for _, name := range []string{"srv/photos/a.jpg", "srv/settings", "srv/other", "usr/local/bin/backup", "home/alex/notes", "home/alex/photos/b.jpg"} {
		put(t, host.Root, name, "")
		if err := os.Chmod(filepath.Join(host.Root, name), 0o666); err != nil { //nolint:gosec // It has to be wrong.
			t.Fatal(err)
		}
	}
	node.Containers = func(context.Context) ([]hardening.Container, error) {
		return []hardening.Container{{Folders: []string{"/", "/srv", "/usr/local/bin", "/home/alex", "/home/alex/photos", "/srv/photos", "/srv/settings"}}}, nil
	}
	var found []string
	for _, item := range check(t, node, "everyone")["everyone"].Changes {
		found = append(found, item.Path)
	}
	if want := []string{"/home/alex/notes", "/srv/other", "/usr/local/bin/backup"}; !slices.Equal(found, want) {
		t.Errorf("found = %q, want %q", found, want)
	}
	node.Containers = func(context.Context) ([]hardening.Container, error) { return nil, errors.New("no answer") }
	if finding := check(t, node, "everyone")["everyone"]; !finding.Failed || finding.Holds() {
		t.Errorf("without an answer of Docker: %+v", finding)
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
		"nobody may use sudo, and su is not that of Debian": {func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "etc/group", "root:x:0:\nsudo:x:27:\nsugroup:x:900:\nalex:x:1000:\n")
			put(t, root, "etc/pam.d/su", "auth sufficient pam_rootok.so\n")
			if finding := check(t, &hardening.Node{Root: root, Runner: &fake.Host{Root: root}}, "su")["su"]; strings.Contains(finding.Blocked, "Add this line") {
				t.Errorf("the advice takes the only way to root: %s", finding.Blocked)
			}
		}, []string{"su"}},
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

// container is a node that shares its kernel with another one.
type container struct{ *fake.Host }

func (c container) Output(ctx context.Context, run command.Command) ([]byte, error) {
	if run.Args[0] == "systemd-detect-virt" {
		return []byte("docker\n"), nil
	}
	return c.Host.Output(ctx, run)
}

// Only what the node can never fulfill as it is does not count. Whatever the user can do
// something about stays open.
func TestWhatIsNotPossible(t *testing.T) {
	const loginuid, cmdline, apparmor, pi = "proc/self/loginuid", "proc/cmdline", "sys/module/apparmor/parameters/enabled", "boot/firmware/cmdline.txt"
	audited := func(options string) map[string]string { return map[string]string{loginuid: "", cmdline: options} }
	for name, test := range map[string]struct {
		files      map[string]string
		gone       []string
		container  bool
		rule       string
		impossible bool
		// why is a part of what the user reads. Without it, Nodekeep can fix the rule.
		why string
		// terminal tells that the user can do it on the node itself.
		terminal bool
	}{
		"no audit log in the kernel":       {rule: "audit-users", impossible: true, why: "has no audit log"},
		"no audit log, and its size":       {rule: "audit-size", impossible: true, why: "has no audit log"},
		"an audit log":                     {files: audited("root=/dev/sda1 audit=1\n"), rule: "audit-users"},
		"the audit log of another node":    {files: audited(""), container: true, rule: "audit-users", impossible: true, why: "belongs to its host"},
		"the start turns off the log":      {files: audited("audit=0 rootwait\n"), rule: "audit-users", why: `"audit=0"`, terminal: true},
		"the start turns it off for good":  {files: audited("audit=OFF audit=1\n"), rule: "audit-size", why: "/boot/firmware/cmdline.txt", terminal: true},
		"GRUB turns off the log":           {files: map[string]string{loginuid: "", cmdline: "audit=0\n", "etc/default/grub": ""}, gone: []string{pi}, rule: "audit-users", why: "run update-grub", terminal: true},
		"AppArmor is off":                  {rule: "apparmor"},
		"no AppArmor in the kernel":        {gone: []string{apparmor}, rule: "apparmor", impossible: true, why: "has no AppArmor"},
		"the AppArmor of another node":     {container: true, rule: "apparmor", impossible: true, why: "belongs to its host"},
		"AppArmor, and an unknown start":   {gone: []string{pi}, rule: "apparmor", why: "how this node starts", terminal: true},
		"a start without GRUB":             {rule: "boot-password", impossible: true, why: "without GRUB"},
		"a start with GRUB":                {files: map[string]string{"boot/grub/grub.cfg": ""}, rule: "boot-password", why: "restart by itself"},
		"a disk that fstab does not know":  {files: map[string]string{"proc/self/mounts": "/dev/sda1 /home ext4 rw 0 0\n"}, rule: "partitions", why: "/etc/fstab", terminal: true},
		"nobody has a key":                 {gone: []string{"home/alex/.ssh/authorized_keys"}, rule: "ssh-keys", why: "Add one"},
		"a program that the user installs": {rule: "file-watch", why: "install AIDE", terminal: true},
	} {
		t.Run(name, func(t *testing.T) {
			node, host := newNode(t)
			if test.container {
				node.Runner = container{host}
			}
			for file, content := range test.files {
				put(t, host.Root, file, content)
			}
			for _, file := range test.gone {
				if err := os.Remove(filepath.Join(host.Root, file)); err != nil {
					t.Fatal(err)
				}
			}
			finding := check(t, node, test.rule)[test.rule]
			if finding.Holds() || finding.Impossible != test.impossible || finding.Terminal != test.terminal || finding.Fixable() != (test.why == "") || !strings.Contains(finding.Blocked, test.why) {
				t.Errorf("finding = %+v", finding)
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
		"sudo asks for no password":       {map[string]string{"etc/sudoers.d/own": "alex ALL=(ALL) NOPASSWD: ALL\n"}, "sudo-password", false},
		"sudo has no terminal":            {map[string]string{"etc/sudoers.d/own": "Defaults !use_pty\n"}, "sudo-terminal", false},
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

// The agent can end at any time, and containers come and go.
func TestRevertWithoutApply(t *testing.T) {
	node, host := newNode(t)
	if err := os.Remove(filepath.Join(host.Root, "etc/docker/daemon.json")); err != nil {
		t.Fatal(err)
	}
	before := files(t, host.Root)
	var changes []hardening.Change
	for _, id := range []string{"su", "docker-restart", "send-redirects"} {
		changes = append(changes, check(t, node, id)[id].Changes...)
	}
	if err := node.Revert(t.Context(), changes, func(string) {}); err != nil {
		t.Errorf("nothing was changed yet: %v", err)
	}
	if now := files(t, host.Root); !reflect.DeepEqual(now, before) {
		t.Errorf("files = %v, want %v", now, before)
	}
	if err := node.Apply(t.Context(), changes, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(host.Root, "proc/sys/net/ipv4/conf/end0")); err != nil {
		t.Fatal(err)
	}
	if err := node.Revert(t.Context(), changes, func(string) {}); err != nil {
		t.Errorf("an interface is gone: %v", err)
	}
}

func TestAnotherFileHasTheLastWord(t *testing.T) {
	for id, file := range map[string][2]string{
		"ssh-root":       {"etc/ssh/sshd_config.d/00-a.conf", "PermitRootLogin yes\n"},
		"sudo-log":       {"etc/sudoers.d/own", "Defaults !logfile\n"},
		"send-redirects": {"etc/sysctl.d/99-own.conf", "net.ipv4.conf.all.send_redirects = 1\n"},
	} {
		t.Run(id, func(t *testing.T) {
			node, host := newNode(t)
			put(t, host.Root, file[0], file[1])
			if err := node.Apply(t.Context(), check(t, node, id)[id].Changes, func(string) {}); err != nil {
				t.Fatal(err)
			}
			if finding := check(t, node, id)[id]; finding.Holds() || len(finding.Details) == 0 {
				t.Errorf("finding = %+v", finding)
			}
		})
	}
}

func TestRightsDoNotFollowLinks(t *testing.T) {
	node, host := newNode(t)
	file, other := filepath.Join(host.Root, "srv/open"), filepath.Join(host.Root, "srv/other")
	put(t, host.Root, "srv/open", "")
	if err := os.Chmod(file, 0o666); err != nil { //nolint:gosec // It has to be wrong.
		t.Fatal(err)
	}
	finding := check(t, node, "everyone")["everyone"]
	if err := errors.Join(os.Rename(file, other), os.Symlink(other, file)); err != nil {
		t.Fatal(err)
	}
	if err := node.Apply(t.Context(), finding.Changes, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(other); err != nil || info.Mode().Perm() != 0o666 {
		t.Errorf("the target of a link was changed: %v, %v", info, err)
	}
}

func TestAFixKeepsWhatIsStricter(t *testing.T) {
	node, host := newNode(t)
	for name, content := range map[string]string{
		"etc/ssh/sshd_config.d/10-own.conf": "MaxAuthTries 2\nLogLevel VERBOSE\nMaxSessions 3\nCiphers aes256-gcm@openssh.com\n",
		"etc/security/faillock.conf":        "deny = 3\nunlock_time = 0\n",
		"etc/profile":                       "umask 077\n",
		"etc/sysctl.d/10-own.conf":          "kernel.kptr_restrict = 2\n",
		"proc/sys/kernel/kptr_restrict":     "2\n",
		"proc/sys/kernel/dmesg_restrict":    "0\n",
		"proc/sys/kernel/yama/ptrace_scope": "3\n",
	} {
		put(t, host.Root, name, content)
	}
	ids := []string{"ssh-attempts", "ssh-log", "ssh-sessions", "ssh-ciphers", "lock", "umask", "kernel-log", "ptrace"}
	findings := check(t, node, ids...)
	for _, id := range []string{"ssh-attempts", "ssh-log", "ssh-ciphers"} {
		if !findings[id].Holds() {
			t.Errorf("%s = %+v", id, findings[id])
		}
	}
	var changes []hardening.Change
	for _, id := range ids {
		changes = append(changes, findings[id].Changes...)
	}
	if err := node.Apply(t.Context(), changes, func(string) {}); err != nil {
		t.Fatal(err)
	}
	for id, finding := range check(t, node, ids...) {
		if !finding.Holds() {
			t.Errorf("%s is still open: %+v", id, finding)
		}
	}
	now := files(t, host.Root)
	for name, want := range map[string]string{
		"/etc/ssh/sshd_config.d/00-nodekeep-ssh-sessions.conf": "MaxSessions 3\nMaxStartups 10:30:60\n",
		"/etc/security/faillock.conf":                          "deny = 3\nunlock_time = 0\n",
		"/etc/profile":                                         "umask 077\n",
		"/etc/profile.d/nodekeep-umask.sh":                     "umask 077\n",
		"/etc/sysctl.d/99-nodekeep-kernel-log.conf":            "kernel.dmesg_restrict = 1\nkernel.kptr_restrict = 2\n",
		"/etc/sysctl.d/99-nodekeep-ptrace.conf":                "kernel.yama.ptrace_scope = 3\n",
		"/proc/sys/kernel/yama/ptrace_scope":                   "3\n",
	} {
		if !strings.HasSuffix(now[name], want) {
			t.Errorf("%s = %q, want %q at the end", name, now[name], want)
		}
	}
}

func TestPAMThatSomebodyHasEdited(t *testing.T) {
	node, host := newNode(t)
	if err := node.Apply(t.Context(), check(t, node, "lock")["lock"].Changes, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if finding := check(t, node, "lock")["lock"]; !finding.Holds() {
		t.Errorf("finding = %+v", finding)
	}
	put(t, host.Root, "etc/pam.d/common-auth", "auth required pam_unix.so\n")
	if finding := check(t, node, "lock")["lock"]; finding.Holds() || len(finding.Details) == 0 {
		t.Errorf("the lock is not in force: %+v", finding)
	}
}

// commands remembers what the node has run.
type commands struct {
	*fake.Host
	log []string
}

func (c *commands) Output(ctx context.Context, run command.Command) ([]byte, error) {
	c.log = append(c.log, strings.Join(run.Args, " "))
	return c.Host.Output(ctx, run)
}

func TestServiceOfTheUserIsNotLocked(t *testing.T) {
	node, host := newNode(t)
	put(t, host.Root, "etc/systemd/system/rpcbind.service", "[Service]\nExecStart=/bin/true\n")
	changes := check(t, node, "sharing")["sharing"].Changes
	runner := &commands{Host: host}
	node.Runner = runner
	if err := node.Apply(t.Context(), changes, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(runner.log, "systemctl disable --now rpcbind.service") || slices.Contains(runner.log, "systemctl mask rpcbind.service") {
		t.Errorf("commands = %q", runner.log)
	}
}
