// Package homenet knows which addresses count as home.
package homenet

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Networks are the private ones, those of VPNs such as Tailscale, and the node itself.
var Networks = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7", "fe80::/10"}

// private are those that nobody has on the internet, and that a home can give to its devices.
var private = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}

// Contains reports whether an address is at home.
func Contains(address netip.Addr) bool {
	return ContainsAll(netip.PrefixFrom(address, address.BitLen()))
}

// ContainsAll reports whether all addresses of a network are at home.
func ContainsAll(network netip.Prefix) bool { return within(network, Networks) }

// Private reports whether all addresses of a network are private ones.
func Private(network netip.Prefix) bool { return within(network, private) }

// within reports whether one of some networks has all addresses of another one.
func within(network netip.Prefix, networks []string) bool {
	return slices.ContainsFunc(networks, func(name string) bool {
		outer := netip.MustParsePrefix(name)
		return outer.Bits() <= network.Bits() && outer.Contains(network.Addr())
	})
}

// In reports whether an address is in one of some networks.
func In(address netip.Addr, networks []netip.Prefix) bool {
	address = address.Unmap()
	return slices.ContainsFunc(networks, func(network netip.Prefix) bool { return network.Contains(address) })
}

// WithoutNode returns the networks from which devices of the home reach Traefik, but not the
// containers of this node, and not the node itself. containers are the networks of Docker, and local
// are the others that the node is in, each with the address that it has there.
//
// A program on the node can be a tunnel, whose visitors come from the internet. In a container, it
// has an address there, or that of the node if the container uses its network. Docker also lets
// everyone seem to come from its own network who has reached a port of the node through another
// container.
func WithoutNode(containers, local []netip.Prefix) []netip.Prefix {
	var networks, own []netip.Prefix
	for _, name := range Networks {
		// An address of its own link says nothing about where it comes from.
		if network := netip.MustParsePrefix(name); !network.Addr().IsLinkLocalUnicast() {
			networks = append(networks, network)
		}
	}
	networks = without(networks, containers)
	for _, network := range local {
		// The node can have moved to a home that has the same addresses as a network of Docker. It
		// finds the devices there, because their network is the smaller one.
		if slices.ContainsFunc(containers, func(other netip.Prefix) bool { return other.Overlaps(network) && other.Bits() <= network.Bits() }) {
			networks = append(networks, network.Masked())
		}
		// Nobody reaches Traefik over IPv6 with an address of their own.
		if network.Addr().Is4() {
			own = append(own, netip.PrefixFrom(network.Addr(), 32))
		}
	}
	return without(networks, own)
}

// without returns networks in smaller parts that leave some others out.
func without(networks, others []netip.Prefix) []netip.Prefix {
	var parts []netip.Prefix
	var split func(netip.Prefix)
	split = func(network netip.Prefix) {
		overlaps := false
		for _, other := range others {
			if other.Bits() <= network.Bits() && other.Overlaps(network) {
				return
			}
			overlaps = overlaps || other.Overlaps(network)
		}
		if !overlaps {
			parts = append(parts, network)
			return
		}
		lower, upper := halves(network)
		split(lower)
		split(upper)
	}
	for _, network := range networks {
		split(network)
	}
	return parts
}

// halves returns the two parts of a network.
func halves(network netip.Prefix) (lower, upper netip.Prefix) {
	bits := network.Bits()
	address := network.Addr().AsSlice()
	address[bits/8] |= 0x80 >> (bits % 8)
	other, _ := netip.AddrFromSlice(address)
	return netip.PrefixFrom(network.Addr(), bits+1), netip.PrefixFrom(other, bits+1)
}

// Own returns the public IPv6 networks that the node is in. A provider gives each home one,
// so that whoever has an address of it is at home too.
func Own() []string {
	var networks []string
	for _, prefix := range networksOf(func(device string) bool {
		return strings.HasPrefix(device, "docker") || strings.HasPrefix(device, "br-") || strings.HasPrefix(device, "veth")
	}) {
		if public(prefix) {
			networks = append(networks, prefix.Masked().String())
		}
	}
	slices.Sort(networks)
	return slices.Compact(networks)
}

// ofDocker matches the names that Docker chooses for its interfaces. The bridge of a home can
// have a name such as "br-lan".
var ofDocker = regexp.MustCompile(`^(docker.*|br-[0-9a-f]{12}|veth.*)$`)

// Local returns the networks that the node itself is in, with the address that it has there, but
// without those of Docker. bridges are the interfaces of its networks, which can have a name of their
// own.
func Local(bridges []string) []netip.Prefix {
	return networksOf(func(device string) bool { return ofDocker.MatchString(device) || slices.Contains(bridges, device) })
}

// Around returns the network in which the node has an address, or an invalid one.
func Around(address string, local []netip.Prefix) netip.Prefix {
	for _, network := range local {
		if network.Addr().String() == address {
			return network.Masked()
		}
	}
	return netip.Prefix{}
}

// Neighbours returns how many devices of a network the node has spoken to lately. root is in front of
// the file of the kernel, and empty except in tests. Nothing is there for IPv6.
func Neighbours(root string, network netip.Prefix) int {
	data, _ := os.ReadFile(filepath.Join(root, "/proc/net/arp"))
	devices := map[string]bool{}
	for line := range strings.Lines(string(data)) {
		// Such as "192.168.1.31 0x1 0x2 02:00:00:00:00:31 * eth0". One that has not answered has
		// 0x0 in the third place.
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[2] == "0x0" {
			continue
		}
		if address, err := netip.ParseAddr(fields[0]); err == nil && network.Contains(address) {
			devices[fields[3]] = true
		}
	}
	return len(devices)
}

// networksOf returns the networks of all interfaces that are not left out, with the address of each.
func networksOf(leaveOut func(device string) bool) []netip.Prefix {
	interfaces, _ := net.Interfaces()
	var networks []netip.Prefix
	for _, device := range interfaces {
		if leaveOut(device.Name) {
			continue
		}
		addresses, _ := device.Addrs()
		for _, address := range addresses {
			if prefix, err := netip.ParsePrefix(address.String()); err == nil {
				networks = append(networks, prefix)
			}
		}
	}
	return networks
}

// public reports whether an address is one that devices of a home share a public network
// with. The network of a home has 64 bits.
func public(prefix netip.Prefix) bool {
	address := prefix.Addr()
	return address.Is6() && !address.Is4In6() && address.IsGlobalUnicast() && !address.IsPrivate() && prefix.Bits() == 64
}
