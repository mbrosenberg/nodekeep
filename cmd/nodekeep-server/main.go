// Command nodekeep-server is the unprivileged web gateway of Nodekeep.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/envflag"
	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/server"
	"github.com/mbrosenberg/nodekeep/internal/server/login"
	"github.com/mbrosenberg/nodekeep/internal/version"
	"github.com/mbrosenberg/nodekeep/web"
)

type config struct {
	listen      string
	publicURL   string
	agentSocket string
	issuer      string
	oidcAddress string
	clientID    string
	check       bool
	showVersion bool
}

func parseConfig(args []string) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("nodekeep-server", flag.ContinueOnError)
	flags.StringVar(&cfg.listen, "listen", "127.0.0.1:8080", "TCP address to listen on")
	flags.StringVar(&cfg.publicURL, "public-url", "", "URL under which browsers reach this server, such as https://nodekeep.home.example.dev")
	flags.StringVar(&cfg.agentSocket, "agent-socket", agentclient.DefaultSocket, "Unix socket of nodekeep-agent")
	flags.StringVar(&cfg.issuer, "oidc-issuer", "", "public URL of Pocket ID")
	flags.StringVar(&cfg.oidcAddress, "oidc-address", "", "address at which this process reaches Pocket ID, if not the public one")
	flags.StringVar(&cfg.clientID, "oidc-client-id", "nodekeep", "client ID of Nodekeep at Pocket ID")
	flags.BoolVar(&cfg.check, "check", false, "check whether the server that runs with the same settings works, and exit")
	flags.BoolVar(&cfg.showVersion, "version", false, "print version information and exit")
	if err := envflag.Parse(flags, args, "NODEKEEP_", map[string]string{"version": "", "check": ""}); err != nil {
		return config{}, err
	}
	if cfg.showVersion || cfg.check {
		return cfg, nil
	}
	if cfg.clientID == "" {
		return config{}, errors.New("--oidc-client-id must not be empty")
	}
	for name, value := range map[string]string{"--public-url": cfg.publicURL, "--oidc-issuer": cfg.issuer} {
		if err := validateURL(value); err != nil {
			return config{}, fmt.Errorf("%s %w", name, err)
		}
	}
	return cfg, nil
}

// validateURL accepts the origin of an HTTPS site, and plain HTTP on the local host for
// development.
func validateURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Trim(parsed.Path, "/") != "" {
		return errors.New("must be a URL such as https://nodekeep.home.example.dev, without a path")
	}
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || !isLoopback(parsed.Hostname())) {
		return errors.New("must use https unless it refers to localhost")
	}
	return nil
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func main() {
	cfg, err := parseConfig(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "nodekeep-server:", err)
		os.Exit(2)
	}
	if cfg.showVersion {
		fmt.Println("nodekeep-server", version.Get())
		return
	}
	if cfg.check {
		if err := check(cfg.listen); err != nil {
			fmt.Fprintln(os.Stderr, "nodekeep-server:", err)
			os.Exit(1)
		}
		return
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg); err != nil {
		slog.Error("nodekeep-server failed", "error", err)
		os.Exit(1)
	}
}

// check asks the server on address for its health. The image has no other program that
// could.
func check(address string) error {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("the server answered " + resp.Status)
	}
	return nil
}

func run(ctx context.Context, cfg config) error {
	logins, err := login.New(login.Config{
		Issuer: cfg.issuer, Address: cfg.oidcAddress, ClientID: cfg.clientID, PublicURL: cfg.publicURL,
		// Only a server on the local host can have such an address.
		InsecureCookies: strings.HasPrefix(cfg.publicURL, "http://"),
	}, agentclient.New(cfg.agentSocket))
	if err != nil {
		return err
	}
	gateway, err := server.New(server.Options{PublicURL: cfg.publicURL, AgentSocket: cfg.agentSocket, Login: logins, UI: web.Dist()})
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.listen)
	if err != nil {
		return err
	}
	slog.Info("nodekeep-server started", "version", version.Get().Version, "address", listener.Addr().String())
	return lifecycle.Serve(ctx, lifecycle.NewServer(gateway), listener)
}
