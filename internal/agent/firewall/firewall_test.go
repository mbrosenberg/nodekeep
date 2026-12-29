package firewall

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
)

const (
	// someRules is what "ufw show added" prints on a host with a few rules.
	someRules = `Added user rules (see 'ufw status' for running firewall):
ufw limit 22/tcp comment 'SSH'
ufw allow 80,443/tcp
ufw allow 9000/tcp comment 'left over'
ufw allow from 192.0.2.0/24 to any port 5432 proto tcp
ufw route allow in on eth0 out on docker0
`
	noRules = "Added user rules (see 'ufw status' for running firewall):\n(None)\n"
	// sshdFails makes the program that stands for the SSH server fail.
	sshdFails = "fail"
)

// host is a host with programs that stand for UFW and the SSH server.
type host struct {
	*Firewall
	tracker *runs.Tracker
	calls   string
}

// newHost returns a host whose UFW prints status and added when it is asked for
// them, and records every other call. It fails a call whose arguments contain
// failing, unless that is empty. The SSH server prints sshd.
//
// The programs use nothing but the shell, so they work without any other program
// in the PATH.
func newHost(t *testing.T, status, added, sshd, failing string) host {
	t.Helper()
	directory := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const show = `show() { while IFS= read -r line || [ -n "$line" ]; do printf '%s\n' "$line"; done < "$1"; }
`
	calls := filepath.Join(directory, "calls")
	faketool.Install(t, "ufw", show+`
case "$*" in
"status verbose") show '`+write("status", status)+`'; exit ;;
"show added") show '`+write("added", added)+`'; exit ;;
esac
for word in "$@"; do printf '[%s]' "$word"; done >> '`+calls+`'
echo >> '`+calls+`'
failing='`+failing+`'
case "$*" in *"${failing:-no such call}"*) echo "ERROR: Could not perform the change" >&2; exit 1 ;; esac
echo "Rules updated"
echo "Rules updated (v6)"
`)
	if sshd == sshdFails {
		faketool.Install(t, "sshd", `echo "sshd: no hostkeys available -- exiting." >&2; exit 1`)
	} else {
		faketool.Install(t, "sshd", show+`[ "$*" = "-T" ] || exit 2; show '`+write("sshd", sshd)+`'`)
	}
	tracker := runs.NewTracker()
	return host{Firewall: New(Config{}, tracker), tracker: tracker, calls: calls}
}

// performed returns the calls of UFW that could change something, one line each,
// with every argument in brackets.
func (h host) performed(t *testing.T) []string {
	t.Helper()
	content, err := os.ReadFile(h.calls)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	for _, line := range lines {
		// Whatever a test does, these never happen.
		if strings.Contains(line, "[disable]") || strings.Contains(line, "[reset]") {
			t.Errorf("ufw was called with %s", line)
		}
	}
	return lines
}

func TestLive(t *testing.T) {
	h := newHost(t, activeStatus, someRules, "port 2222\nport 22\naddressfamily any\n", "")
	if !h.Installed() {
		t.Fatal("Installed() = false")
	}
	live, err := h.Live(t.Context())
	want := Live{
		Enabled: true, DefaultIncoming: Deny, DefaultOutgoing: Allow, SSHPorts: []uint16{22, 2222},
		Rules: []Rule{
			{Managed: true, Protected: true, Action: Limit, Direction: In, Port: "22", Protocol: "tcp", Comment: "SSH", Spec: "limit 22/tcp comment 'SSH'"},
			{Managed: true, Action: Allow, Direction: In, Port: "80,443", Protocol: "tcp", Spec: "allow 80,443/tcp"},
			{Managed: true, Action: Allow, Direction: In, Port: "9000", Protocol: "tcp", Comment: "left over", Spec: "allow 9000/tcp comment 'left over'"},
			{Managed: true, Action: Allow, Direction: In, Port: "5432", Protocol: "tcp", Source: "192.0.2.0/24", Spec: "allow from 192.0.2.0/24 to any port 5432 proto tcp"},
			{Spec: "route allow in on eth0 out on docker0"},
		},
	}
	if err != nil || !reflect.DeepEqual(live, want) {
		t.Errorf("Live() =\n%+v, %v, want\n%+v", live, err, want)
	}
	if calls := h.performed(t); calls != nil {
		t.Errorf("reading the firewall called ufw with %q", calls)
	}
}

