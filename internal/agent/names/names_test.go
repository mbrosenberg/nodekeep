package names

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func question(name string, id uint16) []byte {
	return build(dnsmessage.Header{ID: id, RecursionDesired: true}, dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET})
}

// reply answers a question with addresses, behind an alias as many services have one.
func reply(asked []byte, addresses ...string) []byte {
	header, question, _, _ := read(asked)
	message := dnsmessage.Message{Header: dnsmessage.Header{ID: header.ID, Response: true}, Questions: []dnsmessage.Question{question}}
	alias := dnsmessage.MustNewName("edge.example.net.")
	message.Answers = append(message.Answers, dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET}, Body: &dnsmessage.CNAMEResource{CNAME: alias}})
	for _, text := range addresses {
		address := netip.MustParseAddr(text)
		var body dnsmessage.ResourceBody = &dnsmessage.AAAAResource{AAAA: address.As16()}
		if address.Is4() {
			body = &dnsmessage.AResource{A: address.As4()}
		}
		message.Answers = append(message.Answers, dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: alias, Class: dnsmessage.ClassINET, TTL: 60}, Body: body})
	}
	data, err := message.Pack()
	if err != nil {
		panic(err)
	}
	return data
}

// upstream is a DNS server that knows a few names.
func upstream(t *testing.T) (port string) {
	t.Helper()
	var conn net.PacketConn
	var listener net.Listener
	var err error
	for range 10 { // Another program can have the port for TCP.
		if conn, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		if listener, err = net.Listen("tcp4", conn.LocalAddr().String()); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	var many []string
	for i := range 60 {
		many = append(many, fmt.Sprintf("203.0.113.%d", i+1))
	}
	go func() {
		buffer := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFrom(buffer)
			if err != nil {
				return
			}
			asked := buffer[:n]
			var answers [][]byte
			switch _, question, _, _ := read(asked); nameOf(question) {
			case "api.example.com":
				// Whoever guesses the number of a question, or asks something else, is not heard.
				wrong := reply(asked, "198.51.100.7")
				wrong[0]++
				answers = [][]byte{wrong, reply(append(slices.Clone(asked[:2]), questionOf("other.example.com.")...), "198.51.100.7"), reply(asked, "203.0.113.10", "2001:db8::10", "127.0.0.1", "0.0.0.0", "169.254.1.1")}
			case "many.example.com":
				header, question, _, _ := read(asked)
				header.Response, header.Truncated = true, true
				answers = [][]byte{build(header, question)}
			case "none.example.com":
				header, question, _, _ := read(asked)
				header.Response, header.RCode = true, dnsmessage.RCodeNameError
				answers = [][]byte{build(header, question)}
			}
			for _, answer := range answers {
				_, _ = conn.WriteTo(answer, from)
			}
		}
	}()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if asked, err := readLong(conn); err == nil {
				_ = writeLong(conn, reply(asked, many...))
			}
			conn.Close()
		}
	}()
	_, port, _ = net.SplitHostPort(conn.LocalAddr().String())
	return port
}

func questionOf(name string) []byte { return question(name, 0)[2:] }

