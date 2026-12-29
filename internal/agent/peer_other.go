//go:build !linux

package agent

import (
	"errors"
	"net"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
)

// peerCredentials is implemented for Linux only. Elsewhere the agent compiles,
// but denies every RPC.
func peerCredentials(net.Conn) (*audit.Peer, error) {
	return nil, errors.New("peer credentials are supported on Linux only")
}