func TestLiveWhileOff(t *testing.T) {
	h := newHost(t, "Status: inactive\n", someRules, "port 22\n", "")
	live, err := h.Live(t.Context())
	if err != nil || live.Enabled || live.DefaultIncoming != "" || live.DefaultOutgoing != "" || len(live.Rules) != 5 || !live.Rules[0].Protected {
		t.Errorf("Live() = %+v, %v", live, err)
	}
	h = newHost(t, "Status: inactive\n", noRules, "port 22\n", "")
	if live, err := h.Live(t.Context()); err != nil || !reflect.DeepEqual(live, Live{SSHPorts: []uint16{22}}) {
		t.Errorf("Live() without rules = %+v, %v", live, err)
	}
}

// TestLiveProtectsAnotherPort checks a host whose SSH server listens elsewhere.
func TestLiveProtectsAnotherPort(t *testing.T) {
	rules := "ufw allow 2222/tcp\nufw allow 22/tcp\nufw allow 2222/udp\nufw allow 8080/tcp\nufw allow in on wg0\nufw deny 2222/tcp\n"
	h := newHost(t, activeStatus, rules, "port 2222\n", "")
	live, err := h.Live(t.Context())
	if err != nil || !slices.Equal(live.SSHPorts, []uint16{22, 2222}) || live.SSHUnknown {
		t.Fatalf("Live() = %+v, %v", live, err)
	}
	var protected []string
	for _, rule := range live.Rules {
		if rule.Protected {
			protected = append(protected, rule.Spec)
		}
	}
	if want := []string{"allow 2222/tcp", "allow 22/tcp", "allow in on wg0"}; !slices.Equal(protected, want) {
		t.Errorf("protected = %q, want %q", protected, want)
	}
}

// TestLiveProtectsListenAddress checks a host whose SSH server names its port
// in ListenAddress. The server then prints the default of Port as well, on which
// it does not listen. An apply of a file without the rule must leave it alone.
func TestLiveProtectsListenAddress(t *testing.T) {
	rules := "ufw allow 2222/tcp\nufw allow 80,443/tcp\nufw allow 9000/tcp\n"
	h := newHost(t, activeStatus, rules, "port 22\nlistenaddress [::]:2222\nlistenaddress 0.0.0.0:2222\n", "")
	live, err := h.Live(t.Context())
	if err != nil || !slices.Equal(live.SSHPorts, []uint16{22, 2222}) || live.SSHUnknown || !live.Rules[0].Protected || live.Rules[2].Protected {
		t.Fatalf("Live() = %+v, %v", live, err)
	}
	started, err := h.Apply("alex@example.com", "", file(web))
	if run, log := runstest.Finished(t, h.tracker, started, err); run.Status != runs.StatusSucceeded {
		t.Fatalf("run = %+v\n%s", run, log)
	}
	if calls, want := h.performed(t), []string{"[--force][delete][allow][in][from][any][to][any][port][9000][proto][tcp]"}; !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
	// A rule that blocks that port is refused like one for port 22.
	if plan := NewPlan(live, file(web, in(Deny, "2222", "tcp"))); !strings.Contains(plan.Blocked, "port 2222") {
		t.Errorf("Blocked = %q", plan.Blocked)
	}
}

func TestLiveWithoutSSHServer(t *testing.T) {
	h := newHost(t, activeStatus, someRules, "port 2222\n", "")
	h.Firewall = New(Config{SSHDCommand: "nodekeep-test-no-such-sshd"}, h.tracker)
	if live, err := h.Live(t.Context()); err != nil || !slices.Equal(live.SSHPorts, []uint16{22}) || live.SSHUnknown {
		t.Errorf("Live() = %+v, %v", live, err)
	}
}

// TestLiveWithSilentSSHServer checks a host whose SSH server does not tell its
// ports. Any rule may be the one that lets its administrator in.
func TestLiveWithSilentSSHServer(t *testing.T) {
	for _, sshd := range []string{sshdFails, "addressfamily any\n", ""} {
		h := newHost(t, activeStatus, someRules, sshd, "")
		live, err := h.Live(t.Context())
		if err != nil || !slices.Equal(live.SSHPorts, []uint16{22}) || !live.SSHUnknown {
			t.Fatalf("Live() = %+v, %v", live, err)
		}
		for _, rule := range live.Rules {
			if rule.Protected != rule.Managed {
				t.Errorf("the rule %q has protected = %v", rule.Spec, rule.Protected)
			}
		}
		// The rule for port 9000 is not in the file, and stays.
		started, err := h.Apply("alex@example.com", "", file(in(Limit, "22", "tcp"), web, from(in(Allow, "5432", "tcp"), "192.0.2.0/24")))
		if run, log := runstest.Finished(t, h.tracker, started, err); run.Status != runs.StatusSucceeded || run.Summary != "The firewall matches firewall.yaml" || h.performed(t) != nil {
			t.Errorf("run = %+v, calls %q\n%s", run, h.performed(t), log)
		}
	}
}

