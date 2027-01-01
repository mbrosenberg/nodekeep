package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	commit = "0123456789012345678901234567890123456789"
	blob   = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
)

type answers func(r *http.Request) (int, string)

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := a(r)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
}

func client(token string, answer answers) *Client {
	c := New(func(context.Context) (string, error) { return token, nil })
	c.HTTP.Transport = answer
	return c
}

// TestAddresses checks what the client asks for, and that the names of others stay in their place.
func TestAddresses(t *testing.T) {
	var asked []string
	answer := answers(func(r *http.Request) (int, string) {
		if r.URL.Host != "api.github.com" && r.Header.Get("Authorization") != "" {
			t.Errorf("the token goes to %s", r.URL.Host)
		}
		asked = append(asked, r.URL.Host+r.URL.RequestURI())
		return http.StatusOK, "[]"
	})
	file := Entry{Path: "a b/50%#?.yml", ID: blob}
	for _, token := range []string{"", "secret"} {
		c := client(token, answer)
		_, _ = (&Tree{client: c, name: "example/ops", commit: commit, token: token}).Content(t.Context(), file)
		_, _ = c.File(t.Context(), "example/ops", file.Path, "feature/x&y")
		_, _ = c.Head(t.Context(), "example/ops", "feature/x?")
		_, _ = c.LastChange(t.Context(), "example/ops", file.Path, "main&path=x")
	}
	api := []string{
		"api.github.com/repos/example/ops/contents/a%20b/50%25%23%3F.yml?ref=feature%2Fx%26y",
		"api.github.com/repos/example/ops/commits/feature%2Fx%3F",
		"api.github.com/repos/example/ops/commits?path=a+b%2F50%25%23%3F.yml&per_page=1&sha=main%26path%3Dx",
	}
	want := slices.Concat([]string{"raw.githubusercontent.com/example/ops/" + commit + "/a%20b/50%25%23%3F.yml"}, api, []string{"api.github.com/repos/example/ops/git/blobs/" + blob}, api)
	if !slices.Equal(asked, want) {
		t.Errorf("asked for\n%s\nwant\n%s", strings.Join(asked, "\n"), strings.Join(want, "\n"))
	}
	if page := Page("example/ops", file.Path, "feature/x"); page != "https://github.com/example/ops/blob/feature/x/a%20b/50%25%23%3F.yml" {
		t.Errorf("Page() = %s", page)
	}
}

