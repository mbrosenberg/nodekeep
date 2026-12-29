package selfupgrade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mbrosenberg/nodekeep/internal/agent/latest"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// github is a server that answers like the API of GitHub. No test asks the real
// one.
type github struct {
	*httptest.Server
	requests atomic.Int32

	mu      sync.Mutex
	handler http.HandlerFunc
	headers []http.Header
}

// newGitHub returns a server that answers with handler.
func newGitHub(t *testing.T, handler http.HandlerFunc) *github {
	t.Helper()
	g := &github{handler: handler}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.requests.Add(1)
		g.mu.Lock()
		g.headers = append(g.headers, r.Header.Clone())
		handler := g.handler
		g.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(g.Close)
	return g
}

// answer replaces what the server answers with.
func (g *github) answer(handler http.HandlerFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.handler = handler
}

// latestURL is the address of the latest release on the server.
func (g *github) latestURL() string { return g.URL + "/repos/" + repository + "/releases/latest" }

// describes returns a handler that answers with a release.
func describes(fields map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fields)
	}
}

// published returns the description of a release as GitHub sends it.
func published(tag string) map[string]any {
	return map[string]any{
		"tag_name": tag, "name": "Nodekeep " + tag, "html_url": releasePages + "tag/" + tag,
		"body": "## Changes\r\n\r\n* The first change\r\n", "published_at": "2026-05-04T03:02:01Z",
		"draft": false, "prerelease": false, "author": map[string]any{"login": "release-bot"}, "assets": []any{},
	}
}

// checker returns an upgrader for an agent of the given version that asks the
// server for releases. The host can upgrade itself, so the message of its
// status is about the releases.
func (h *host) checker(version string, g *github) *Upgrader {
	return New(Config{Version: version, Script: h.script, StateDir: h.state, CheckReleases: true, ReleasesURL: g.latestURL()}, h.tracker)
}

func TestLatestRelease(t *testing.T) {
	h := newHost(t, "exit 0")
	g := newGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "hunter2"})
		describes(published("v0.3.1"))(w, r)
	})
	u := h.checker("0.3.0", g)
	before := time.Now().Add(-time.Second)
	status := u.Status(t.Context())
	if !status.Available || status.Message != "" || status.Current != "v0.3.0" || status.Latest != "v0.3.1" || !status.UpdateAvailable ||
		status.ReleaseURL != releasePages+"tag/v0.3.1" || status.ReleaseNotes != "## Changes\n\n* The first change" ||
		!status.PublishedAt.Equal(time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)) || status.CheckedAt.Before(before) || status.Last != nil {
		t.Errorf("status = %+v", status)
	}
	// The answer is used for hours.
	if again := u.Status(t.Context()); again != status || g.requests.Load() != 1 {
		t.Errorf("second status = %+v after %d requests", again, g.requests.Load())
	}

	// Something has changed, so the agent asks again. It keeps no cookies.
	u.releases.Invalidate()
	if status := u.Status(t.Context()); status.Latest != "v0.3.1" || g.requests.Load() != 2 {
		t.Errorf("status after the next check = %+v after %d requests", status, g.requests.Load())
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, header := range g.headers {
		if header.Get("Accept") != "application/vnd.github+json" || header.Get("User-Agent") != "nodekeep-agent" {
			t.Errorf("request headers = %v", header)
		}
		for _, name := range []string{"Authorization", "Cookie", "Referer"} {
			if header.Get(name) != "" {
				t.Errorf("the request has the header %s: %v", name, header)
			}
		}
	}
}

func TestUpdateAvailable(t *testing.T) {
	h := newHost(t, "exit 0")
	g := newGitHub(t, describes(published("v0.10.0")))
	for current, want := range map[string]bool{"0.9.9": true, "0.3.0": true, "0.10.0": false, "0.10.1": false, "1.0.0": false, "dev": false} {
		status := h.checker(current, g).Status(t.Context())
		if status.Latest != "v0.10.0" || status.UpdateAvailable != want {
			t.Errorf("status of %s = %+v, want an update: %v", current, status, want)
		}
	}
}