func TestLiveFails(t *testing.T) {
	h := newHost(t, "", noRules, "port 22\n", "")
	if _, err := h.Live(t.Context()); err == nil || err.Error() != "ufw did not tell whether the firewall is on" {
		t.Errorf("Live() with an empty status = %v", err)
	}
	h = newHost(t, activeStatus, strings.Repeat("ufw allow 22/tcp\n", maxLiveRules+1), "port 22\n", "")
	if _, err := h.Live(t.Context()); err == nil || !strings.Contains(err.Error(), "more than 1000 rules") {
		t.Errorf("Live() with too many rules = %v", err)
	}

	faketool.Install(t, "ufw", `echo "ERROR: You need to be root to run this script" >&2; exit 1`)
	if _, err := h.Live(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "cannot read the state of the firewall: ERROR: You need to be root to run this script") {
		t.Errorf("Live() without privileges = %v", err)
	}
	faketool.Install(t, "ufw", `[ "$1" = status ] && echo "Status: active" && exit; echo "ERROR: problem running" >&2; exit 1`)
	if _, err := h.Live(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "cannot read the rules of the firewall: ERROR: problem running") {
		t.Errorf("Live() without the rules = %v", err)
	}
	started, err := h.Apply("", "", file(ssh22))
	if run, _ := runstest.Finished(t, h.tracker, started, err); run.Status != runs.StatusFailed || !strings.HasPrefix(run.Summary, "cannot read the rules of the firewall") {
		t.Errorf("run = %+v", run)
	}
}

func TestWithoutUFW(t *testing.T) {
	h := newHost(t, activeStatus, someRules, "port 22\n", "")
	faketool.Hide(t)
	if h.Installed() {
		t.Error("Installed() = true")
	}
	if _, err := h.Live(t.Context()); !errors.Is(err, ErrNotInstalled) || err.Error() != "ufw is not installed" {
		t.Errorf("Live() = %v, want %v", err, ErrNotInstalled)
	}
	if _, err := h.Apply("", "", file(ssh22)); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("Apply() = %v, want %v", err, ErrNotInstalled)
	}
	if started := h.tracker.List(10); len(started) != 0 {
		t.Errorf("runs = %+v", started)
	}
}

func TestApply(t *testing.T) {
	h := newHost(t, activeStatus, someRules, "port 22\n", "")
	desired, err := ParseDesired([]byte(`version: 1
default_outgoing: reject
rules:
  - {port: "443,80", proto: tcp, action: allow}
  - {port: 53, action: allow, interface: eth0, comment: DNS for the network}
  - {port: 25, proto: tcp, action: reject, direction: out}
  - {port: 22, proto: tcp, action: allow, source: 203.0.113.0/24, comment: SSH from the office}
  - {port: "5432", proto: tcp, action: allow, source: 192.0.2.0/24}
`))
	if err != nil {
		t.Fatal(err)
	}
	started, err := h.Apply("alex@example.com", "0123abcd", desired)
	if err != nil || started.Kind != runs.KindFirewallApply || started.Target != runs.TargetHost || started.Actor != "alex@example.com" || started.CommitSHA != "0123abcd" {
		t.Fatalf("Apply() = %+v, %v", started, err)
	}
	run, log := runstest.Finished(t, h.tracker, started, err)
	if run.Status != runs.StatusSucceeded || run.Summary != "Added 3 rules, removed 1 rule, set 1 default" {
		t.Errorf("run = %+v\n%s", run, log)
	}
	// The rule for SSH comes first. The one that the host has for it is not in the
	// file, and stays, like the rule that Nodekeep cannot read.
	want := []string{
		"[allow][in][from][203.0.113.0/24][to][any][port][22][proto][tcp][comment][SSH from the office]",
		"[allow][in][on][eth0][from][any][to][any][port][53][comment][DNS for the network]",
		"[reject][out][from][any][to][any][port][25][proto][tcp]",
		"[default][reject][outgoing]",
		"[--force][delete][allow][in][from][any][to][any][port][9000][proto][tcp]",
	}
	if calls := h.performed(t); !slices.Equal(calls, want) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	for _, line := range []string{
		"info Adding the rule allow 22/tcp from 203.0.113.0/24\n",
		"info Rules updated (v6)\n",
		"info Setting the default for outgoing connections to reject\n",
		"info Removing the rule allow 9000/tcp\n",
	} {
		if !strings.Contains(log, line) {
			t.Errorf("the log lacks %q:\n%s", line, log)
		}
	}
}

