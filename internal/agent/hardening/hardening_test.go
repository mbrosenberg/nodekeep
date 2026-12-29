package hardening

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

const control = "nodekeep-control"

var roles = []stackclass.Role{
	stackclass.RoleApp, stackclass.RoleIngress, stackclass.RoleDNS,
	stackclass.RoleIdentity, stackclass.RoleSecretStore, stackclass.RoleControlPlane,
}

// hardened returns a container that passes every check.
func hardened() docker.Detail {
	return docker.Detail{
		MemoryLimit: 128 << 20,
		Confinement: docker.Confinement{
			User: "1000:1000", ReadonlyRootfs: true, CapDrop: []string{"ALL"}, CapAdd: []string{"NET_BIND_SERVICE"},
			NoNewPrivileges: true, NetworkMode: "platform", Networks: []string{"platform"},
			Published: []docker.PublishedPort{{HostIP: "127.0.0.1", HostPort: 8102, Port: 8080, Protocol: "tcp"}},
		},
	}
}

// fact returns the fact about one check.
func fact(t *testing.T, detail docker.Detail, role stackclass.Role, network string, check Check) Fact {
	t.Helper()
	facts := Evaluate(detail, role, network)
	if len(facts) != 9 {
		t.Fatalf("Evaluate() returned %d facts, want 9", len(facts))
	}
	return facts[check-1]
}

func TestEvaluateOrder(t *testing.T) {
	t.Parallel()
	for _, detail := range []docker.Detail{hardened(), {}} {
		for _, role := range roles {
			facts := Evaluate(detail, role, control)
			if len(facts) != 9 {
				t.Fatalf("Evaluate() returned %d facts, want 9", len(facts))
			}
			for i, fact := range facts {
				if fact.Check != Check(i+1) {
					t.Errorf("fact %d is about %v, want %v", i, fact.Check, Check(i+1))
				}
				if fact.Passed && (fact.Expected || fact.Reason != "") {
					t.Errorf("%v passed, but has a reason or is expected: %+v", fact.Check, fact)
				}
				if !fact.Passed && (fact.Reason == "" || !strings.HasSuffix(fact.Reason, ".")) {
					t.Errorf("%v did not pass, and its reason is no sentence: %q", fact.Check, fact.Reason)
				}
			}
		}
	}
}

func TestEvaluateHardened(t *testing.T) {
	t.Parallel()
	for _, role := range roles {
		facts := Evaluate(hardened(), role, control)
		if Findings(facts) != 0 {
			t.Errorf("role %s: %+v, want no findings", role, facts)
		}
		for _, fact := range facts {
			if !fact.Passed {
				t.Errorf("role %s: %v did not pass: %q", role, fact.Check, fact.Reason)
			}
		}
	}
}

// A container that was started without any setting fails what has to be asked
// for, and passes what is the default.
func TestEvaluateDefaults(t *testing.T) {
	t.Parallel()
	facts := Evaluate(docker.Detail{Confinement: docker.Confinement{NetworkMode: "bridge", Networks: []string{"bridge"}}}, stackclass.RoleApp, control)
	var failed []Check
	for _, fact := range facts {
		if fact.Expected {
			t.Errorf("%v is expected for an application", fact.Check)
		}
		if !fact.Passed {
			failed = append(failed, fact.Check)
		}
	}
	want := []Check{NonRoot, ReadOnlyRootfs, CapsDropped, NoNewPrivileges, MemoryLimitSet}
	if !reflect.DeepEqual(failed, want) || Findings(facts) != len(want) {
		t.Errorf("failed checks = %v (%d findings), want %v", failed, Findings(facts), want)
	}
}

