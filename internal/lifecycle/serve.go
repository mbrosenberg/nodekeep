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
	// bodyTimeout is how long a client may send nothing before the body of a request is
	// complete.
	bodyTimeout = 30 * time.Second
	// bodyLimit is how long all of the body may take. The largest one that a daemon accepts
	// has 4 MiB, which also a slow line can send in this time.
	bodyLimit = 10 * time.Minute
	// maxHeaderBytes bounds the header of a request. Cookies and the headers of
	// a reverse proxy fit many times.
	maxHeaderBytes = 64 << 10
)

// NewServer returns an HTTP server for handler with the limits shared by the
// Nodekeep daemons. A client cannot keep a connection open for long by sending a
// header or a body slowly, or not at all. Responses have no time limit, because some
// of them are streams.
func NewServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           bodyDeadline(handler, bodyTimeout, bodyLimit),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// bodyDeadline ends a request if nothing of its body arrives for timeout, or if the body is
// not complete after limit. The deadline ends with the body: a handler may take longer, and
// its response longer still.
func bodyDeadline(next http.Handler, timeout, limit time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
			next.ServeHTTP(w, r)
			return
		}
		body := &deadlineBody{ReadCloser: r.Body, connection: http.NewResponseController(w), timeout: timeout, end: time.Now().Add(limit)}
		if err := body.extend(); err != nil {
			// A writer that knows no deadlines is not a connection.
			next.ServeHTTP(w, r)
			return
		}
		// Not lifted when the handler returns without reading the body: the server
		// then reads what is left of it, and needs the deadline too.
		r.Body = body
		next.ServeHTTP(w, r)
	})
}

// deadlineBody moves the read deadline on with all that arrives, and lifts it once all of the
// body was read.
type deadlineBody struct {
	io.ReadCloser
	connection *http.ResponseController
	timeout    time.Duration
	end        time.Time
	lift       sync.Once
}

func (b *deadlineBody) extend() error {
	deadline := time.Now().Add(b.timeout)
	if deadline.After(b.end) {
		deadline = b.end
	}
	return b.connection.SetReadDeadline(deadline)
}

func (b *deadlineBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	if errors.Is(err, io.EOF) {
		b.lift.Do(func() { _ = b.connection.SetReadDeadline(time.Time{}) })
	} else if n > 0 {
		_ = b.extend()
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
