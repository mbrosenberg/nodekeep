package debian

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

func TestCompare(t *testing.T) {
	// Each version is older than the next one.
	versions := []string{
		"1.0~beta1", "1.0~rc1-1", "1.0", "1.0-1", "1.0-1+deb13u1", "1.0-1+deb13u2", "1.0-1+deb13u10", "1.0a", "1.0+dfsg", "1.0.1", "1.9", "1.10", "3.5.1-1", "1:0.1", "2:0",
	}
	for i, a := range versions {
		for j, b := range versions {
			got := Compare(a, b)
			if i < j && got >= 0 || i > j && got <= 0 || i == j && got != 0 {
				t.Errorf("Compare(%q, %q) = %d", a, b, got)
			}
		}
	}
	for _, same := range [][2]string{{"1.0-0", "1.0"}, {"0:1.0", "1.0"}, {"1.01", "1.1"}} {
		if Compare(same[0], same[1]) != 0 {
			t.Errorf("%q and %q are not the same", same[0], same[1])
		}
	}
}

// runner answers programs by their name, and remembers what it has run.
type runner struct {
	command.Runner
	answers map[string]string
	ran     []string
}

func (r *runner) Output(_ context.Context, c command.Command) ([]byte, error) {
	r.ran = append(r.ran, strings.Join(c.Args, " "))
	return []byte(r.answers[c.Args[0]]), nil
}

func (r *runner) Stream(ctx context.Context, c command.Command, _ func(string)) error {
	_, err := r.Output(ctx, c)
	return err
}

const simulated = `NOTE: This is only a simulation!
Reading package lists...
Inst libssl3t64 [3.5.1-1] (3.5.1-1+deb13u1 Debian-Security:13/stable-security [arm64]) [openssl:arm64 ]
Conf libssl3t64 (3.5.1-1+deb13u1 Debian-Security:13/stable-security [arm64])
Inst linux-image-6.12.63+deb13-arm64 (6.12.63-1 Debian:13.3/stable [arm64])
Inst linux-image-arm64 [6.12.57-1] (6.12.63-1 Debian:13.3/stable [arm64])
`