func TestCheckIsSwitchedOff(t *testing.T) {
	h := newHost(t, "exit 0")
	g := newGitHub(t, describes(published("v0.3.1")))
	u := New(Config{Version: "0.3.0", Script: h.script, StateDir: h.state, ReleasesURL: g.latestURL()}, h.tracker)
	status := u.Status(t.Context())
	if !status.Available || status.Message != "The search for a newer release is switched off." || status.Latest != "" ||
		status.UpdateAvailable || !status.CheckedAt.IsZero() || status.ReleaseURL != "" {
		t.Errorf("status = %+v", status)
	}
	if requests := g.requests.Load(); requests != 0 {
		t.Errorf("the agent has sent %d requests", requests)
	}
}

func TestReleaseProblems(t *testing.T) {
	change := func(name string, value any) http.HandlerFunc {
		fields := published("v0.3.1")
		fields[name] = value
		return describes(fields)
	}
	tests := map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"rate limit": {
			func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "hunter2: rate limit exceeded", http.StatusForbidden)
			},
			"GitHub answered with status 403",
		},
		"no release": {http.NotFound, "GitHub answered with status 404"},
		"no content": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }, "GitHub answered with status 204"},
		"not JSON": {
			func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>hunter2</html>")) },
			"the answer of GitHub is not the description of a release",
		},
		"another type": {
			func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`["hunter2"]`)) },
			"the answer of GitHub is not the description of a release",
		},
		"wrong types":   {change("tag_name", 3), "the answer of GitHub is not the description of a release"},
		"too large":     {change("body", "hunter2"+strings.Repeat("a", maxReleaseBytes)), "the answer of GitHub is too large"},
		"draft":         {change("draft", true), "the latest release is a draft or a prerelease"},
		"prerelease":    {change("prerelease", true), "the latest release is a draft or a prerelease"},
		"no tag":        {change("tag_name", ""), "the latest release has no version of the form v1.2.3"},
		"tag of an rc":  {change("tag_name", "v0.3.1-rc.1"), "the latest release has no version of the form v1.2.3"},
		"tag without v": {change("tag_name", "0.3.1"), "the latest release has no version of the form v1.2.3"},
		"tag with a command": {
			change("tag_name", "v0.3.1; echo hunter2"), "the latest release has no version of the form v1.2.3",
		},
		"tag with a line break": {change("tag_name", "v0.3.1\n"), "the latest release has no version of the form v1.2.3"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			h := newHost(t, "exit 0")
			u := h.checker("0.3.0", newGitHub(t, test.handler))
			if found, err := u.fetchRelease(t.Context()); err == nil || err.Error() != test.want {
				t.Errorf("fetchRelease() = %+v, %v, want the error %q", found, err, test.want)
			}
			status := u.Status(t.Context())
			if want := runs.Sentence("cannot look for a newer release: " + test.want); status.Message != want || !status.Available ||
				status.Latest != "" || status.UpdateAvailable || status.ReleaseURL != "" || status.ReleaseNotes != "" || !status.CheckedAt.IsZero() {
				t.Errorf("status = %+v, want the message %q", status, want)
			}
			if strings.Contains(status.Message, "hunter2") {
				t.Errorf("the message quotes the answer: %s", status.Message)
			}
		})
	}
}

func TestReleaseTimes(t *testing.T) {
	h := newHost(t, "exit 0")
	for _, value := range []any{nil, "", "yesterday", 1777777777} {
		fields := published("v0.3.1")
		fields["published_at"] = value
		found, err := h.checker("0.3.0", newGitHub(t, describes(fields))).fetchRelease(t.Context())
		// A number is not what GitHub sends, and a release without a time is fine.
		if _, isNumber := value.(int); isNumber != (err != nil) || !found.publishedAt.IsZero() {
			t.Errorf("published_at %v: %+v, %v", value, found, err)
		}
	}
}

