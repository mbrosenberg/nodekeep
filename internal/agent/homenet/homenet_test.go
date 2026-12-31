package homenet

import (
	"net/netip"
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
