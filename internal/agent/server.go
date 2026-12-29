package agent

import (
	"net/http"

	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
)

// NewServer returns an HTTP server for the agent's Unix socket. It accepts
// HTTP/1.1 and unencrypted HTTP/2, and identifies the peer of each connection.
func NewServer(opts Options) *http.Server {
	srv := lifecycle.NewServer(NewHandler(opts))
	srv.ConnContext = ConnContext
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	return srv
}
