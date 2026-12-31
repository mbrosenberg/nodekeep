package docker

import (
	"slices"
	"strconv"
	"strings"
)

// Check is one of the limits that keep a container away from the node.
type Check struct {
	// Good says what holds if the container has passed, and Bad what is wrong otherwise.
	Good, Bad string
	Passed    bool
	// Power tells that a container without this limit can harm the node or other
	// containers. The others only make it harder for someone who has broken in.
	Power bool
}

// harmless are the capabilities that give no power over the node.
var harmless = []string{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD", "NET_BIND_SERVICE", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}

// OpenPorts returns the ports of the node, such as "8443/tcp", that lead to the container
// from other devices. It is "random/tcp" if Docker chooses the port.
func (c Confinement) OpenPorts() []string {
	var ports []string
	for _, port := range c.Published {
		if isOpen(port.HostIP) {
			number := "random"
			if port.HostPort > 0 {
				number = strconv.Itoa(int(port.HostPort))
			}
			ports = append(ports, number+"/"+port.Protocol)
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

// isOpen reports whether other devices reach a port on an address of the node.
func isOpen(address string) bool {
	return !strings.HasPrefix(address, "127.") && address != "::1"
}

// Root reports whether the container runs as root.
func (c Confinement) Root() bool {
	user, _, _ := strings.Cut(c.User, ":")
	return user == "" || user == "root" || user == "0"
}

// Powers returns what gives a container power over the node or other containers, in words.
func (c Confinement) Powers() []string {
	var powers []string
	for _, check := range c.Checks() {
		if check.Power && !check.Passed {
			powers = append(powers, check.Bad)
		}
	}
	return powers
}

// Checks judges how a container is confined.
func (c Confinement) Checks() []Check {
	user, _, _ := strings.Cut(c.User, ":")
	powers := slices.DeleteFunc(slices.Clone(c.CapAdd), func(name string) bool { return slices.Contains(harmless, name) })
	ports := c.OpenPorts()
	return []Check{
		{"Has no control over the node", "Is privileged, so it can control the node", !c.Privileged, true},
		{"Has no access to Docker", "Has access to Docker, so it can control the node", !c.DockerSocket, true},
		{"Has no special rights", "Has more rights than usual: " + strings.Join(powers, ", "), len(powers) == 0, true},
		{"Is separated from the programs of the node", "Is not separated from the programs of the node", !c.HostProcesses, true},
		{"Uses no devices of the node", "Uses devices of the node", !c.Devices, true},
		{"Keeps the protection that Docker gives to each container", "Switches off or replaces a protection that Docker gives to each container, so it can get control over the node", !c.Unconfined, true},
		{"Has a network of its own", "Uses the network of the node itself", c.NetworkMode != "host", true},
		{"Opens no port of the node", "Opens the port " + strings.Join(ports, ", ") + " of the node, past Traefik and the sign-in", len(ports) == 0, true},
		{"Has a memory limit", "Has no memory limit, so it can take the memory of all others", c.MemoryLimited, true},
		{"Runs as user " + user + ", not as root", "Runs as root inside the container", !c.Root(), false},
		{"Has only the rights that it needs", "Keeps the usual rights of Linux, although it may not need them", slices.Contains(c.CapDrop, "ALL"), false},
		{"Cannot get more rights", "Its programs can get more rights", c.NoNewPrivileges, false},
		{"Cannot change its own files", "Can change its own files", c.ReadonlyRootfs, false},
	}
}