// TestApplyTurnsOn checks the order on a host whose firewall is off: the rule
// for SSH, the other rules, the defaults, and only then the firewall itself.
func TestApplyTurnsOn(t *testing.T) {
	h := newHost(t, "Status: inactive\n", noRules, "port 22\nport 2222\n", "")
	started, err := h.Apply("", "", file(web, in(Limit, "22", "tcp"), in(Allow, "2222", "tcp")))
	run, log := runstest.Finished(t, h.tracker, started, err)
	if run.Status != runs.StatusSucceeded || run.Summary != "Added 3 rules, set 2 defaults, turned the firewall on" {
		t.Errorf("run = %+v\n%s", run, log)
	}
	want := []string{
		"[limit][in][from][any][to][any][port][22][proto][tcp]",
		"[allow][in][from][any][to][any][port][2222][proto][tcp]",
		"[allow][in][from][any][to][any][port][80,443][proto][tcp]",
		"[default][deny][incoming]",
		"[default][allow][outgoing]",
		"[--force][enable]",
	}
	if calls := h.performed(t); !slices.Equal(calls, want) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
}

// TestApplyRefuses checks that a file which could lock somebody out changes
// nothing at all, not even its harmless parts.
func TestApplyRefuses(t *testing.T) {
	tests := []struct {
		name, status, added, sshd string
		desired                   Desired
		want                      string
	}{
		{"a block of SSH", activeStatus, someRules, "port 22\n", file(web, in(Deny, "22", "tcp")), "Rule 2 of firewall.yaml blocks incoming connections to port 22"},
		{"a block of another port of the server", activeStatus, someRules, "port 2222\n", file(web, in(Reject, "2000:3000", "tcp")), "port 2222"},
		{"a block of a network", activeStatus, someRules, "port 22\n", file(web, from(in(Deny, "", ""), "203.0.113.0/24")), "port 22"},
		{"a block while the ports are not known", activeStatus, someRules, sshdFails, file(web, in(Deny, "8080", "tcp")), "the SSH server did not tell its ports"},
		{"turning on without SSH", "Status: inactive\n", noRules, "port 22\n", file(web), "so Nodekeep does not turn the firewall on"},
		{"turning on without another port of the server", "Status: inactive\n", noRules, "port 2222\n", file(web, ssh22), "on port 2222"},
		{"turning on with SSH from one network", "Status: inactive\n", noRules, "port 22\n", file(web, from(ssh22, "192.0.2.0/24")), "so Nodekeep does not turn the firewall on"},
		{"turning on with a block on the host", "Status: inactive\n", "ufw deny 22/tcp\n", "port 22\n", file(web, in(Allow, "22", "")), `The host has the rule "deny 22/tcp"`},
		{"turning on with a block that is only shown", "Status: inactive\n", "ufw deny OpenSSH\n", "port 22\n", file(web, ssh22), `The host has the rule "deny OpenSSH"`},
		{
			"a stricter default without SSH", "Status: active\nDefault: allow (incoming), allow (outgoing), disabled (routed)\n", noRules, "port 22\n",
			file(web), "so Nodekeep does not change the default for incoming connections to deny",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			h := newHost(t, test.status, test.added, test.sshd, "")
			started, err := h.Apply("", "", test.desired)
			run, log := runstest.Finished(t, h.tracker, started, err)
			if run.Status != runs.StatusFailed || !strings.Contains(run.Summary, test.want) {
				t.Errorf("run = %+v, want a failure with %q\n%s", run, test.want, log)
			}
			if calls := h.performed(t); calls != nil {
				t.Errorf("ufw was called with %q", calls)
			}
		})
	}
}

