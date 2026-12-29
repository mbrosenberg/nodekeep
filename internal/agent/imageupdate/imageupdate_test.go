package imageupdate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// seen is a request that the fake registry has received.
type seen struct {
	method, host, target string
	header               http.Header
}

func (s seen) String() string { return s.method + " " + s.host + s.target }

// recorder remembers the requests of a test.
type recorder struct {
	mu       sync.Mutex
	requests []seen
}

func (r *recorder) add(request *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, seen{request.Method, request.Host, request.URL.RequestURI(), request.Header.Clone()})
}

func (r *recorder) all() []seen {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.requests)
}

func (r *recorder) count() int { return len(r.all()) }

// lines returns the requests as texts, such as "GET registry.example.net/v2/…".
func (r *recorder) lines() []string {
	var lines []string
	for _, request := range r.all() {
		lines = append(lines, request.String())
	}
	return lines
}

// newChecker returns a checker for which every registry is a server of this
// test, so that no request leaves the host. The connections are encrypted and
// verified, as outside of tests.
func newChecker(t *testing.T, config Config, handler http.HandlerFunc) (*Checker, *recorder) {
	t.Helper()
	record := &recorder{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record.add(r)
		handler(w, r)
	}))
	t.Cleanup(server.Close)

	transport := server.Client().Transport.(*http.Transport).Clone()
	address := server.Listener.Addr().String()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	// The certificate of the server is for this name.
	transport.TLSClientConfig.ServerName = "example.com"
	t.Cleanup(transport.CloseIdleConnections)

	config.Enabled, config.Transport = true, transport
	checker := New(config)
	t.Cleanup(checker.Close)
	return checker, record
}

func mustURL(t *testing.T, text string) *url.URL {
	t.Helper()
	address, err := url.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return address
}

// roundTripper is a transport without a network.
type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

// tagList answers with the tags of a repository.
func tagList(w http.ResponseWriter, tags ...string) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"name":"ignored","tags":["%s"]}`, strings.Join(tags, `","`))
}

// refresh asks about one image and returns the result.
func refresh(t *testing.T, checker *Checker, image Image) Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	results := checker.Refresh(ctx, []Image{image})
	if len(results) != 1 {
		t.Fatalf("Refresh returned %d results, want 1", len(results))
	}
	return results[0]
}

func TestNewerVersion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		reference string
		tags      []string
		request   string
		state     State
		available string
	}{
		{
			reference: "demo/budget:1.4.2", tags: []string{"1.4.1", "1.4.2", "1.5.0", "1.10.0", "1.11.0-rc1", "latest", "v2.0.0", "2.0"},
			request: "GET registry-1.docker.io/v2/demo/budget/tags/list?n=1000", state: StateAvailable, available: "1.10.0",
		},
		{
			reference: "nginx:1.27", tags: []string{"1.27", "1.26", "1.27.1", "mainline"},
			request: "GET registry-1.docker.io/v2/library/nginx/tags/list?n=1000", state: StateCurrent,
		},
		{
			reference: "registry.example.net/demo/photos:17-alpine", tags: []string{"17-alpine", "18-alpine", "18", "19-slim", "17.4-alpine"},
			request: "GET registry.example.net/v2/demo/photos/tags/list?n=1000", state: StateAvailable, available: "18-alpine",
		},
		{
			reference: "Registry.Example.NET:5000/team/app:v2.11", tags: []string{"v2.12", "2.13", "v3", "v2.12.1"},
			request: "GET registry.example.net:5000/v2/team/app/tags/list?n=1000", state: StateAvailable, available: "v2.12",
		},
		{
			// Tags that are none are ignored, whatever they contain.
			reference: "demo/notes:2", tags: []string{"3 ", "../4", "5\\n", "", strings.Repeat("9", 200)},
			request: "GET registry-1.docker.io/v2/demo/notes/tags/list?n=1000", state: StateCurrent,
		},
	}
	for _, test := range tests {
		t.Run(test.reference, func(t *testing.T) {
			t.Parallel()
			checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, _ *http.Request) { tagList(w, test.tags...) })
			before := time.Now()
			got := refresh(t, checker, Image{Reference: test.reference})
			want := Result{Reference: test.reference, CurrentTag: got.CurrentTag, AvailableTag: test.available, State: test.state, CheckedAt: got.CheckedAt}
			if got != want || got.CheckedAt.Before(before.Add(-time.Second)) || got.CheckedAt.After(time.Now()) {
				t.Errorf("result = %+v, want %+v", got, want)
			}
			if reference, _ := ParseReference(test.reference); got.CurrentTag != reference.Tag {
				t.Errorf("current tag = %q, want %q", got.CurrentTag, reference.Tag)
			}
			requests := record.all()
			if len(requests) != 1 || requests[0].String() != test.request {
				t.Fatalf("requests = %v, want %q", record.lines(), test.request)
			}
			header := requests[0].header
			if header.Get("User-Agent") != userAgent || header.Get("Authorization") != "" || header.Get("Cookie") != "" {
				t.Errorf("headers = %v, want the user agent and no credentials", header)
			}
		})
	}
}

func TestPagination(t *testing.T) {
	t.Parallel()
	checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("last") {
		case "":
			w.Header().Add("Link", `<https://registry.example.net/v2/demo/other/tags/list>; rel="previous"`)
			w.Header().Add("Link", `</v2/demo/budget/tags/list?last=1.4.2&n=1000>; rel="next"`)
			tagList(w, "1.4.1", "1.4.2")
		case "1.4.2":
			w.Header().Set("Link", `<https://registry.example.net/v2/demo/budget/tags/list?last=1.5.0&n=1000>; rel=next`)
			tagList(w, "1.5.0")
		case "1.5.0":
			// Neither another host nor another path continues the list.
			w.Header().Add("Link", `<https://other.example.net/v2/demo/budget/tags/list?last=1.6.0>; rel="next"`)
			tagList(w, "1.6.0")
		default:
			tagList(w, "9.9.9")
		}
	})
	got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"})
	if got.State != StateAvailable || got.AvailableTag != "1.6.0" {
		t.Errorf("result = %+v, want 1.6.0", got)
	}
	want := []string{
		"GET registry.example.net/v2/demo/budget/tags/list?n=1000",
		"GET registry.example.net/v2/demo/budget/tags/list?last=1.4.2&n=1000",
		"GET registry.example.net/v2/demo/budget/tags/list?last=1.5.0&n=1000",
	}
	if !slices.Equal(record.lines(), want) {
		t.Errorf("requests = %v, want %v", record.lines(), want)
	}
}

