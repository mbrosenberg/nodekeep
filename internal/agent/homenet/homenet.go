// Package homenet knows which addresses count as home.
package homenet

import (
	"net"
	"net/netip"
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

// WithoutContainers returns the networks from which devices of the home reach Traefik, but not the
// containers of this node. containers are the networks of Docker, and local are the others that
// the node is in.
//
// A container can be a tunnel, whose visitors come from the internet. Docker also lets everyone
// seem to come from its own network who has reached a port of the node through another container.
func WithoutContainers(containers, local []netip.Prefix) []string {
	networks := without(containers)
	for _, network := range local {
		// The node can have moved to a home that has the same addresses as a network of Docker. It
		// finds the devices there, because their network is the smaller one.
		if slices.ContainsFunc(containers, func(other netip.Prefix) bool { return other.Overlaps(network) && other.Bits() <= network.Bits() }) {
			networks = append(networks, network.String())
		}
	}
	return networks
}

// without returns the networks of a home in smaller parts that leave some others out. An address
// of its own link says nothing about where it comes from, so it is not in them either.
func without(others []netip.Prefix) []string {
	var parts []string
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
			parts = append(parts, network.String())
			return
		}
		lower, upper := halves(network)
		split(lower)
		split(upper)
	}
	for _, name := range Networks {
		if network := netip.MustParsePrefix(name); !network.Addr().IsLinkLocalUnicast() {
			split(network)
		}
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
			networks = append(networks, prefix.String())
		}
	}
	slices.Sort(networks)
	return slices.Compact(networks)
}

// ofDocker matches the names that Docker chooses for its interfaces. The bridge of a home can
// have a name such as "br-lan".
var ofDocker = regexp.MustCompile(`^(docker.*|br-[0-9a-f]{12}|veth.*)$`)

// Local returns the networks that the node itself is in, without those of Docker. bridges are the
// interfaces of its networks, which can have a name of their own.
func Local(bridges []string) []netip.Prefix {
	return networksOf(func(device string) bool { return ofDocker.MatchString(device) || slices.Contains(bridges, device) })
}

// networksOf returns the networks of all interfaces that are not left out.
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
				networks = append(networks, prefix.Masked())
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
