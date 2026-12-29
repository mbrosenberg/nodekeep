// Package agent implements the privileged Nodekeep host daemon. It answers the
// NodekeepService on a local Unix socket.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/identity"
	"github.com/mbrosenberg/nodekeep/internal/agent/metrics"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

const (
	// maxRequestBytes bounds a request. The largest contain a file.
	maxRequestBytes = 4 << 20

	healthPath = "/healthz"
)

// Options are the parts of the agent.
type Options struct {
	Version version.Info
	// Allowlist names the processes that may call the agent.
	Allowlist Allowlist

	Store    *store.Store
	Events   *events.Bus
	Changes  *change.Engine
	Identity *identity.Verifier
	Docker   *docker.Client
	Host     *host.Collector
	Platform *platform.Platform
	Apps     *apps.Apps
	Metrics  *metrics.Recorder
}

type service struct {
	nodekeepv1connect.UnimplementedNodekeepServiceHandler
	nodekeepv1connect.UnimplementedGatewayServiceHandler
	Options

	terminals terminals
}

// NewServer returns the HTTP server for the agent's Unix socket. It accepts HTTP/1.1
// and unencrypted HTTP/2, and identifies the peer of each connection.
func NewServer(opts Options) *http.Server {
	s := &service{Options: opts}
	s.registerWorkloads()
	s.registerSetup()
	s.registerApps()
	s.registerSecrets()
	s.registerTerminal()

	mux := http.NewServeMux()
	options := connect.WithHandlerOptions(connect.WithInterceptors(errorInterceptor{}), connect.WithReadMaxBytes(maxRequestBytes))
	path, handler := nodekeepv1connect.NewNodekeepServiceHandler(s, options)
	mux.Handle(path, s.authorize(handler))
	path, handler = nodekeepv1connect.NewGatewayServiceHandler(s, options)
	mux.Handle(path, s.authorize(handler))
	mux.HandleFunc("GET "+healthPath, s.health)

	srv := lifecycle.NewServer(mux)
	srv.ConnContext = ConnContext
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	return srv
}

// health answers every process that can open the socket, such as the installer. Only
// those on the allowlist learn the version.
func (s *service) health(w http.ResponseWriter, r *http.Request) {
	answer := map[string]string{"status": "ok"}
	if s.Allowlist.allows(peerFrom(r.Context())) {
		answer["version"] = s.Version.Version
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// errorInterceptor gives errors the code that fits, and hides those that are not meant
// for users.
type errorInterceptor struct{}

func (errorInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		response, err := next(ctx, req)
		return response, publicError(ctx, req.Spec().Procedure, err)
	}
}

func (errorInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		return publicError(ctx, conn.Spec().Procedure, next(ctx, conn))
	}
}

func (errorInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func publicError(ctx context.Context, procedure string, err error) error {
	var refusal change.Refusal
	var known *connect.Error
	switch {
	case err == nil, errors.As(err, &known):
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &refusal):
		return connect.NewError(connect.CodeFailedPrecondition, refusal)
	case errors.Is(err, identity.ErrDenied):
		return connect.NewError(connect.CodePermissionDenied, err)
	case errors.Is(err, change.ErrBusy), errors.Is(err, change.ErrStopped):
		return connect.NewError(connect.CodeAborted, err)
	case errors.Is(err, change.ErrNoUndo):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, change.ErrNoPlan), errors.Is(err, change.ErrNoRun), errors.Is(err, change.ErrNoResult), errors.Is(err, docker.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, platform.ErrNoSettings):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("there is no such entry"))
	case errors.Is(err, docker.ErrUnavailable):
		slog.Warn("Docker does not answer", "error", err)
		return connect.NewError(connect.CodeUnavailable, errors.New("Docker does not answer")) //nolint:staticcheck // A name.
	}
	slog.Error("a call has failed", "procedure", procedure, "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("Nodekeep could not do this; its log has the details")) //nolint:staticcheck // A name.
}