func TestAnswer(t *testing.T) {
	config := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(config, []byte("# comment\nsearch example.test\nnameserver 127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opened := map[string][]netip.Addr{}
	n := &Names{Config: config, port: upstream(t), Open: func(_ context.Context, name string, addresses []netip.Addr) error {
		opened[name] = addresses
		return nil
	}}
	header, _, addresses, err := read(n.answer(t.Context(), "br-aaaaaaaaaaaa", question("API.example.com.", 7)))
	want := []netip.Addr{netip.MustParseAddr("203.0.113.10"), netip.MustParseAddr("2001:db8::10")}
	if err != nil || header.ID != 7 || !slices.Equal(addresses, want) || !slices.Equal(opened["api.example.com"], want) {
		t.Errorf("answer = %+v, %v, %v; open are %v", header, addresses, err, opened)
	}
	if got, others := n.Of("br-aaaaaaaaaaaa", want[0]), n.Of("br-bbbbbbbbbbbb", want[0]); !slices.Equal(got, []string{"api.example.com"}) || len(others) != 0 {
		t.Errorf("Of() = %q, and in another network %q", got, others)
	}
	if got := n.Addresses("*.example.com"); !slices.Equal(got, want) || len(n.Addresses("example.com")) != 0 {
		t.Errorf("Addresses() = %v", got)
	}

	if header, _, _, _ := read(n.answer(t.Context(), "br-aaaaaaaaaaaa", question("none.example.com.", 8))); header.RCode != dnsmessage.RCodeNameError {
		t.Errorf("a name that is not there: %+v", header)
	}
	// A server that has no answer does not keep the next one from giving one.
	failing, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer failing.Close()
	go func() {
		buffer := make([]byte, 1500)
		for {
			length, from, err := failing.ReadFrom(buffer)
			if err != nil {
				return
			}
			header, question, _, _ := read(buffer[:length])
			_, _ = failing.WriteTo(failure(header, question), from)
		}
	}()
	n.Local = func(context.Context, string) string { return failing.LocalAddr().String() }
	if header, _, addresses, _ := read(n.answer(t.Context(), "br-aaaaaaaaaaaa", question("api.example.com.", 10))); header.RCode != dnsmessage.RCodeSuccess || len(addresses) != 2 {
		t.Errorf("after a server without an answer: %+v, %v", header, addresses)
	}
	n.Config = os.DevNull // It is the only one now.
	if header, _, _, _ := read(n.answer(t.Context(), "br-aaaaaaaaaaaa", question("api.example.com.", 11))); header.RCode != dnsmessage.RCodeServerFailure || header.ID != 11 {
		t.Errorf("no server has an answer: %+v", header)
	}
	n.Local, n.Config = nil, config
	if got := n.answer(t.Context(), "br-aaaaaaaaaaaa", []byte("nonsense")); got != nil {
		t.Errorf("an answer to nonsense: %q", got)
	}

	// A long answer comes over TCP, and the program has to ask again too.
	asked := question("many.example.com.", 9)
	answer := n.answer(t.Context(), "br-aaaaaaaaaaaa", asked)
	if _, _, addresses, err := read(answer); err != nil || len(addresses) != 60 || len(opened["many.example.com"]) != 60 {
		t.Errorf("a long answer has %d addresses, %v", len(addresses), err)
	}
	if header, _, addresses, err := read(fit(asked, answer)); err != nil || !header.Truncated || header.ID != 9 || len(addresses) != 0 {
		t.Errorf("a long answer over UDP = %+v, %v, %v", header, addresses, err)
	}
	roomy := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("many.example.com."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	option := dnsmessage.Resource{Body: &dnsmessage.OPTResource{}}
	if err := option.Header.SetEDNS0(4096, dnsmessage.RCodeSuccess, false); err != nil {
		t.Fatal(err)
	}
	roomy.Additionals = append(roomy.Additionals, option)
	asked, err = roomy.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if got := fit(asked, answer); len(got) != len(answer) {
		t.Error("a program with room for a long answer does not get it")
	}
}

func TestClosedAnswer(t *testing.T) {
	config := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(config, []byte("nameserver 127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := &Names{Config: config, port: upstream(t), Open: func(context.Context, string, []netip.Addr) error { return errors.New("nft does not answer") }}
	if header, _, addresses, _ := read(n.answer(t.Context(), "br-aaaaaaaaaaaa", question("api.example.com.", 7))); header.RCode != dnsmessage.RCodeServerFailure || len(addresses) != 0 {
		t.Errorf("an app hears of an address that is closed: %+v, %v", header, addresses)
	}
}

func TestServe(t *testing.T) {
	config := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(config, []byte("nameserver 127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := &Names{Config: config, port: upstream(t), Open: func(context.Context, string, []netip.Addr) error { return nil }}
	if err := errors.Join(n.Serve(true), n.Serve(true)); err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(int(n.Port()))
	host := "127.0.0.1"
	ask := func(network string) (int, error) {
		conn, err := net.Dial(network, net.JoinHostPort(host, port))
		if err != nil {
			return 0, err
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		asked := question("api.example.com.", 3)
		if network == "tcp" {
			_ = writeLong(conn, asked)
			answer, err := readLong(conn)
			_, _, addresses, _ := read(answer)
			return len(addresses), err
		}
		_, _ = conn.Write(asked)
		buffer := make([]byte, 1500)
		length, err := conn.Read(buffer)
		_, _, addresses, _ := read(buffer[:length])
		return len(addresses), err
	}
	for _, network := range []string{"udp", "tcp"} {
		if found, err := ask(network); err != nil || found != 2 {
			t.Errorf("over %s, there are %d addresses, %v", network, found, err)
		}
	}

	// Somebody who holds all connections keeps nobody else waiting.
	for range maxOwn {
		conn, err := net.Dial("tcp", net.JoinHostPort(host, port))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
	if found, err := ask("tcp"); err == nil {
		t.Errorf("one network has more than %d connections: %d", maxOwn, found)
	}
	host = "127.0.0.2" // It is not one of the interface, so it counts as another network.
	if found, err := ask("tcp"); err != nil || found != 2 {
		t.Errorf("another network has to wait: %d, %v", found, err)
	}

	if err := n.Serve(false); err != nil {
		t.Fatal(err)
	}
	if _, err := ask("tcp"); err == nil {
		t.Error("it answers after the end")
	}
	if err := errors.Join(n.Serve(true), n.Serve(false)); err != nil {
		t.Errorf("it does not begin again: %v", err)
	}
}

func TestHear(t *testing.T) {
	dns := reply(question("api.example.com.", 1), "203.0.113.10")
	packet := append([]byte{0x45}, make([]byte, 27)...) // The headers of IPv4 and UDP
	packet = append(packet, dns...)
	message := func(parts ...[]byte) []byte {
		data := configure(5380, slices.Concat(parts...))
		binary.NativeEndian.PutUint16(data[4:], logMessage)
		return data
	}
	n := &Names{}
	if err := n.hear(slices.Concat(message(attribute(partPacket, packet)), message(attribute(partPacket, packet[:20])), message([]byte{1, 0, 9, 0}))); err != nil {
		t.Fatal(err)
	}
	if got := n.Of("", netip.MustParseAddr("203.0.113.10")); !slices.Equal(got, []string{"api.example.com"}) {
		t.Errorf("Of() = %q", got)
	}
	n = &Names{}
	n.asks(1, "api.example.com")
	if err := n.hear(message(attribute(partPacket, packet))); err != nil || len(n.known) != 0 {
		t.Errorf("a question of the agent counts as one of a program: %v, %v", n.known, err)
	}

	// What a container hears from a server of its own is no name for anybody else.
	loopback := binary.BigEndian.AppendUint32(nil, 1)
	device, err := net.InterfaceByIndex(1)
	if err != nil {
		t.Skip("there is no interface")
	}
	n = &Names{}
	if err := n.hear(message(attribute(partDevice, loopback), attribute(partPacket, packet))); err != nil {
		t.Fatal(err)
	}
	address := netip.MustParseAddr("203.0.113.10")
	if len(n.Of(device.Name, address)) == 0 || len(n.Of("br-bbbbbbbbbbbb", address)) != 0 || len(n.Addresses("api.example.com")) != 0 {
		t.Error("a name of one network counts everywhere")
	}
}

// TestTrust has an answer of a container's own server, which repeats an address that is right.
func TestTrust(t *testing.T) {
	n := &Names{}
	known, planted := netip.MustParseAddr("203.0.113.10"), netip.MustParseAddr("203.0.113.66")
	n.Learn(Source{Network: "br-aaaaaaaaaaaa", Trusted: true}, "api.example.com", []netip.Addr{known})
	n.Learn(Source{Network: "br-aaaaaaaaaaaa"}, "api.example.com", []netip.Addr{known, planted})
	if got := n.Addresses("api.example.com"); !slices.Equal(got, []netip.Addr{known}) {
		t.Errorf("Addresses() = %v", got)
	}
}

func TestKnownIsBounded(t *testing.T) {
	n := &Names{}
	address := netip.MustParseAddr("2001:db8::1")
	for i := range 3 * maxKnown {
		n.Learn(Source{}, strings.Repeat("a", i%5+1)+".example.com", []netip.Addr{address})
		address = address.Next()
	}
	if len(n.known) > maxKnown || len(n.Of("", address.Prev())) == 0 {
		t.Errorf("there are %d addresses", len(n.known))
	}

	// Many names can lead to one address. The latest stay.
	for i := range 3 * maxNames {
		n.Learn(Source{}, fmt.Sprintf("n%02d.example.com", i), []netip.Addr{address})
	}
	if got := n.Of("", address); len(got) != maxNames || got[maxNames-1] != fmt.Sprintf("n%02d.example.com", 3*maxNames-1) {
		t.Errorf("Of() = %q", got)
	}
}

// TestListen gets an answer from the kernel, in a network of its own if this user may have
// one.
func TestListen(t *testing.T) {
	const inside = "NODEKEEP_TEST_NETWORK"
	if os.Getenv(inside) == "" {
		enter := []string{"--net"}
		if os.Geteuid() != 0 {
			enter = append(enter, "--user", "--map-root-user")
		}
		if output, err := exec.Command("unshare", append(enter, "nft", "list", "tables")...).CombinedOutput(); err != nil {
			t.Skipf("no network for a test: %s", output)
		}
		cmd := exec.Command("unshare", append(enter, "sh", "-euc", `ip link set lo up
nft 'table inet t { chain input { type filter hook input priority filter; udp sport 5353 log group 5380 snaplen 1024; }; }'
exec "$0" -test.run='^TestListen$' -test.v`, os.Args[0])...)
		cmd.Env = append(os.Environ(), inside+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%v\n%s", err, output)
		}
		return
	}
	n := &Names{}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- n.Listen(ctx, 5380) }()
	conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5353}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9999})
	if err != nil {
		t.Fatal(err)
	}
	address := netip.MustParseAddr("203.0.113.10")
	for deadline := time.Now().Add(5 * time.Second); len(n.Of("", address)) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the kernel does not tell what a DNS server has answered")
		}
		_, _ = conn.Write(reply(question("api.example.com.", 1), "203.0.113.10")) // Nobody has to listen to it.
	}
	cancel()
	if err := <-ended; err != nil {
		t.Errorf("Listen() = %v", err)
	}
}
