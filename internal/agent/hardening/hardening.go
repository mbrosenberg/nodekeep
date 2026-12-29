// Package hardening tells how well a container is confined, from the settings
// that the container engine reports for it. It reads nothing else: no
// environment variable, no file, and nothing inside the container.
//
// Some stacks need what would be a weakness elsewhere. A reverse proxy has to
// publish ports, and Nodekeep has to be in its own network. The role of a stack
// excuses exactly that, and nothing more.
package hardening

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

// Check names one property of a container that limits what a compromised
// program in it can do. The numbers are those of the contract.
type Check int

// The checks, in the order in which Evaluate reports them.
const (
	// NonRoot: the main process does not run as root.
	NonRoot Check = iota + 1
	NotPrivileged
	// ReadOnlyRootfs: the root file system of the container is read-only.
	ReadOnlyRootfs
	// NoDockerSock: the socket of the container engine is not mounted.
	NoDockerSock
	// CapsDropped: all capabilities are dropped. Single ones may be added back.
	CapsDropped
	// NoNewPrivileges: the processes cannot gain privileges.
	NoNewPrivileges
	MemoryLimitSet
	// IsolatedFromControlNet: the container is not in the network of Nodekeep and
	// the identity provider.
	IsolatedFromControlNet
	// NoPublicPorts: no port is published on an address that other hosts reach.
	NoPublicPorts
)

var checkNames = [...]string{
	NonRoot:                "non_root",
	NotPrivileged:          "not_privileged",
	ReadOnlyRootfs:         "read_only_rootfs",
	NoDockerSock:           "no_docker_sock",
	CapsDropped:            "caps_dropped",
	NoNewPrivileges:        "no_new_privileges",
	MemoryLimitSet:         "memory_limit_set",
	IsolatedFromControlNet: "isolated_from_control_net",
	NoPublicPorts:          "no_public_ports",
}

// String returns the name of the check in the HTTP API, for example "non_root".
func (c Check) String() string {
	if c < NonRoot || int(c) >= len(checkNames) {
		return "unspecified"
	}
	return checkNames[c]
}

// Fact is the result of one check for one container.
type Fact struct {
	Check  Check
	Passed bool
	// Expected tells that the check did not pass, and that the role of the stack
	// requires that. Such a fact is not a finding.
	Expected bool
	// Reason explains in one sentence why the check did not pass, or why that is
	// expected. It is empty if the check passed.
	Reason string
}

// Findings counts the facts that neither passed nor are expected.
func Findings(facts []Fact) int {
	count := 0
	for _, fact := range facts {
		if !fact.Passed && !fact.Expected {
			count++
		}
	}
	return count
}

// maxNamedPorts is how many ports a reason names.
const maxNamedPorts = 6

// hostNetwork is the network mode in which a container has no network of its
// own.
const hostNetwork = "host"

// SharedNetwork starts the network mode of a container that uses the network of
// another container, whose name or ID follows. The engine reports no networks
// for such a container: its programs are in those of the other one.
const SharedNetwork = "container:"

// roleNames are the roles in the words of a reason.
var roleNames = map[stackclass.Role]string{
	stackclass.RoleIngress:      "the reverse proxy",
	stackclass.RoleDNS:          "the name server",
	stackclass.RoleIdentity:     "the identity provider",
	stackclass.RoleControlPlane: "Nodekeep",
}

// publicPorts are the ports that a role has to publish, in the form "80/tcp".
var publicPorts = map[stackclass.Role][]string{
	stackclass.RoleIngress: {"80/tcp", "443/tcp", "443/udp"},
	stackclass.RoleDNS:     {"53/tcp", "53/udp"},
}

// controlMembers are the roles whose containers belong in the control network:
// the reverse proxy routes to Nodekeep and to the identity provider there.
var controlMembers = []stackclass.Role{stackclass.RoleIngress, stackclass.RoleIdentity, stackclass.RoleControlPlane}

// Evaluate returns one fact for each check, in their order. controlNetwork is the
// name of the network of Nodekeep, or empty if there is none to stay out of.
//
// For a container that shares the network of another one, the caller passes the
// network mode and the networks of that container. If it leaves the mode as it
// is, nothing is known about the networks, and the container does not count as
// isolated.
func Evaluate(detail docker.Detail, role stackclass.Role, controlNetwork string) []Fact {
	confinement := detail.Confinement
	finding := func(check Check, passed bool, reason string) Fact {
		if passed {
			return Fact{Check: check, Passed: true}
		}
		return Fact{Check: check, Reason: reason}
	}
	capabilities := "Keeps capabilities that it may not need, because it does not drop all of them."
	if confinement.Privileged {
		capabilities = "Runs in privileged mode, which keeps every capability."
	}
	return []Fact{
		finding(NonRoot, !root(confinement.User), "Runs as root."),
		finding(NotPrivileged, !confinement.Privileged, "Runs in privileged mode, which gives it every right on the host."),
		finding(ReadOnlyRootfs, confinement.ReadonlyRootfs, "Can write to its root file system."),
		finding(NoDockerSock, !confinement.DockerSocket, "Mounts the socket of the container engine, or a directory that contains it, which gives it control of the host."),
		finding(CapsDropped, !confinement.Privileged && slices.Contains(confinement.CapDrop, "ALL"), capabilities),
		finding(NoNewPrivileges, confinement.NoNewPrivileges, "Can gain privileges, because no-new-privileges is not set."),
		finding(MemoryLimitSet, detail.MemoryLimit > 0, "Has no memory limit."),
		controlNet(confinement, role, controlNetwork),
		public(confinement, role),
	}
}

