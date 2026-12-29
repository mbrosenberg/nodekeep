package openbao

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/openbao/openbaotest"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

var budget = secrets.Path{Scope: secrets.ScopeApps, Target: "budget", Topic: "db"}

func newClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	client, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.http.CloseIdleConnections)
	return client
}

// newFixture returns a server and a client with a token.
func newFixture(t *testing.T) (*openbaotest.Server, *Client) {
	t.Helper()
	server := openbaotest.New(t)
	return server, newClient(t, Config{Address: server.URL, TokenFile: openbaotest.WriteFile(t, openbaotest.Token+"\n")})
}

func atVersion(number int) *int { return &number }

func TestSecretLifecycle(t *testing.T) {
	server, client := newFixture(t)
	created, err := client.Put(t.Context(), budget, map[string]string{"DB_PASSWORD": "one", "DATABASE_URL": "two"}, atVersion(0))
	if err != nil {
		t.Fatal(err)
	}
	if created.Path != budget || created.Version != 1 || created.UpdatedAt.IsZero() || !slices.Equal(created.Keys, []string{"DATABASE_URL", "DB_PASSWORD"}) {
		t.Errorf("created = %+v", created)
	}
	for name, expected := range map[string]*int{"create again": atVersion(0), "outdated": atVersion(7)} {
		if _, err := client.Put(t.Context(), budget, map[string]string{"A": "x"}, expected); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v, want ErrConflict", name, err)
		}
	}
	if updated, err := client.Put(t.Context(), budget, map[string]string{"DB_PASSWORD": "three"}, atVersion(1)); err != nil || updated.Version != 2 {
		t.Errorf("update = %+v, %v", updated, err)
	}
	if updated, err := client.Put(t.Context(), budget, map[string]string{"DB_PASSWORD": "four"}, nil); err != nil || updated.Version != 3 {
		t.Errorf("update without a version = %+v, %v", updated, err)
	}
	if got := server.Entries["apps/budget/db"].Values; len(got) != 1 || got["DB_PASSWORD"] != "four" {
		t.Errorf("stored values = %v", got)
	}

	list, err := client.List(t.Context())
	if err != nil || len(list) != 1 || list[0].Version != 3 || !slices.Equal(list[0].Keys, []string{"DB_PASSWORD"}) {
		t.Errorf("List() = %+v, %v", list, err)
	}
	if err := client.Delete(t.Context(), budget); err != nil {
		t.Error(err)
	}
	if err := client.Delete(t.Context(), budget); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Delete() = %v, want ErrNotFound", err)
	}
	if list, err := client.List(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("List() of an empty engine = %+v, %v", list, err)
	}
	// Values can be written, but are never requested.
	for _, request := range server.Requests {
		if strings.HasPrefix(request, "GET secret/data") {
			t.Errorf("the client reads values: %s", request)
		}
	}
}

func TestListFollowsNamingScheme(t *testing.T) {
	server, client := newFixture(t)
	for _, name := range []string{
		"platform/traefik/cloudflare", "apps/photos/db", "apps/budget/db", // these three
		"apps/loose", "apps/budget/nested/deep", "apps/Upper/db", "other/budget/db", "root",
	} {
		server.Entries[name] = &openbaotest.Entry{Values: map[string]string{"KEY": "x"}, Version: 1}
	}
	server.Entries["apps/photos/db"].Deleted = true
	list, err := client.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, secret := range list {
		got = append(got, fmt.Sprint(secret.Path, " ", secret.Keys))
	}
	if want := []string{"secret/apps/budget/db [KEY]", "secret/apps/photos/db []", "secret/platform/traefik/cloudflare [KEY]"}; !slices.Equal(got, want) {
		t.Errorf("List() = %q, want %q", got, want)
	}
	status, err := client.Status(t.Context())
	if err != nil || status.Secrets == nil || *status.Secrets != 3 || status.Problem != nil || status.Version != "2.7.4" || !status.Initialized || status.Sealed {
		t.Errorf("Status() = %+v, %v", status, err)
	}
}

