package lifecycle

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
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
