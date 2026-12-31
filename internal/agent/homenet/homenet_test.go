package homenet

import (
	"net/netip"
	"slices"
	"testing"
)

func TestPublic(t *testing.T) {
	for network, want := range map[string]bool{
		"2001:db8:1:2::7/64": true, "2001:db8::7/128": false, "fd00::7/64": false, "fe80::1/64": false, "::1/128": false, "203.0.113.7/24": false,
	} {
		if got := public(netip.MustParsePrefix(network)); got != want {
			t.Errorf("public(%s) = %v", network, got)
		}
	}
}

func TestContains(t *testing.T) {
	for address, want := range map[string]bool{"192.168.1.7": true, "100.100.1.1": true, "fe80::1": true, "203.0.113.7": false, "2001:db8::1": false} {
		if got := Contains(netip.MustParseAddr(address)); got != want {
			t.Errorf("Contains(%s) = %v", address, got)
		}
	}
}

func TestPrivate(t *testing.T) {
	for network, want := range map[string]bool{
		"172.28.0.0/24": true, "10.0.0.0/8": true, "fd00:1::/64": true, "100.64.0.0/24": false, "10.0.0.0/7": false, "0.0.0.0/0": false, "fe80::/64": false, "::ffff:10.0.0.0/120": false,
	} {
		if got := Private(netip.MustParsePrefix(network)); got != want {
			t.Errorf("Private(%s) = %v", network, got)
		}
	}
}

func TestInterfacesOfDocker(t *testing.T) {
	for device, want := range map[string]bool{"docker0": true, "br-0123456789ab": true, "veth12ab34": true, "br-lan": false, "eth0": false, "wg0": false, "br-0123456789abc": false} {
		if got := ofDocker.MatchString(device); got != want {
			t.Errorf("%s belongs to Docker: %v", device, got)
		}
	}
}

func TestWithoutNode(t *testing.T) {
	prefixes := func(names ...string) (prefixes []netip.Prefix) {
		for _, name := range names {
			prefixes = append(prefixes, netip.MustParsePrefix(name))
		}
		return prefixes
	}
	if got := WithoutNode(nil, nil); slices.ContainsFunc(got, func(p netip.Prefix) bool { return p.Addr().IsLinkLocalUnicast() }) || !slices.Contains(got, netip.MustParsePrefix("172.16.0.0/12")) || !slices.Contains(got, netip.MustParsePrefix("fc00::/7")) {
		t.Errorf("without any = %v", got)
	}
	parts := WithoutNode(prefixes("172.18.0.0/16", "172.18.4.0/24", "192.168.144.0/20", "fd12:3456:789a::/64", "8.8.8.0/24"),
		prefixes("127.0.0.1/8", "192.168.1.10/24", "172.18.77.1/24", "172.0.0.5/8", "100.64.0.1/32", "fd00:1::10/64"))
	for address, want := range map[string]bool{
		"172.18.0.1": false, "172.18.4.9": false, "172.18.255.255": false, "172.18.77.5": true, "172.17.255.255": true, "172.19.0.0": true, "172.31.1.1": true, "172.32.0.1": false,
		"192.168.144.1": false, "192.168.159.255": false, "192.168.143.255": true, "192.168.160.0": true, "192.168.1.7": true, "::ffff:192.168.1.7": true, "::ffff:172.18.0.1": false,
		"10.1.2.3": true, "100.64.0.7": true, "8.8.8.8": false,
		// Those of the node itself, where a tunnel can run too.
		"127.0.0.1": false, "192.168.1.10": false, "192.168.1.9": true, "192.168.1.11": true, "172.18.77.1": false, "172.18.77.2": true, "100.64.0.1": false,
		"fd12:3456:789a::5": false, "fd12:3456:789a:1::5": true, "fe80::1": false,
	} {
		if got := In(netip.MustParseAddr(address), parts); got != want {
			t.Errorf("%s is in %v: %v", address, parts, got)
		}
	}
	if len(parts) > 200 {
		t.Errorf("there are %d parts", len(parts))
	}
	// Somebody can give Docker a whole range, or even more than that.
	if got := WithoutNode(prefixes("172.0.0.0/8"), nil); In(netip.MustParseAddr("172.16.0.1"), got) {
		t.Errorf("WithoutNode(172.0.0.0/8) = %v", got)
	}
}
