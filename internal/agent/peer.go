package agent

import (
	"errors"
	"fmt"
	"syscall"

	"context"
	"log/slog"
	"net"
	"slices"
	"sync"
)

// maxConnections is how many connections one user may have open. The server needs a few,
// and one for each log that someone watches.
const maxConnections = 256

// Peer is the process at the other end of a connection.
type Peer struct{ UID uint32 }

type peerKey struct{}

// ConnContext attaches the credentials of the connecting process to ctx. Use it
// as http.Server.ConnContext. Without credentials, every RPC is denied.
func ConnContext(ctx context.Context, conn net.Conn) context.Context {
	if known, ok := conn.(*peerConn); ok {
		if known.peer == nil {
			return ctx
		}
		return context.WithValue(ctx, peerKey{}, known.peer)
	}
	peer, err := peerCredentials(conn)
	if err != nil {
		slog.Warn("cannot determine peer credentials", "error", err)
		return ctx
	}
	return context.WithValue(ctx, peerKey{}, peer)
}

// peerFrom returns the credentials attached by ConnContext, or nil.
func peerFrom(ctx context.Context) *Peer {
	peer, _ := ctx.Value(peerKey{}).(*Peer)
	return peer
}

// Allowlist names the users whose processes may call the agent, by the credentials
// that the kernel reports for their connection.
type Allowlist []uint32

func (a Allowlist) allows(peer *Peer) bool { return peer != nil && slices.Contains(a, peer.UID) }

// LimitPeers returns a listener that closes a connection as soon as it is accepted if its
// user is not on the allowlist, or has too many already. Nobody can then keep the others
// from connecting, or use up the memory of the agent with connections.
func LimitPeers(listener net.Listener, allowlist Allowlist) net.Listener {
	return &peerListener{Listener: listener, allowlist: allowlist, open: map[uint32]int{}}
}

type peerListener struct {
	net.Listener
	allowlist Allowlist

	mu   sync.Mutex
	open map[uint32]int
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		peer, err := peerCredentials(conn)
		switch {
		case err != nil:
			slog.Warn("cannot determine peer credentials", "error", err)
		case !l.allowlist.allows(peer):
			slog.Warn("a connection was refused, because its user may not call the agent", "uid", peer.UID)
		case !l.admit(peer.UID):
			slog.Warn("a connection was refused, because its user has too many", "uid", peer.UID)
		default:
			return &peerConn{Conn: conn, peer: peer, release: func() { l.release(peer.UID) }}, nil
		}
		_ = conn.Close()
	}
}

func (l *peerListener) admit(uid uint32) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[uid] >= maxConnections {
		return false
	}
	l.open[uid]++
	return true
}

func (l *peerListener) release(uid uint32) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open[uid]--
}

// peerConn is a connection whose peer is known.
type peerConn struct {
	net.Conn
	peer    *Peer
	release func()
	once    sync.Once
}

func (c *peerConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
}

// peerCredentials asks the kernel which process opened conn. The kernel records
// the credentials when the connection is made, so a caller cannot forge them.
func peerCredentials(conn net.Conn) (*Peer, error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errors.New("not a Unix socket connection")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return nil, fmt.Errorf("access socket: %w", err)
	}
	var cred *syscall.Ucred
	var credErr error
	err = raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err := errors.Join(err, credErr); err != nil {
		return nil, fmt.Errorf("read SO_PEERCRED: %w", err)
	}
	return &Peer{UID: cred.Uid}, nil
}
