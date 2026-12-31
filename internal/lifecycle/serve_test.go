package lifecycle

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func listen(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return listener
}

func TestServeFinishesInFlightRequests(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		time.Sleep(50 * time.Millisecond)
		if err := r.Context().Err(); err != nil {
			t.Errorf("the request was canceled: %v", err)
		}
		_, _ = io.WriteString(w, "done")
	})}
	listener := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	served := make(chan error, 1)
	// The request is released only once shutdown has begun.
	srv.RegisterOnShutdown(func() { close(release) })
	go func() { served <- Serve(ctx, srv, listener) }()

	type result struct {
		body string
		err  error
	}
	response := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + listener.Addr().String())
		if err != nil {
			response <- result{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		response <- result{string(body), err}
	}()

	<-started
	cancel()
	if got := <-response; got.err != nil || got.body != "done" {
		t.Errorf("in-flight request = %q, %v; want done", got.body, got.err)
	}
	if err := <-served; err != nil {
		t.Errorf("Serve() = %v, want nil", err)
	}
}

func TestServeEndsStreams(t *testing.T) {
	started := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	})}
	listener := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	served := make(chan error, 1)
	go func() { served <- Serve(ctx, srv, listener) }()
	go func() {
		if resp, err := http.Get("http://" + listener.Addr().String()); err == nil {
			_ = resp.Body.Close()
		}
	}()

	<-started
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve() = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream keeps the server from stopping")
	}
}

func TestServeReportsListenerFailure(t *testing.T) {
	listener := listen(t)
	_ = listener.Close()
	if err := Serve(context.Background(), &http.Server{}, listener); err == nil {
		t.Error("Serve() on a closed listener = nil, want error")
	}
}

// serveWithBodyDeadline runs handler behind a deadline for bodies and returns
// the address of the server.
func serveWithBodyDeadline(t *testing.T, timeout, limit time.Duration, handler http.Handler) string {
	t.Helper()
	srv := NewServer(nil)
	srv.Handler = bodyDeadline(handler, timeout, limit)
	listener := listen(t)
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	return listener.Addr().String()
}

func TestNewServerBoundsRequests(t *testing.T) {
	srv := NewServer(http.NotFoundHandler())
	if srv.ReadHeaderTimeout <= 0 || srv.IdleTimeout <= 0 || srv.MaxHeaderBytes != maxHeaderBytes {
		t.Errorf("server = %+v, want limits for headers and idle connections", srv)
	}
	// Streams must be able to last.
	if srv.WriteTimeout != 0 || srv.ReadTimeout != 0 {
		t.Errorf("timeouts = %s and %s, want none for whole requests", srv.ReadTimeout, srv.WriteTimeout)
	}
}

func TestBodyThatNeverArrivesEndsTheRequest(t *testing.T) {
	read := make(chan error, 1)
	address := serveWithBodyDeadline(t, 100*time.Millisecond, time.Minute, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		read <- err
	}))
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// A header that promises more than the single byte that follows.
	if _, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: nodekeep\r\nContent-Length: 1000\r\n\r\nx"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-read:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("reading the body = %v, want a deadline error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handler still waits for the body")
	}
	// The server gives up the connection instead of waiting for the rest.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Errorf("the connection was not closed: %v", err)
	}
}

func TestSlowBody(t *testing.T) {
	const timeout, parts = time.Second, 15
	for name, test := range map[string]struct {
		limit time.Duration
		want  error
	}{
		"arrives if it goes on":     {time.Minute, nil},
		"ends the request some day": {timeout, os.ErrDeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			read := make(chan error, 1)
			address := serveWithBodyDeadline(t, timeout, test.limit, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err == nil && len(body) != parts {
					t.Errorf("the body has %d bytes, want %d", len(body), parts)
				}
				read <- err
			}))
			body, client := io.Pipe()
			go func() {
				// Together, the breaks are longer than the timeout.
				for range parts {
					time.Sleep(timeout / 10)
					if _, err := client.Write([]byte("x")); err != nil {
						return
					}
				}
				_ = client.Close()
			}()
			if resp, err := http.Post("http://"+address, "text/plain", body); err == nil {
				_ = resp.Body.Close()
			}
			if err := <-read; !errors.Is(err, test.want) {
				t.Errorf("reading the body = %v, want %v", err, test.want)
			}
		})
	}
}

func TestBodyDeadlineEndsWithTheBody(t *testing.T) {
	const timeout = 100 * time.Millisecond
	address := serveWithBodyDeadline(t, timeout, time.Minute, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading the body = %v", err)
		}
		// Slower than the deadline, like a handler that waits for a program. The
		// request must not be canceled meanwhile.
		select {
		case <-r.Context().Done():
			t.Error("the request was canceled after its body had arrived")
		case <-time.After(3 * timeout):
		}
		_, _ = w.Write(body)
	}))
	for _, body := range []string{"complete", ""} {
		resp, err := http.Post("http://"+address, "text/plain", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		echoed, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || string(echoed) != body {
			t.Errorf("response to %q = %q, %v", body, echoed, err)
		}
	}
}
