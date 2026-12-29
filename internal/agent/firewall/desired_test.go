package firewall

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestParseDesired(t *testing.T) {
	t.Parallel()
	desired, err := ParseDesired([]byte(`# The firewall of the host.
version: 1
default_incoming: reject
default_outgoing: deny
rules:
  - port: 22
    proto: tcp
    action: limit
    comment: SSH
  - port: "443,80"
    proto: tcp
    action: allow
    direction: in
    source: any
    comment: Web (HTTP/3 is off)
  - port: "8000:8100"
    proto: udp
    action: allow
    source: 192.0.2.77/24
  - action: allow
    interface: wg0
  - port: "0053"
    action: allow
    source: 2001:DB8::1/128
    interface: eth0.10
  - port: 25
    proto: tcp
    action: reject
    direction: out
  - action: deny
    direction: out
    source: 203.0.113.9
`))
	if err != nil {
		t.Fatal(err)
	}
	want := Desired{DefaultIncoming: Reject, DefaultOutgoing: Deny, Rules: []Rule{
		{Managed: true, Action: Limit, Direction: In, Port: "22", Protocol: "tcp", Comment: "SSH"},
		{Managed: true, Action: Allow, Direction: In, Port: "80,443", Protocol: "tcp", Comment: "Web (HTTP/3 is off)"},
		{Managed: true, Action: Allow, Direction: In, Port: "8000:8100", Protocol: "udp", Source: "192.0.2.0/24"},
		{Managed: true, Action: Allow, Direction: In, Interface: "wg0"},
		{Managed: true, Action: Allow, Direction: In, Port: "53", Source: "2001:db8::1", Interface: "eth0.10"},
		{Managed: true, Action: Reject, Direction: Out, Port: "25", Protocol: "tcp"},
		{Managed: true, Action: Deny, Direction: Out, Source: "203.0.113.9"},
	}}
	if !reflect.DeepEqual(desired, want) {
		t.Errorf("ParseDesired() =\n%+v, want\n%+v", desired, want)
	}
}

func TestParseDesiredDefaults(t *testing.T) {
	t.Parallel()
	desired, err := ParseDesired([]byte("version: 1\n"))
	if want := (Desired{DefaultIncoming: Deny, DefaultOutgoing: Allow}); err != nil || !reflect.DeepEqual(desired, want) {
		t.Errorf("ParseDesired() = %+v, %v, want %+v", desired, err, want)
	}
}

