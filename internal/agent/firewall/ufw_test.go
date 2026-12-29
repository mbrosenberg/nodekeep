package firewall

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

const activeStatus = `Status: active
Logging: on (low)
Default: deny (incoming), allow (outgoing), disabled (routed)
New profiles: skip

To                         Action      From
--                         ------      ----
22/tcp                     LIMIT IN    Anywhere                   # SSH
80,443/tcp                 ALLOW IN    Anywhere
22/tcp (v6)                LIMIT IN    Anywhere (v6)              # SSH
80,443/tcp (v6)            ALLOW IN    Anywhere (v6)
`

func TestParseStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, output       string
		enabled            bool
		incoming, outgoing Action
	}{
		{"active", activeStatus, true, Deny, Allow},
		{"other defaults", "Status: active\nDefault: reject (incoming), deny (outgoing), deny (routed)\n", true, Reject, Deny},
		{"inactive", "Status: inactive\n", false, "", ""},
		// The defaults are not in effect then, and some versions print them.
		{"inactive with defaults", "Status: inactive\nDefault: allow (incoming), allow (outgoing), disabled (routed)\n", false, "", ""},
		{"defaults that are not known", "Status: active\nDefault: limit (incoming), allow (outgoing)\n", true, "", ""},
		{"no defaults", "Status: active\n", true, "", ""},
	}
	for _, test := range tests {
		enabled, incoming, outgoing, err := parseStatus(test.output)
		if err != nil || enabled != test.enabled || incoming != test.incoming || outgoing != test.outgoing {
			t.Errorf("%s: parseStatus() = %v, %q, %q, %v", test.name, enabled, incoming, outgoing, err)
		}
	}
	for _, output := range []string{"", "ERROR: problem running ufw-init\n", "Status: unknown\n", "Status: active and more\n"} {
		if _, _, _, err := parseStatus(output); err == nil {
			t.Errorf("parseStatus(%q) succeeded", output)
		}
	}
}

func TestParseSSHPorts(t *testing.T) {
	t.Parallel()
	output := "port 22\nport 2222\naddressfamily any\ngatewayports no\nPort 22022\nport 0\nport 70000\nport 22 extra\n"
	if ports := parseSSHPorts(output); !slices.Equal(ports, []uint16{22, 2222, 22022}) {
		t.Errorf("parseSSHPorts() = %v", ports)
	}
	// A ListenAddress with a port of its own is where the server listens. The
	// server still prints the default of Port, which it does not use then.
	output = "port 22\nlistenaddress 0.0.0.0:2222\nlistenaddress [::]:2222\nlistenaddress [2001:db8::1]:2200 rdomain mgmt\n" +
		"listenaddress 192.0.2.1:0\nlistenaddress 192.0.2.1:70000\nlistenaddress 192.0.2.1\nlistenaddress 192.0.2.1:22 extra words\nlistenaddresses 192.0.2.1:2300\n"
	if ports := parseSSHPorts(output); !slices.Equal(ports, []uint16{22, 2222, 2222, 2200}) {
		t.Errorf("parseSSHPorts() with addresses = %v", ports)
	}
}

