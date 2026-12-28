// Command nodekeep-agent is the privileged host daemon of Nodekeep. It listens
// only on a local Unix socket.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

const shutdownTimeout = 10 * time.Second

func main() {
	socket := flag.String("socket", "/run/nodekeep/agent.sock", "Unix socket path to listen on")
	showVersion := flag.Bool("version", false, "print version information and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("nodekeep-agent", version.Get())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *socket); err != nil {
		slog.Error("nodekeep-agent failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, socket string) error {
	listener, err := agent.Listen(socket)
	if err != nil {
		return err
	}

	info := version.Get()
	srv := &http.Server{
		Handler:           agent.NewHandler(agent.NewHealthProvider(info, time.Now())),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	slog.Info("nodekeep-agent started", "socket", socket, "version", info.Version)
	return lifecycle.Serve(ctx, srv, listener, shutdownTimeout, func() {
		slog.Info("nodekeep-agent shutting down")
	})
}
