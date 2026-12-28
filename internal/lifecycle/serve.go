// Package lifecycle runs HTTP servers with graceful shutdown.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// ShutdownTimeout is how long the Nodekeep daemons let in-flight requests finish.
const ShutdownTimeout = 10 * time.Second

// NewServer returns an HTTP server for handler with the connection timeouts
// shared by the Nodekeep daemons.
func NewServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// Serve runs srv on listener until ctx is canceled, then calls onShutdown (if
// not nil) and gives in-flight requests up to timeout to finish.
func Serve(ctx context.Context, srv *http.Server, listener net.Listener, timeout time.Duration, onShutdown func()) error {
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	if onShutdown != nil {
		onShutdown()
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", errors.Join(err, srv.Close()))
	}
	return nil
}
