package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
)

const (
	// maxConnections is how many connections one user on the allowlist may have
	// open, and maxOtherConnections how many anyone else. The server needs a few,
	// and one for each log that someone watches. Others can ask for the health of
	// the agent only.
	maxConnections      = 256
	maxOtherConnections = 8
)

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
func peerFrom(ctx context.Context) *audit.Peer {
	peer, _ := ctx.Value(peerKey{}).(*audit.Peer)
	return peer
}

// PeerID is a user ID together with a group ID.
type PeerID struct{ UID, GID uint32 }

// ParsePeerID reads the form "UID:GID".
func ParsePeerID(text string) (PeerID, error) {
	user, group, ok := strings.Cut(strings.TrimSpace(text), ":")
	uid, uidErr := strconv.ParseUint(user, 10, 32)
	gid, gidErr := strconv.ParseUint(group, 10, 32)
	if !ok || uidErr != nil || gidErr != nil {
		return PeerID{}, fmt.Errorf("%q is not a pair of numeric IDs such as 65532:994", text)
	}
	return PeerID{uint32(uid), uint32(gid)}, nil
}

// Allowlist names the processes that may call the agent, by the credentials
// that the kernel reports for their connection: the effective user and the
// effective group at the time they connected.
//
// The effective group is the primary group of a process unless the process
// changed it. Every member of a group can do that with newgrp or sg, also those
// who have it as a supplementary group. A listed group thus admits all its
// members, whatever their user.
type Allowlist struct {
	// UIDs admits a user with any group.
	UIDs []uint32
	// GIDs admits a group with any user.
	GIDs []uint32
	// Peers admits a user only together with a group. It is the strictest form.
	Peers []PeerID
}

func (a Allowlist) allows(peer *audit.Peer) bool {
	return peer != nil && (slices.Contains(a.UIDs, peer.UID) || slices.Contains(a.GIDs, peer.GID) ||
		slices.Contains(a.Peers, PeerID{peer.UID, peer.GID}))
}

// LimitPeers returns a listener that identifies the peer of each connection as
// soon as it is accepted, and closes the connection at once if its user has too
// many already. It records that in log. No user can then keep the others from
// connecting, or use up the memory of the agent with connections.
func LimitPeers(listener net.Listener, allowlist Allowlist, log *audit.Log) net.Listener {
	return &peerListener{Listener: listener, allowlist: allowlist, log: log, open: map[connOwner]int{}}
}

// connOwner is who a connection counts for.
type connOwner struct {
	uid     uint32
	unknown bool // the credentials could not be determined
}

type peerListener struct {
	net.Listener
	allowlist Allowlist
	log       *audit.Log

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
		_ = conn.Close()
		record := audit.Record{Peer: peer, Action: connectAction, Class: "read", Reason: "this user has too many connections"}
		if err := l.log.AppendLimited(record); err != nil {
			slog.Error("cannot record audit event", "error", err)
		}
	}
}

// connectAction is the action that is recorded for a connection that was not
// accepted. No RPC has this name.
const connectAction = "socket.connect"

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
	peer    *audit.Peer
	release func()
	once    sync.Once
}

func (c *peerConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
}
