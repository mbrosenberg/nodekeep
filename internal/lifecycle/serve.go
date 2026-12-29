// Package lifecycle runs HTTP servers with graceful shutdown.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// ShutdownTimeout is how long the Nodekeep daemons let in-flight requests finish.
const ShutdownTimeout = 10 * time.Second

const (
	// streamGrace is how long streams go on after shutdown was requested, so that short
	// requests can finish.
	streamGrace = 2 * time.Second
	// bodyTimeout is how long a client may take to send the body of a request.
	// Bodies are small: the largest one that a daemon accepts has 128 KiB.
	bodyTimeout = 30 * time.Second
	// maxHeaderBytes bounds the header of a request. Cookies and the headers of
	// a reverse proxy fit many times.
	maxHeaderBytes = 64 << 10
)

// NewServer returns an HTTP server for handler with the limits shared by the
// Nodekeep daemons. A client cannot keep a connection open by sending a header
// or a body slowly, or not at all. Responses have no time limit, because some
// of them are streams.
func NewServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           bodyDeadline(handler, bodyTimeout),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// bodyDeadline gives the body of each request until timeout to arrive. The
// deadline ends with the body: a handler may take longer, and its response
// longer still.
func bodyDeadline(next http.Handler, timeout time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
			next.ServeHTTP(w, r)
			return
		}
		control := http.NewResponseController(w)
		if err := control.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			// A writer that knows no deadlines is not a connection.
			next.ServeHTTP(w, r)
			return
		}
		// Not lifted when the handler returns without reading the body: the server
		// then reads what is left of it, and needs the deadline too.
		r.Body = &deadlineBody{ReadCloser: r.Body, lift: func() { _ = control.SetReadDeadline(time.Time{}) }}
		next.ServeHTTP(w, r)
	})
}

// deadlineBody lifts the read deadline once all of the body was read.
type deadlineBody struct {
	io.ReadCloser
	lift func()
	once sync.Once
}

func (b *deadlineBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	if errors.Is(err, io.EOF) {
		b.once.Do(b.lift)
	}
	return n, err
}

// Serve runs srv on listener until ctx is canceled. It then gives requests
// ShutdownTimeout to finish, and cancels streams and all that still runs after streamGrace.
func Serve(ctx context.Context, srv *http.Server, listener net.Listener) error {
	requests, stopStreams := context.WithCancel(context.WithoutCancel(ctx))
	defer stopStreams()
	srv.BaseContext = func(net.Listener) context.Context { return requests }
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ShutdownTimeout)
	defer cancel()
	// A stream would otherwise never end. Its context is that of all other requests too,
	// so those get a moment to finish first.
	timer := time.AfterFunc(streamGrace, stopStreams)
	defer timer.Stop()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", errors.Join(err, srv.Close()))
	}
	return nil
}