func TestParseRule(t *testing.T) {
	t.Parallel()
	managed := func(rule Rule, spec string) Rule {
		rule.Managed, rule.Spec = true, spec
		if rule.Direction == "" {
			rule.Direction = In
		}
		return rule
	}
	tests := []struct {
		spec string
		want Rule
	}{
		// The short notation.
		{"allow 22/tcp", Rule{Action: Allow, Port: "22", Protocol: "tcp"}},
		{"allow 53", Rule{Action: Allow, Port: "53"}},
		{"limit 22/tcp comment 'SSH'", Rule{Action: Limit, Port: "22", Protocol: "tcp", Comment: "SSH"}},
		{"allow 443,80/tcp comment 'web, and it's fine'", Rule{Action: Allow, Port: "80,443", Protocol: "tcp", Comment: "web, and it's fine"}},
		{"allow 8000:8100/udp", Rule{Action: Allow, Port: "8000:8100", Protocol: "udp"}},
		{"deny out 25/tcp", Rule{Action: Deny, Direction: Out, Port: "25", Protocol: "tcp"}},
		{"reject 113", Rule{Action: Reject, Port: "113"}},
		// The full notation.
		{"allow from 192.0.2.0/24 to any port 5432 proto tcp", Rule{Action: Allow, Port: "5432", Protocol: "tcp", Source: "192.0.2.0/24"}},
		{"allow from 192.0.2.7", Rule{Action: Allow, Source: "192.0.2.7"}},
		{"deny from 2001:db8::/32", Rule{Action: Deny, Source: "2001:db8::/32"}},
		{"allow in on eth0 to any port 53", Rule{Action: Allow, Port: "53", Interface: "eth0"}},
		{"allow in on wg0", Rule{Action: Allow, Interface: "wg0"}},
		{"allow in on eth0 from 192.0.2.0/24 to any port 80,443 proto tcp comment 'web'", Rule{Action: Allow, Port: "80,443", Protocol: "tcp", Source: "192.0.2.0/24", Interface: "eth0", Comment: "web"}},
		{"deny out on eth1 to any port 25 proto tcp", Rule{Action: Deny, Direction: Out, Port: "25", Protocol: "tcp", Interface: "eth1"}},
		{"allow in from any to any port 443 proto tcp", Rule{Action: Allow, Port: "443", Protocol: "tcp"}},
		{"allow proto udp from 203.0.113.0/24 to any", Rule{Action: Allow, Protocol: "udp", Source: "203.0.113.0/24"}},
		{"allow from 192.0.2.99/24 to any port 0022", Rule{Action: Allow, Port: "22", Source: "192.0.2.0/24"}},
	}
	for _, test := range tests {
		if got, want := parseRule(test.spec), managed(test.want, test.spec); !reflect.DeepEqual(got, want) {
			t.Errorf("parseRule(%q) =\n%+v, want\n%+v", test.spec, got, want)
		}
	}
}

// TestParseRuleLeavesAlone checks the rules that are only shown. Taking one of them
// for a simpler rule could remove or keep the wrong thing.
func TestParseRuleLeavesAlone(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{
		"route allow in on eth0 out on docker0 to any port 80 proto tcp",
		"route deny 22/tcp",
		"allow OpenSSH",
		"allow Nginx Full",
		"allow from 192.0.2.0/24 to any app OpenSSH",
		"allow from 192.0.2.0/24 app OpenSSH",
		"allow log 22/tcp",
		"allow log-all from 192.0.2.0/24",
		"allow to 192.0.2.10 port 22 proto tcp",
		"allow from 192.0.2.0/24 port 1024 to any port 22 proto tcp",
		"allow to any proto esp",
		"allow 22/sctp",
		"allow 22/",
		"allow in on eth0 22/tcp",
		"allow in on eth0;reboot",
		"allow from host.example.net",
		"allow from 192.0.2.0/24 from 203.0.113.0/24",
		"allow from 0.0.0.0/0 to any port 22",
		"allow to any port ssh",
		"allow to any port",
		"allow 0/tcp",
		"allow 70000",
		"allow",
		"deny out",
		"allow to any",
		"insert 1 allow 22/tcp",
		"delete allow 22/tcp",
		"disable",
		"",
		"allow 22/tcp comment 'open",
	} {
		rule := parseRule(spec)
		if want := (Rule{Spec: spec}); !reflect.DeepEqual(rule, want) {
			t.Errorf("parseRule(%q) = %+v, want only the text", spec, rule)
		}
		// Such a rule cannot become a command.
		if words, err := rule.words(); err == nil {
			t.Errorf("parseRule(%q).words() = %q", spec, words)
		}
	}
}

func TestParseRuleCleansText(t *testing.T) {
	t.Parallel()
	rule := parseRule("allow \x1b[31mOpenSSH\x07 " + strings.Repeat("x", 2*maxSpecBytes))
	if rule.Managed || len(rule.Spec) > maxSpecBytes || strings.ContainsAny(rule.Spec, "\x1b\x07") || !strings.HasPrefix(rule.Spec, "allow OpenSSH") {
		t.Errorf("parseRule() = %+v", rule)
	}
	rule = parseRule("allow 22/tcp comment 'a\tb" + strings.Repeat("y", 2*maxCommentBytes) + "'")
	if !rule.Managed || rule.Port != "22" || len(rule.Comment) > maxCommentBytes || !strings.HasPrefix(rule.Comment, "a b") {
		t.Errorf("parseRule() = %+v", rule)
	}
}