func TestPaginationIsBounded(t *testing.T) {
	t.Parallel()
	checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<`+r.URL.Path+`?n=1000>; rel="next"`)
		tagList(w, "1.5.0")
	})
	if got := refresh(t, checker, Image{Reference: "demo/budget:1.4.2"}); got.State != StateAvailable || got.AvailableTag != "1.5.0" {
		t.Errorf("result = %+v, want 1.5.0", got)
	}
	if record.count() != maxPages {
		t.Errorf("%d requests, want %d", record.count(), maxPages)
	}
}

func TestNextPage(t *testing.T) {
	t.Parallel()
	current := mustURL(t, "https://registry.example.net/v2/demo/budget/tags/list?n=1000")
	for link, want := range map[string]string{
		`</v2/demo/budget/tags/list?last=a&n=1000>; rel="next"`: "https://registry.example.net/v2/demo/budget/tags/list?last=a&n=1000",
		`<?last=a>; rel=next`: "https://registry.example.net/v2/demo/budget/tags/list?last=a",
		`</v2/x>; rel="first", <https://registry.example.net/v2/demo/budget/tags/list?last=b>; REL="NEXT"; title="more"`: "https://registry.example.net/v2/demo/budget/tags/list?last=b",
		``:                                   "",
		`</v2/demo/budget/tags/list?last=a>`: "",
		`</v2/demo/budget/tags/list?last=a>; rel="prev"`:                                  "",
		`</v2/demo/budget/tags/list?last=a>; rel="nextpage"`:                              "",
		`</v2/demo/other/tags/list?last=a>; rel="next"`:                                   "",
		`</v2/_catalog>; rel="next"`:                                                      "",
		`<https://other.example.net/v2/demo/budget/tags/list?last=a>; rel="next"`:         "",
		`<http://registry.example.net/v2/demo/budget/tags/list?last=a>; rel="next"`:       "",
		`<//other.example.net/v2/demo/budget/tags/list>; rel="next"`:                      "",
		`<https://user@registry.example.net/v2/demo/budget/tags/list?last=a>; rel="next"`: "",
		`<` + strings.Repeat("a", maxHeaderBytes) + `>; rel="next"`:                       "",
	} {
		next, more := nextPage(current, http.Header{"Link": {link}})
		got := ""
		if more {
			got = next.String()
		}
		if got != want {
			t.Errorf("nextPage(%q) = %q, want %q", link, got, want)
		}
	}
}