// root reports whether a user setting of the engine stands for root. The engine
// reads the part before the colon as a name, and else as a number.
func root(user string) bool {
	name, _, _ := strings.Cut(user, ":")
	if name == "" || name == "root" {
		return true
	}
	id, err := strconv.Atoi(name)
	return err == nil && id == 0
}

// controlNet checks that the container is not in the control network.
func controlNet(confinement docker.Confinement, role stackclass.Role, network string) Fact {
	fact := Fact{Check: IsolatedFromControlNet}
	switch {
	case network == "":
		fact.Passed = true
	case confinement.NetworkMode == hostNetwork:
		fact.Reason = "Shares the network of the host, which reaches every network of the containers."
	case strings.HasPrefix(confinement.NetworkMode, SharedNetwork):
		fact.Reason = "Shares the network of another container, whose networks are not known."
	case !slices.Contains(confinement.Networks, network):
		fact.Passed = true
	case slices.Contains(controlMembers, role):
		fact.Expected = true
		fact.Reason = fmt.Sprintf("Is in the network %s, as %s must be.", network, roleNames[role])
	default:
		fact.Reason = fmt.Sprintf("Is in the network %s, which is only for Nodekeep, the reverse proxy, and the identity provider.", network)
	}
	return fact
}

// public checks that no port of the container is open to other hosts.
func public(confinement docker.Confinement, role stackclass.Role) Fact {
	fact := Fact{Check: NoPublicPorts}
	if confinement.NetworkMode == hostNetwork {
		fact.Reason = "Shares the network of the host, so other hosts reach every port that it opens."
		return fact
	}
	// chosen tells that the engine chooses a port, which no role can expect.
	var needed, other []docker.PublishedPort
	chosen := false
	for _, port := range confinement.Published {
		if address, err := netip.ParseAddr(port.HostIP); err == nil && address.IsLoopback() {
			continue
		}
		switch {
		case port.HostPort == 0:
			chosen = true
		case slices.Contains(publicPorts[role], label(port)):
			needed = append(needed, port)
		default:
			other = append(other, port)
		}
	}
	switch {
	case len(other) > 0 || chosen:
		fact.Reason = fmt.Sprintf("Publishes %s on an address that other hosts reach", ports(other, chosen))
		if len(publicPorts[role]) > 0 {
			fact.Reason += ", which " + roleNames[role] + " does not need"
		}
		fact.Reason += "."
	case len(needed) > 0:
		fact.Expected = true
		fact.Reason = fmt.Sprintf("Publishes %s, as %s must.", ports(needed, false), roleNames[role])
	default:
		fact.Passed = true
	}
	return fact
}

// label returns the port of the host and the protocol, for example "443/tcp".
func label(port docker.PublishedPort) string {
	return strconv.Itoa(int(port.HostPort)) + "/" + port.Protocol
}

// ports names published ports for a sentence, for example "port 80/tcp" or
// "ports 80/tcp, 443/tcp, and 2 more". A port is named once, also if it is
// published on several addresses. chosen adds a port that the engine chooses.
func ports(list []docker.PublishedPort, chosen bool) string {
	slices.SortFunc(list, func(a, b docker.PublishedPort) int {
		return cmp.Or(cmp.Compare(a.HostPort, b.HostPort), strings.Compare(a.Protocol, b.Protocol))
	})
	var names []string
	for _, port := range list {
		names = append(names, label(port))
	}
	names = slices.Compact(names)
	noun := "ports "
	if len(names) == 1 {
		noun = "port "
	}
	if more := len(names) - maxNamedPorts; more > 0 {
		names = append(names[:maxNamedPorts], strconv.Itoa(more)+" more")
	}
	if chosen {
		names = append(names, "a port that the engine chooses")
		if len(names) == 1 {
			return names[0]
		}
	}
	switch len(names) {
	case 1:
		return noun + names[0]
	case 2:
		return noun + names[0] + " and " + names[1]
	}
	return noun + strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
}
