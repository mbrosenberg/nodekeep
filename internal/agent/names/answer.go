package names

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

const (
	// maxMessage is how long a message can be, and shortMessage one over UDP to a program that
	// does not say more.
	maxMessage   = 65535
	shortMessage = 512
	// maxQuestions is how many questions wait for an answer at once, and maxOwn how many of them
	// can be from one network, so that one app cannot keep the others waiting.
	maxQuestions = 64
	maxOwn       = 16
	// serverTimeout is how long one DNS server may take.
	serverTimeout = 3 * time.Second
	// idleTimeout is how long a connection may be silent.
	idleTimeout = 10 * time.Second
)

// Serve begins or ends to answer questions. It does nothing if that is so already.
func (n *Names) Serve(on bool) error {
	n.serving.Lock()
	defer n.serving.Unlock()
	switch {
	case on == (n.server != nil):
	case on:
		server, err := n.listen()
		if err != nil {
			return fmt.Errorf("answer the DNS questions of apps: %w", err)
		}
		n.server = server
		server.serve()
	default:
		n.server.end()
		_ = n.server.close()
		n.server.work.Wait()
		n.server = nil
	}
	return nil
}

// Port returns where the agent answers questions, or zero while it does not.
func (n *Names) Port() uint16 {
	n.serving.Lock()
	defer n.serving.Unlock()
	if n.server == nil {
		return 0
	}
	return n.server.port
}

// listen takes a port that no other program has, neither with TCP nor with UDP.
func (n *Names) listen() (*server, error) {
	var problems []error
	for range 10 {
		server := &server{names: n, busy: map[string]int{}}
		server.ctx, server.end = context.WithCancel(context.Background())
		err := server.listen(n.Host)
		if err == nil {
			return server, nil
		}
		server.end()
		problems = append(problems, err, server.close())
	}
	return nil, errors.Join(problems...)
}

// server answers questions until close.
type server struct {
	names    *Names
	port     uint16
	packets  []packets
	listener net.Listener
	work     sync.WaitGroup
	// ctx is done after end.
	ctx context.Context
	end context.CancelFunc

	mu sync.Mutex
	// all is how many questions wait, and busy how many are from each network.
	all  int
	busy map[string]int
}

// packets is a socket for UDP. nftables leads questions here that were for another server, so
// an answer has to come from the address at which its question has arrived.
type packets struct {
	net.PacketConn
	// read also returns the interface at which the question has arrived.
	read  func([]byte) (n, device int, reply func([]byte), err error)
	setup error
}

var errNoControl = errors.New("the kernel does not say where a question has arrived")

func newPackets4(conn net.PacketConn) packets {
	socket := ipv4.NewPacketConn(conn)
	return packets{conn, func(buffer []byte) (int, int, func([]byte), error) {
		n, control, from, err := socket.ReadFrom(buffer)
		if err != nil || control == nil {
			return 0, 0, nil, cmp.Or(err, errNoControl)
		}
		return n, control.IfIndex, func(message []byte) {
			_, _ = socket.WriteTo(message, &ipv4.ControlMessage{Src: control.Dst, IfIndex: control.IfIndex}, from)
		}, nil
	}, socket.SetControlMessage(ipv4.FlagDst|ipv4.FlagInterface, true)}
}

func newPackets6(conn net.PacketConn) packets {
	socket := ipv6.NewPacketConn(conn)
	return packets{conn, func(buffer []byte) (int, int, func([]byte), error) {
		n, control, from, err := socket.ReadFrom(buffer)
		if err != nil || control == nil {
			return 0, 0, nil, cmp.Or(err, errNoControl)
		}
		return n, control.IfIndex, func(message []byte) {
			_, _ = socket.WriteTo(message, &ipv6.ControlMessage{Src: control.Dst, IfIndex: control.IfIndex}, from)
		}, nil
	}, socket.SetControlMessage(ipv6.FlagDst|ipv6.FlagInterface, true)}
}

func (s *server) listen(host string) error {
	var err error
	if s.listener, err = net.Listen("tcp", net.JoinHostPort(host, "0")); err != nil {
		return err
	}
	s.port = s.listener.Addr().(*net.TCPAddr).AddrPort().Port()
	address := net.JoinHostPort(host, strconv.Itoa(int(s.port)))
	conn, err := net.ListenPacket("udp4", address)
	if err != nil {
		return err
	}
	s.packets = append(s.packets, newPackets4(conn))
	if conn, err := net.ListenPacket("udp6", address); err == nil { // A node can be without IPv6.
		s.packets = append(s.packets, newPackets6(conn))
	}
	for _, socket := range s.packets {
		if socket.setup != nil {
			return socket.setup
		}
	}
	return nil
}

