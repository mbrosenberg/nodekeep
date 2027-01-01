package homenet

import (
	"net/netip"
	"os"
	"path/filepath"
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

func TestAround(t *testing.T) {
	local := []netip.Prefix{netip.MustParsePrefix("10.8.0.2/24"), netip.MustParsePrefix("192.168.1.20/24")}
	if got := Around("192.168.1.20", local).String(); got != "192.168.1.0/24" {
		t.Errorf("network = %s", got)
	}
	if got := Around("192.168.1.21", local); got.IsValid() {
		t.Errorf("the node is in %s with an address that it does not have", got)
	}
}

func TestNeighbours(t *testing.T) {
	root, network := t.TempDir(), netip.MustParsePrefix("192.168.1.0/24")
	if got := Neighbours(root, network); got != 0 {
		t.Errorf("without the file, there are %d", got)
	}
	const table = `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.1      0x1         0x2         02:00:00:00:00:01     *        eth0
192.168.1.31     0x1         0x2         02:00:00:00:00:31     *        eth0
192.168.1.32     0x1         0x2         02:00:00:00:00:31     *        eth0
192.168.1.40     0x1         0x0         00:00:00:00:00:00     *        eth0
172.18.0.2       0x1         0x2         02:42:ac:12:00:02     *        br-0123456789ab
`
	if err := os.MkdirAll(filepath.Join(root, "proc/net"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "proc/net/arp"), []byte(table), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Neighbours(root, network); got != 2 {
		t.Errorf("there are %d devices, want the two that have answered", got)
	}
}