func TestSingleChecks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		check  Check
		change func(*docker.Detail)
		reason string // empty if the check passes
	}{
		{"no user", NonRoot, func(d *docker.Detail) { d.Confinement.User = "" }, "Runs as root."},
		{"root", NonRoot, func(d *docker.Detail) { d.Confinement.User = "root" }, "Runs as root."},
		{"user 0", NonRoot, func(d *docker.Detail) { d.Confinement.User = "0" }, "Runs as root."},
		{"user 0 with a group", NonRoot, func(d *docker.Detail) { d.Confinement.User = "0:1000" }, "Runs as root."},
		{"root with a group", NonRoot, func(d *docker.Detail) { d.Confinement.User = "root:users" }, "Runs as root."},
		{"no user with a group", NonRoot, func(d *docker.Detail) { d.Confinement.User = ":1000" }, "Runs as root."},
		// The engine reads these as the number zero as well.
		{"user 0 with leading zeros", NonRoot, func(d *docker.Detail) { d.Confinement.User = "000" }, "Runs as root."},
		{"user 0 with a sign", NonRoot, func(d *docker.Detail) { d.Confinement.User = "+0:0" }, "Runs as root."},
		{"another user in the group of root", NonRoot, func(d *docker.Detail) { d.Confinement.User = "1000:0" }, ""},
		{"a name", NonRoot, func(d *docker.Detail) { d.Confinement.User = "nobody" }, ""},
		{"a name that starts like root", NonRoot, func(d *docker.Detail) { d.Confinement.User = "rooter" }, ""},
		{"a number that starts with zero", NonRoot, func(d *docker.Detail) { d.Confinement.User = "0100" }, ""},

		{"privileged", NotPrivileged, func(d *docker.Detail) { d.Confinement.Privileged = true }, "Runs in privileged mode, which gives it every right on the host."},
		{"writable", ReadOnlyRootfs, func(d *docker.Detail) { d.Confinement.ReadonlyRootfs = false }, "Can write to its root file system."},
		{"engine socket", NoDockerSock, func(d *docker.Detail) { d.Confinement.DockerSocket = true }, "Mounts the socket of the container engine, or a directory that contains it, which gives it control of the host."},

		{"no capability dropped", CapsDropped, func(d *docker.Detail) { d.Confinement.CapDrop = nil }, "Keeps capabilities that it may not need, because it does not drop all of them."},
		{"some capabilities dropped", CapsDropped, func(d *docker.Detail) { d.Confinement.CapDrop = []string{"NET_RAW", "MKNOD"} }, "Keeps capabilities that it may not need, because it does not drop all of them."},
		{"all dropped among others", CapsDropped, func(d *docker.Detail) { d.Confinement.CapDrop = []string{"ALL", "NET_RAW"} }, ""},
		{"all dropped, none added", CapsDropped, func(d *docker.Detail) { d.Confinement.CapAdd = nil }, ""},
		{"all dropped, but privileged", CapsDropped, func(d *docker.Detail) { d.Confinement.Privileged = true }, "Runs in privileged mode, which keeps every capability."},

		{"may gain privileges", NoNewPrivileges, func(d *docker.Detail) { d.Confinement.NoNewPrivileges = false }, "Can gain privileges, because no-new-privileges is not set."},
		{"no memory limit", MemoryLimitSet, func(d *docker.Detail) { d.MemoryLimit = 0 }, "Has no memory limit."},
		{"a CPU limit only", MemoryLimitSet, func(d *docker.Detail) { d.MemoryLimit, d.NanoCPUs = 0, 1e9 }, "Has no memory limit."},
	}
	for _, test := range tests {
		// No role excuses any of these.
		for _, role := range roles {
			detail := hardened()
			test.change(&detail)
			got := fact(t, detail, role, control, test.check)
			if got.Passed != (test.reason == "") || got.Expected || got.Reason != test.reason {
				t.Errorf("%s, role %s: %+v, want the reason %q", test.name, role, got, test.reason)
			}
			// Another check does not answer for this one.
			findings := 0
			if test.reason != "" {
				findings = 1
			}
			if test.check == NotPrivileged || test.name == "all dropped, but privileged" {
				findings = 2 // a privileged container keeps its capabilities as well
			}
			if count := Findings(Evaluate(detail, role, control)); count != findings {
				t.Errorf("%s, role %s: %d findings, want %d", test.name, role, count, findings)
			}
		}
	}
}

