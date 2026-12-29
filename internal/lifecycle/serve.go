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

// Options control how Serve shuts down.
type Options struct {
	// Drain is how long the server keeps accepting requests after shutdown was
	// requested. A reverse proxy notices a failing readiness check only if the
	// server still answers it. Zero closes the listener at once.
	Drain time.Duration
	// Timeout is how long in-flight requests may take to finish after the
	// listener is closed.
	Timeout time.Duration
	// OnShutdown, if not nil, is called when shutdown is requested, before the
	// drain period.
	OnShutdown func()
}

// Serve runs srv on listener until ctx is canceled. It then drains and shuts
// down as described by opts.
func Serve(ctx context.Context, srv *http.Server, listener net.Listener, opts Options) error {
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	if opts.OnShutdown != nil {
		opts.OnShutdown()
	}
	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-time.After(opts.Drain):
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), opts.Timeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", errors.Join(err, srv.Close()))
	}
	return nil
}
