package firewall

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

func TestParseDestination(t *testing.T) {
	for text, want := range map[string]string{
		" API.example.com. ": "api.example.com", "*.example.com": "*.example.com", "nas": "nas", "_dns.example.com": "_dns.example.com",
		"192.168.1.9/24": "192.168.1.0/24", "203.0.113.7": "203.0.113.7", "2001:DB8::1": "2001:db8::1",
	} {
		if got, err := ParseDestination(text, "443", "tcp"); err != nil || got.To != want {
			t.Errorf("ParseDestination(%q) = %q, %v; want %q", text, got.To, err, want)
		}
	}
	for _, text := range []string{"", "*", "*.", "a.*.example.com", "https://example.com", "example.com:443", "1.2.3", "0.0.0.0/0", `a" } accept`, "-a.example.com", strings.Repeat("long.", 60) + "example.com"} {
		if got, err := ParseDestination(text, "", ""); err == nil {
			t.Errorf("ParseDestination(%q) = %q, want an error", text, got.To)
		}
	}
	if _, err := ParseDestination("example.com", "web", ""); err == nil {
		t.Error("ParseDestination() takes a port that is none")
	}
}

func TestCovers(t *testing.T) {
	address := netip.MustParseAddr("203.0.113.10")
	for _, test := range []struct {
		to, names string
		want      bool
	}{
		{"203.0.113.0/24", "", true}, {"203.0.113.10", "", true}, {"203.0.113.11", "", false},
		{"api.example.com", "api.example.com", true}, {"api.example.com", "", false}, {"example.com", "api.example.com", false},
		{"*.example.com", "a.b.example.com", true}, {"*.example.com", "example.com", false}, {"*.example.com", "badexample.com", false}, {"api.example.com", "edge.example.net api.example.com", true},
	} {
		destination := Destination{To: test.to, Ports: []Range{{443, 443}}, Protocol: "tcp"}
		if got := destination.Covers(strings.Fields(test.names), address, 443, "tcp"); got != test.want {
			t.Errorf("%s covers %q: %v", test.to, test.names, got)
		}
		if destination.Covers(strings.Fields(test.names), address, 80, "tcp") || destination.Covers(strings.Fields(test.names), address, 443, "udp") {
			t.Errorf("%s covers another port", test.to)
		}
	}
}

// addresses returns those that a test needs.
func addresses(texts ...string) []netip.Addr {
	var found []netip.Addr
	for _, text := range texts {
		found = append(found, netip.MustParseAddr(text))
	}
	return found
}

func TestOpen(t *testing.T) {
	kernel := &orders{}
	f := &Firewall{Runner: kernel}
	f.loaded(loadable{limits: Limits{Apps: map[string][]Destination{"photos": {{To: "*.example.com"}, {To: "203.0.113.7"}}, "wiki": {{To: "api.example.com"}}}}})
	open := func(name string, texts ...string) string {
		t.Helper()
		kernel.scripts = nil
		if err := f.Open(t.Context(), name, addresses(texts...)); err != nil {
			t.Fatal(err)
		}
		return strings.Join(kernel.scripts, "")
	}
	got := open("api.example.com", "203.0.113.10", "2001:db8::10")
	for _, want := range []string{setOf("*.example.com", false) + " { 203.0.113.10 }", setOf("api.example.com", false) + " { 203.0.113.10 }", setOf("api.example.com", true) + " { 2001:db8::10 }"} {
		if !strings.Contains(got, "add element inet nodekeep "+want) {
			t.Errorf("Open() does not open %s:\n%s", want, got)
		}
	}
	if got := open("api.example.com", "203.0.113.10"); got != "" {
		t.Errorf("what is open is opened again:\n%s", got)
	}
	if got := open("api.example.net", "203.0.113.10"); got != "" {
		t.Errorf("a name that no app may connect to is open:\n%s", got)
	}
	f.loaded(loadable{limits: Limits{Apps: map[string][]Destination{"wiki": {{To: "api.example.com"}}}}})
	if got := open("api.example.com", "203.0.113.10"); got == "" {
		t.Error("new rules know what was open before")
	}
}

// full is an nftables in which a set has no place until something in it is deleted.
type full struct {
	command.Runner
	set, deleted string
}