func TestInvalidInputIsNotSent(t *testing.T) {
	server, client := newFixture(t)
	values := map[string]string{"KEY": "x"}
	for _, path := range []secrets.Path{{}, {Scope: "apps", Target: "..", Topic: "db"}, {Scope: "sys", Target: "a", Topic: "b"}, {Scope: "apps", Target: "a/b", Topic: "c"}} {
		if _, err := client.Put(t.Context(), path, values, nil); !errors.Is(err, secrets.ErrInvalidPath) {
			t.Errorf("Put(%s) = %v", path, err)
		}
		if err := client.Delete(t.Context(), path); !errors.Is(err, secrets.ErrInvalidPath) {
			t.Errorf("Delete(%s) = %v", path, err)
		}
	}
	if _, err := client.Put(t.Context(), budget, map[string]string{"lower": "x"}, nil); !errors.Is(err, secrets.ErrInvalidKey) {
		t.Errorf("Put() with an invalid key = %v", err)
	}
	if len(server.Requests) != 0 {
		t.Errorf("requests = %q, want none", server.Requests)
	}
}

func TestStatusProblems(t *testing.T) {
	for name, tt := range map[string]struct {
		change        func(*openbaotest.Server)
		want          error
		wantReachable bool
	}{
		"sealed":          {func(s *openbaotest.Server) { s.Sealed = true }, ErrSealed, true},
		"not initialized": {func(s *openbaotest.Server) { s.Uninitialized = true }, ErrNotInitialized, true},
		"no engine":       {func(s *openbaotest.Server) { s.Engine = "" }, ErrNoEngine, true},
		"old engine":      {func(s *openbaotest.Server) { s.Engine = "1" }, ErrNoEngine, true},
		"denied":          {func(s *openbaotest.Server) { s.DenyRequests = true }, ErrDenied, true},
		"down":            {func(s *openbaotest.Server) { s.Close() }, ErrUnreachable, false},
		"another program": {func(s *openbaotest.Server) { s.Config.Handler = http.NotFoundHandler() }, ErrUnreachable, false},
	} {
		t.Run(name, func(t *testing.T) {
			server, client := newFixture(t)
			tt.change(server)
			status, err := client.Status(t.Context())
			if err != nil || !errors.Is(status.Problem, tt.want) || status.Reachable != tt.wantReachable || status.Secrets != nil {
				t.Errorf("Status() = %+v, %v; want the problem %v", status, err, tt.want)
			}
		})
	}
}

func TestNoWriteToOtherEngine(t *testing.T) {
	server, client := newFixture(t)
	server.Engine = "1"
	if _, err := client.Put(t.Context(), budget, map[string]string{"KEY": "x"}, nil); !errors.Is(err, ErrNoEngine) || len(server.Entries) != 0 {
		t.Errorf("Put() to KV version 1 = %v, stored %v; want ErrNoEngine and nothing", err, server.Entries)
	}
}

