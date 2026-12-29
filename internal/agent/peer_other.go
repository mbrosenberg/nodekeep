//go:build !linux

package agent

import (
	"errors"
	"net"
)

// peerCredentials is implemented for Linux only. Elsewhere the agent compiles,
// but denies every RPC.
func peerCredentials(net.Conn) (*Peer, error) {
	return nil, errors.New("peer credentials are supported on Linux only")
}
