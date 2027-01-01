package firewall

import (
	"context"
	"errors"
	"net/netip"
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

// visits lets Traefik alone go to an app in the network of the node.
var visits = Rule{ID: "visits8123", Title: "Visitors", Ports: []Range{{8123, 8123}}, Protocol: "tcp", Source: Containers, From: []netip.Addr{netip.MustParseAddr("172.18.0.2"), netip.MustParseAddr("172.19.0.2")}}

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
		"keep Traefik out too":        {Rule{Block: true, Ports: []Range{{8123, 8123}}, Source: Everyone}, false},
		"leave a port to Traefik":     {Rule{Block: true, Ports: []Range{{8123, 8123}}, Source: Home}, true},
		"keep out containers":         {Rule{Block: true, Ports: []Range{{25, 25}}, Source: Containers}, false},
		"a rule that has ended":       {Rule{Ports: []Range{{25, 25}}, Source: Home, Until: time.Now().Add(-time.Hour)}, false},
	} {
		if err := test.rule.Check(append(slices.Clone(needed), visits)); (err == nil) != test.ok {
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
	games := []Rule{{ID: "a", Ports: []Range{{8000, 8010}}, Source: Everyone}, {Block: true, Ports: []Range{{8005, 8005}}, Source: Everyone}, {Block: true, Ports: []Range{{8006, 8006}}, Source: Home}}
	for port, want := range map[uint16]int{8004: 1, 8005: 0, 8006: 1} {
		if got := Admitting(games, port, "tcp"); len(got) != want {
			t.Errorf("Admitting(%d) = %v, want %d rules", port, got, want)
		}
	}
}

func TestInternet(t *testing.T) {
	for source, want := range map[string]bool{Everyone: true, Home: false, Containers: false, "192.168.1.7": false, "10.8.0.0/24": false, "203.0.113.7": true, "2001:db8::/32": true, "fd00::1": false, "10.0.0.0/7": true} {
		if got := (Rule{Source: source}).Internet(); got != want {
			t.Errorf("Internet(%s) = %v", source, got)
		}
	}
}

// chain returns the lines of a chain in a script.
func chain(t *testing.T, script, name string) string {
	t.Helper()
	_, rest, ok := strings.Cut(script, "\tchain "+name+" {\n")
	if !ok {
		t.Fatalf("there is no chain %s", name)
	}
	lines, _, _ := strings.Cut(rest, "\t}\n")
	return lines
}

func TestContainers(t *testing.T) {
	rules := []Rule{
		{ID: "web", Ports: []Range{{443, 443}}, Protocol: "tcp", Source: Home, Inside: true}, {ID: "ssh", Ports: []Range{{22, 22}}, Source: Home},
		{ID: "one", Ports: []Range{{5432, 5432}}, Source: "172.18.0.5"}, {ID: "all", Ports: []Range{{8000, 8010}}, Source: Everyone},
		{ID: "shut", Block: true, Ports: []Range{{8005, 8005}}, Source: Everyone}, {ID: "mail", Block: true, Ports: []Range{{25, 25}}, Source: Home}, visits,
	}
	got := chain(t, script(rules, bridges{}, nil, Limits{}, ""), "containers")
	for text, want := range map[string]bool{
		"\t\tip saddr { 172.18.0.2, 172.19.0.2 } meta l4proto tcp ct original proto-dst { 8123 } counter name rule_visits8123 goto noticed\n": true,
		"rule_web": true, "rule_ssh": false, "rule_one": true, "rule_all": true, "{ 25 }": false, "rule_mail": false} {
		if strings.Contains(got, text) != want {
			t.Errorf("containers: %q is there: %v, want %v\n%s", text, !want, want, got)
		}
	}
	if strings.Contains(chain(t, script(rules, bridges{}, nil, Limits{}, ""), "allowed"), "8123") {
		t.Error("devices at home get past Traefik")
	}
	if got := Admitting(rules, 8123, "tcp"); len(got) > 0 {
		t.Errorf("Admitting(8123) = %v", got)
	}
	if !rules[4].Closes(8005, "tcp") || rules[4].Closes(8006, "tcp") || rules[5].Closes(25, "tcp") || visits.Closes(8123, "tcp") {
		t.Error("Closes() is wrong")
	}
	if block := strings.Index(got, "{ 8005 } counter name rule_shut drop"); block < 0 || block > strings.Index(got, "rule_all") {
		t.Errorf("containers reach a port that is blocked:\n%s", got)
	}
}

func TestLimitComesLast(t *testing.T) {
	rules := append(slices.Clone(needed), Rule{ID: "mine", Ports: []Range{{22, 22}}, Source: "192.168.1.7"}, Rule{ID: "slow", Ports: []Range{{22, 22}}, Source: "10.8.0.0/24", Limited: true})
	got := chain(t, script(rules, bridges{}, nil, Limits{}, ""), "allowed")
	if mine, limit := strings.Index(got, "rule_mine accept"), strings.Index(got, "@recent"); mine < 0 || limit < mine {
		t.Errorf("a limit holds for an address that has a rule without one:\n%s", got)
	}
}

func TestBridges(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"eth0", "docker0", "br-0123456789ab", "br-cloud", "br-lan", "cloud0"} {
		if err := os.MkdirAll(filepath.Join(root, "/sys/class/net", name), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	docker := []string{"docker0", "br-0123456789ab", "cloud0", "br-cloud"}
	f := &Firewall{Root: root, Bridges: func(context.Context) ([]string, error) { return docker, nil }}
	got, err := f.script(t.Context(), needed, "")
	if want := `iifname { "docker0", "br-*", "cloud0" } iifname != { "br-lan" } goto containers`; err != nil || !strings.Contains(got.script, want) {
		t.Errorf("script() = %s, %v; want %s", got.script, err, want)
	}
	f.Bridges = func(context.Context) ([]string, error) { return nil, errors.New("Docker does not answer") }
	if err := f.Check(t.Context(), needed); err == nil {
		t.Error("Check() forgets the networks of Docker")
	}
}

// node keeps what programs have got, and has a table once it was loaded.
type node struct {
	command.Runner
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
	case strings.HasPrefix(call, "nft --json") && n.table != "":
		return []byte(n.table), nil
	case strings.HasPrefix(call, "nft --json"):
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
	written := func(rules []Rule) string {
		t.Helper()
		rendered, err := f.script(t.Context(), rules, "")
		if err != nil {
			t.Fatal(err)
		}
		return rendered.script
	}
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
	if err != nil || string(saved) != n.loaded || n.loaded != written(needed) {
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
	if err := f.Try(t.Context(), wider, false); err != nil || n.loaded != written(wider) {
		t.Errorf("Try() = %v", err)
	}
	if hold(needed) != 0 {
		t.Error("a trial ends early")
	}
	// A container that starts again during the trial has another address.
	limits := Limits{Port: 5380, Apps: map[string][]Destination{"notes": {}}}
	f.Limits = func(context.Context) (Limits, error) { return limits, nil }
	for _, mac := range []string{"02:42:ac:14:03:02", "02:42:ac:14:03:09"} {
		limits.Networks = []Network{{Interface: "br-cccccccccccc", App: "notes", Shared: true, Members: []Member{{MAC: mac, Address: netip.MustParseAddr("172.20.3.2"), App: "notes"}}}}
		if hold(needed); !strings.Contains(n.loaded, mac) || !strings.HasPrefix(n.loaded, written(wider)) || hold(needed) != 0 {
			t.Errorf("during a trial, the node has %s", n.loaded)
		}
	}
	if now, _ := os.ReadFile(f.File); string(now) != string(saved) {
		t.Error("the rules of a trial are in the file")
	}
	f.Limits = nil
	if err := f.Reset(t.Context()); err != nil || n.loaded != string(saved) {
		t.Errorf("Reset() = %v", err)
	}
	if hold(needed); len(n.calls) != 1 {
		t.Errorf("after a trial, it runs %v", n.calls)
	}
	if err := f.Try(t.Context(), wider, false); err != nil {
		t.Fatal(err)
	}
	n.broken = true
	if err := f.Reset(t.Context()); err == nil {
		t.Error("Reset() hides an error")
	}
	n.broken = false
	if hold(needed); n.loaded != string(saved) {
		t.Error("a trial that could not go back stays")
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
		{"counter": {"family": "inet", "name": "rule_ssh", "packets": 6, "bytes": 360}}, {"counter": {"name": "rule_old", "packets": 1}}, {"counter": {"name": "attempts", "packets": 11}},
		{"set": {"name": "home4", "elem": [{"prefix": {"addr": "10.0.0.0", "len": 8}}]}},
		{"set": {"name": "refused4", "elem": [{"elem": {"val": {"concat": ["203.0.113.7", "tcp", 23]}, "expires": 82800, "counter": {"packets": 9, "bytes": 1}}},
			{"elem": {"val": {"concat": ["192.168.77.2", "udp", 161]}, "expires": 86398, "counter": {"packets": 2, "bytes": 1}}}]}},
		{"set": {"name": "attackers", "elem": [{"elem": {"val": "203.0.113.9", "expires": 3600, "comment": "probe photos.home.example.dev", "counter": {"packets": 4, "bytes": 1}}}]}}]}`}
	f := &Firewall{File: filepath.Join(t.TempDir(), "firewall.nft"), Runner: n, Root: t.TempDir()}
	seen, err := f.Seen(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(seen.Refused) != 2 || seen.Refused[0].Address != "192.168.77.2" || seen.Refused[1].Attempts != 9 || time.Since(seen.Refused[1].Last).Round(time.Minute) != time.Hour {
		t.Errorf("refused = %+v", seen.Refused)
	}
	if seen.Attempts != 11 {
		t.Errorf("attempts = %d", seen.Attempts)
	}
	if len(seen.Attackers) != 1 || seen.Attackers[0].Address.String() != "203.0.113.9" || seen.Attackers[0].Reason != "probe photos.home.example.dev" || seen.Attackers[0].Attempts != 4 || time.Until(seen.Attackers[0].Until).Round(time.Minute) != time.Hour {
		t.Errorf("attackers = %+v", seen.Attackers)
	}
	if want := map[string]uint64{"ssh": 6, "old": 1}; !reflect.DeepEqual(seen.Connections, want) {
		t.Errorf("connections = %v, want %v", seen.Connections, want)
	}
	if err := f.Hold(t.Context(), needed); err != nil || !strings.Contains(n.loaded, "delete counter inet nodekeep rule_old\n") || strings.Contains(n.loaded, "delete counter inet nodekeep rule_ssh") {
		t.Errorf("the counter of an old rule stays: %v", err)
	}
}

// orders keeps the scripts for nft.
type orders struct {
	command.Runner
	scripts []string
}

func (o *orders) Output(_ context.Context, c command.Command) ([]byte, error) {
	o.scripts = append(o.scripts, c.Stdin)
	return nil, nil
}

func TestBlock(t *testing.T) {
	kernel := &orders{}
	f := &Firewall{Runner: kernel}
	if err := f.Block(t.Context(), netip.MustParseAddr("203.0.113.9"), "guess "+strings.Repeat("long.", 40)+"example.dev", time.Hour); err != nil || len(kernel.scripts[0]) > 200 {
		t.Errorf("Block() with a long name = %v, %q", err, kernel.scripts)
	}
	for address, reason := range map[string]string{"203.0.113.7": `x" }; flush ruleset`, "2001:db8::1": "probe", "203.0.113.8": ""} {
		if err := f.Block(t.Context(), netip.MustParseAddr(address), reason, time.Hour); err == nil {
			t.Errorf("Block(%s, %q) works", address, reason)
		}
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
	first, second := script(rules, bridges{docker: []string{"cloud0"}, others: []string{"br-lan"}}, []string{"2001:db8:1::/64"}, Limits{}, cut), script(needed, bridges{}, nil, Limits{}, "")+"delete counter inet nodekeep rule_a1\ndelete counter inet nodekeep rule_b2\n"
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "a"), []byte(first), 0o600), os.WriteFile(filepath.Join(dir, "b"), []byte(second), 0o600), os.WriteFile(filepath.Join(dir, "c"), []byte(remove), 0o600)); err != nil {
		t.Fatal(err)
	}
	orders := &orders{}
	f := &Firewall{Runner: orders}
	address := netip.MustParseAddr("203.0.113.7")
	if err := errors.Join(f.Block(t.Context(), address, "guess "+strings.Repeat("long.", 40), time.Minute), f.Unblock(t.Context(), address), f.UnblockAll(t.Context())); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"add", "remove", "flush"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(orders.scripts[i]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if output, err := run("cd " + dir + " && nft --file c && nft --file a && nft --file add && nft --file add && nft --file b && nft list set inet nodekeep attackers | grep -q 203.0.113.7 && nft --file remove && nft --file remove && ! nft list set inet nodekeep attackers | grep -q 203.0.113.7 && nft --file flush && nft --json list table inet nodekeep >/dev/null && nft --file c && test -z \"$(nft list tables)\""); err != nil {
		t.Errorf("nft: %v\n%s", err, output)
	}
}
