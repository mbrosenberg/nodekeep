package demo

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

// controlNetwork is the network of Nodekeep, the reverse proxy, and the identity
// provider.
const controlNetwork = "nodekeep-control"

// Roles of the stacks of the platform, as the API names them.
const (
	roleIngress      = string(stackclass.RoleIngress)
	roleDNS          = string(stackclass.RoleDNS)
	roleIdentity     = string(stackclass.RoleIdentity)
	roleControlPlane = string(stackclass.RoleControlPlane)
)

// weaknesses explain the checks that a container can fail by its own settings.
var weaknesses = map[string]string{
	"non_root":          "Runs as root.",
	"not_privileged":    "Runs in privileged mode, which gives it every right on the host.",
	"read_only_rootfs":  "Can write to its root file system.",
	"no_docker_sock":    "Mounts the socket of the container engine, or a directory that contains it, which gives it control of the host.",
	"caps_dropped":      "Keeps capabilities that it may not need, because it does not drop all of them.",
	"no_new_privileges": "Can gain privileges, because no-new-privileges is not set.",
	"memory_limit_set":  "Has no memory limit.",
}

// roleNames are the roles in the words of a reason, for those whose stacks need
// what would be a weakness elsewhere.
var roleNames = map[string]string{
	roleIngress:      "the reverse proxy",
	roleDNS:          "the name server",
	roleIdentity:     "the identity provider",
	roleControlPlane: "Nodekeep",
}

// publicPorts names the ports that the containers of a role publish, by role.
// Every other role publishes on the loopback address only.
var publicPorts = map[string]string{
	roleIngress: "ports 80/tcp and 443/tcp",
	roleDNS:     "ports 53/tcp and 53/udp",
}

// Hardening implements telemetry.Source.
func (s *Source) Hardening(context.Context) (telemetry.HardeningList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := telemetry.HardeningList{DockerAvailable: true, Containers: []telemetry.ContainerHardening{}, ObservedAt: time.Now().UTC()}
	for _, c := range s.live {
		item := telemetry.ContainerHardening{ContainerID: c.id(), ContainerName: c.name(), Stack: c.stack}
		item.Scope, item.Role = telemetry.Class(c.stack, c.name())
		for _, check := range telemetry.HardeningChecks {
			fact := telemetry.HardeningFact{Check: check, Passed: true}
			member := item.Role == roleIngress || item.Role == roleIdentity || item.Role == roleControlPlane
			switch {
			case check == "isolated_from_control_net" && member:
				fact.Passed, fact.Expected = false, true
				fact.Reason = fmt.Sprintf("Is in the network %s, as %s must be.", controlNetwork, roleNames[item.Role])
			case check == "isolated_from_control_net" && slices.Contains(c.weak, check):
				fact.Passed = false
				fact.Reason = fmt.Sprintf("Is in the network %s, which is only for Nodekeep, the reverse proxy, and the identity provider.", controlNetwork)
			case check == "no_public_ports" && publicPorts[item.Role] != "":
				fact.Passed, fact.Expected = false, true
				fact.Reason = fmt.Sprintf("Publishes %s, as %s must.", publicPorts[item.Role], roleNames[item.Role])
			case slices.Contains(c.weak, check):
				fact.Passed, fact.Reason = false, weaknesses[check]
			}
			if !fact.Passed && !fact.Expected {
				item.FindingCount++
			}
			item.Facts = append(item.Facts, fact)
		}
		list.Containers = append(list.Containers, item)
	}
	slices.SortFunc(list.Containers, func(a, b telemetry.ContainerHardening) int { return strings.Compare(a.ContainerName, b.ContainerName) })
	return list, nil
}