func TestToken(t *testing.T) {
	t.Parallel()
	const token = "synthetic-token"
	checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Host == "auth.example.net" && r.URL.Path == "/token":
			query := r.URL.Query()
			if query.Get("service") != "registry.example.net" || query.Get("scope") != "repository:demo/budget:pull" || query.Get("account") != "" {
				t.Errorf("token request with %v", query)
			}
			if r.Header.Get("Authorization") != "" {
				t.Error("the token request carries credentials")
			}
			fmt.Fprintf(w, `{"token":%q,"expires_in":300}`, token)
		case r.Host != "registry.example.net":
			t.Errorf("request to %s", r.Host)
		case r.Header.Get("Authorization") != "Bearer "+token:
			// Registries name more than Nodekeep needs.
			w.Header().Set("WWW-Authenticate", `Bearer realm="https://auth.example.net/token",service="registry.example.net",scope="repository:demo/budget:pull,push"`)
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Query().Get("last") == "":
			w.Header().Set("Link", `</v2/demo/budget/tags/list?last=1.4.2>; rel="next"`)
			tagList(w, "1.4.2")
		default:
			tagList(w, "1.5.0")
		}
	})
	if got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"}); got.State != StateAvailable || got.AvailableTag != "1.5.0" {
		t.Errorf("result = %+v, want 1.5.0", got)
	}
	want := []string{
		"GET registry.example.net/v2/demo/budget/tags/list?n=1000",
		"GET auth.example.net/token?scope=repository%3Ademo%2Fbudget%3Apull&service=registry.example.net",
		"GET registry.example.net/v2/demo/budget/tags/list?n=1000",
		// The token serves for the rest of the list.
		"GET registry.example.net/v2/demo/budget/tags/list?last=1.4.2",
	}
	if !slices.Equal(record.lines(), want) {
		t.Errorf("requests = %v, want %v", record.lines(), want)
	}
}

