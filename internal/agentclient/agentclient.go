// Package agentclient connects to nodekeep-agent over its Unix socket, and has what
// nodekeep-server and the agent agree on.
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

const (
	// SessionHeader carries the token of the session that a call belongs to.
	SessionHeader = "Nodekeep-Session"
	// AddressHeader carries from where the browser has come, and TunnelHeader tells that the request
	// itself says that it has come through a tunnel. nodekeep-server sets both for each call.
	AddressHeader = "Nodekeep-Address"
	TunnelHeader  = "Nodekeep-Tunnel"
	// UnattendedHeader tells that a page makes a call by itself, while nobody uses it. Such a
	// call does not keep the session alive.
	UnattendedHeader = "Unattended"
	// VersionHeader tells the web interface the version of nodekeep-server.
	VersionHeader = "Nodekeep-Version"
	// LocalHeader tells that root on the host makes the call, and no user of the web
	// interface. nodekeep-server never sends it.
	LocalHeader = "Nodekeep-Local"
	// RunHeader names the run of a playbook, together with LocalHeader. Its modules make
	// changes that belong to that run.
	RunHeader = "Nodekeep-Run"
	// RunVariable and SocketVariable tell these modules the run, and where the agent listens.
	RunVariable    = "NODEKEEP_RUN"
	SocketVariable = "NODEKEEP_SOCKET"

	// ClientID identifies Nodekeep itself at Pocket ID, and AppsClientID the sign-in that
	// Nodekeep puts in front of apps. A token for an app is worth nothing at Nodekeep.
	ClientID     = "nodekeep"
	AppsClientID = "nodekeep-apps"
	// CallbackPath is where Pocket ID sends people back to Nodekeep, and VisitCallbackPath
	// where it sends them back to the address of an app.
	CallbackPath      = "/auth/callback"
	VisitCallbackPath = "/.nodekeep/callback"
	// DevicePath is where nodekeep-server recognizes a browser on its way to Pocket ID. It is at
	// the address of Pocket ID, because everyone signs in there, whatever they want to open.
	DevicePath = "/.nodekeep/device"

	// DownloadPath is where the agent answers with a file. A name that it has made up follows.
	DownloadPath = "/download/"

	// Traefik gives these headers of an answer about a visit to the app.
	UserHeader   = "Remote-User"
	NameHeader   = "Remote-Name"
	EmailHeader  = "Remote-Email"
	GroupsHeader = "Remote-Groups"

	// maxMessageBytes bounds a single response of the agent.
	maxMessageBytes = 8 << 20
)

// VisitCallbackURL returns where Pocket ID sends the visitor of an app back to.
func VisitCallbackURL(host string) string { return "https://" + host + VisitCallbackPath }

// NewTransport returns a transport that sends every request to the Unix socket,
// whatever the host in its URL.
func NewTransport(socket string) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
		IdleConnTimeout: 30 * time.Second,
		// A page of an app loads many files at once, and Traefik asks about each of them.
		MaxIdleConnsPerHost: 32,
	}
}

const address = "http://agent"

var limit = connect.WithReadMaxBytes(maxMessageBytes)

// Client makes the calls of nodekeep-server.
type Client struct {
	nodekeepv1connect.NodekeepServiceClient
	nodekeepv1connect.GatewayServiceClient
}

// New returns a client for nodekeep-server. It connects on first use and reconnects as
// needed.
func New(socket string) Client {
	client := newClient(NewTransport(socket))
	return Client{nodekeepv1connect.NewNodekeepServiceClient(client, address, limit), nodekeepv1connect.NewGatewayServiceClient(client, address, limit)}
}

// NewLocal returns a client that acts for root on the host.
func NewLocal(socket string) nodekeepv1connect.NodekeepServiceClient {
	return nodekeepv1connect.NewNodekeepServiceClient(newClient(local{NewTransport(socket)}), address, limit)
}

type local struct{ next http.RoundTripper }

func (l local) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(LocalHeader, "1")
	return l.next.RoundTrip(r)
}

func newClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