func (s *server) close() error {
	var problems []error
	for _, socket := range s.packets {
		problems = append(problems, socket.Close())
	}
	if s.listener != nil {
		problems = append(problems, s.listener.Close())
	}
	return errors.Join(problems...)
}

func (s *server) serve() {
	for _, socket := range s.packets {
		s.work.Go(func() { s.servePackets(socket) })
	}
	s.work.Go(s.serveConnections)
}

// begin does something at the same time as others, unless there are too many of them. A
// program asks again if it gets no answer.
func (s *server) begin(network string, do func()) bool {
	count := func(more int) {
		s.all += more
		if s.busy[network] += more; s.busy[network] == 0 {
			delete(s.busy, network)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.all >= maxQuestions || s.busy[network] >= maxOwn {
		return false
	}
	count(1)
	s.work.Go(func() {
		do()
		s.mu.Lock()
		defer s.mu.Unlock()
		count(-1)
	})
	return true
}

func (s *server) servePackets(socket packets) {
	buffer := make([]byte, maxMessage)
	for {
		n, device, reply, err := socket.read(buffer)
		if s.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			continue
		}
		network := deviceName(device)
		question := append([]byte(nil), buffer[:n]...)
		s.begin(network, func() {
			if answer := s.names.answer(s.ctx, network, question); answer != nil {
				reply(fit(question, answer))
			}
		})
	}
}

func (s *server) serveConnections() {
	for {
		conn, err := s.listener.Accept()
		if s.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(100 * time.Millisecond) // Such as when there are too many files.
			continue
		}
		network := deviceWith(conn.LocalAddr())
		if !s.begin(network, func() { s.converse(network, conn) }) {
			conn.Close()
		}
	}
}

// converse answers the questions of a connection one after the other.
func (s *server) converse(network string, conn net.Conn) {
	defer context.AfterFunc(s.ctx, func() { conn.Close() })()
	defer conn.Close()
	for {
		_ = conn.SetDeadline(time.Now().Add(idleTimeout))
		question, err := readLong(conn)
		if err != nil {
			return
		}
		answer := s.names.answer(s.ctx, network, question)
		if answer == nil || writeLong(conn, answer) != nil {
			return
		}
	}
}

// deviceName returns the name of an interface, or nothing if it is gone.
func deviceName(index int) string {
	device, err := net.InterfaceByIndex(index)
	if err != nil {
		return ""
	}
	return device.Name
}

// deviceWith returns the name of the interface with an address. nftables leads each question
// to the address of the interface at which it has arrived.
func deviceWith(address net.Addr) string {
	tcp, ok := address.(*net.TCPAddr)
	devices, err := net.Interfaces()
	if !ok || err != nil {
		return ""
	}
	for _, device := range devices {
		addresses, _ := device.Addrs()
		if slices.ContainsFunc(addresses, func(a net.Addr) bool { network, ok := a.(*net.IPNet); return ok && network.IP.Equal(tcp.IP) }) {
			return device.Name
		}
	}
	return ""
}

// readLong reads a message with its length in front, as in TCP.
func readLong(from io.Reader) ([]byte, error) {
	var length [2]byte
	if _, err := io.ReadFull(from, length[:]); err != nil {
		return nil, err
	}
	message := make([]byte, binary.BigEndian.Uint16(length[:]))
	_, err := io.ReadFull(from, message)
	return message, err
}

func writeLong(to io.Writer, message []byte) error {
	_, err := to.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(message))), message...))
	return err
}

// answer returns what a DNS server of the node answers to a question from a network of Docker.
// It is nil if the question makes no sense.
func (n *Names) answer(ctx context.Context, network string, asked []byte) []byte {
	header, question, _, err := read(asked)
	if err != nil || header.Response {
		return nil
	}
	answer, addresses, err := n.ask(ctx, asked, question)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("no DNS server of the node answers", "name", nameOf(question), "error", err)
		}
		return failure(header, question)
	}
	if len(addresses) > 0 {
		name := nameOf(question)
		n.Learn(Source{network, true}, name, addresses)
		// Without this, the app would hear of an address that is closed.
		if err := n.Open(ctx, name, addresses); err != nil {
			slog.Error("cannot open the addresses of a name", "name", name, "error", err)
			return failure(header, question)
		}
	}
	binary.BigEndian.PutUint16(answer, header.ID)
	return answer
}