func TestParseAdded(t *testing.T) {
	t.Parallel()
	rules, err := parseAdded(`Added user rules (see 'ufw status' for running firewall):
ufw limit 22/tcp comment 'SSH'
ufw allow 80,443/tcp
ufw route allow in on eth0 out on docker0

`)
	want := []Rule{
		{Managed: true, Action: Limit, Direction: In, Port: "22", Protocol: "tcp", Comment: "SSH", Spec: "limit 22/tcp comment 'SSH'"},
		{Managed: true, Action: Allow, Direction: In, Port: "80,443", Protocol: "tcp", Spec: "allow 80,443/tcp"},
		{Spec: "route allow in on eth0 out on docker0"},
	}
	if err != nil || !reflect.DeepEqual(rules, want) {
		t.Errorf("parseAdded() = %+v, %v", rules, err)
	}
	if rules, err := parseAdded("Added user rules (see 'ufw status' for running firewall):\n(None)\n"); err != nil || len(rules) != 0 {
		t.Errorf("parseAdded() without rules = %+v, %v", rules, err)
	}
	if _, err := parseAdded(strings.Repeat("ufw allow 22/tcp\n", maxLiveRules+1)); err == nil || !strings.Contains(err.Error(), "more than 1000 rules") {
		t.Errorf("parseAdded() with too many rules = %v", err)
	}
}

// TestWordsReadBack checks that a rule which is added in the full notation is the
// same rule when it is read again, in that notation and in the short one that
// UFW prints for a rule about a port alone.
func TestWordsReadBack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		rule  Rule
		words string
		// short is what UFW prints for the rule, if that is not the full notation.
		short string
	}{
		{Rule{Action: Allow, Direction: In, Port: "443", Protocol: "tcp"}, "allow in from any to any port 443 proto tcp", "allow 443/tcp"},
		{Rule{Action: Limit, Direction: In, Port: "22"}, "limit in from any to any port 22", "limit 22"},
		{Rule{Action: Reject, Direction: Out, Port: "25,465,587", Protocol: "tcp"}, "reject out from any to any port 25,465,587 proto tcp", "reject out 25,465,587/tcp"},
		{Rule{Action: Allow, Direction: In, Port: "8000:8100", Protocol: "udp", Source: "192.0.2.0/24"}, "allow in from 192.0.2.0/24 to any port 8000:8100 proto udp", ""},
		{Rule{Action: Deny, Direction: In, Source: "2001:db8::1"}, "deny in from 2001:db8::1 to any", ""},
		{Rule{Action: Allow, Direction: In, Interface: "wg0"}, "allow in on wg0 from any to any", "allow in on wg0"},
		{Rule{Action: Allow, Direction: Out, Interface: "eth0", Port: "53", Protocol: "udp", Source: "203.0.113.5"}, "allow out on eth0 from 203.0.113.5 to any port 53 proto udp", ""},
		{Rule{Action: Allow, Direction: In, Protocol: "tcp", Source: "::1"}, "allow in from ::1 to any proto tcp", ""},
	}
	for _, test := range tests {
		words, err := test.rule.words()
		if err != nil || strings.Join(words, " ") != test.words {
			t.Errorf("%v.words() = %q, %v, want %q", test.rule, words, err, test.words)
			continue
		}
		for _, spec := range []string{test.words, test.short} {
			if spec == "" {
				continue
			}
			read := parseRule(spec)
			if read.Spec, read.Managed = "", false; !reflect.DeepEqual(read, test.rule) {
				t.Errorf("parseRule(%q) = %+v, want %+v", spec, read, test.rule)
			}
		}
	}
}