// TestTokenFileAppearsLater checks that the agent starts although the program that
// writes the token has not done so yet, for example because OpenBao is sealed.
func TestTokenFileAppearsLater(t *testing.T) {
	server := openbaotest.New(t)
	path := filepath.Join(t.TempDir(), "token")
	client := newClient(t, Config{Address: server.URL, TokenFile: path})
	if _, err := client.List(t.Context()); !errors.Is(err, ErrCredentials) {
		t.Errorf("List() without a token = %v, want ErrCredentials", err)
	}
	if err := os.WriteFile(path, []byte(openbaotest.Token), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := client.List(t.Context()); err != nil {
		t.Errorf("List() with the token = %v", err)
	}
}

// A new OpenBao has no AppRole before an administrator has initialized it.
func TestAppRoleFileAppearsLater(t *testing.T) {
	server := openbaotest.New(t)
	path := openbaotest.WriteFile(t, `{"role_id": "`+openbaotest.RoleID+`", "secret_id": "`+openbaotest.SecretID+`"}`)
	hidden := path + ".hidden"
	if err := os.Rename(path, hidden); err != nil {
		t.Fatal(err)
	}
	client := newClient(t, Config{Address: server.URL, AppRoleFile: path})
	if _, err := client.List(t.Context()); !errors.Is(err, ErrCredentials) {
		t.Errorf("without a file: %v, want ErrCredentials", err)
	}
	if err := os.Rename(hidden, path); err != nil {
		t.Fatal(err)
	}
	if _, err := client.List(t.Context()); err != nil {
		t.Errorf("with the file: %v", err)
	}
}

func TestAppRole(t *testing.T) {
	server := openbaotest.New(t)
	server.Tokens = nil
	working := server.Config.Handler
	role := openbaotest.WriteFile(t, `{"role_id": "`+openbaotest.RoleID+`", "secret_id": "`+openbaotest.SecretID+`"}`)
	client := newClient(t, Config{Address: server.URL, AppRoleFile: role})
	list := func(when string, wantLogins int) {
		t.Helper()
		if _, err := client.List(t.Context()); err != nil {
			t.Errorf("%s: %v", when, err)
		}
		if server.Logins != wantLogins {
			t.Errorf("%s: %d logins, want %d", when, server.Logins, wantLogins)
		}
	}
	list("first use", 1)
	list("second use", 1)
	server.Tokens = nil
	list("after the token was revoked", 2)
	client.login.ends = time.Now()
	list("after the token ended", 3)

	// A denied request causes one more login, and not a loop.
	server.DenyRequests = true
	if _, err := client.List(t.Context()); !errors.Is(err, ErrDenied) || server.Logins != 4 {
		t.Errorf("denied request = %v after %d logins", err, server.Logins)
	}
	server.Tokens, client.login.current = nil, ""
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	if _, err := client.List(t.Context()); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("login at a broken server = %v, want ErrNoAnswer", err)
	}
	server.Config.Handler = working
	server.RejectLogins = true
	if _, err := client.List(t.Context()); !errors.Is(err, ErrCredentials) {
		t.Errorf("rejected login = %v, want ErrCredentials", err)
	}
}

func TestTokenFileIsReadAgain(t *testing.T) {
	server := openbaotest.New(t)
	path := openbaotest.WriteFile(t, "s.old")
	client := newClient(t, Config{Address: server.URL, TokenFile: path})
	if _, err := client.List(t.Context()); !errors.Is(err, ErrDenied) {
		t.Errorf("List() with an unknown token = %v", err)
	}
	if err := os.WriteFile(path, []byte(openbaotest.Token), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := client.List(t.Context()); err != nil {
		t.Errorf("List() with the new token = %v", err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := client.List(t.Context()); !errors.Is(err, ErrCredentials) {
		t.Errorf("List() with a readable token file = %v, want ErrCredentials", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+r.URL.Path, code)
		}))
		token := newClient(t, Config{Address: server.URL, TokenFile: openbaotest.WriteFile(t, openbaotest.Token)})
		role := newClient(t, Config{Address: server.URL, AppRoleFile: openbaotest.WriteFile(t, `{"role_id": "a", "secret_id": "b"}`)})
		if _, err := token.Put(t.Context(), budget, map[string]string{"KEY": "x"}, nil); !errors.Is(err, ErrRejected) {
			t.Errorf("Put() with a %d redirect = %v, want ErrRejected", code, err)
		}
		if _, err := role.List(t.Context()); !errors.Is(err, ErrCredentials) {
			t.Errorf("login with a %d redirect = %v, want ErrCredentials", code, err)
		}
		if status, _ := token.Status(t.Context()); status.Reachable {
			t.Errorf("a server that redirects with %d counts as OpenBao", code)
		}
		server.Close()
	}
	if reached {
		t.Error("a request reached the target of a redirect")
	}
}