func TestControlNetwork(t *testing.T) {
	t.Parallel()
	member := hardened()
	member.Confinement.Networks = []string{control, "platform"}
	for role, reason := range map[stackclass.Role]string{
		stackclass.RoleIngress:      "Is in the network nodekeep-control, as the reverse proxy must be.",
		stackclass.RoleIdentity:     "Is in the network nodekeep-control, as the identity provider must be.",
		stackclass.RoleControlPlane: "Is in the network nodekeep-control, as Nodekeep must be.",
	} {
		if got := fact(t, member, role, control, IsolatedFromControlNet); got.Passed || !got.Expected || got.Reason != reason {
			t.Errorf("role %s: %+v, want it expected with the reason %q", role, got, reason)
		}
		if count := Findings(Evaluate(member, role, control)); count != 0 {
			t.Errorf("role %s: %d findings, want none", role, count)
		}
	}
	for _, role := range []stackclass.Role{stackclass.RoleApp, stackclass.RoleDNS, stackclass.RoleSecretStore, "", "unknown"} {
		got := fact(t, member, role, control, IsolatedFromControlNet)
		want := "Is in the network nodekeep-control, which is only for Nodekeep, the reverse proxy, and the identity provider."
		if got.Passed || got.Expected || got.Reason != want {
			t.Errorf("role %q: %+v, want a finding", role, got)
		}
	}

	for _, role := range roles {
		// Another network with a similar name is not the control network.
		other := hardened()
		other.Confinement.Networks = []string{control + "-2", "platform"}
		if got := fact(t, other, role, control, IsolatedFromControlNet); !got.Passed {
			t.Errorf("role %s in another network: %+v, want it to pass", role, got)
		}
		// Without a control network, there is nothing to stay out of.
		for _, detail := range []docker.Detail{member, hostMode()} {
			if got := fact(t, detail, role, "", IsolatedFromControlNet); !got.Passed {
				t.Errorf("role %s without a control network: %+v, want it to pass", role, got)
			}
		}
		// The network of the host reaches everything, whatever the role.
		got := fact(t, hostMode(), role, control, IsolatedFromControlNet)
		if got.Passed || got.Expected || got.Reason != "Shares the network of the host, which reaches every network of the containers." {
			t.Errorf("role %s in the network of the host: %+v, want a finding", role, got)
		}
	}
}

// A container that shares the network of another one has no networks of its
// own. Unless the caller has found those of the other container, it is not known
// to be isolated.
func TestSharedNetwork(t *testing.T) {
	t.Parallel()
	shared := hardened()
	shared.Confinement.NetworkMode, shared.Confinement.Networks, shared.Confinement.Published = SharedNetwork+strings.Repeat("a", 64), nil, nil
	for _, role := range roles {
		got := fact(t, shared, role, control, IsolatedFromControlNet)
		if got.Passed || got.Expected || got.Reason != "Shares the network of another container, whose networks are not known." {
			t.Errorf("role %s: %+v, want a finding", role, got)
		}
		if got := fact(t, shared, role, "", IsolatedFromControlNet); !got.Passed {
			t.Errorf("role %s without a control network: %+v, want it to pass", role, got)
		}
		// The ports are those of the other container, and its finding.
		if got := fact(t, shared, role, control, NoPublicPorts); !got.Passed {
			t.Errorf("role %s: %+v, want no public ports", role, got)
		}
	}
}

// hostMode returns a container without a network of its own.
func hostMode() docker.Detail {
	detail := hardened()
	detail.Confinement.NetworkMode, detail.Confinement.Networks, detail.Confinement.Published = "host", []string{"host"}, nil
	return detail
}

func tcp(ports ...uint16) []docker.PublishedPort {
	var list []docker.PublishedPort
	for _, port := range ports {
		list = append(list, docker.PublishedPort{HostPort: port, Port: port, Protocol: "tcp"})
	}
	return list
}

