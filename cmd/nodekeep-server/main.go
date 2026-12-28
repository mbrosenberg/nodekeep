// Command nodekeep-server is the unprivileged web gateway of Nodekeep.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/server"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

const shutdownTimeout = 10 * time.Second

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "TCP address to listen on")
	showVersion := flag.Bool("version", false, "print version information and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("nodekeep-server", version.Get())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *listen); err != nil {
		slog.Error("nodekeep-server failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, address string) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}

	info := version.Get()
	health := server.NewHealth(info)
	srv := &http.Server{
		Handler:           server.NewHandler(health),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	slog.Info("nodekeep-server started", "address", listener.Addr().String(), "version", info.Version)
	return lifecycle.Serve(ctx, srv, listener, shutdownTimeout, func() {
		slog.Info("nodekeep-server shutting down")
		health.SetReady(false)
	})
}