func TestParseDesiredRejects(t *testing.T) {
	t.Parallel()
	rule := func(lines ...string) string {
		return "version: 1\nrules:\n  - " + strings.Join(lines, "\n    ") + "\n"
	}
	var many strings.Builder
	many.WriteString("version: 1\nrules:\n")
	for port := 1; port <= maxRules+1; port++ {
		fmt.Fprintf(&many, "  - {port: %d, action: allow}\n", port)
	}
	tests := []struct{ name, content, want string }{
		{"empty", "", "is empty"},
		{"not YAML", "version: [1\n", "is not valid YAML"},
		{"a list", "- version: 1\n", "has an unexpected key or type"},
		{"no version", "rules: []\n", "version must be 1"},
		{"another version", "version: 2\n", "version must be 1"},
		{"unknown key", "version: 1\nenabled: false\n", "line 2 has an unexpected key or type"},
		{"unknown key of a rule", rule("port: 22", "action: allow", "log: true"), "line 5 has an unexpected key or type"},
		{"repeated key", rule("port: 22", "port: 80", "action: allow"), "line 4"},
		{"several documents", "version: 1\n---\nversion: 1\n", "several YAML documents"},
		{"too large", "version: 1\n#" + strings.Repeat("x", maxFileBytes), "is too large"},
		{"too many rules", many.String(), "more than 200 rules"},
		{"default that limits", "version: 1\ndefault_incoming: limit\n", "default_incoming must be allow, deny, or reject"},
		{"default that is off", "version: 1\ndefault_outgoing: disabled\n", "default_outgoing must be allow, deny, or reject"},

		{"no action", rule("port: 22"), "rule 1: the action must be"},
		{"unknown action", rule("port: 22", "action: accept"), "rule 1: the action must be"},
		{"action in capitals", rule("port: 22", "action: ALLOW"), "rule 1: the action must be"},
		{"unknown direction", rule("port: 22", "action: allow", "direction: both"), "the direction must be in or out"},
		{"limit for outgoing", rule("port: 22", "action: limit", "direction: out"), "limit is for incoming connections only"},
		{"unknown protocol", rule("port: 22", "proto: sctp", "action: allow"), "the protocol must be tcp or udp"},
		{"port zero", rule("port: 0", "action: allow"), "the port must be"},
		{"port too high", rule("port: 65536", "action: allow"), "the port must be"},
		{"port with a name", rule("port: ssh", "action: allow"), "the port must be"},
		{"port with a protocol", rule("port: 22/tcp", "action: allow"), "the port must be"},
		{"port with an option", rule(`port: "22 --dry-run"`, "action: allow"), "the port must be"},
		{"negative port", rule("port: -22", "action: allow"), "the port must be"},
		{"range backwards", rule(`port: "8100:8000"`, "proto: tcp", "action: allow"), "the port must be"},
		{"range of one", rule(`port: "80:80"`, "proto: tcp", "action: allow"), "the port must be"},
		{"range with a hyphen", rule("port: 8000-8100", "proto: tcp", "action: allow"), "the port must be"},
		{"empty item", rule(`port: "80,,443"`, "proto: tcp", "action: allow"), "the port must be"},
		{"range without a protocol", rule(`port: "8000:8100"`, "action: allow"), "needs a protocol"},
		{"list without a protocol", rule(`port: "80,443"`, "action: allow"), "needs a protocol"},
		{"too many ports", rule(`port: "1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16"`, "proto: tcp", "action: allow"), "up to 15 ports"},
		{"too many ports in ranges", rule(`port: "1:2,3:4,5:6,7:8,9:10,11:12,13:14,15:16"`, "proto: tcp", "action: allow"), "up to 15 ports"},
		{"source with a name", rule("port: 22", "action: allow", "source: host.example.net"), "the source must be an address or a network"},
		{"source with an option", rule("port: 22", "action: allow", "source: --force"), "the source must be an address or a network"},
		{"source with a zone", rule("port: 22", "action: allow", "source: fe80::1%eth0"), "the source must be an address or a network"},
		{"source of every address", rule("port: 22", "action: allow", "source: 0.0.0.0/0"), "write any"},
		{"interface with a space", rule("action: allow", `interface: "eth0 out"`), "the interface must be the name"},
		{"interface with an option", rule("action: allow", "interface: --force"), "the interface must be the name"},
		{"interface too long", rule("action: allow", "interface: abcdefghijklmnop"), "the interface must be the name"},
		{"comment with a quote", rule("port: 22", "action: allow", `comment: "it's SSH"`), "the comment starts with"},
		{"comment with an option", rule("port: 22", "action: allow", "comment: --dry-run"), "the comment starts with"},
		{"comment with a line break", rule("port: 22", "action: allow", `comment: "a\nb"`), "the comment starts with"},
		{"comment too long", rule("port: 22", "action: allow", "comment: "+strings.Repeat("x", 65)), "the comment starts with"},
		{"comment that is a word of ufw", rule("port: 22", "action: allow", "comment: in"), "the comment cannot be a single word"},
		{"comment that asks for a log", rule("port: 22", "action: allow", "comment: Log"), "the comment cannot be a single word"},
		{"interface that is a word of ufw", rule("action: allow", "interface: from"), "the interface cannot be a word"},
		{"about everything", rule("action: allow"), "needs a port, a source, or an interface"},
		{"about every address", rule("action: deny", "source: any", "proto: tcp"), "needs a port, a source, or an interface"},

		{"twice", "version: 1\nrules:\n  - {port: 22, action: allow}\n  - {port: 80, action: allow}\n  - {port: \"022\", action: allow, comment: again}\n", "rule 3 repeats rule 1"},
		{"twice in other words", "version: 1\nrules:\n  - {port: \"443,80\", proto: tcp, action: allow}\n  - {port: \"80,443\", proto: tcp, action: allow, source: any, direction: in}\n", "rule 2 repeats rule 1"},
		{"two actions", "version: 1\nrules:\n  - {port: 80, action: allow}\n  - {port: 80, action: deny}\n", "rule 2 is about the same connections as rule 1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			desired, err := ParseDesired([]byte(test.content))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("ParseDesired() = %+v, %v, want an error with %q", desired, err, test.want)
			}
		})
	}
}

// TestParseDesiredKeepsContent checks that an error does not repeat what the file
// says, which the parser of YAML does by itself.
func TestParseDesiredKeepsContent(t *testing.T) {
	t.Parallel()
	for _, content := range []string{
		"version: 1\nrules:\n  - port: 22\n    action: allow\n    password: hunter2-value\n",
		"version: 1\nrules: hunter2-value\n",
		"version: hunter2-value\n",
		"version: 1\nrules:\n  - {port: 22, action: hunter2-value}\n",
		"version: 1\nrules:\n  - {port: 22, action: allow, source: hunter2-value}\n",
		"version: 1\nrules:\n  - {port: 22, action: allow, comment: \"hunter2-value'\"}\n",
		"version: 1\nhunter2-value\n",
	} {
		if _, err := ParseDesired([]byte(content)); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("ParseDesired(%q) = %v, want an error without the content", content, err)
		}
	}
}