func TestPublicPorts(t *testing.T) {
	t.Parallel()
	web := append(tcp(80, 443), docker.PublishedPort{HostPort: 443, Port: 443, Protocol: "udp"})
	names := append(tcp(53), docker.PublishedPort{HostPort: 53, Port: 53, Protocol: "udp"})
	tests := []struct {
		name      string
		role      stackclass.Role
		published []docker.PublishedPort
		expected  bool
		reason    string // empty if the check passes
	}{
		{"nothing published", stackclass.RoleApp, nil, false, ""},
		{"loopback only", stackclass.RoleApp, []docker.PublishedPort{
			{HostIP: "127.0.0.1", HostPort: 8102, Port: 8080, Protocol: "tcp"},
			{HostIP: "::1", HostPort: 8102, Port: 8080, Protocol: "tcp"},
			{HostIP: "127.0.0.53", HostPort: 53, Port: 53, Protocol: "udp"},
		}, false, ""},
		{"loopback with a port of the engine's choice", stackclass.RoleApp, []docker.PublishedPort{{HostIP: "127.0.0.1", Port: 8080, Protocol: "tcp"}}, false, ""},

		{"application on all addresses", stackclass.RoleApp, tcp(443), false, "Publishes port 443/tcp on an address that other hosts reach."},
		{"application on one address of the host", stackclass.RoleApp, []docker.PublishedPort{{HostIP: "192.0.2.10", HostPort: 8080, Port: 80, Protocol: "tcp"}}, false,
			"Publishes port 8080/tcp on an address that other hosts reach."},
		{"application on IPv4 and IPv6", stackclass.RoleApp, []docker.PublishedPort{
			{HostIP: "192.0.2.10", HostPort: 8080, Port: 80, Protocol: "tcp"},
			{HostIP: "2001:db8::10", HostPort: 8080, Port: 80, Protocol: "tcp"},
			{HostIP: "127.0.0.1", HostPort: 9000, Port: 9000, Protocol: "tcp"},
		}, false, "Publishes port 8080/tcp on an address that other hosts reach."},
		{"application with two ports", stackclass.RoleApp, tcp(8443, 8080), false, "Publishes ports 8080/tcp and 8443/tcp on an address that other hosts reach."},
		{"application with many ports", stackclass.RoleApp, tcp(1, 2, 3, 4, 5, 6, 7, 8, 9), false,
			"Publishes ports 1/tcp, 2/tcp, 3/tcp, 4/tcp, 5/tcp, 6/tcp, and 3 more on an address that other hosts reach."},
		{"a port of the engine's choice", stackclass.RoleApp, []docker.PublishedPort{{Port: 8080, Protocol: "tcp"}}, false,
			"Publishes a port that the engine chooses on an address that other hosts reach."},
		{"a named port and one of the engine's choice", stackclass.RoleApp, append(tcp(8080), docker.PublishedPort{Port: 9000, Protocol: "tcp"}), false,
			"Publishes port 8080/tcp and a port that the engine chooses on an address that other hosts reach."},
		{"the secret store", stackclass.RoleSecretStore, tcp(8200), false, "Publishes port 8200/tcp on an address that other hosts reach."},
		{"the identity provider", stackclass.RoleIdentity, tcp(443), false, "Publishes port 443/tcp on an address that other hosts reach."},
		{"Nodekeep", stackclass.RoleControlPlane, tcp(8080), false, "Publishes port 8080/tcp on an address that other hosts reach."},

		{"reverse proxy", stackclass.RoleIngress, web, true, "Publishes ports 80/tcp, 443/tcp, and 443/udp, as the reverse proxy must."},
		{"reverse proxy with HTTPS only", stackclass.RoleIngress, tcp(443), true, "Publishes port 443/tcp, as the reverse proxy must."},
		{"reverse proxy with a dashboard on loopback", stackclass.RoleIngress, append(tcp(80, 443), docker.PublishedPort{HostIP: "127.0.0.1", HostPort: 8080, Port: 8080, Protocol: "tcp"}), true,
			"Publishes ports 80/tcp and 443/tcp, as the reverse proxy must."},
		{"reverse proxy with a public dashboard", stackclass.RoleIngress, append(tcp(8080), web...), false,
			"Publishes port 8080/tcp on an address that other hosts reach, which the reverse proxy does not need."},
		// What counts is the port of the host, not the one in the container.
		{"reverse proxy on another port of the host", stackclass.RoleIngress, []docker.PublishedPort{{HostPort: 8443, Port: 443, Protocol: "tcp"}}, false,
			"Publishes port 8443/tcp on an address that other hosts reach, which the reverse proxy does not need."},
		{"reverse proxy on port 80 of the host", stackclass.RoleIngress, []docker.PublishedPort{{HostPort: 80, Port: 8000, Protocol: "tcp"}}, true,
			"Publishes port 80/tcp, as the reverse proxy must."},
		{"reverse proxy with port 80/udp", stackclass.RoleIngress, []docker.PublishedPort{{HostPort: 80, Port: 80, Protocol: "udp"}}, false,
			"Publishes port 80/udp on an address that other hosts reach, which the reverse proxy does not need."},
		{"reverse proxy with a port of the engine's choice", stackclass.RoleIngress, append(tcp(443), docker.PublishedPort{Port: 80, Protocol: "tcp"}), false,
			"Publishes a port that the engine chooses on an address that other hosts reach, which the reverse proxy does not need."},
		{"reverse proxy that answers names", stackclass.RoleIngress, names, false,
			"Publishes ports 53/tcp and 53/udp on an address that other hosts reach, which the reverse proxy does not need."},

		{"name server", stackclass.RoleDNS, names, true, "Publishes ports 53/tcp and 53/udp, as the name server must."},
		{"name server with UDP only", stackclass.RoleDNS, names[1:], true, "Publishes port 53/udp, as the name server must."},
		{"name server on one address", stackclass.RoleDNS, []docker.PublishedPort{{HostIP: "192.0.2.10", HostPort: 53, Port: 1053, Protocol: "udp"}}, true,
			"Publishes port 53/udp, as the name server must."},
		{"name server with metrics", stackclass.RoleDNS, append(tcp(9153), names...), false,
			"Publishes port 9153/tcp on an address that other hosts reach, which the name server does not need."},
		{"name server that serves HTTPS", stackclass.RoleDNS, tcp(443), false,
			"Publishes port 443/tcp on an address that other hosts reach, which the name server does not need."},
	}
	for _, test := range tests {
		detail := hardened()
		detail.Confinement.Published = test.published
		got := fact(t, detail, test.role, control, NoPublicPorts)
		if got.Passed != (test.reason == "") || got.Expected != test.expected || got.Reason != test.reason {
			t.Errorf("%s: %+v, want expected = %v with the reason %q", test.name, got, test.expected, test.reason)
		}
		findings := 0
		if test.reason != "" && !test.expected {
			findings = 1
		}
		if count := Findings(Evaluate(detail, test.role, control)); count != findings {
			t.Errorf("%s: %d findings, want %d", test.name, count, findings)
		}
	}

	// In the network of the host, every port of the program is public. No role
	// needs that.
	for _, role := range roles {
		got := fact(t, hostMode(), role, control, NoPublicPorts)
		if got.Passed || got.Expected || got.Reason != "Shares the network of the host, so other hosts reach every port that it opens." {
			t.Errorf("role %s in the network of the host: %+v, want a finding", role, got)
		}
	}
}