// failure says that there is no answer, so that the program asks again.
func failure(header dnsmessage.Header, question dnsmessage.Question) []byte {
	return build(dnsmessage.Header{ID: header.ID, Response: true, RecursionDesired: header.RecursionDesired, RecursionAvailable: true, RCode: dnsmessage.RCodeServerFailure}, question)
}

func build(header dnsmessage.Header, question dnsmessage.Question) []byte {
	message, err := (&dnsmessage.Message{Header: header, Questions: []dnsmessage.Question{question}}).Pack()
	if err != nil {
		return nil
	}
	return message
}

// fit returns an answer that is not too long for UDP. The program then asks again with TCP.
func fit(asked, answer []byte) []byte {
	if len(answer) <= shortMessage || len(answer) <= room(asked) {
		return answer
	}
	header, question, _, err := read(answer)
	if err != nil {
		return nil
	}
	header.Truncated = true
	return build(header, question)
}

// room returns how long an answer over UDP the program takes.
func room(asked []byte) int {
	var parser dnsmessage.Parser
	if _, err := parser.Start(asked); err != nil {
		return shortMessage
	}
	if err := errors.Join(parser.SkipAllQuestions(), parser.SkipAllAnswers(), parser.SkipAllAuthorities()); err != nil {
		return shortMessage
	}
	for {
		record, err := parser.AdditionalHeader()
		if err != nil {
			return shortMessage
		}
		if record.Type == dnsmessage.TypeOPT {
			return int(record.Class)
		}
		if parser.SkipAdditional() != nil {
			return shortMessage
		}
	}
}

// ask passes a question on to the DNS servers of the node until one has an answer. One that
// says that it has none does not keep the next one from answering, as in every resolver.
func (n *Names) ask(ctx context.Context, asked []byte, question dnsmessage.Question) ([]byte, []netip.Addr, error) {
	servers, err := n.servers(ctx, nameOf(question))
	if err != nil {
		return nil, nil, err
	}
	var refusal []byte
	var problems []error
	for _, server := range servers {
		answer, addresses, err := n.exchange(ctx, "udp", server, asked, question)
		if errors.Is(err, errTruncated) {
			answer, addresses, err = n.exchange(ctx, "tcp", server, asked, question)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", server, err))
			continue
		}
		if header, _, _, _ := read(answer); header.RCode != dnsmessage.RCodeServerFailure && header.RCode != dnsmessage.RCodeRefused {
			return answer, addresses, nil
		}
		refusal = answer
	}
	if refusal != nil {
		return refusal, nil, nil
	}
	return nil, nil, cmp.Or(errors.Join(problems...), errors.New("the node has no DNS server"))
}

var errTruncated = errors.New("the answer is too long for UDP")

// exchange asks one DNS server. The question gets a number that nobody else can guess.
func (n *Names) exchange(ctx context.Context, network, server string, asked []byte, question dnsmessage.Question) ([]byte, []netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, serverTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, network, server)
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	message := append([]byte(nil), asked...)
	_, _ = rand.Read(message[:2])
	id := binary.BigEndian.Uint16(message)
	n.asks(id, nameOf(question))
	if network == "tcp" {
		err = writeLong(conn, message)
	} else {
		_, err = conn.Write(message)
	}
	if err != nil {
		return nil, nil, err
	}
	buffer := make([]byte, maxMessage)
	for {
		var answer []byte
		if network == "tcp" {
			answer, err = readLong(conn)
		} else {
			var length int
			length, err = conn.Read(buffer)
			answer = buffer[:length]
		}
		if err != nil {
			return nil, nil, err
		}
		header, answered, addresses, err := read(answer)
		switch {
		case !header.Response || header.ID != id || !same(question, answered):
			continue // It belongs to another question.
		case header.Truncated && network != "tcp":
			return nil, nil, errTruncated
		}
		return answer, addresses, err
	}
}

// servers returns the DNS servers for a name. Except for the names of the node itself, they
// are those that Docker asks too.
func (n *Names) servers(ctx context.Context, name string) ([]string, error) {
	config, err := os.ReadFile(n.Config)
	if err != nil {
		return nil, err
	}
	var servers []string
	if n.Local != nil {
		if server := n.Local(ctx, name); server != "" {
			servers = append(servers, server)
		}
	}
	for line := range strings.Lines(string(config)) {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "nameserver" {
			servers = append(servers, net.JoinHostPort(fields[1], cmp.Or(n.port, "53")))
		}
	}
	return servers, nil
}
