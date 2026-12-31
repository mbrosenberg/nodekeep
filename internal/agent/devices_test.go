package agent

import (
	"net/netip"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
)

func TestOriginOf(t *testing.T) {
	home := homenet.WithoutContainers([]netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}, nil)
	for _, test := range []struct {
		address string
		tunnel  bool
		want    string
	}{
		{"192.168.1.7", false, fromHome},
		{"172.19.0.7", false, fromHome},
		{"100.64.0.7", false, fromVPN},
		{"fd7a:115c:a1e0::7", false, fromVPN},
		{"203.0.113.24", false, fromInternet},
		{"2001:db8::1", false, fromInternet},
		// The proxy of Cloudflare says that it is there, but its address is on the internet anyway.
		{"203.0.113.24", true, fromInternet},
		{"172.18.0.5", false, fromTunnel},
		{"::ffff:172.18.0.5", false, fromTunnel},
		{"192.168.1.7", true, fromTunnel},
		{"", false, ""},
		{"somewhere", true, ""},
	} {
		if got := originOf(test.address, test.tunnel, home); got != test.want {
			t.Errorf("originOf(%q, %v) = %q, want %q", test.address, test.tunnel, got, test.want)
		}
	}
}
