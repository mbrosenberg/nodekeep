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
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	})}
	listener := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	served := make(chan error, 1)
	// The request is released only once shutdown has begun.
	go func() {
		served <- Serve(ctx, srv, listener, Options{Timeout: 5 * time.Second, OnShutdown: func() { close(release) }})
	}()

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

func TestServeReportsShutdownTimeout(t *testing.T) {
	started := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	})}
	listener := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	served := make(chan error, 1)
	go func() { served <- Serve(ctx, srv, listener, Options{Timeout: 10 * time.Millisecond}) }()
	go func() {
		if resp, err := http.Get("http://" + listener.Addr().String()); err == nil {
			_ = resp.Body.Close()
		}
	}()

	<-started
	cancel()
	if err := <-served; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Serve() = %v, want deadline exceeded", err)
	}
}

func TestServeReportsListenerFailure(t *testing.T) {
	listener := listen(t)
	_ = listener.Close()
	if err := Serve(context.Background(), &http.Server{}, listener, Options{Timeout: time.Second}); err == nil {
		t.Error("Serve() on a closed listener = nil, want error")
	}
}

func TestServeAnswersWhileDraining(t *testing.T) {
	draining := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-draining:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
		}
	})}
	listener := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	served := make(chan error, 1)
	go func() {
		served <- Serve(ctx, srv, listener, Options{
			Drain: 500 * time.Millisecond, Timeout: time.Second, OnShutdown: func() { close(draining) },
		})
	}()

	cancel()
	<-draining
	// A new connection, as a health check of a reverse proxy would open.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get("http://" + listener.Addr().String())
	if err != nil {
		t.Fatalf("request while draining: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status while draining = %d, want 503", resp.StatusCode)
	}
	if err := <-served; err != nil {
		t.Errorf("Serve() = %v, want nil", err)
	}
	if _, err := client.Get("http://" + listener.Addr().String()); err == nil {
		t.Error("server still accepts connections after shutdown")
	}
}

// serveWithBodyDeadline runs handler behind a deadline for bodies and returns
// the address of the server.
func serveWithBodyDeadline(t *testing.T, timeout time.Duration, handler http.Handler) string {
	t.Helper()
	srv := NewServer(nil)
	srv.Handler = bodyDeadline(handler, timeout)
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
	address := serveWithBodyDeadline(t, 100*time.Millisecond, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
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

func TestBodyDeadlineEndsWithTheBody(t *testing.T) {
	const timeout = 100 * time.Millisecond
	address := serveWithBodyDeadline(t, timeout, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