func TestReleaseTimeout(t *testing.T) {
	h := newHost(t, "exit 0")
	g := newGitHub(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	u := h.checker("0.3.0", g)
	u.releaseTimeout = 50 * time.Millisecond
	start := time.Now()
	if _, err := u.fetchRelease(t.Context()); err == nil || err.Error() != "GitHub did not answer within 50ms" {
		t.Errorf("fetchRelease(): %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("fetchRelease() took %s", elapsed)
	}
	// A slow body is no better than a slow header.
	g.answer(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":`))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	if _, err := u.fetchRelease(t.Context()); err == nil || err.Error() != "GitHub did not answer within 50ms" {
		t.Errorf("fetchRelease() with a slow body: %v", err)
	}
}

func TestReleaseServerIsDown(t *testing.T) {
	h := newHost(t, "exit 0")
	g := newGitHub(t, describes(published("v0.3.1")))
	u := h.checker("0.3.0", g)
	g.Close()
	_, err := u.fetchRelease(t.Context())
	if err == nil || !strings.HasPrefix(err.Error(), "GitHub cannot be reached: ") || strings.Contains(err.Error(), "/repos/") || strings.Contains(err.Error(), "http://") {
		t.Errorf("fetchRelease(): %v", err)
	}
}

func TestReleaseRedirects(t *testing.T) {
	h := newHost(t, "exit 0")
	elsewhere := newGitHub(t, describes(published("v9.9.9")))
	g := newGitHub(t, nil)
	g.answer(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + repository + "/releases/latest":
			// A repository that was renamed answers like this.
			http.Redirect(w, r, "/repositories/1234/releases/latest", http.StatusMovedPermanently)
		case "/repositories/1234/releases/latest":
			describes(published("v0.3.1"))(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	u := h.checker("0.3.0", g)
	if found, err := u.fetchRelease(t.Context()); err != nil || found.version.String() != "v0.3.1" {
		t.Errorf("fetchRelease() on the same host = %+v, %v", found, err)
	}

	// Another host does not speak for GitHub.
	g.answer(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.latestURL(), http.StatusFound)
	})
	if found, err := u.fetchRelease(t.Context()); err == nil || err.Error() != "GitHub answered with a redirect to another host" {
		t.Errorf("fetchRelease() with a redirect to another host = %+v, %v", found, err)
	}
	if requests := elsewhere.requests.Load(); requests != 0 {
		t.Errorf("the other host got %d requests", requests)
	}
	// And a redirect does not go on forever.
	g.answer(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, r.URL.Path+"x", http.StatusFound) })
	before := g.requests.Load()
	if _, err := u.fetchRelease(t.Context()); err == nil || err.Error() != "GitHub answered with too many redirects" {
		t.Errorf("fetchRelease() with endless redirects: %v", err)
	}
	if requests := g.requests.Load() - before; requests > maxRedirects+1 {
		t.Errorf("the agent followed %d redirects", requests)
	}
}

func TestFailedCheckKeepsRelease(t *testing.T) {
	h := newHost(t, "exit 0")
	g := newGitHub(t, describes(published("v0.3.1")))
	u := h.checker("0.3.0", g)
	// Every look starts a check.
	u.releases = latest.New(time.Nanosecond, checkTimeout, u.checkRelease)
	first := u.Status(t.Context())
	if first.Latest != "v0.3.1" || first.Message != "" {
		t.Fatalf("status = %+v", first)
	}

	g.answer(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "hunter2", http.StatusBadGateway) })
	failed := u.Status(t.Context())
	if failed.Message != "Cannot look for a newer release: GitHub answered with status 502." || failed.Latest != "v0.3.1" || !failed.UpdateAvailable ||
		failed.ReleaseURL != first.ReleaseURL || !failed.CheckedAt.Equal(first.CheckedAt) {
		t.Errorf("status after a failed check = %+v", failed)
	}

	// The next check succeeds again.
	g.answer(describes(published("v0.4.0")))
	if status := u.Status(t.Context()); status.Message != "" || status.Latest != "v0.4.0" || status.ReleaseURL != releasePages+"tag/v0.4.0" || status.CheckedAt.Before(first.CheckedAt) {
		t.Errorf("status after the next check = %+v", status)
	}
}

