package agent

import (
	"context"
	"log/slog"
	"net"
	"slices"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
)

type peerKey struct{}

// ConnContext attaches the credentials of the connecting process to ctx. Use it
// as http.Server.ConnContext. Without credentials, every RPC is denied.
func ConnContext(ctx context.Context, conn net.Conn) context.Context {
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

// Allowlist names the users and groups that may call the agent. A process is
// allowed if either its user or its primary group is listed.
type Allowlist struct {
	UIDs []uint32
	GIDs []uint32
}

func (a Allowlist) allows(peer *audit.Peer) bool {
	return peer != nil && (slices.Contains(a.UIDs, peer.UID) || slices.Contains(a.GIDs, peer.GID))
}
