// Package homenet knows which addresses count as home.
package homenet

import (
	"net"
	"net/netip"
	"slices"
	"strings"
)

// Networks are the private ones, those of VPNs such as Tailscale, and the node itself.
var Networks = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7", "fe80::/10"}

// Contains reports whether an address is at home.
func Contains(address netip.Addr) bool {
	return ContainsAll(netip.PrefixFrom(address, address.BitLen()))
}

// ContainsAll reports whether all addresses of a network are at home.
func ContainsAll(network netip.Prefix) bool {
	return slices.ContainsFunc(Networks, func(name string) bool {
		home := netip.MustParsePrefix(name)
		return home.Bits() <= network.Bits() && home.Contains(network.Addr())
	})
}

// Own returns the public IPv6 networks that the node is in. A provider gives each home one,
// so that whoever has an address of it is at home too.
func Own() []string {
	interfaces, _ := net.Interfaces()
	var networks []string
	for _, device := range interfaces {
		if strings.HasPrefix(device.Name, "docker") || strings.HasPrefix(device.Name, "br-") || strings.HasPrefix(device.Name, "veth") {
			continue
		}
		addresses, _ := device.Addrs()
		for _, address := range addresses {
			if prefix, err := netip.ParsePrefix(address.String()); err == nil && public(prefix) {
				networks = append(networks, prefix.Masked().String())
			}
		}
	}
	slices.Sort(networks)
	return slices.Compact(networks)
}

// public reports whether an address is one that devices of a home share a public network
// with. The network of a home has 64 bits.
func public(prefix netip.Prefix) bool {
	address := prefix.Addr()
	return address.Is6() && !address.Is4In6() && address.IsGlobalUnicast() && !address.IsPrivate() && prefix.Bits() == 64
}