func (f *full) Output(_ context.Context, c command.Command) ([]byte, error) {
	switch {
	case slices.Contains(c.Args, "--json"):
		address, elements := netip.MustParseAddr("198.18.0.0"), []string{}
		for i := range maxAddresses {
			elements = append(elements, fmt.Sprintf(`{"elem": {"val": %q, "timeout": 172800, "expires": %d}}`, address, maxAddresses-i))
			address = address.Next()
		}
		return fmt.Appendf(nil, `{"nftables": [{"set": {"name": "home4", "elem": [{"prefix": {"addr": "10.0.0.0", "len": 8}}]}}, {"set": {"name": %q, "elem": [%s]}}]}`, f.set, strings.Join(elements, ",")), nil
	case strings.HasPrefix(c.Stdin, "delete element"):
		f.deleted = c.Stdin
	case f.deleted == "":
		return nil, errors.New("too many open files in system")
	}
	return nil, nil
}

func TestOpenInFullSet(t *testing.T) {
	kernel := &full{set: setOf("*.example.com", false)}
	f := &Firewall{Runner: kernel}
	f.loaded(loadable{limits: Limits{Apps: map[string][]Destination{"photos": {{To: "*.example.com"}}}}})
	if err := f.Open(t.Context(), "api.example.com", addresses("203.0.113.10")); err != nil {
		t.Fatal(err)
	}
	// Those that end first are the last ones here.
	if strings.Count(kernel.deleted, "\n") != maxAddresses/4 || !strings.HasPrefix(kernel.deleted, "delete element inet nodekeep "+kernel.set+" { 198.18.31.255 }\n") || strings.Contains(kernel.deleted, " 198.18.0.0 ") {
		t.Errorf("deleted are %d addresses, first %.100q", strings.Count(kernel.deleted, "\n"), kernel.deleted)
	}
}

func TestLeftovers(t *testing.T) {
	var objects []object
	for _, name := range []string{"chain input", "chain out_photos", "set home4", "set name4_1", "map members4", "counter rule_web", "counter rule_old"} {
		kind, name, _ := strings.Cut(name, " ")
		var item object
		*map[string]*string{"chain": &item.Chain.Name, "set": &item.Set.Name, "map": &item.Map.Name, "counter": &item.Counter.Name}[kind] = name
		objects = append(objects, item)
	}
	want := "delete map inet nodekeep members4\ndelete chain inet nodekeep out_photos\ndelete set inet nodekeep name4_1\ndelete counter inet nodekeep rule_old\n"
	if got := leftovers(script(needed, bridges{}, nil, Limits{}, ""), objects); got != want {
		t.Errorf("leftovers() =\n%s\nwant\n%s", got, want)
	}
}

// TestMain lets the program of the tests be a server or a client in a network of its own.
func TestMain(m *testing.M) {
	if len(os.Args) < 3 || os.Args[1] != "as" {
		os.Exit(m.Run())
	}
	role, args := os.Args[2], os.Args[3:]
	switch role {
	case "server": // of tcp or udp
		listeners := map[bool]func(string){true: serveTCP, false: serveUDP}
		for _, address := range args {
			protocol, address, _ := strings.Cut(address, "/")
			go listeners[protocol == "tcp"](address)
		}
		select {}
	case "client": // which says what an address answers
		conn, err := net.DialTimeout(args[0], args[1], time.Second)
		if err == nil {
			_, err = ask(conn)
		}
		var slow net.Error
		switch {
		case err == nil:
			fmt.Println("open")
		case errors.As(err, &slow) && slow.Timeout():
			fmt.Println("silent")
		default:
			fmt.Println("refused")
		}
	case "holder": // which says when a connection ends
		conn, err := net.Dial("tcp", args[0])
		for err == nil {
			time.Sleep(50 * time.Millisecond)
			_, err = ask(conn)
		}
		fmt.Println("ended")
	case "liar": // which says what an address answers after a packet that seems to come from there
		from, own := netip.MustParseAddrPort(args[0]), netip.MustParseAddrPort(args[1])
		if err := lie(args[2], from, own); err != nil {
			panic(err)
		}
		time.Sleep(100 * time.Millisecond)
		conn, err := net.DialUDP("udp", net.UDPAddrFromAddrPort(own), net.UDPAddrFromAddrPort(from))
		if err == nil {
			_, err = ask(conn)
		}
		if err == nil {
			fmt.Println("open")
		} else {
			fmt.Println("closed")
		}
	}
}