// TestNothingLeaks lets every request fail in every way, on a server that quotes
// what it receives.
func TestNothingLeaks(t *testing.T) {
	const value = "correct-horse-battery-staple"
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	check := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: no error", name)
			return
		}
		for _, text := range []string{value, openbaotest.Token, openbaotest.SecretID} {
			if strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), text) || strings.Contains(logs.String(), text) {
				t.Errorf("%s: %q appears in %q or in the log %s", name, text, err, &logs)
			}
		}
	}
	for _, status := range []int{200, 204, 400, 401, 403, 404, 405, 429, 500, 502, 503} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body bytes.Buffer
			_, _ = body.ReadFrom(r.Body)
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"errors": [%q, %q]} trailing`, body.String(), r.Header.Get("X-Vault-Token"))
		}))
		client := newClient(t, Config{Address: server.URL, TokenFile: openbaotest.WriteFile(t, openbaotest.Token)})
		role := newClient(t, Config{Address: server.URL, AppRoleFile: openbaotest.WriteFile(t, `{"role_id": "a", "secret_id": "`+openbaotest.SecretID+`"}`)})
		_, err := client.Put(t.Context(), budget, map[string]string{"KEY": value}, nil)
		check(fmt.Sprint("put ", status), err)
		check(fmt.Sprint("delete ", status), client.Delete(t.Context(), budget))
		_, err = role.Put(t.Context(), budget, map[string]string{"KEY": value}, nil)
		check(fmt.Sprint("login ", status), err)
		server.Close()
		_, err = client.Put(t.Context(), budget, map[string]string{"KEY": value}, nil)
		check("server is down", err)
	}
	_, err := newClient(t, Config{Address: "http://127.0.0.1:1", TokenFile: openbaotest.WriteFile(t, openbaotest.Token)}).
		Put(t.Context(), budget, map[string]string{value: value}, nil)
	check("value in the wrong field", err)
	for _, content := range []string{`{"role_id": "a", "secret_id": 1, "x": "` + openbaotest.SecretID + `"}`, openbaotest.SecretID} {
		_, err = New(Config{Address: "http://127.0.0.1:1", AppRoleFile: openbaotest.WriteFile(t, content)})
		check("malformed AppRole file", err)
	}
	_, err = New(Config{Address: "http://127.0.0.1:1", TokenFile: openbaotest.WriteFile(t, openbaotest.Token+"\n"+openbaotest.Token)})
	check("malformed token file", err)
}

func TestSlowServer(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	client := newClient(t, Config{Address: server.URL, TokenFile: openbaotest.WriteFile(t, openbaotest.Token)})
	client.http.Timeout = 20 * time.Millisecond
	if _, err := client.Put(t.Context(), budget, map[string]string{"KEY": "x"}, nil); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("Put() = %v, want ErrNoAnswer", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.Status(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Status() of a canceled request = %v", err)
	}
}

func TestLargeResponseIsRejected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte(" "), maxResponseBytes+1))
		_, _ = w.Write([]byte(`{"data": {}}`))
	}))
	defer server.Close()
	client := newClient(t, Config{Address: server.URL, TokenFile: openbaotest.WriteFile(t, openbaotest.Token)})
	if _, err := client.List(t.Context()); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("List() = %v, want ErrNoAnswer", err)
	}
}

func TestTLS(t *testing.T) {
	fake := openbaotest.New(t)
	server := httptest.NewTLSServer(fake.Config.Handler)
	defer server.Close()
	server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	token := openbaotest.WriteFile(t, openbaotest.Token)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := newClient(t, Config{Address: server.URL, CAFile: ca, TokenFile: token}).List(t.Context()); err != nil {
		t.Errorf("List() with the CA file = %v", err)
	}
	before := len(fake.Requests)
	status, err := newClient(t, Config{Address: server.URL, TokenFile: token}).Status(t.Context())
	if err != nil || status.Reachable || !errors.Is(status.Problem, ErrCertificate) || len(fake.Requests) != before {
		t.Errorf("Status() without the CA file = %+v, %v", status, err)
	}
}

func TestUnixSocket(t *testing.T) {
	fake := openbaotest.New(t)
	socket := filepath.Join(t.TempDir(), "openbao.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(fake.Config.Handler)
	server.Listener = listener
	server.Start()
	defer server.Close()
	client := newClient(t, Config{Address: "unix://" + socket, TokenFile: openbaotest.WriteFile(t, openbaotest.Token)})
	if status, err := client.Status(t.Context()); err != nil || status.Problem != nil {
		t.Errorf("Status() = %+v, %v", status, err)
	}
}

func TestNewRejectsInvalidSettings(t *testing.T) {
	token := openbaotest.WriteFile(t, openbaotest.Token)
	readable := openbaotest.WriteFile(t, openbaotest.Token)
	if err := os.Chmod(readable, 0o644); err != nil {
		t.Fatal(err)
	}
	const local = "http://127.0.0.1:8200"
	for name, cfg := range map[string]Config{
		"no address":          {TokenFile: token},
		"plain HTTP":          {Address: "http://bao.example.net:8200", TokenFile: token},
		"credentials in URL":  {Address: "https://user:pass@bao.example.net", TokenFile: token},
		"path in URL":         {Address: "https://bao.example.net/v1", TokenFile: token},
		"query in URL":        {Address: "https://bao.example.net/?a=b", TokenFile: token},
		"other scheme":        {Address: "ftp://localhost", TokenFile: token},
		"relative socket":     {Address: "unix://openbao.sock", TokenFile: token},
		"no credentials":      {Address: local},
		"two credentials":     {Address: local, TokenFile: token, AppRoleFile: token},
		"readable token file": {Address: local, TokenFile: readable},
		"directory":           {Address: local, TokenFile: t.TempDir()},
		"empty token file":    {Address: local, TokenFile: openbaotest.WriteFile(t, "\n")},
		"large token file":    {Address: local, TokenFile: openbaotest.WriteFile(t, strings.Repeat("x", maxCredentialBytes+1))},
		"token as AppRole":    {Address: local, AppRoleFile: token},
		"CA without TLS":      {Address: local, TokenFile: token, CAFile: token},
		"invalid CA":          {Address: "https://bao.example.net", TokenFile: token, CAFile: token},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	for _, address := range []string{local, "http://[::1]:8200", "http://localhost:8200/", "https://bao.example.net:8200", "unix:///run/openbao/openbao.sock"} {
		if _, err := New(Config{Address: address, TokenFile: token}); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestRead(t *testing.T) {
	server, client := newFixture(t)
	server.Readable = true
	server.Entries["apps/budget/db"] = &openbaotest.Entry{Values: map[string]string{"DB_PASSWORD": "correct horse"}, Version: 4}
	server.Entries["apps/budget/old"] = &openbaotest.Entry{Values: map[string]string{"KEY": "gone"}, Version: 2, Deleted: true}

	values, version, err := client.Read(t.Context(), budget)
	if err != nil || version != 4 || len(values) != 1 || values["DB_PASSWORD"] != "correct horse" {
		t.Errorf("Read = %d values, version %d, %v", len(values), version, err)
	}
	for name, path := range map[string]secrets.Path{
		"missing": {Scope: secrets.ScopeApps, Target: "budget", Topic: "none"},
		"deleted": {Scope: secrets.ScopeApps, Target: "budget", Topic: "old"},
	} {
		if _, _, err := client.Read(t.Context(), path); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}
	// Nothing outside the naming scheme is asked for.
	before := len(server.Requests)
	if _, _, err := client.Read(t.Context(), secrets.Path{Scope: "sys", Target: "policies", Topic: "acl"}); !errors.Is(err, secrets.ErrInvalidPath) {
		t.Errorf("invalid path: %v, want ErrInvalidPath", err)
	}
	if len(server.Requests) != before {
		t.Errorf("an invalid path was sent: %q", server.Requests[before:])
	}
}

// A policy that does not permit reading is the default, and the error says what
// to change. It does not contain what the server answered.
func TestReadNeedsItsOwnPermission(t *testing.T) {
	server, client := newFixture(t)
	server.Entries["apps/budget/db"] = &openbaotest.Entry{Values: map[string]string{"DB_PASSWORD": "correct horse"}, Version: 1}
	values, _, err := client.Read(t.Context(), budget)
	if !errors.Is(err, ErrReadDenied) || values != nil {
		t.Errorf("Read = %v, %v, want ErrReadDenied", values, err)
	}
	if strings.Contains(err.Error(), "permission denied") {
		t.Errorf("the error quotes the server: %v", err)
	}
}