// TestWordsRefuse checks that nothing becomes a part of a command that is not in
// the spelling of this package, whatever it is.
func TestWordsRefuse(t *testing.T) {
	t.Parallel()
	base := Rule{Action: Allow, Direction: In, Port: "443", Protocol: "tcp"}
	change := func(edit func(*Rule)) Rule {
		rule := base
		edit(&rule)
		return rule
	}
	for name, rule := range map[string]Rule{
		"no action":             change(func(r *Rule) { r.Action = "" }),
		"command as action":     change(func(r *Rule) { r.Action = "disable" }),
		"option as action":      change(func(r *Rule) { r.Action = "--force" }),
		"no direction":          change(func(r *Rule) { r.Direction = "" }),
		"words as direction":    change(func(r *Rule) { r.Direction = "in on eth0" }),
		"option as port":        change(func(r *Rule) { r.Port = "--dry-run" }),
		"words as port":         change(func(r *Rule) { r.Port = "22 comment x" }),
		"port not canonical":    change(func(r *Rule) { r.Port = "0443" }),
		"ports not sorted":      change(func(r *Rule) { r.Port = "443,80" }),
		"service as port":       change(func(r *Rule) { r.Port = "ssh" }),
		"protocol with a space": change(func(r *Rule) { r.Protocol = "tcp from" }),
		"unknown protocol":      change(func(r *Rule) { r.Protocol = "esp" }),
		"option as source":      change(func(r *Rule) { r.Source = "-h" }),
		"name as source":        change(func(r *Rule) { r.Source = "any" }),
		"source with hosts":     change(func(r *Rule) { r.Source = "192.0.2.7/24" }),
		"source with words":     change(func(r *Rule) { r.Source = "192.0.2.7 app OpenSSH" }),
		"option as interface":   change(func(r *Rule) { r.Interface = "--force" }),
		"words as interface":    change(func(r *Rule) { r.Interface = "eth0 out on eth1" }),
		"interface with a path": change(func(r *Rule) { r.Interface = "../eth0" }),
		"word as interface":     change(func(r *Rule) { r.Interface = "log" }),
	} {
		if words, err := rule.words(); err == nil {
			t.Errorf("%s: words() = %q", name, words)
		}
		if words, err := rule.addWords(); err == nil {
			t.Errorf("%s: addWords() = %q", name, words)
		}
	}
	// The last ones are words that UFW would read as a part of the rule.
	for _, comment := range []string{"--dry-run", "-x", " SSH", "SSH ", "it's", "a\nb", "a\x00b", `a"b`, "a;b", "$(reboot)", strings.Repeat("x", 65), "in", "out", "log", "log-all", "comment"} {
		rule := base
		rule.Comment = comment
		if words, err := rule.addWords(); err == nil {
			t.Errorf("addWords() with the comment %q = %q", comment, words)
		}
		// A rule is removed without its comment.
		if _, err := rule.words(); err != nil {
			t.Errorf("words() with the comment %q = %v", comment, err)
		}
	}
	rule := base
	rule.Comment = "HTTPS for everyone (v4/v6)"
	if words, err := rule.addWords(); err != nil || !slices.Equal(words, []string{"allow", "in", "from", "any", "to", "any", "port", "443", "proto", "tcp", "comment", "HTTPS for everyone (v4/v6)"}) {
		t.Errorf("addWords() = %q, %v", words, err)
	}
}

func TestRuleString(t *testing.T) {
	t.Parallel()
	for want, rule := range map[string]Rule{
		"allow 443/tcp":                         {Action: Allow, Direction: In, Port: "443", Protocol: "tcp"},
		"limit 22":                              {Action: Limit, Direction: In, Port: "22"},
		"deny out 25/tcp":                       {Action: Deny, Direction: Out, Port: "25", Protocol: "tcp"},
		"allow every port on wg0":               {Action: Allow, Direction: In, Interface: "wg0"},
		"reject every udp port from 192.0.2.7":  {Action: Reject, Direction: In, Protocol: "udp", Source: "192.0.2.7"},
		"allow 53 from 192.0.2.0/24 on eth0":    {Action: Allow, Direction: In, Port: "53", Source: "192.0.2.0/24", Interface: "eth0"},
		"route allow in on eth0 out on docker0": {Spec: "route allow in on eth0 out on docker0"},
	} {
		if got := rule.String(); got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	}
}