// lie sends a packet to the node that seems to come from somebody else, and goes to the
// container itself. The kernel then knows a connection that the other one has begun.
func lie(mac string, from, own netip.AddrPort) error {
	device, err := net.InterfaceByName("eth0")
	if err != nil {
		return err
	}
	node, err := net.ParseMAC(mac)
	if err != nil {
		return err
	}
	packet := []byte{0x45, 0, 0, 29, 0, 1, 0, 0, 64, 17, 0, 0}
	packet = append(append(packet, from.Addr().AsSlice()...), own.Addr().AsSlice()...)
	var sum uint32
	for i := 0; i < len(packet); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(packet[i:]))
	}
	binary.BigEndian.PutUint16(packet[10:], ^uint16(sum+sum>>16))
	packet = binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(packet, from.Port()), own.Port())
	packet = append(packet, 0, 9, 0, 0, 'x') // The length, no checksum, and one byte
	socket, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	defer unix.Close(socket)
	to := &unix.SockaddrLinklayer{Protocol: 0x0008, Ifindex: device.Index, Halen: 6} // IPv4, in the order of the network
	copy(to.Addr[:], node)
	return unix.Sendto(socket, packet, 0, to)
}

func ask(conn net.Conn) (string, error) {
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := conn.Write([]byte("hello\n")); err != nil {
		return "", err
	}
	return bufio.NewReader(conn).ReadString('\n')
}

func serveTCP(address string) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		panic(err)
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			panic(err)
		}
		go io.Copy(conn, conn)
	}
}

func serveUDP(address string) {
	conn, err := net.ListenPacket("udp", address)
	if err != nil {
		panic(err)
	}
	buffer := make([]byte, 1500)
	for {
		if n, from, err := conn.ReadFrom(buffer); err == nil {
			_, _ = conn.WriteTo(buffer[:n], from)
		}
	}
}

// cable builds the network of a test: a router with two addresses of the internet, the node,
// and containers in four networks of Docker.
const cable = `
mount -t tmpfs none /run && mkdir -p /run/netns
ip link set lo up
echo 1 >/proc/sys/net/ipv4/ip_forward
echo 2 >/proc/sys/net/ipv4/conf/all/rp_filter # As Debian has it
six() { false; }
if [ -d /proc/sys/net/ipv6 ]; then
  echo 1 >/proc/sys/net/ipv6/conf/all/forwarding
  six() { true; }
fi
join() { # a namespace, its interface, and the addresses of both ends
  ip netns add "$1"
  ip link add "$2" type veth peer name eth0 netns "$1"
  ip -n "$1" link set lo up
  ip -n "$1" link set eth0 up
}
join world lan
ip link set lan up
ip address add 192.168.1.5/24 dev lan
ip -n world address add 192.168.1.1/24 dev eth0
ip -n world address add 203.0.113.10/32 dev lo
ip -n world address add 203.0.113.66/32 dev lo
ip -n world route add 172.16.0.0/12 via 192.168.1.5
ip route add default via 192.168.1.1
if six; then
  ip address add 2001:db8:1::5/64 dev lan nodad
  ip -n world address add 2001:db8:1::1/64 dev eth0 nodad
  ip -n world address add 2001:db8:2::10/128 dev lo
  ip -n world address add 2001:db8:2::66/128 dev lo
  ip -n world route add fd00::/8 via 2001:db8:1::5
  ip -6 route add default via 2001:db8:1::1
fi
container() { # its name, its bridge, the number of the network, and its own
  if ! ip link show "$2" >/dev/null 2>&1; then
    ip link add "$2" type bridge
    ip link set "$2" address "02:42:ac:14:0$3:01" up
    ip address add "172.20.$3.1/24" dev "$2"
    if six; then ip address add "fd00:$3::1/64" dev "$2" nodad; fi
  fi
  join "$1" "v$1"
  ip -n "$1" link set eth0 address "02:42:ac:14:0$3:0$4"
  ip link set "v$1" master "$2" up
  ip -n "$1" address add "172.20.$3.$4/24" dev eth0
  ip -n "$1" route add default via "172.20.$3.1"
  if six; then
    ip -n "$1" address add "fd00:$3::$4/64" dev eth0 nodad
    ip -n "$1" -6 route add default via "fd00:$3::1"
  fi
}
ip link add docker0 type bridge
ip address add 172.17.0.1/16 dev docker0
ip link set docker0 up
container photos br-aaaaaaaaaaaa 1 2
container database br-aaaaaaaaaaaa 1 3
container wiki br-bbbbbbbbbbbb 2 2
container notes br-cccccccccccc 3 2
container guest br-cccccccccccc 3 3
container new br-dddddddddddd 4 2
ip netns exec world "$program" as server tcp/:443 tcp/:80 tcp/:53 udp/:53 udp/:443 &
ip netns exec world "$program" as server tcp/:9000 udp/203.0.113.66:4444 &
ip netns exec database "$program" as server tcp/:5432 udp/:53 &
"$program" as server tcp/:443 tcp/:8123 tcp/:8124 tcp/:5380 udp/:5380 tcp/172.17.0.1:5587 tcp/172.17.0.1:5588 &
sleep 0.5
try() { # what a container gets from an address
  case $3 in [*) six || return 0 ;; esac
  echo "$1 $2 $3 $(ip netns exec "$1" "$program" as client "$2" "$3")"
}
`

