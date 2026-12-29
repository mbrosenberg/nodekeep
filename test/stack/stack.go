// Package stack runs the real nodekeep-server and the real service of nodekeep-agent in
// one process, against the stand-ins of package fake.
package stack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/identity"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/server"
	"github.com/mbrosenberg/nodekeep/internal/server/login"
	"github.com/mbrosenberg/nodekeep/internal/version"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const clientID = "nodekeep"

// Stack is a running Nodekeep.
type Stack struct {
	URL      string
	Socket   string
	Identity *fake.Identity
	Engine   *fake.Engine
	Store    *store.Store

	stop []func()
}

// Start starts everything on free ports, or the web interface on address if it is not
// empty. dir takes the sockets.
func Start(ctx context.Context, dir, address string, ui fs.FS) (_ *Stack, err error) {
	s := &Stack{Identity: fake.NewIdentity(clientID), Engine: fake.NewEngine(), Socket: filepath.Join(dir, "agent.sock")}
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	if address == "" {
		address = "127.0.0.1:0"
	}
	if s.Identity.URL, err = s.serve("tcp", "127.0.0.1:0", s.Identity); err != nil {
		return nil, err
	}
	engineSocket := filepath.Join(dir, "docker.sock")
	if _, err = s.serve("unix", engineSocket, s.Engine); err != nil {
		return nil, err
	}

	if s.Store, err = store.Open(ctx, store.Memory); err != nil {
		return nil, err
	}
	s.stop = append(s.stop, func() { _ = s.Store.Close() })
	bus := &events.Bus{}
	changes, err := change.NewEngine(ctx, s.Store, bus)
	if err != nil {
		return nil, err
	}
	s.stop = append(s.stop, func() { changes.Close(context.Background()) })
	allowlist := agent.Allowlist{uint32(os.Geteuid())}
	srv := agent.NewServer(agent.Options{
		Version: version.Get(), Allowlist: allowlist, Store: s.Store, Events: bus, Changes: changes,
		Docker: docker.NewClient(engineSocket, 0), Host: host.NewCollector(),
		Identity: identity.NewVerifier(func(context.Context) (string, error) { return s.Identity.URL, nil }, clientID, oidc.NewRemoteKeySet(ctx, s.Identity.URL+"/.well-known/jwks.json")),
	})
	if missing := changes.Missing(); len(missing) > 0 {
		return nil, fmt.Errorf("nothing performs these changes: %v", missing)
	}
	listener, err := agent.Listen(s.Socket, os.Getgid())
	if err != nil {
		return nil, err
	}
	s.run(srv, agent.LimitPeers(listener, allowlist))

	// The server has to know its own address before it starts.
	public, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	s.URL = "http://" + public.Addr().String()
	logins, err := login.New(login.Config{Issuer: s.Identity.URL, ClientID: clientID, PublicURL: s.URL, InsecureCookies: true}, agentclient.New(s.Socket))
	if err != nil {
		return nil, errors.Join(err, public.Close())
	}
	gateway, err := server.New(server.Options{PublicURL: s.URL, AgentSocket: s.Socket, Login: logins, UI: ui})
	if err != nil {
		return nil, errors.Join(err, public.Close())
	}
	s.run(&http.Server{Handler: gateway}, public)
	return s, nil
}

func (s *Stack) serve(network, address string, handler http.Handler) (string, error) {
	listener, err := net.Listen(network, address)
	if err != nil {
		return "", err
	}
	s.run(&http.Server{Handler: handler}, listener)
	return "http://" + listener.Addr().String(), nil
}

func (s *Stack) run(srv *http.Server, listener net.Listener) {
	go func() { _ = srv.Serve(listener) }()
	s.stop = append(s.stop, func() { _ = srv.Close() })
}

// Close stops everything, in reverse order.
func (s *Stack) Close() {
	for i := len(s.stop) - 1; i >= 0; i-- {
		s.stop[i]()
	}
}