func TestAnswers(t *testing.T) {
	for name, test := range map[string]struct {
		token  string
		status int
		body   string
		want   error
	}{
		"limited":             {"", http.StatusForbidden, "API rate limit exceeded for 192.0.2.1", ErrLimited},
		"limited with token":  {"x", http.StatusForbidden, "You have exceeded a secondary rate limit", ErrLimited},
		"too many":            {"x", http.StatusTooManyRequests, "", ErrLimited},
		"no right":            {"x", http.StatusForbidden, "Resource not accessible by personal access token", ErrRefused},
		"ended":               {"x", http.StatusUnauthorized, "Bad credentials", ErrDenied},
		"empty repository":    {"", http.StatusConflict, "Git Repository is empty.", ErrNotFound},
		"no such branch":      {"", http.StatusUnprocessableEntity, "No commit found for SHA: x", ErrNotFound},
		"broken":              {"", http.StatusBadGateway, "", ErrAnswer},
		"something else":      {"", http.StatusOK, "<html>", ErrAnswer},
		"nothing with a name": {"", http.StatusOK, "../../../x", ErrAnswer},
	} {
		if _, err := client(test.token, func(*http.Request) (int, string) { return test.status, test.body }).Head(t.Context(), "example/ops", "main"); !errors.Is(err, test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLastChange(t *testing.T) {
	at := time.Date(2026, 12, 12, 19, 40, 0, 0, time.UTC)
	for body, want := range map[string]Commit{
		`[]`: {},
		`[{"sha": "` + commit + `", "commit": {"committer": {"date": "2026-12-12T19:40:00Z"}}}]`: {commit, at},
	} {
		if got, err := client("", func(*http.Request) (int, string) { return http.StatusOK, body }).LastChange(t.Context(), "example/ops", "x.yml", "main"); err != nil || got != want {
			t.Errorf("LastChange() = %v, %v", got, err)
		}
	}
	if _, err := client("", func(*http.Request) (int, string) { return http.StatusOK, `[{"sha": "../x"}]` }).LastChange(t.Context(), "example/ops", "x.yml", "main"); !errors.Is(err, ErrAnswer) {
		t.Errorf("LastChange() accepts a strange commit: %v", err)
	}
}

// TestTree reads what GitHub answers for a repository, also if the answer is cut.
func TestTree(t *testing.T) {
	entry := func(path, mode, kind, id string) string {
		return fmt.Sprintf(`{"path": %q, "mode": %q, "type": %q, "sha": %q, "size": 7, "url": "https://example.com"}`, path, mode, kind, id)
	}
	tree := func(end string, entries ...string) string {
		return `{"sha": "` + commit + `", "url": "x", "tree": [` + strings.Join(entries, ", ") + end
	}
	site := entry("site.yml", "100644", "blob", blob)
	large := make([]string, 60_000)
	for i := range large {
		large[i] = entry(fmt.Sprintf("folder/%d.yml", i), "100644", "blob", blob)
	}
	for name, test := range map[string]struct {
		body     string
		files    int
		complete bool
	}{
		"all":             {tree(`], "truncated": false}`, site, entry("run.yml", "100755", "blob", blob)), 2, true},
		"no files":        {tree(`], "truncated": false}`, entry("a", "040000", "tree", blob), entry("a.yml", "120000", "blob", blob), entry("b.yml", "160000", "commit", blob), entry("c.yml", "100644", "blob", "../x")), 0, true},
		"cut by GitHub":   {tree(`], "truncated": true}`, site), 1, false},
		"cut in an entry": {tree(`, {"path": "x`, site), 1, false},
		"cut at the end":  {tree(`]`, site), 1, false},
		"very large":      {tree(`], "truncated": false}`, large...), -1, false},
	} {
		tree, err := client("", func(*http.Request) (int, string) { return http.StatusOK, test.body }).Tree(t.Context(), "example/ops", commit)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		files, complete := tree.Files, tree.Complete
		if complete != test.complete || test.files >= 0 && len(files) != test.files || test.files < 0 && len(files) < 10_000 {
			t.Errorf("%s: %d files, complete %t", name, len(files), complete)
		}
	}
	for _, body := range []string{"", "[]", "{}", `{"tree": 5}`, "<html>"} {
		if _, err := client("", func(*http.Request) (int, string) { return http.StatusOK, body }).Tree(t.Context(), "example/ops", commit); !errors.Is(err, ErrAnswer) {
			t.Errorf("Tree() of %q = %v", body, err)
		}
	}
}

// TestRefusedToken checks that a token that has ended or lacks a right is not in the way of what
// everyone may read, and that it is the reason where it is one.
func TestRefusedToken(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		refused := map[int]error{http.StatusUnauthorized: ErrDenied, http.StatusForbidden: ErrRefused}[status]
		asked, tokens := 0, 0
		c := client("", func(r *http.Request) (int, string) {
			asked++
			path, private := strings.CutPrefix(r.URL.Path, "/repos/example/budget")
			if !private {
				path = strings.TrimPrefix(r.URL.Path, "/repos/example/ops")
			}
			switch {
			case r.Header.Get("Authorization") != "":
				return status, "Bad credentials"
			case r.URL.Host == "raw.githubusercontent.com":
				return http.StatusOK, "content"
			case private || strings.HasPrefix(path, "/releases"):
				return http.StatusNotFound, ""
			case strings.HasPrefix(path, "/git/trees/"):
				return http.StatusOK, `{"tree": [{"path": "a.yml", "mode": "100644", "type": "blob", "sha": "` + blob + `"}], "truncated": false}`
			case path == "/commits/main":
				return http.StatusOK, commit
			}
			return http.StatusOK, "{}"
		})
		c.Token = func(context.Context) (string, error) {
			tokens++
			return "old", nil
		}
		if head, err := c.Head(t.Context(), "example/ops", "main"); err != nil || head != commit {
			t.Errorf("Head() = %s, %v", head, err)
		}
		tree, err := c.Tree(t.Context(), "example/ops", commit)
		if err != nil {
			t.Fatal(err)
		}
		asked, tokens = 0, 0
		for range 3 {
			if content, err := tree.Content(t.Context(), tree.Files[0]); err != nil || content != "content" {
				t.Errorf("Content() = %s, %v", content, err)
			}
		}
		if asked != 3 || tokens != 0 {
			t.Errorf("three files took %d requests, and %d looks for the token", asked, tokens)
		}
		if tag, err := c.LatestRelease(t.Context(), "example/ops"); err != nil || tag != "" {
			t.Errorf("LatestRelease() without a release = %q, %v", tag, err)
		}
		if _, err := c.Head(t.Context(), "example/budget", "main"); !errors.Is(err, refused) {
			t.Errorf("Head() of a private repository = %v", err)
		}
		if _, err := c.Repository(t.Context(), "example/budget"); !errors.Is(err, refused) {
			t.Errorf("Repository() of a private one = %v", err)
		}
		if _, err := c.Repositories(t.Context(), "old"); !errors.Is(err, refused) {
			t.Errorf("Repositories() = %v", err)
		}
		if err := c.Check(t.Context(), "old"); !errors.Is(err, refused) {
			t.Errorf("Check() = %v", err)
		}
	}
}

// TestManyRepositories checks that all pages come, up to a limit.
func TestManyRepositories(t *testing.T) {
	for there, want := range map[int]int{0: 0, 100: 100, 101: 101, 900: 500} {
		c := client("x", func(r *http.Request) (int, string) {
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			count := min(100, max(0, there-(page-1)*100))
			return http.StatusOK, "[" + strings.TrimSuffix(strings.Repeat("{},", count), ",") + "]"
		})
		if list, err := c.Repositories(t.Context(), "old"); err != nil || len(list) != want {
			t.Errorf("%d of %d repositories, %v", len(list), there, err)
		}
	}
}