func TestTokenInAccessTokenField(t *testing.T) {
	t.Parallel()
	checker, _ := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/auth/token":
			if r.URL.Query().Get("tenant") != "demo" {
				t.Errorf("the parameters of the realm are lost: %v", r.URL.Query())
			}
			fmt.Fprint(w, `{"access_token":"other-synthetic-token"}`)
		case r.Header.Get("Authorization") != "Bearer other-synthetic-token":
			w.Header().Set("WWW-Authenticate", `bearer realm="https://registry.example.net/auth/token?tenant=demo"`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			tagList(w, "1.4.2")
		}
	})
	if got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"}); got.State != StateCurrent {
		t.Errorf("result = %+v, want the current state", got)
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()
	const (
		login    = "The registry registry.example.net requires a login, and Nodekeep asks without one."
		unusable = "The registry registry.example.net sent an answer that Nodekeep cannot use."
	)
	unauthorized := func(challenge string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "registry.example.net" {
				http.Error(w, "secret-body-text", http.StatusForbidden)
				return
			}
			w.Header().Set("WWW-Authenticate", challenge)
			http.Error(w, "secret-body-text", http.StatusUnauthorized)
		}
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "secret-body-text", code) }
	}
	tests := []struct {
		name     string
		handler  http.HandlerFunc
		message  string
		requests int
	}{
		{"basic", unauthorized(`Basic realm="registry"`), login, 1},
		{"no challenge", status(http.StatusUnauthorized), login, 1},
		{"forbidden", status(http.StatusForbidden), login, 1},
		// A login service is asked only over an encrypted connection, and without a
		// user in its address.
		{"plain realm", unauthorized(`Bearer realm="http://auth.example.net/token"`), login, 1},
		{"realm with user", unauthorized(`Bearer realm="https://user:secret@auth.example.net/token"`), login, 1},
		{"realm without host", unauthorized(`Bearer realm="/token"`), login, 1},
		{"no realm", unauthorized(`Bearer service="registry.example.net"`), login, 1},
		{"token refused", unauthorized(`Bearer realm="https://auth.example.net/token"`), login, 2},
		{"token ignored", func(w http.ResponseWriter, r *http.Request) {
			if r.Host == "auth.example.net" {
				fmt.Fprint(w, `{"token":"synthetic-token"}`)
				return
			}
			unauthorized(`Bearer realm="https://auth.example.net/token"`)(w, r)
		}, login, 3},
		{"token with a line break", func(w http.ResponseWriter, r *http.Request) {
			if r.Host == "auth.example.net" {
				fmt.Fprint(w, `{"token":"synthetic\r\nX-Injected: 1"}`)
				return
			}
			unauthorized(`Bearer realm="https://auth.example.net/token"`)(w, r)
		}, unusable, 2},
		{"empty token", func(w http.ResponseWriter, r *http.Request) {
			if r.Host == "auth.example.net" {
				fmt.Fprint(w, `{}`)
				return
			}
			unauthorized(`Bearer realm="https://auth.example.net/token"`)(w, r)
		}, unusable, 2},
		{"not found", status(http.StatusNotFound), "The registry registry.example.net does not know the image.", 1},
		{"limited", status(http.StatusTooManyRequests), "The registry registry.example.net accepts no more requests at the moment.", 1},
		{"server error", status(http.StatusInternalServerError), "The registry registry.example.net answered with status 500.", 1},
		{"not json", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>secret-body-text</html>") }, unusable, 1},
		{"wrong type", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"tags":"1.5.0"}`) }, unusable, 1},
		{"too large", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"tags":["`+strings.Repeat("a", maxBodyBytes)+`"]}`)
		}, unusable, 1},
		{"redirect to a plain address", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://registry.example.net/v2/demo/budget/tags/list", http.StatusFound)
		}, "The registry registry.example.net redirects to an address that Nodekeep does not follow.", 1},
		{"endless redirects", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://registry.example.net"+r.URL.Path+"?again", http.StatusTemporaryRedirect)
		}, "The registry registry.example.net redirects to an address that Nodekeep does not follow.", maxRedirects + 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			checker, record := newChecker(t, Config{}, test.handler)
			got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"})
			if got.State != StateFailed || got.Message != test.message || got.AvailableTag != "" || got.CheckedAt.IsZero() {
				t.Errorf("result = %+v, want the failure %q", got, test.message)
			}
			if record.count() != test.requests {
				t.Errorf("requests = %v, want %d", record.lines(), test.requests)
			}
		})
	}
}

func TestRedirectIsFollowed(t *testing.T) {
	t.Parallel()
	checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "registry.example.net" {
			http.Redirect(w, r, "https://mirror.example.net"+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		tagList(w, "1.5.0")
	})
	if got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"}); got.State != StateAvailable || got.AvailableTag != "1.5.0" {
		t.Errorf("result = %+v, want 1.5.0", got)
	}
	if record.count() != 2 {
		t.Errorf("requests = %v, want two", record.lines())
	}
}

func TestSlowRegistry(t *testing.T) {
	t.Parallel()
	released := make(chan struct{})
	checker, _ := newChecker(t, Config{}, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-released:
		}
	})
	t.Cleanup(func() { close(released) })
	checker.requestTimeout = 50 * time.Millisecond

	start := time.Now()
	got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"})
	if got.State != StateFailed || got.Message != "The registry registry.example.net did not answer in time." {
		t.Errorf("result = %+v, want a timeout", got)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the answer took %s", elapsed)
	}
}

func TestSlowImage(t *testing.T) {
	t.Parallel()
	// Each page is fast, but there is no end to them within the time for an image.
	checker, _ := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		w.Header().Set("Link", `<`+r.URL.Path+`>; rel="next"`)
		tagList(w, "1.5.0")
	})
	checker.imageTimeout = 50 * time.Millisecond
	if got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"}); got.State != StateFailed || got.Message != "The registry registry.example.net did not answer in time." {
		t.Errorf("result = %+v, want a timeout", got)
	}
}

func TestUnreachableRegistry(t *testing.T) {
	t.Parallel()
	checker := New(Config{Enabled: true, Transport: roundTripper(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp 192.0.2.10:443: connect: connection refused")
	})})
	t.Cleanup(checker.Close)
	got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"})
	if got.State != StateFailed || got.Message != "The registry registry.example.net cannot be reached." {
		t.Errorf("result = %+v, want that the registry cannot be reached", got)
	}
}