// TestApplyPassesNoFreeText checks that a rule with a part in another spelling
// than that of this package ends the run before the first command, also if it
// comes last.
func TestApplyPassesNoFreeText(t *testing.T) {
	change := func(edit func(*Rule)) Rule {
		rule := in(Allow, "8443", "tcp")
		edit(&rule)
		return rule
	}
	for name, rule := range map[string]Rule{
		"action":    change(func(r *Rule) { r.Action = "--force reset" }),
		"direction": change(func(r *Rule) { r.Direction = "in on eth0" }),
		"port":      change(func(r *Rule) { r.Port = "8443 comment x" }),
		"option":    change(func(r *Rule) { r.Port = "--dry-run" }),
		"protocol":  change(func(r *Rule) { r.Protocol = "tcp;reboot" }),
		"source":    change(func(r *Rule) { r.Source = "$(reboot)" }),
		"interface": change(func(r *Rule) { r.Interface = "-h" }),
		"comment":   change(func(r *Rule) { r.Comment = "it's --force" }),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t, activeStatus, someRules, "port 22\n", "")
			started, err := h.Apply("", "", file(web, in(Allow, "8080", "tcp"), rule))
			run, log := runstest.Finished(t, h.tracker, started, err)
			if run.Status != runs.StatusFailed || run.Summary != "a rule has a part that Nodekeep does not pass to ufw" {
				t.Errorf("run = %+v\n%s", run, log)
			}
			if calls := h.performed(t); calls != nil {
				t.Errorf("ufw was called with %q", calls)
			}
		})
	}

	// A default that UFW does not have is no better.
	h := newHost(t, activeStatus, someRules, "port 22\n", "")
	started, err := h.Apply("", "", Desired{DefaultIncoming: Deny, DefaultOutgoing: "allow outgoing", Rules: []Rule{web}})
	if run, _ := runstest.Finished(t, h.tracker, started, err); run.Status != runs.StatusFailed || h.performed(t) != nil {
		t.Errorf("run = %+v, calls %q", run, h.performed(t))
	}
}

// TestApplyStops checks that a step which fails is the last one.
func TestApplyStops(t *testing.T) {
	h := newHost(t, activeStatus, someRules, "port 22\n", "8443")
	started, err := h.Apply("", "", file(in(Limit, "22", "tcp"), web, from(in(Allow, "5432", "tcp"), "192.0.2.0/24"), in(Allow, "8080", "tcp"), in(Allow, "8443", "tcp"), in(Allow, "8444", "tcp")))
	run, log := runstest.Finished(t, h.tracker, started, err)
	if run.Status != runs.StatusFailed || run.Summary != "could not add the rule allow 8443/tcp, and stopped there: ERROR: Could not perform the change: exit status 1" {
		t.Errorf("run = %+v\n%s", run, log)
	}
	want := []string{
		"[allow][in][from][any][to][any][port][8080][proto][tcp]",
		"[allow][in][from][any][to][any][port][8443][proto][tcp]",
	}
	if calls := h.performed(t); !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

func TestApplyWithoutDifference(t *testing.T) {
	h := newHost(t, activeStatus, someRules, "port 22\n", "")
	// The rule for SSH of the host limits, and the file has none.
	started, err := h.Apply("", "", file(web, in(Allow, "9000", "tcp"), from(in(Allow, "5432", "tcp"), "192.0.2.0/24")))
	run, log := runstest.Finished(t, h.tracker, started, err)
	if run.Status != runs.StatusSucceeded || run.Summary != "The firewall matches firewall.yaml" || h.performed(t) != nil {
		t.Errorf("run = %+v, calls %q\n%s", run, h.performed(t), log)
	}
}

// TestApplyReplaces checks a rule that gets another action. UFW keeps one rule
// for the same connections, so adding the new one removes the old one.
func TestApplyReplaces(t *testing.T) {
	h := newHost(t, activeStatus, someRules, "port 22\n", "")
	started, err := h.Apply("", "", file(web, in(Deny, "9000", "tcp"), from(in(Allow, "5432", "tcp"), "192.0.2.0/24")))
	run, log := runstest.Finished(t, h.tracker, started, err)
	if run.Status != runs.StatusSucceeded || run.Summary != "Added 1 rule, removed 1 rule" || !strings.Contains(log, "info The new rule has replaced allow 9000/tcp\n") {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if calls, want := h.performed(t), []string{"[deny][in][from][any][to][any][port][9000][proto][tcp]"}; !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}