func TestFirstCheckInProgress(t *testing.T) {
	h := newHost(t, "exit 0")
	release := make(chan struct{})
	g := newGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		describes(published("v0.3.1"))(w, r)
	})
	u := h.checker("0.3.0", g)
	// A caller that does not wait gets what is known, which is nothing yet.
	impatient, cancel := context.WithCancel(t.Context())
	cancel()
	if status := u.Status(impatient); status.Message != "The first search for a newer release is still in progress." || status.Latest != "" || !status.Available {
		t.Errorf("status during the first check = %+v", status)
	}
	close(release)
	if status := u.Status(t.Context()); status.Message != "" || status.Latest != "v0.3.1" {
		t.Errorf("status after the first check = %+v", status)
	}
}

func TestReleasePage(t *testing.T) {
	t.Parallel()
	tag := version{0, 3, 1}
	page := releasePages + "tag/v0.3.1"
	for named, want := range map[string]string{
		page: page,
		// GitHub names the page of the tag, but another page of the releases is fine.
		releasePages + "v0.3.1": releasePages + "v0.3.1",
		"":                      page,
		"https://example.com/":  page,
		"http://github.com/" + repository + "/releases/tag/v0.3.1":               page,
		"https://github.com.example.com/" + repository + "/releases/tag/v0.3.1":  page,
		"https://github.com:8443/" + repository + "/releases/tag/v0.3.1":         page,
		"https://alex:hunter2@github.com/" + repository + "/releases/tag/v0.3.1": page,
		"https://github.com/other/project/releases/tag/v0.3.1":                   page,
		"https://github.com/" + repository + "-fork/releases/tag/v0.3.1":         page,
		"https://github.com/" + repository + "/releases/../../../other/project":  page,
		"https://github.com/" + repository + "/releases/%2e%2e/%2e%2e/settings":  page,
		"https://github.com/" + repository + "/releases/tag/v0.3.1?next=example": page,
		"https://github.com/" + repository + "/releases/tag/v0.3.1#fragment":     page,
		"https://github.com/" + repository + "/releases/tag/v0.3.1\u202e":        page,
		"https://github.com/" + repository + "/releases/tag/v0.3.1\n":            page,
		"javascript:alert(1)//github.com/" + repository + "/releases/":           page,
		"//github.com/" + repository + "/releases/tag/v0.3.1":                    page,
		releasePages + strings.Repeat("a", maxURLBytes):                          page,
	} {
		if got := releasePage(tag, named); got != want {
			t.Errorf("releasePage(%q) = %q, want %q", named, got, want)
		}
	}
}

func TestCleanNotes(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"": "",
		"\r\n  ## Changes\r\n\r\n* One\t(two)\r\n": "## Changes\n\n* One\t(two)",
		"a\x00b\x07c\x1b[31md\x7f":                 "abc[31md",
		"left\u202eright\u200b\u2028\u2029!":       "leftright!",
		"valid \xff\xfe bytes":                     "valid \uFFFD bytes",
		"bare\rreturn":                             "barereturn",
	} {
		if got := cleanNotes(text); got != want {
			t.Errorf("cleanNotes(%q) = %q, want %q", text, got, want)
		}
	}
	long := cleanNotes(strings.Repeat("Nödekeep ", maxNotesBytes))
	if len(long) != maxNotesBytes-1 && len(long) != maxNotesBytes || !utf8.ValidString(long) || !strings.HasSuffix(long, "…") {
		t.Errorf("long notes have %d bytes, valid: %v", len(long), utf8.ValidString(long))
	}
	if short := strings.Repeat("a", maxNotesBytes); cleanNotes(short) != short {
		t.Error("notes of the maximum length were cut")
	}
}
