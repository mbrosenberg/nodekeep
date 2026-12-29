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
	"unicode"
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

// hostile is what a program that pretends to be Nodekeep could send to rewrite the
// terminal, or to make the text read as something else.
const hostile = "\x1b[2J\x1b]0;title\x07\u202e\u200b\u009b31m\r\n"

// assertPrintable fails if text could do more to a terminal than show itself.
func assertPrintable(t *testing.T, name, text string) {
	t.Helper()
	for _, r := range strings.TrimSuffix(text, "\n") {
		if !unicode.IsPrint(r) {
			t.Errorf("%s contains %U: %q", name, r, text)
			return
		}
	}
}

func TestPrintable(t *testing.T) {
	for text, want := range map[string]string{
		"":                          "",
		"Up 2 days (healthy)":       "Up 2 days (healthy)",
		"café → 日本語":                "café → 日本語",
		"a\x1b[31mred\x1b[0m":       "a?[31mred?[0m",
		"line\nbreak\tand\rreturn":  "line break and return",
		"right\u202eto left\u2066":  "right?to left?",
		"zero\u200bwidth\ufeff":     "zero?width?",
		"separator\u2028\u2029":     "separator??",
		"bell\x07 del\x7f c1\u009b": "bell? del? c1?",
		"not\xff UTF-8\xc3":         "not? UTF-8?",
		"kept \ufffd":               "kept \ufffd",
		"no-break\u00a0space":       "no-break?space",
	} {
		if got := printable(text); got != want {
			t.Errorf("printable(%q) = %q, want %q", text, got, want)
		}
	}
	long := printable(strings.Repeat("é", maxPrintable))
	if len(long) > maxPrintable || !strings.HasSuffix(long, "é…") {
		t.Errorf("a long text has %d bytes and ends in %q", len(long), long[len(long)-8:])
	}
}

// TestHealthOfImpostor checks that nothing of an answer reaches the terminal as it
// is. On the host, any user can listen on the port of the server.
func TestHealthOfImpostor(t *testing.T) {
	quoted := strings.NewReplacer("\x1b", `\u001b`, "\x07", `\u0007`, "\r", `\r`, "\n", `\n`).Replace(hostile)
	for name, test := range map[string]struct {
		code      int
		body      string
		out, fail string // what is printed, and the error
	}{
		"server": {http.StatusOK, `{"status":"ok","version":"1.2.3","commit":"abc1234"}`, `{"status":"ok","version":"1.2.3","commit":"abc1234"}` + "\n", ""},
		"agent": {http.StatusOK, `{"status":"HEALTH_STATUS_SERVING","version":"1.2.3","commit":"abc1234","startTime":"2026-01-02T03:04:05.5+01:00"}`,
			`{"status":"HEALTH_STATUS_SERVING","version":"1.2.3","commit":"abc1234","startTime":"2026-01-02T02:04:05.5Z"}` + "\n", ""},
		"other fields":      {http.StatusOK, `{"status":"ok","note":"` + quoted + `","startTime":"` + quoted + `"}`, `{"status":"ok"}` + "\n", ""},
		"hostile version":   {http.StatusOK, `{"status":"ok","version":"1.2.3` + quoted + `"}`, `{"status":"ok","version":"1.2.3?[2J?]0;title????31m  "}` + "\n", ""},
		"long version":      {http.StatusOK, `{"status":"ok","version":"` + strings.Repeat("9", 4096) + `"}`, `{"status":"ok","version":"` + strings.Repeat("9", 125) + `…"}` + "\n", ""},
		"hostile state":     {http.StatusOK, `{"status":"ok` + quoted + `"}`, "", `unhealthy: status "ok?[2J?]0;title????31m  "`},
		"other state":       {http.StatusOK, `{"status":"unavailable"}`, "", `unhealthy: status "unavailable"`},
		"no state":          {http.StatusOK, `{}`, "", `unhealthy: status ""`},
		"no JSON":           {http.StatusOK, hostile + "ok", "", "the answer is not a health report of Nodekeep"},
		"HTML":              {http.StatusOK, "<html>Sign in</html>", "", "the answer is not a health report of Nodekeep"},
		"a list":            {http.StatusOK, `["ok"]`, "", "the answer is not a health report of Nodekeep"},
		"too long":          {http.StatusOK, strings.Repeat(" ", 64<<10) + `{"status":"ok"}`, "", "the answer is not a health report of Nodekeep"},
		"unavailable":       {http.StatusServiceUnavailable, `{"status":"unavailable"}`, "", "unhealthy: HTTP 503 Service Unavailable: status unavailable"},
		"hostile failure":   {http.StatusServiceUnavailable, hostile, "", "unhealthy: HTTP 503 Service Unavailable"},
		"hostile not found": {http.StatusNotFound, `{"status":"` + quoted + `"}`, "", "unhealthy: HTTP 404 Not Found: status ?[2J?]0;title????31m  "},
		"claims to be fine": {http.StatusInternalServerError, `{"status":"ok"}`, "", "unhealthy: HTTP 500 Internal Server Error: status ok"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(respond(test.code, test.body))
			defer server.Close()
			var out bytes.Buffer
			err := run([]string{"health", "--server", server.URL}, &out, io.Discard)
			if out.String() != test.out {
				t.Errorf("output = %q, want %q", out.String(), test.out)
			}
			assertPrintable(t, "the output", out.String())
			if test.fail == "" {
				if err != nil {
					t.Errorf("run() = %v", err)
				}
				return
			}
			if err == nil || err.Error() != test.fail {
				t.Errorf("run() = %v, want %q", err, test.fail)
			}
			if err != nil {
				assertPrintable(t, "the error", err.Error())
			}
		})
	}
}

// TestHealthStatusLine checks that the reason of the status line, which is free
// text, is not printed either.
func TestHealthStatusLine(t *testing.T) {
	for code, want := range map[string]string{"200": "", "503": "unhealthy: HTTP 503 Service Unavailable: status ok"} {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = conn.Read(make([]byte, 4096))
			_, _ = io.WriteString(conn, "HTTP/1.1 "+code+" \x1b[2Jall is well\x1b[31m\r\nContent-Length: 15\r\nConnection: close\r\n\r\n"+`{"status":"ok"}`)
		}()
		var out bytes.Buffer
		err = run([]string{"health", "--server", "http://" + listener.Addr().String()}, &out, io.Discard)
		if text := out.String() + " " + printableError(err); strings.Contains(text, "all is well") || strings.Contains(text, "\x1b") {
			t.Errorf("status %s: the reason is printed: %q", code, text)
		}
		if (want == "") != (err == nil) || (err != nil && err.Error() != want) {
			t.Errorf("status %s: run() = %v, want %q", code, err, want)
		}
	}
}

func printableError(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