func TestUpgrades(t *testing.T) {
	p := Packages{Runner: &runner{answers: map[string]string{
		"apt-get":    simulated,
		"apt-cache":  "Package: libssl3t64\nVersion: 3.5.1-1+deb13u1\nSource: openssl\n\nPackage: linux-image-arm64\nVersion: 6.12.63-1\nSource: linux-signed-arm64 (6.12.63+1)\n\n",
		"dpkg-query": "installed libssl3t64 arm64 openssl\ninstalled linux-image-arm64 arm64 linux-signed-arm64\nconfig-files old arm64 old\n",
	}}}
	got, err := p.Upgrades(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []Upgrade{
		{Package: "libssl3t64", Source: "openssl", From: "3.5.1-1", To: "3.5.1-1+deb13u1"},
		{Package: "linux-image-6.12.63+deb13-arm64", Source: "linux-image-6.12.63+deb13-arm64", To: "6.12.63-1"},
		{Package: "linux-image-arm64", Source: "linux", From: "6.12.57-1", To: "6.12.63-1", SourceTo: "6.12.63+1"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Upgrades() = %+v", got)
	}
}

func TestKeepAndRestore(t *testing.T) {
	run, dir := &runner{answers: map[string]string{"dpkg-query": "installed linux-image-arm64 arm64 linux\n"}}, filepath.Join(t.TempDir(), "kept")
	p := Packages{Runner: run}
	log := func(string) {}
	if err := p.Restore(t.Context(), dir, log); !errors.Is(err, ErrNothingKept) {
		t.Errorf("Restore() without files = %v", err)
	}
	if err := p.Keep(t.Context(), dir, []Upgrade{{Package: "linux-image-arm64", From: "1", To: "2"}, {Package: "linux-image-2", To: "2"}}, log); err != nil {
		t.Fatal(err)
	}
	if want := []string{"dpkg-repack --deb-option=-Zgzip --deb-option=-z1 linux-image-arm64"}; !slices.Equal(run.ran, want) {
		t.Errorf("ran %q", run.ran)
	}
	deb := filepath.Join(dir, "linux-image-arm64_1_arm64.deb")
	if err := os.WriteFile(deb, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run.ran = nil
	if err := p.Restore(t.Context(), dir, log); err != nil {
		t.Fatal(err)
	}
	if len(run.ran) != 5 || !strings.HasSuffix(run.ran[1], "--configure --pending") || !strings.HasSuffix(run.ran[2], "--allow-downgrades --reinstall "+deb) || !strings.HasSuffix(run.ran[4], "remove --yes linux-image-2") {
		t.Errorf("ran %q", run.ran)
	}
}

// TestRestoreLeavesRemovedPackagesAway goes back after somebody has removed a package, whose
// vulnerabilities must not come back.
func TestRestoreLeavesRemovedPackagesAway(t *testing.T) {
	run, dir := &runner{answers: map[string]string{"dpkg-query": "config-files samba arm64 samba\nhalf-installed attr arm64 attr\n"}}, t.TempDir()
	p := Packages{Runner: run}
	// telnet has gone by this very change.
	upgrades := []Upgrade{{Package: "samba", From: "1", To: "2"}, {Package: "attr", From: "1", To: "2"}, {Package: "telnet", From: "1"}}
	if err := p.Keep(t.Context(), dir, upgrades, func(string) {}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"samba", "attr", "telnet"} {
		if err := os.WriteFile(filepath.Join(dir, name+"_1_arm64.deb"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Restore(t.Context(), dir, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if last := run.ran[len(run.ran)-1]; strings.Contains(last, "samba_") || !strings.Contains(last, "attr_") || !strings.Contains(last, "telnet_") {
		t.Errorf("ran %q", last)
	}
}

// busy is a dpkg that waits for another one.
type busy struct {
	command.Runner
	times int
}

func (b *busy) Stream(_ context.Context, _ command.Command, yield func(string)) error {
	if b.times--; b.times < 0 {
		return nil
	}
	lines := []string{
		"dpkg: error: dpkg frontend lock was locked by another process with pid 12", "Note: removing the lock file is always wrong, can damage the locked area",
		"and the entire system. See <https://wiki.debian.org/Teams/Dpkg/FAQ#db-lock>.",
	}
	for _, line := range lines {
		yield(line)
	}
	return errors.New(lines[2]) // As the runner of the node does it.
}

func TestWaitForTheLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if err := (Packages{Runner: &busy{times: 3}}).Drop(t.Context(), func(string) {}, []string{"samba"}); err != nil {
			t.Errorf("Drop() = %v", err)
		}
		if err := (Packages{Runner: &busy{times: 1000}}).Drop(t.Context(), func(string) {}, []string{"samba"}); err == nil || !strings.Contains(err.Error(), "another process with pid 12") {
			t.Errorf("Drop() = %v", err)
		}
	})
}

// needs says what apt would remove together with some packages.
type needs struct {
	runner
	by map[string]string
}

func (n *needs) Output(ctx context.Context, c command.Command) ([]byte, error) {
	if !slices.Contains(c.Args, "--simulate") {
		return n.runner.Output(ctx, c)
	}
	var text strings.Builder
	for _, name := range c.Args[slices.Index(c.Args, "remove")+1:] {
		for ; name != ""; name = n.by[name] {
			text.WriteString("Remv " + name + " [1]\n")
		}
	}
	return []byte(text.String()), nil
}

func (n *needs) Stream(ctx context.Context, c command.Command, _ func(string)) error {
	_, err := n.Output(ctx, c)
	return err
}

// TestRestoreKeepsWhatOthersNeed checks that going back removes nothing that came later.
func TestRestoreKeepsWhatOthersNeed(t *testing.T) {
	run, dir := &needs{by: map[string]string{"libpython3": "python3", "python3": "ansible-core", "libapparmor": "apparmor-utils"}}, t.TempDir()
	p := Packages{Runner: run}
	added := []Upgrade{{Package: "apparmor-utils", To: "4"}, {Package: "libapparmor", To: "4"}, {Package: "libpython3", To: "3"}, {Package: "python3", To: "3"}}
	if err := p.Keep(t.Context(), dir, added, func(string) {}); err != nil {
		t.Fatal(err)
	}
	var lines []string
	if err := p.Restore(t.Context(), dir, func(line string) { lines = append(lines, line) }); err != nil {
		t.Fatal(err)
	}
	if got := run.ran[len(run.ran)-1]; !strings.HasSuffix(got, " remove --yes apparmor-utils libapparmor") {
		t.Errorf("ran %q", got)
	}
	if len(lines) != 2 || lines[1] != "python3 stays, because it is needed by now: ansible-core" {
		t.Errorf("log = %q", lines)
	}
}

func TestPending(t *testing.T) {
	p := Packages{Runner: &runner{answers: map[string]string{"needrestart": `NEEDRESTART-VER: 3.11
NEEDRESTART-KCUR: 6.12.57+deb13-arm64
NEEDRESTART-KEXP: 6.12.63+deb13-arm64
NEEDRESTART-KSTA: 3
NEEDRESTART-SVC: ssh.service
NEEDRESTART-SVC: docker.service
NEEDRESTART-SVC: nodekeep-agent.service
`}}}
	got, err := p.Pending(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Services, []string{"ssh.service"}) || !slices.Equal(got.Node, []string{"the kernel 6.12.63+deb13-arm64", "docker", "nodekeep-agent"}) {
		t.Errorf("Pending() = %+v", got)
	}
}

// TestPurge checks that an installation can be taken back wherever it has stopped.
func TestPurge(t *testing.T) {
	for name, test := range map[string]struct {
		answer string
		purges bool
	}{
		"dpkg has never heard of it": {"", false},
		"interrupted":                {"half-installed tailscale arm64 tailscale\n", true},
		"removed":                    {"config-files tailscale arm64 tailscale\n", true},
		"installed":                  {"installed tailscale arm64 tailscale\n", true},
	} {
		run := &runner{answers: map[string]string{"dpkg-query": test.answer}}
		if err := (Packages{Runner: run}).Purge(t.Context(), func(string) {}, "tailscale"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := strings.HasSuffix(run.ran[len(run.ran)-1], "purge --yes tailscale"); got != test.purges {
			t.Errorf("%s: ran %q", name, run.ran)
		}
	}
}

func TestSource(t *testing.T) {
	root := t.TempDir()
	source := Source{Name: "example", URL: "https://packages.example.com/stable", Component: "main", Key: []byte("key")}
	if err := source.Add(root); err == nil {
		t.Error("a system that nobody knows has a source")
	}
	if err := errors.Join(os.MkdirAll(filepath.Join(root, "etc"), 0o700), os.WriteFile(filepath.Join(root, "etc/os-release"), []byte("ID=debian\nVERSION_CODENAME=trixie\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := source.Add(root); err != nil {
		t.Fatal(err)
	}
	key, list := source.files(root)
	content, err := os.ReadFile(list)
	if want := "deb [arch=" + runtime.GOARCH + " signed-by=/etc/apt/keyrings/example.asc] https://packages.example.com/stable/debian trixie main\n"; err != nil || string(content) != want {
		t.Errorf("source = %q, %v", content, err)
	}
	if content, err := os.ReadFile(key); err != nil || string(content) != "key" {
		t.Errorf("key = %q, %v", content, err)
	}
	for range 2 { // It may be gone already.
		if err := source.Remove(root); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{key, list} {
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there", file)
		}
	}
}