func TestMessagesShowNothingOfTheAnswer(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusBadGateway} {
		checker, _ := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
			if r.Host == "auth.example.net" {
				fmt.Fprint(w, `{"token":"synthetic-token"}`)
				return
			}
			if r.Header.Get("Authorization") == "" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="https://auth.example.net/token?hint=secret-realm-text",service="secret-service-text"`)
				http.Error(w, "secret-body-text", http.StatusUnauthorized)
				return
			}
			http.Error(w, "secret-body-text", code)
		})
		got := refresh(t, checker, Image{Reference: "registry.example.net/demo/budget:1.4.2"})
		if got.State != StateFailed || strings.Contains(got.Message, "secret") || strings.Contains(got.Message, "synthetic-token") || strings.Contains(got.Message, "auth.example.net") {
			t.Errorf("status %d: result = %+v, want a failure without a part of the answer", code, got)
		}
	}
}

func TestDigest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		local     []string
		remote    string
		state     State
		available string
		message   string
		requests  int
	}{
		{name: "same", local: []string{"demo/notes@" + digestA}, remote: digestA, state: StateCurrent, requests: 1},
		{name: "one of several", local: []string{"registry.example.net/demo/notes@" + digestB, "demo/notes@" + digestA, "not a digest"}, remote: digestA, state: StateCurrent, requests: 1},
		{name: "without a name", local: []string{digestA}, remote: digestA, state: StateCurrent, requests: 1},
		{name: "moved", local: []string{"demo/notes@" + digestA}, remote: digestB, state: StateAvailable, available: "stable", requests: 1},
		{
			name: "no digest in the answer", local: []string{"demo/notes@" + digestA}, state: StateFailed, requests: 1,
			message: "The registry registry.example.net sent an answer that Nodekeep cannot use.",
		},
		{
			name: "something else in the answer", local: []string{"demo/notes@" + digestA}, remote: digestA + ", " + digestB, state: StateFailed, requests: 1,
			message: "The registry registry.example.net sent an answer that Nodekeep cannot use.",
		},
		// Without a digest of the local image there is nothing to compare, and
		// nothing to ask.
		{name: "no local digest", state: StateFailed, message: messageNoDigest},
		{name: "no valid local digest", local: []string{"demo/notes@sha256:abc", ""}, state: StateFailed, message: messageNoDigest},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodHead || r.URL.RequestURI() != "/v2/demo/notes/manifests/stable" {
					t.Errorf("request %s %s", r.Method, r.URL.RequestURI())
				}
				if accept := r.Header.Get("Accept"); !strings.Contains(accept, "application/vnd.oci.image.index.v1+json") || !strings.Contains(accept, "application/vnd.docker.distribution.manifest.list.v2+json") {
					t.Errorf("Accept = %q, want the lists of images for several platforms", accept)
				}
				if test.remote != "" {
					w.Header().Set("Docker-Content-Digest", test.remote)
				}
			})
			got := refresh(t, checker, Image{Reference: "registry.example.net/demo/notes:stable", Digests: test.local})
			if got.State != test.state || got.AvailableTag != test.available || got.Message != test.message || got.CurrentTag != "stable" {
				t.Errorf("result = %+v, want state %d, tag %q, message %q", got, test.state, test.available, test.message)
			}
			if got.CheckedAt.IsZero() != (test.requests == 0) {
				t.Errorf("checked at %s with %d requests", got.CheckedAt, test.requests)
			}
			if record.count() != test.requests {
				t.Errorf("requests = %v, want %d", record.lines(), test.requests)
			}
		})
	}
}

func TestDigestAfterPull(t *testing.T) {
	t.Parallel()
	checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Docker-Content-Digest", digestB)
	})
	image := Image{Reference: "demo/notes", Digests: []string{"demo/notes@" + digestA}}
	if got := refresh(t, checker, image); got.State != StateAvailable || got.AvailableTag != "latest" || got.CurrentTag != "latest" {
		t.Errorf("result = %+v, want an update of latest", got)
	}
	// The answer was about another local image.
	image.Digests = []string{"demo/notes@" + digestB}
	if got := refresh(t, checker, image); got.State != StateCurrent {
		t.Errorf("result after the pull = %+v, want the current state", got)
	}
	if record.count() != 2 {
		t.Errorf("requests = %v, want two", record.lines())
	}
}

func TestNoRegistryIsAsked(t *testing.T) {
	t.Parallel()
	checker, record := newChecker(t, Config{}, func(http.ResponseWriter, *http.Request) {})
	tests := []struct {
		reference string
		want      Result
	}{
		{"demo/budget@" + digestA, Result{State: StatePinned}},
		{"registry.example.net/demo/budget:1.4.2@" + digestA, Result{State: StatePinned, CurrentTag: "1.4.2"}},
		{digestA, Result{State: StateFailed, Message: messageImageID}},
		{"", Result{State: StateFailed, Message: messageReference}},
		{"demo/budget:1.4.2; rm -rf /", Result{State: StateFailed, Message: messageReference}},
		{"demo/../budget:1.4.2", Result{State: StateFailed, Message: messageReference}},
		{"../../etc/passwd", Result{State: StateFailed, Message: messageReference}},
		{"Demo/Budget:1.4.2", Result{State: StateFailed, Message: messageReference}},
		{"https://registry.example.net/demo/budget:1.4.2", Result{State: StateFailed, Message: messageReference}},
		{"registry.example.net/demo/budget:1.4.2?n=1", Result{State: StateFailed, Message: messageReference}},
		{"demo/budget:$(id)", Result{State: StateFailed, Message: messageReference}},
		{strings.Repeat("a", 600), Result{State: StateFailed, Message: messageReference}},
	}
	var images []Image
	for _, test := range tests {
		images = append(images, Image{Reference: test.reference, Digests: []string{"demo/budget@" + digestA}})
	}
	for _, results := range [][]Result{checker.Lookup(images), checker.Refresh(context.Background(), images)} {
		if len(results) != len(tests) {
			t.Fatalf("%d results, want %d", len(results), len(tests))
		}
		for i, test := range tests {
			test.want.Reference = test.reference
			if results[i] != test.want {
				t.Errorf("result for %q = %+v, want %+v", test.reference, results[i], test.want)
			}
		}
	}
	checker.Close()
	if record.count() != 0 {
		t.Errorf("requests = %v, want none", record.lines())
	}
}

func TestDisabled(t *testing.T) {
	t.Parallel()
	var (
		mu       sync.Mutex
		requests int
	)
	checker := New(Config{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		return nil, errors.New("no network in tests")
	})})
	images := []Image{{Reference: "demo/budget:1.4.2"}, {Reference: "demo/notes", Digests: []string{digestA}}}
	if checker.Enabled() {
		t.Error("the checker is enabled")
	}
	if results := checker.Lookup(images); results != nil {
		t.Errorf("Lookup = %+v, want nothing", results)
	}
	if results := checker.Refresh(context.Background(), images); results != nil {
		t.Errorf("Refresh = %+v, want nothing", results)
	}
	checker.Close()
	mu.Lock()
	defer mu.Unlock()
	if requests != 0 {
		t.Errorf("%d requests, want none", requests)
	}

	var none *Checker
	if none.Enabled() || none.Lookup(images) != nil || none.Refresh(context.Background(), images) != nil {
		t.Error("a missing checker answers")
	}
	none.Close()
}

func TestAnswersAreKept(t *testing.T) {
	t.Parallel()
	checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, _ *http.Request) { tagList(w, "1.5.0") })
	image := Image{Reference: "demo/budget:1.4.2"}
	first := refresh(t, checker, image)
	if second := refresh(t, checker, image); second != first || first.State != StateAvailable {
		t.Errorf("second result = %+v, want %+v", second, first)
	}
	if results := checker.Lookup([]Image{image, image}); len(results) != 2 || results[0] != first || results[1] != first {
		t.Errorf("Lookup = %+v, want %+v twice", results, first)
	}
	checker.Close()
	if record.count() != 1 {
		t.Errorf("requests = %v, want one", record.lines())
	}
}

func TestAnswersExpire(t *testing.T) {
	t.Parallel()
	checker, record := newChecker(t, Config{MaxAge: time.Nanosecond}, func(w http.ResponseWriter, _ *http.Request) { tagList(w, "1.5.0") })
	image := Image{Reference: "demo/budget:1.4.2"}
	refresh(t, checker, image)
	time.Sleep(time.Millisecond)
	if got := refresh(t, checker, image); got.State != StateAvailable {
		t.Errorf("result = %+v, want 1.5.0", got)
	}
	if record.count() != 2 {
		t.Errorf("requests = %v, want two", record.lines())
	}
}

func TestFailuresAreKeptForAShorterTime(t *testing.T) {
	t.Parallel()
	var (
		mu     sync.Mutex
		broken = true
	)
	handler := func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if broken {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		tagList(w, "1.5.0")
	}
	image := Image{Reference: "demo/budget:1.4.2"}

	patient, record := newChecker(t, Config{}, handler)
	refresh(t, patient, image)
	if got := refresh(t, patient, image); got.State != StateFailed || record.count() != 1 {
		t.Errorf("result = %+v after %v, want the failure of one request", got, record.lines())
	}

	eager, record := newChecker(t, Config{RetryAfter: time.Nanosecond}, handler)
	if got := refresh(t, eager, image); got.State != StateFailed {
		t.Errorf("result = %+v, want a failure", got)
	}
	mu.Lock()
	broken = false
	mu.Unlock()
	time.Sleep(time.Millisecond)
	if got := refresh(t, eager, image); got.State != StateAvailable || got.Message != "" || record.count() != 2 {
		t.Errorf("result = %+v after %v, want 1.5.0 from the second request", got, record.lines())
	}
}

func TestLookupDoesNotWait(t *testing.T) {
	t.Parallel()
	released := make(chan struct{})
	checker, record := newChecker(t, Config{}, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-released:
			tagList(w, "1.5.0")
		case <-r.Context().Done():
		}
	})
	images := []Image{{Reference: "demo/budget:1.4.2"}, {Reference: "demo/budget@" + digestA}}
	unknown := Result{Reference: "demo/budget:1.4.2", CurrentTag: "1.4.2"}

	// The registry does not answer before released is closed, so a Lookup that
	// returns has not waited for it.
	for range 3 {
		results := checker.Lookup(images)
		if len(results) != 2 || results[0] != unknown || results[1].State != StatePinned {
			t.Fatalf("Lookup = %+v, want an unknown and a pinned image", results)
		}
	}
	close(released)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Refresh waits for the request that Lookup has started.
	results := checker.Refresh(ctx, images)
	if len(results) != 2 || results[0].State != StateAvailable || results[0].AvailableTag != "1.5.0" {
		t.Fatalf("Refresh = %+v, want 1.5.0", results)
	}
	if later := checker.Lookup(images); later[0] != results[0] {
		t.Errorf("Lookup = %+v, want %+v", later[0], results[0])
	}
	checker.Close()
	if record.count() != 1 {
		t.Errorf("requests = %v, want one", record.lines())
	}
}

func TestOldAnswerWhileAsking(t *testing.T) {
	t.Parallel()
	var (
		mu       sync.Mutex
		answered bool
	)
	released := make(chan struct{})
	checker, _ := newChecker(t, Config{MaxAge: time.Nanosecond}, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		first := !answered
		answered = true
		mu.Unlock()
		if first {
			tagList(w, "1.5.0")
			return
		}
		select {
		case <-released:
			tagList(w, "1.6.0")
		case <-r.Context().Done():
		}
	})
	images := []Image{{Reference: "demo/budget:1.4.2"}}
	first := refresh(t, checker, images[0])
	time.Sleep(time.Millisecond)
	if results := checker.Lookup(images); results[0] != first || first.AvailableTag != "1.5.0" {
		t.Errorf("Lookup = %+v, want the old answer %+v", results[0], first)
	}
	close(released)
	if got := refresh(t, checker, images[0]); got.AvailableTag != "1.6.0" {
		t.Errorf("result = %+v, want 1.6.0", got)
	}
}

func TestClose(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	checker, record := newChecker(t, Config{}, func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	})
	images := []Image{{Reference: "demo/budget:1.4.2"}}
	checker.Lookup(images)
	<-started
	done := make(chan struct{})
	go func() {
		checker.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Close waits for the registry")
	}
	// An interrupted request says nothing about the registry, and nobody asks
	// after the end.
	want := Result{Reference: "demo/budget:1.4.2", CurrentTag: "1.4.2"}
	if results := checker.Lookup(images); results[0] != want {
		t.Errorf("Lookup = %+v, want %+v", results[0], want)
	}
	if results := checker.Refresh(context.Background(), images); results[0] != want {
		t.Errorf("Refresh = %+v, want %+v", results[0], want)
	}
	checker.Close()
	if record.count() != 1 {
		t.Errorf("requests = %v, want one", record.lines())
	}
}

func TestRefreshEndsWithItsContext(t *testing.T) {
	t.Parallel()
	checker, _ := newChecker(t, Config{}, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	results := checker.Refresh(ctx, []Image{{Reference: "demo/budget:1.4.2"}})
	// The registry had the time of the caller only, which is no failure of its own.
	if want := (Result{Reference: "demo/budget:1.4.2", CurrentTag: "1.4.2"}); len(results) != 1 || results[0] != want {
		t.Errorf("Refresh = %+v, want %+v", results, want)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Refresh took %s", elapsed)
	}
}

func TestConcurrentUse(t *testing.T) {
	t.Parallel()
	checker, _ := newChecker(t, Config{}, func(w http.ResponseWriter, _ *http.Request) { tagList(w, "1.5.0") })
	var images []Image
	for i := range 20 {
		images = append(images, Image{Reference: fmt.Sprintf("registry.example.net/demo/app%d:1.4.2", i)})
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			checker.Lookup(images)
			checker.Refresh(context.Background(), images)
		})
	}
	group.Wait()
	for _, result := range checker.Lookup(images) {
		if result.State != StateAvailable || result.AvailableTag != "1.5.0" {
			t.Errorf("result = %+v, want 1.5.0", result)
		}
	}
}

func TestBounds(t *testing.T) {
	t.Parallel()
	checker := New(Config{Enabled: true, Transport: roundTripper(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("no network in tests")
	})})
	t.Cleanup(checker.Close)

	// Of many images, only the first ones are asked about.
	var images []Image
	for i := range maxImages + 20 {
		images = append(images, Image{Reference: fmt.Sprintf("demo/app%d:1.4.2", i)})
	}
	results, jobs, waits := checker.plan(images, true, false)
	if len(results) != len(images) || len(jobs) != maxImages || len(waits) != 0 {
		t.Errorf("%d results and %d jobs, want %d and %d", len(results), len(jobs), len(images), maxImages)
	}
	for _, work := range jobs {
		checker.finish(work.key)
	}

	// The oldest answers make room for new ones.
	for i := range maxEntries + 20 {
		checker.store(fmt.Sprintf("key %d", i), Result{State: StateCurrent})
	}
	checker.mu.Lock()
	defer checker.mu.Unlock()
	if len(checker.entries) != maxEntries {
		t.Errorf("%d entries, want %d", len(checker.entries), maxEntries)
	}
	if _, kept := checker.entries[fmt.Sprintf("key %d", maxEntries+19)]; !kept {
		t.Error("the newest answer is gone")
	}
	if len(checker.pending) != 0 {
		t.Errorf("%d images are still asked about", len(checker.pending))
	}
}

func TestChallengeParameters(t *testing.T) {
	t.Parallel()
	header := func(values ...string) http.Header { return http.Header{"Www-Authenticate": values} }
	tests := []struct {
		header http.Header
		want   map[string]string
	}{
		{header(`Bearer realm="https://auth.example.net/token",service="registry.example.net",scope="repository:demo/budget:pull,push"`), map[string]string{
			"realm": "https://auth.example.net/token", "service": "registry.example.net", "scope": "repository:demo/budget:pull,push",
		}},
		{header(`Basic realm="registry"`, `BEARER Realm = "https://auth.example.net/token" , service=registry.example.net,error="a \"quoted\" word"`), map[string]string{
			"realm": "https://auth.example.net/token", "service": "registry.example.net", "error": `a "quoted" word`,
		}},
		// The first value counts.
		{header(`Bearer realm="https://auth.example.net/token",realm="https://other.example.net/token"`), map[string]string{"realm": "https://auth.example.net/token"}},
		{header(`Bearer realm="https://auth.example.net/token`), map[string]string{"realm": "https://auth.example.net/token"}},
		{header(`Bearer`), map[string]string{}},
		{header(`Bearer ,,=x,realm`), map[string]string{}},
		{header(`Basic realm="registry"`), nil},
		{header(`Bearer realm="` + strings.Repeat("a", maxHeaderBytes) + `"`), nil},
		{header(), nil},
	}
	for _, test := range tests {
		got, ok := bearerChallenge(test.header)
		if ok != (test.want != nil) || len(got) != len(test.want) {
			t.Errorf("bearerChallenge(%v) = %v, %v, want %v", test.header, got, ok, test.want)
			continue
		}
		for name, value := range test.want {
			if got[name] != value {
				t.Errorf("bearerChallenge(%v)[%q] = %q, want %q", test.header, name, got[name], value)
			}
		}
	}
}
