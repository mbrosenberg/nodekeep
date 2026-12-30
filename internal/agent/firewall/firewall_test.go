package firewall

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

func TestParsePorts(t *testing.T) {
	for text, want := range map[string]string{
		"": "", "80": "80", " 443,80 ,": "80, 443", "8000-8010, 8005-8020, 8021": "8000-8021", "1-65535": "1-65535",
	} {
		ports, err := ParsePorts(text)
		if got := PortsText(ports); err != nil || got != want {
			t.Errorf("ParsePorts(%q) = %q, %v; want %q", text, got, err, want)
		}
	}
	for _, text := range []string{"0", "web", "70000", "20-10", "80;drop", "1-2-3"} {
		if ports, err := ParsePorts(text); err == nil {
			t.Errorf("ParsePorts(%q) = %v, want an error", text, ports)
		}
	}
}

func TestParseSource(t *testing.T) {
	for text, want := range map[string]string{"192.168.1.7": "192.168.1.7", " 10.8.0.9/24 ": "10.8.0.0/24", "2001:db8::1": "2001:db8::1", "::ffff:192.168.1.7": "192.168.1.7"} {
		if got, err := ParseSource(text); err != nil || got != want {
			t.Errorf("ParseSource(%q) = %q, %v; want %q", text, got, err, want)
		}
	}
	for _, text := range []string{"", "home", "0.0.0.0/0", "0.0.0.0", "fe80::1%eth0", "192.168.1.7 accept"} {
		if got, err := ParseSource(text); err == nil {
			t.Errorf("ParseSource(%q) = %q, want an error", text, got)
		}
	}
}

var needed = []Rule{
	{ID: "web", Title: "Web", Ports: []Range{{80, 80}, {443, 443}}, Protocol: "tcp", Source: Everyone},
	{ID: "ssh", Title: "SSH", Ports: []Range{{22, 22}}, Protocol: "tcp", Source: Home, Limited: true},
}

func TestCheck(t *testing.T) {
	for name, test := range map[string]struct {
		rule Rule
		ok   bool
	}{
		"open a port":                 {Rule{Ports: []Range{{8123, 8123}}, Source: Home}, true},
		"everything from one address": {Rule{Source: "192.168.1.7"}, true},
		"everything for everyone":     {Rule{Source: Everyone}, false},
		"keep out one address":        {Rule{Block: true, Source: "192.168.1.7"}, true},
		"keep out a port":             {Rule{Block: true, Ports: []Range{{25, 25}}, Source: Everyone}, true},
		"lock everyone out":           {Rule{Block: true, Ports: []Range{{1, 100}}, Protocol: "tcp", Source: Home}, false},
		"the same port of UDP":        {Rule{Block: true, Ports: []Range{{443, 443}}, Protocol: "udp", Source: Home}, true},
		"keep out containers":         {Rule{Block: true, Ports: []Range{{25, 25}}, Source: Containers}, false},
		"a rule that has ended":       {Rule{Ports: []Range{{25, 25}}, Source: Home, Until: time.Now().Add(-time.Hour)}, false},
	} {
		if err := test.rule.Check(needed); (err == nil) != test.ok {
			t.Errorf("%s: Check() = %v", name, err)
		}
	}
}

func TestAdmitting(t *testing.T) {
	rules := append(slices.Clone(needed), Rule{Block: true, Source: "192.168.1.7"}, Rule{Ports: []Range{{443, 443}}, Source: Containers})
	if got := Admitting(rules, 443, "tcp"); len(got) != 1 || got[0].ID != "web" {
		t.Errorf("Admitting(443) = %v", got)
	}
	if got := Admitting(rules, 443, "udp"); len(got) != 0 {
		t.Errorf("Admitting(443, udp) = %v", got)
	}
}

// node keeps what programs have got, and has a table once it was loaded.
type node struct {
	calls  []string
	loaded string
	broken bool
	table  string
	root   string
}

func (n *node) Output(_ context.Context, c command.Command) ([]byte, error) {
	call := strings.Join(c.Args, " ")
	n.calls = append(n.calls, call)
	switch {
	case strings.HasPrefix(call, "nft --file") && n.broken:
		return nil, errors.New("syntax error")
	case strings.HasPrefix(call, "nft --file"):
		n.loaded = c.Stdin
	case strings.HasPrefix(call, "nft --json list") && n.table != "":
		return []byte(n.table), nil
	case strings.HasPrefix(call, "nft --json list"):
		return nil, errors.New("no such table")
	case strings.HasPrefix(call, "systemctl --quiet enable"):
		return nil, errors.Join(os.MkdirAll(filepath.Join(n.root, filepath.Dir(wantedPath)), 0o750), os.WriteFile(filepath.Join(n.root, wantedPath), nil, 0o600))
	case strings.HasPrefix(call, "nft list chain") && (n.loaded == "" || n.loaded == remove):
		return nil, errors.New("no such chain")
	}
	return nil, nil
}

func (n *node) Stream(context.Context, command.Command, func(string)) error { return nil }

