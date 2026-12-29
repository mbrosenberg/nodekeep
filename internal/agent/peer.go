package agent

import (
	"context"
	"log/slog"
	"net"
	"slices"
	"sync"
)

const (
	// maxConnections is how many connections one user on the allowlist may have
	// open, and maxOtherConnections how many anyone else. The server needs a few,
	// and one for each log that someone watches. Others can ask for the health of
	// the agent only.
	maxConnections      = 256
	maxOtherConnections = 8
)

// Peer is the process at the other end of a connection.
type Peer struct {
	UID, GID uint32
	PID      int32
}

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

// LimitPeers returns a listener that identifies the peer of each connection as
// soon as it is accepted, and closes the connection at once if its user has too
// many already. No user can then keep the others from connecting, or use up the memory
// of the agent with connections.
func LimitPeers(listener net.Listener, allowlist Allowlist) net.Listener {
	return &peerListener{Listener: listener, allowlist: allowlist, open: map[connOwner]int{}}
}

// connOwner is who a connection counts for.
type connOwner struct {
	uid     uint32
	unknown bool // the credentials could not be determined
}

type peerListener struct {
	net.Listener
	allowlist Allowlist

	mu   sync.Mutex
	open map[connOwner]int
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		peer, err := peerCredentials(conn)
		if err != nil {
			slog.Warn("cannot determine peer credentials", "error", err)
			peer = nil
		}
		owner := connOwner{unknown: peer == nil}
		limit := maxOtherConnections
		if peer != nil {
			owner.uid = peer.UID
			if l.allowlist.allows(peer) {
				limit = maxConnections
			}
		}
		l.mu.Lock()
		admitted := l.open[owner] < limit
		if admitted {
			l.open[owner]++
		}
		l.mu.Unlock()
		if admitted {
			return &peerConn{Conn: conn, peer: peer, release: func() { l.release(owner) }}, nil
		}
		slog.Warn("a connection was refused, because its user has too many", "uid", owner.uid)
		_ = conn.Close()
	}
}

func (l *peerListener) release(owner connOwner) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[owner]--; l.open[owner] <= 0 {
		delete(l.open, owner)
	}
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
