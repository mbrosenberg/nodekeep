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