func TestHold(t *testing.T) {
	root := t.TempDir()
	n := &node{root: root}
	f := &Firewall{File: filepath.Join(root, "firewall.nft"), Runner: n, Root: root}
	hold := func(rules []Rule) int {
		t.Helper()
		n.calls = nil
		if err := f.Hold(t.Context(), rules); err != nil {
			t.Fatal(err)
		}
		return len(n.calls)
	}

	hold(nil) // A trial could have been interrupted.
	if n.loaded != remove || hold(nil) != 0 {
		t.Errorf("without a firewall, the node has %q, and then runs %v", n.loaded, n.calls)
	}
	hold(needed)
	saved, err := os.ReadFile(f.File)
	if err != nil || string(saved) != n.loaded || n.loaded != f.Script(needed) {
		t.Errorf("the file differs from what is loaded: %v", err)
	}
	if unit, err := os.ReadFile(filepath.Join(root, unitPath)); err != nil || !strings.Contains(string(unit), "nft --file "+f.File) {
		t.Errorf("unit = %s, %v", unit, err)
	}
	if hold(needed); len(n.calls) != 1 {
		t.Errorf("nothing has changed, but it runs %v", n.calls)
	}
	if err := f.Apply(t.Context(), needed); err != nil || slices.ContainsFunc(n.calls, func(call string) bool { return strings.HasPrefix(call, "systemctl") }) {
		t.Errorf("the service is there, but Apply() runs %v, %v", n.calls, err)
	}
	n.loaded = "" // Somebody has flushed all rules.
	if hold(needed); n.loaded == "" {
		t.Error("the rules do not come back")
	}

	wider := append(slices.Clone(needed), Rule{ID: "a", Ports: []Range{{9000, 9000}}, Source: Home})
	if err := f.Try(t.Context(), wider, false); err != nil || n.loaded != f.Script(wider) {
		t.Errorf("Try() = %v", err)
	}
	if hold(needed) != 0 {
		t.Error("a trial ends early")
	}
	if err := f.Reset(t.Context()); err != nil || n.loaded != string(saved) {
		t.Errorf("Reset() = %v", err)
	}
	if hold(needed); len(n.calls) != 1 {
		t.Errorf("after a trial, it runs %v", n.calls)
	}

	n.broken = true
	if err := f.Hold(t.Context(), wider); err == nil {
		t.Error("Hold() hides an error")
	}
	if now, _ := os.ReadFile(f.File); string(now) != string(saved) {
		t.Error("rules that do not load are in the file")
	}
	n.broken = false
	hold(nil)
	if _, err := os.Stat(f.File); err == nil || n.loaded != remove {
		t.Error("the rules stay after the end")
	}
}

func TestSeen(t *testing.T) {
	n := &node{root: t.TempDir(), table: `{"nftables": [{"metainfo": {}}, {"table": {"family": "inet", "name": "nodekeep"}},
		{"counter": {"family": "inet", "name": "rule_ssh", "packets": 6, "bytes": 360}}, {"counter": {"name": "rule_old", "packets": 1}},
		{"set": {"name": "home4", "elem": [{"prefix": {"addr": "10.0.0.0", "len": 8}}]}},
		{"set": {"name": "refused4", "elem": [{"elem": {"val": {"concat": ["203.0.113.7", "tcp", 23]}, "expires": 82800, "counter": {"packets": 9, "bytes": 1}}},
			{"elem": {"val": {"concat": ["192.168.77.2", "udp", 161]}, "expires": 86398, "counter": {"packets": 2, "bytes": 1}}}]}}]}`}
	f := &Firewall{File: filepath.Join(t.TempDir(), "firewall.nft"), Runner: n, Root: t.TempDir()}
	seen, err := f.Seen(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(seen.Refused) != 2 || seen.Refused[0].Address != "192.168.77.2" || seen.Refused[1].Attempts != 9 || time.Since(seen.Refused[1].Last).Round(time.Minute) != time.Hour {
		t.Errorf("refused = %+v", seen.Refused)
	}
	if want := map[string]uint64{"ssh": 6, "old": 1}; !reflect.DeepEqual(seen.Connections, want) {
		t.Errorf("connections = %v, want %v", seen.Connections, want)
	}
	if err := f.Hold(t.Context(), needed); err != nil || !strings.Contains(n.loaded, "delete counter inet nodekeep rule_old\n") || strings.Contains(n.loaded, "delete counter inet nodekeep rule_ssh") {
		t.Errorf("the counter of an old rule stays: %v", err)
	}
}

// TestKernel loads the rules into a network of its own, if this user may have one.
func TestKernel(t *testing.T) {
	enter := []string{"--net"}
	if os.Geteuid() != 0 {
		enter = []string{"--user", "--map-root-user", "--net"}
	}
	run := func(script string) ([]byte, error) {
		return exec.Command("unshare", append(enter, "sh", "-ec", script)...).CombinedOutput()
	}
	if output, err := run("nft list tables"); err != nil {
		t.Skipf("no network for a test: %s", output)
	}
	dir := t.TempDir()
	rules := append(slices.Clone(needed),
		Rule{ID: "a1", Title: "x; flush ruleset", Ports: []Range{{8000, 8010}, {9000, 9000}}, Source: Containers}, Rule{ID: "b2", Source: "2001:db8::/32", Limited: true},
		Rule{Block: true, Source: "192.168.1.7"}, Rule{Block: true, Ports: []Range{{25, 25}}, Source: Everyone})
	first, second := script(rules, []string{"br-lan"}, cut), script(needed, nil, "")+"delete counter inet nodekeep rule_a1\ndelete counter inet nodekeep rule_b2\n"
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "a"), []byte(first), 0o600), os.WriteFile(filepath.Join(dir, "b"), []byte(second), 0o600), os.WriteFile(filepath.Join(dir, "c"), []byte(remove), 0o600)); err != nil {
		t.Fatal(err)
	}
	if output, err := run("cd " + dir + " && nft --file c && nft --file a && nft --file b && nft --json list table inet nodekeep >/dev/null && nft --file c && test -z \"$(nft list tables)\""); err != nil {
		t.Errorf("nft: %v\n%s", err, output)
	}
}
