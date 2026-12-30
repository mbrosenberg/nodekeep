// Package homenet knows which addresses count as home.
package homenet

import (
	"net/netip"
	"slices"
)

// Networks are the private ones, those of VPNs such as Tailscale, and the node itself.
var Networks = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7", "fe80::/10"}

// Contains reports whether an address is at home.
func Contains(address netip.Addr) bool {
	return slices.ContainsFunc(Networks, func(network string) bool { return netip.MustParsePrefix(network).Contains(address) })
}
