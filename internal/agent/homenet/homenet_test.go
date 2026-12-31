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

func TestWithoutContainers(t *testing.T) {
	if got := WithoutContainers(nil, nil); slices.Contains(got, "fe80::/10") || !slices.Contains(got, "172.16.0.0/12") || !slices.Contains(got, "fc00::/7") {
		t.Errorf("without any = %v", got)
	}
	parts := WithoutContainers([]netip.Prefix{
		netip.MustParsePrefix("172.18.0.0/16"), netip.MustParsePrefix("172.18.4.0/24"), netip.MustParsePrefix("192.168.144.0/20"),
		netip.MustParsePrefix("fd12:3456:789a::/64"), netip.MustParsePrefix("8.8.8.0/24"),
	}, []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24"), netip.MustParsePrefix("172.18.77.0/24"), netip.MustParsePrefix("172.0.0.0/8")})
	for address, want := range map[string]bool{
		"172.18.0.1": false, "172.18.4.9": false, "172.18.255.255": false, "172.18.77.5": true, "172.17.255.255": true, "172.19.0.0": true, "172.31.1.1": true, "172.32.0.1": false,
		"192.168.144.1": false, "192.168.159.255": false, "192.168.143.255": true, "192.168.160.0": true, "192.168.1.7": true,
		"10.1.2.3": true, "100.64.0.7": true, "127.0.0.1": true, "8.8.8.8": false,
		"fd12:3456:789a::5": false, "fd12:3456:789a:1::5": true, "fe80::1": false,
	} {
		inside := slices.ContainsFunc(parts, func(part string) bool { return netip.MustParsePrefix(part).Contains(netip.MustParseAddr(address)) })
		if inside != want {
			t.Errorf("%s is in %v: %v", address, parts, inside)
		}
	}
	if len(parts) > 100 {
		t.Errorf("there are %d parts", len(parts))
	}
	// Somebody can give Docker a whole range, or even more than that.
	if got := WithoutContainers([]netip.Prefix{netip.MustParsePrefix("172.0.0.0/8")}, nil); slices.Contains(got, "172.16.0.0/12") {
		t.Errorf("WithoutContainers(172.0.0.0/8) = %v", got)
	}
}
