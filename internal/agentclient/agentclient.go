// Package agentclient connects to nodekeep-agent over its Unix socket.
package agentclient

import (
	"context"
	"net"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
)

// DefaultSocket is where the agent listens unless configured otherwise.
const DefaultSocket = "/run/nodekeep/agent.sock"

// maxMessageBytes bounds a single response of the agent.
const maxMessageBytes = 8 << 20

// NewHTTPClient returns an HTTP client that sends every request to the Unix
// socket, whatever the host in its URL.
func NewHTTPClient(socket string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
			IdleConnTimeout: 30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// New returns a client for the AgentService behind socket. It connects on first
// use and reconnects as needed.
func New(socket string) nodekeepv1connect.AgentServiceClient {
	return nodekeepv1connect.NewAgentServiceClient(NewHTTPClient(socket), "http://agent", connect.WithReadMaxBytes(maxMessageBytes))
}
