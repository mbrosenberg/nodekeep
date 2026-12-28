package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func respond(code int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	})
}

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"version"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "nodekeepctl dev ") {
		t.Errorf("output = %q", out.String())
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"health", "--bogus"}, {"health", "extra"}} {
		if err := run(args, io.Discard, io.Discard); !errors.Is(err, errUsage) {
			t.Errorf("run(%q) = %v, want a usage error", args, err)
		}
	}
}

func TestHealthServer(t *testing.T) {
	healthy := httptest.NewServer(respond(http.StatusOK, `{"status":"ok"}`))
	defer healthy.Close()
	unhealthy := httptest.NewServer(respond(http.StatusServiceUnavailable, `{"status":"unavailable"}`))
	defer unhealthy.Close()

	var out bytes.Buffer
	// The trailing slash must not produce a double slash in the request path.
	if err := run([]string{"health", "--server", healthy.URL + "/"}, &out, io.Discard); err != nil {
		t.Errorf("healthy server: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != `{"status":"ok"}` {
		t.Errorf("output = %q", got)
	}
	if err := run([]string{"health", "--server", unhealthy.URL}, io.Discard, io.Discard); err == nil {
		t.Error("unhealthy server: want an error")
	}
}

func TestHealthRejectsRedirect(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "<html>Sign in</html>")
	}))
	defer proxy.Close()

	if err := run([]string{"health", "--server", proxy.URL}, io.Discard, io.Discard); err == nil {
		t.Error("redirect to a login page was reported as healthy")
	}
}

func TestHealthAgentSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: respond(http.StatusOK, `{"status":"HEALTH_STATUS_SERVING"}`)}
	go func() { _ = srv.Serve(listener) }()
	defer srv.Close()

	var out bytes.Buffer
	if err := run([]string{"health", "--socket", path}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "HEALTH_STATUS_SERVING") {
		t.Errorf("output = %q", out.String())
	}
}