// TestPackets sends packets through the rules, if this user may have networks.
func TestPackets(t *testing.T) {
	enter := []string{"--net", "--mount"}
	if os.Geteuid() != 0 {
		enter = append(enter, "--user", "--map-root-user")
	}
	dir := t.TempDir()
	run := func(script string) (string, error) {
		cmd := exec.Command("unshare", append(enter, "--pid", "--fork", "--kill-child", "sh", "-euc", script)...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "program="+os.Args[0])
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	if output, err := run("mount -t tmpfs none /run && mkdir /run/netns && ip netns add test && nft list tables"); err != nil {
		t.Skipf("no network for a test: %s", output)
	}
	limits := Limits{Node: "192.168.1.5", Port: 5380, Relay: netip.MustParseAddrPort("172.17.0.1:5587"), Networks: []Network{
		{Interface: "docker0"}, {Interface: "br-aaaaaaaaaaaa", App: "photos-2"}, {Interface: "br-bbbbbbbbbbbb"},
		{Interface: "br-cccccccccccc", App: "notes", Shared: true, Members: []Member{
			{MAC: "02:42:ac:14:03:02", Address: netip.MustParseAddr("172.20.3.2"), App: "notes"}, {MAC: "02:42:ac:14:03:03", Address: netip.MustParseAddr("172.20.3.3")},
			{MAC: "02:42:ac:14:03:02", Address: netip.MustParseAddr("fd00:3::2"), App: "notes"}, {MAC: "02:42:ac:14:03:03", Address: netip.MustParseAddr("fd00:3::3")},
		}},
	}, Apps: map[string][]Destination{"notes": {}, "photos-2": {{To: "*.example.com", Ports: []Range{{443, 443}}, Protocol: "tcp"}, {To: "192.168.1.1", Ports: []Range{{80, 80}}}, {To: "2001:db8:2::66"}}}}
	rules := []Rule{{ID: "web", Ports: []Range{{443, 443}}, Protocol: "tcp", Source: Home, Inside: true}, {ID: "home", Ports: []Range{{8123, 8123}}, Source: Containers},
		{ID: "visits", Ports: []Range{{8124, 8124}}, Protocol: "tcp", Source: Containers, From: []netip.Addr{netip.MustParseAddr("172.20.2.2")}}}
	limited := script(rules, bridges{}, nil, limits, "")
	for name, content := range map[string]string{
		"free": script(rules, bridges{}, nil, Limits{}, ""), "boot": limited, "members": limits.members(),
		"open": openScript([]opened{{setOf("*.example.com", false), netip.MustParseAddr("203.0.113.10")}, {setOf("*.example.com", true), netip.MustParseAddr("2001:db8:2::10")}}),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	output, err := run(cable + `
nft add table inet docker # It lets the kernel know connections, as Docker does.
nft "add chain inet docker passing { type filter hook forward priority 0; }"
nft add rule inet docker passing ct state established accept
ip netns exec wiki "$program" as holder 203.0.113.66:9000 >kept &
sleep 0.2
nft --file free
ip netns exec photos "$program" as holder 203.0.113.66:443 >held &
try photos tcp 203.0.113.66:443
try photos tcp 192.168.1.5:8123
try photos tcp 192.168.1.5:8124
try wiki tcp 192.168.1.5:8124
sleep 0.2

echo "- The node starts with a limit."
nft --file boot
for app in photos notes guest; do try $app tcp 203.0.113.10:443; done

echo "- The agent runs."
nft --file boot
nft --file members
try photos tcp 203.0.113.10:443
nft --file open
try photos tcp 203.0.113.10:443
try photos udp 203.0.113.10:443
try photos tcp 203.0.113.10:80
try photos tcp 203.0.113.66:443
try photos tcp [2001:db8:2::10]:443
try photos tcp [2001:db8:2::66]:80
try photos tcp 192.168.1.1:80
try photos tcp 192.168.1.1:443
echo "- What Nodekeep has for each app"
try photos tcp 172.20.1.3:5432
try photos udp 172.20.1.3:53
try photos tcp 192.168.1.5:443
try photos udp 203.0.113.66:53
try photos tcp 203.0.113.66:53
try photos udp [2001:db8:2::66]:53
echo "- The node itself"
try photos tcp 192.168.1.5:8123
try photos udp 172.20.1.1:5380
try wiki tcp 192.168.1.5:8123
echo "- The relay for emails"
for app in photos notes wiki world; do try $app tcp 172.17.0.1:5587; done
try photos tcp 172.17.0.1:5588
echo "- A network of several apps"
try notes tcp 203.0.113.10:443
try notes tcp 192.168.1.5:443
try notes tcp 172.20.3.3:443
try guest tcp 203.0.113.10:443
try guest tcp [2001:db8:2::10]:443
try guest tcp 203.0.113.66:53
try notes udp 203.0.113.66:53
echo "- Others"
try wiki tcp 203.0.113.66:443
try new tcp 203.0.113.10:443
echo "- A connection that seems to come from outside does not help."
echo "photos $(ip netns exec photos "$program" as liar 203.0.113.66:4444 172.20.1.2:5000 02:42:ac:14:01:01)"
echo "- Another address does not help."
ip -n photos address add 172.20.2.9/24 dev eth0
ip -n photos route replace default via 172.20.1.1 src 172.20.2.9
try photos tcp 203.0.113.66:443 | sed s/silent/refused/ # The refusal goes to the wrong network.
ip -n guest link set eth0 down
ip -n notes address flush dev eth0
ip -n notes address add 172.20.3.3/24 dev eth0
ip -n notes route add default via 172.20.3.1
try notes tcp 203.0.113.10:443
echo "- held: $(cat held)"
nft --json list sets table inet nodekeep >sets
nft --json --terse list table inet nodekeep >table
`)
	want := `photos tcp 203.0.113.66:443 open
photos tcp 192.168.1.5:8123 open
photos tcp 192.168.1.5:8124 silent
wiki tcp 192.168.1.5:8124 open
- The node starts with a limit.
photos tcp 203.0.113.10:443 refused
notes tcp 203.0.113.10:443 silent
guest tcp 203.0.113.10:443 silent
- The agent runs.
photos tcp 203.0.113.10:443 refused
photos tcp 203.0.113.10:443 open
photos udp 203.0.113.10:443 refused
photos tcp 203.0.113.10:80 refused
photos tcp 203.0.113.66:443 refused
photos tcp [2001:db8:2::10]:443 open
photos tcp [2001:db8:2::66]:80 open
photos tcp 192.168.1.1:80 open
photos tcp 192.168.1.1:443 refused
- What Nodekeep has for each app
photos tcp 172.20.1.3:5432 open
photos udp 172.20.1.3:53 open
photos tcp 192.168.1.5:443 open
photos udp 203.0.113.66:53 open
photos tcp 203.0.113.66:53 open
photos udp [2001:db8:2::66]:53 open
- The node itself
photos tcp 192.168.1.5:8123 refused
photos udp 172.20.1.1:5380 refused
wiki tcp 192.168.1.5:8123 open
- The relay for emails
photos tcp 172.17.0.1:5587 open
notes tcp 172.17.0.1:5587 open
wiki tcp 172.17.0.1:5587 open
world tcp 172.17.0.1:5587 silent
photos tcp 172.17.0.1:5588 refused
- A network of several apps
notes tcp 203.0.113.10:443 refused
notes tcp 192.168.1.5:443 open
notes tcp 172.20.3.3:443 refused
guest tcp 203.0.113.10:443 open
guest tcp [2001:db8:2::10]:443 open
guest tcp 203.0.113.66:53 open
notes udp 203.0.113.66:53 open
- Others
wiki tcp 203.0.113.66:443 open
new tcp 203.0.113.10:443 silent
- A connection that seems to come from outside does not help.
photos closed
- Another address does not help.
photos tcp 203.0.113.66:443 refused
notes tcp 203.0.113.10:443 silent
- held: ended
`
	_, err2 := os.Stat("/proc/sys/net/ipv6")
	six := err2 == nil
	if !six {
		want = regexp.MustCompile(`(?m)^.*\[.*\n`).ReplaceAllString(want, "")
	}
	if err != nil || output != want {
		t.Fatalf("%v\n%s", err, output)
	}

	sets, _ := os.ReadFile(filepath.Join(dir, "sets"))
	connections, err := (&Firewall{Runner: &node{table: string(sets)}}).Connections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for connection, times := range map[Connection]uint64{
		{"br-aaaaaaaaaaaa", netip.MustParseAddr("172.20.1.2"), netip.MustParseAddr("203.0.113.10"), "tcp", 443, false}:  1,
		{"br-aaaaaaaaaaaa", netip.MustParseAddr("172.20.1.2"), netip.MustParseAddr("203.0.113.10"), "tcp", 443, true}:   2,
		{"br-aaaaaaaaaaaa", netip.MustParseAddr("fd00:1::2"), netip.MustParseAddr("2001:db8:2::66"), "tcp", 80, false}:  1,
		{"br-bbbbbbbbbbbb", netip.MustParseAddr("172.20.2.2"), netip.MustParseAddr("192.168.1.5"), "tcp", 8123, false}:  1,
		{"br-bbbbbbbbbbbb", netip.MustParseAddr("172.20.2.2"), netip.MustParseAddr("203.0.113.66"), "tcp", 9000, false}: 0, // It was open before.
		{"br-cccccccccccc", netip.MustParseAddr("172.20.3.3"), netip.MustParseAddr("203.0.113.66"), "tcp", 53, false}:   1, // It has no limit, so it asks whom it wants.
	} {
		if !six && connection.Source.Is6() {
			continue
		}
		if got, ok := connections[connection]; !ok || got.Times != times || time.Since(got.Last) > time.Minute {
			t.Errorf("%+v: %+v, want %d", connection, got, times)
		}
	}
	for connection := range connections {
		if connection.Port == 53 && connection.Source != netip.MustParseAddr("172.20.3.3") || connection.Address == netip.MustParseAddr("192.168.1.5") && connection.Port == 443 || connection.Address == netip.MustParseAddr("172.20.1.3") {
			t.Errorf("a connection that every app needs is there: %+v", connection)
		}
	}

	// Without limits, nothing of them stays.
	table, _ := os.ReadFile(filepath.Join(dir, "table"))
	kernel := &node{root: dir, table: string(table)}
	f := &Firewall{File: filepath.Join(dir, "firewall.nft"), Runner: kernel, Root: dir}
	if err := f.Hold(t.Context(), rules); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "after"), []byte(kernel.loaded), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err = run("nft --file boot; nft --file open; nft --file after; nft --file free; nft list table inet nodekeep >left; nft --file free; nft list table inet nodekeep >fresh")
	left, _ := os.ReadFile(filepath.Join(dir, "left"))
	if err != nil || slices.ContainsFunc([]string{"out_", "members", "closed", "name4", "redirect"}, func(word string) bool { return strings.Contains(string(left), word) }) {
		t.Errorf("%v\n%s\n%s", err, output, left)
	}
}