// Evaluate changes nothing of what it is given, so that a caller can use the
// details again.
func TestEvaluateIsPure(t *testing.T) {
	t.Parallel()
	detail := hardened()
	detail.Confinement.Published = tcp(9000, 443, 80, 8080)
	before := append([]docker.PublishedPort(nil), detail.Confinement.Published...)
	first := Evaluate(detail, stackclass.RoleIngress, control)
	if !reflect.DeepEqual(detail.Confinement.Published, before) {
		t.Errorf("Evaluate() changed the ports to %+v", detail.Confinement.Published)
	}
	if second := Evaluate(detail, stackclass.RoleIngress, control); !reflect.DeepEqual(first, second) {
		t.Errorf("Evaluate() = %+v, then %+v", first, second)
	}
}

func TestFindings(t *testing.T) {
	t.Parallel()
	facts := []Fact{
		{Check: NonRoot, Passed: true},
		{Check: NoPublicPorts, Expected: true, Reason: "Publishes port 443/tcp, as the reverse proxy must."},
		{Check: MemoryLimitSet, Reason: "Has no memory limit."},
		{Check: ReadOnlyRootfs, Reason: "Can write to its root file system."},
	}
	if got := Findings(facts); got != 2 {
		t.Errorf("Findings() = %d, want 2", got)
	}
	if got := Findings(nil); got != 0 {
		t.Errorf("Findings(nil) = %d, want 0", got)
	}
}

func TestCheckString(t *testing.T) {
	t.Parallel()
	want := []string{
		"unspecified", "non_root", "not_privileged", "read_only_rootfs", "no_docker_sock", "caps_dropped",
		"no_new_privileges", "memory_limit_set", "isolated_from_control_net", "no_public_ports", "unspecified",
	}
	for i, name := range want {
		if got := Check(i).String(); got != name {
			t.Errorf("Check(%d).String() = %q, want %q", i, got, name)
		}
	}
	if got := Check(-1).String(); got != "unspecified" {
		t.Errorf("Check(-1).String() = %q", got)
	}
}
