// Command nodekeep-agent is the privileged host daemon of Nodekeep. It listens
// only on a local Unix socket.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/envflag"
	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

// auditCapacity is the number of audit events kept in memory.
const auditCapacity = 1024

type config struct {
	socket       string
	dockerSocket string
	allowlist    agent.Allowlist
	showVersion  bool
}

func parseConfig(args []string) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("nodekeep-agent", flag.ContinueOnError)
	flags.StringVar(&cfg.socket, "socket", agentclient.DefaultSocket, "Unix socket path to listen on; ignored with systemd socket activation")
	flags.StringVar(&cfg.dockerSocket, "docker-socket", "/var/run/docker.sock", "Unix socket of the Docker Engine")
	flags.Func("allowed-uid", "numeric user IDs that may call the agent, separated by commas; the agent's own user is always allowed", idList(&cfg.allowlist.UIDs))
	flags.Func("allowed-gid", "numeric primary group IDs that may call the agent, separated by commas", idList(&cfg.allowlist.GIDs))
	flags.BoolVar(&cfg.showVersion, "version", false, "print version information and exit")
	if err := envflag.Parse(flags, args, "NODEKEEP_AGENT_", map[string]string{"version": ""}); err != nil {
		return config{}, err
	}
	cfg.allowlist.UIDs = append(cfg.allowlist.UIDs, uint32(os.Getuid()))
	return cfg, nil
}

// idList returns a flag parser that adds comma-separated numeric IDs to target.
func idList(target *[]uint32) func(string) error {
	return func(value string) error {
		for field := range strings.SplitSeq(value, ",") {
			id, err := strconv.ParseUint(strings.TrimSpace(field), 10, 32)
			if err != nil {
				return fmt.Errorf("%q is not a numeric ID", field)
			}
			*target = append(*target, uint32(id))
		}
		return nil
	}
}

func main() {
	cfg, err := parseConfig(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "nodekeep-agent:", err)
		os.Exit(2)
	}
	if cfg.showVersion {
		fmt.Println("nodekeep-agent", version.Get())
		return
	}

	// The audit trail is part of the log, so all of it is structured.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, logger); err != nil {
		slog.Error("nodekeep-agent failed", "error", err)
		os.Exit(1)
	}
}

func listen(path string) (net.Listener, error) {
	listener, err := agent.Activated()
	if listener != nil || err != nil {
		return listener, err
	}
	return agent.Listen(path)
}

func run(ctx context.Context, cfg config, logger *slog.Logger) error {
	collector := host.NewCollector()
	memory, err := collector.Memory()
	if err != nil {
		return fmt.Errorf("read host memory: %w", err)
	}
	listener, err := listen(cfg.socket)
	if err != nil {
		return err
	}

	info := version.Get()
	srv := agent.NewServer(agent.Options{
		Health:    agent.NewHealthProvider(info, time.Now()),
		Host:      collector,
		Engine:    docker.NewClient(cfg.dockerSocket, memory.Total),
		Audit:     audit.NewLog(logger, auditCapacity),
		Allowlist: cfg.allowlist,
	})

	slog.Info("nodekeep-agent started", "socket", listener.Addr().String(), "version", info.Version,
		"allowed_uids", cfg.allowlist.UIDs, "allowed_gids", cfg.allowlist.GIDs)
	return lifecycle.Serve(ctx, srv, listener, lifecycle.Options{
		Timeout:    lifecycle.ShutdownTimeout,
		OnShutdown: func() { slog.Info("nodekeep-agent shutting down") },
	})
}
