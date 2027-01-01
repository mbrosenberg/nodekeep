package stack

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/smtp"
	"strings"
	"sync"
)

// relay is the network between the containers and the relay for their emails.
type relay struct {
	mu   sync.Mutex
	busy bool
	// at is where the agent listens, and nil while it does not.
	at *door
}

// Busy tells whether something else uses the address of the relay.
func (r *relay) Busy(busy bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy = busy
}

// end is for an agent that has ended.
func (r *relay) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at != nil {
		_ = r.at.Close()
		r.at = nil
	}
}

// listener lets one agent listen, but not any more when it is dead. Otherwise, the emails for the
// next agent would go to it.
func (r *relay) listener(life *life) func(context.Context, netip.AddrPort) (net.Listener, error) {
	return func(_ context.Context, address netip.AddrPort) (net.Listener, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if life.dead() {
			return nil, errKilled
		}
		if r.busy {
			return nil, errors.New("address already in use")
		}
		r.at = &door{address: address, visitors: make(chan net.Conn), closed: make(chan struct{})}
		return r.at, nil
	}
}

// door is a listener without a socket.
type door struct {
	address  netip.AddrPort
	visitors chan net.Conn
	once     sync.Once
	closed   chan struct{}
}

func (d *door) Accept() (net.Conn, error) {
	select {
	case conn := <-d.visitors:
		return conn, nil
	case <-d.closed:
		return nil, net.ErrClosed
	}
}

func (d *door) Close() error {
	d.once.Do(func() { close(d.closed) })
	return nil
}

func (d *door) Addr() net.Addr { return net.TCPAddrFromAddrPort(d.address) }

// caller is a connection that comes from an address.
type caller struct {
	net.Conn
	from netip.Addr
}

func (c caller) RemoteAddr() net.Addr {
	return net.TCPAddrFromAddrPort(netip.AddrPortFrom(c.from, 40000))
}

// DialRelay connects a container with the relay.
func (s *Stack) DialRelay(container string) (net.Conn, error) {
	_, from := s.Engine.Place(container)
	return s.dialRelay(netip.MustParseAddr(from))
}

func (s *Stack) dialRelay(from netip.Addr) (net.Conn, error) {
	s.relay.mu.Lock()
	at := s.relay.at
	s.relay.mu.Unlock()
	if at == nil {
		return nil, errors.New("connection refused")
	}
	here, there := net.Pipe()
	select {
	case at.visitors <- caller{there, from}:
		return here, nil
	case <-at.closed:
		return nil, errors.New("connection refused")
	}
}

// SendAs sends an email like the program in a container does.
func (s *Stack) SendAs(container, user, password string, to ...string) error {
	conn, err := s.DialRelay(container)
	if err != nil {
		return err
	}
	defer conn.Close()
	client, err := smtp.NewClient(conn, "nodekeep")
	if err != nil {
		return err
	}
	if err := client.Auth(smtp.CRAMMD5Auth(user, password)); err != nil {
		return err
	}
	if err := client.Mail(user + "@localhost"); err != nil {
		return err
	}
	for _, address := range to {
		if err := client.Rcpt(address); err != nil {
			return err
		}
	}
	body, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := body.Write([]byte(strings.Join([]string{"From: Boss <boss@example.com>", "To: " + strings.Join(to, ", "), "Subject: News", "", "Hello"}, "\r\n"))); err != nil {
		return err
	}
	return body.Close()
}
