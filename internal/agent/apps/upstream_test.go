package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/github"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
)

// web answers for GitHub and a registry. The key is the path, with the ref of a file behind it.
type web struct {
	answers map[string]string
	limited bool
	asked   []string // of GitHub
}

func (w *web) RoundTrip(r *http.Request) (*http.Response, error) {
	key := r.URL.Path
	if ref := r.URL.Query().Get("ref"); ref != "" {
		key += "@" + ref
	}
	status, body := http.StatusOK, w.answers[key]
	if r.URL.Host == "api.github.com" {
		w.asked = append(w.asked, key)
		if w.limited {
			status = http.StatusForbidden
		}
	}
	if status == http.StatusOK && body == "" {
		status = http.StatusNotFound
	}
	header := http.Header{"Docker-Content-Digest": {"sha256:" + strings.Repeat("a", 64)}}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

const photos = "/repos/example/photos"

// put lets the repository example/photos have a Compose file.
func (w *web) put(ref, compose string) {
	w.answers[photos+"/contents/@"+ref] = `[{"name":"compose.yaml","type":"file"}]`
	w.answers[photos+"/contents/compose.yaml@"+ref] = compose
}

func (w *web) release(tag, compose string) {
	w.answers[photos+"/releases/latest"] = fmt.Sprintf(`{"tag_name":%q}`, tag)
	w.put(tag, compose)
}

func newWeb() (*web, *Apps) {
	w := &web{answers: map[string]string{photos: `{"full_name":"example/photos","default_branch":"main"}`}}
	client := &http.Client{Transport: w}
	return w, &Apps{
		GitHub:   &github.Client{HTTP: client, Token: func(context.Context) (string, error) { return "", nil }},
		Registry: &registry.Client{HTTP: client},
	}
}

func composeWith(lines ...string) string {
	return "services:\n  web:\n    image: ghcr.io/example/photos:2.4.0\n    environment:\n      TITLE: Photos\n" + strings.Join(lines, "\n") + "\n"
}

func appFrom(ref, compose string) App {
	return App{Title: "Photos", Compose: compose, Source: Source{Repository: "example/photos", Ref: ref}}
}

func look(t *testing.T, a *Apps, app App, known Upstream) Upstream {
	t.Helper()
	found, err := a.LookUpstream(t.Context(), app, known)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestLookUpstream(t *testing.T) {
	w, a := newWeb()
	first, second := composeWith(), composeWith("      CURRENCY: CHF")
	w.release("v1.0.0", first)
	app := appFrom("v1.0.0", first)
	known := look(t, a, app, Upstream{})
	if known.Changed(app) || known.Base != first {
		t.Errorf("without a change = %+v", known)
	}

	w.release("v1.1.0", second)
	known = look(t, a, app, known)
	change := known.Change(app)
	if change == nil || change.Compose != second || len(change.Conflicts) > 0 || change.Source.Ref != "v1.1.0" || !slices.Equal(change.Changes, []string{"+      CURRENCY: CHF"}) {
		t.Fatalf("change = %+v", change)
	}
	// GitHub answers only a few requests in an hour.
	w.asked = nil
	if known = look(t, a, app, known); len(w.asked) != 1 {
		t.Errorf("it asks for %q again", w.asked)
	}

	taken := app
	taken.Compose, taken.Source = change.Compose, change.Source
	if known.Changed(taken) {
		t.Error("the change is still there after the user has taken it over")
	}
	known = look(t, a, taken, known)
	if known.Changed(taken) || !known.Changed(app) {
		t.Errorf("after the change, and after its undo = %+v", known)
	}
	if known = look(t, a, app, known); known.Change(app).ID != change.ID {
		t.Errorf("a scan after the undo = %+v", known)
	}
}

// TestLookUpstreamFirst checks a node that has not looked before the repository has changed.
func TestLookUpstreamFirst(t *testing.T) {
	w, a := newWeb()
	w.release("v1.0.0", composeWith())
	w.release("v1.1.0", composeWith("      CURRENCY: CHF"))
	app := appFrom("v1.0.0", composeWith())
	if found := look(t, a, app, Upstream{}); !found.Changed(app) {
		t.Errorf("the older file is there, but %+v", found)
	}
	gone := appFrom("v0.9.0", composeWith())
	if found := look(t, a, gone, Upstream{}); found.Changed(gone) {
		t.Errorf("nobody can say what is new, but %+v", found)
	}
}

func TestLookUpstreamBranch(t *testing.T) {
	w, a := newWeb()
	w.put("main", composeWith())
	app := appFrom("main", composeWith())
	known := look(t, a, app, Upstream{})
	w.put("main", composeWith("      CURRENCY: CHF"))
	if known = look(t, a, app, known); !known.Changed(app) {
		t.Fatalf("change = %+v", known)
	}
	// The file is away for a while.
	delete(w.answers, photos+"/contents/@main")
	if known = look(t, a, app, known); known.Changed(app) {
		t.Errorf("without a file = %+v", known)
	}
	w.put("main", composeWith("      CURRENCY: EUR"))
	if known = look(t, a, app, known); !slices.Equal(known.Change(app).Changes, []string{"+      CURRENCY: EUR"}) {
		t.Errorf("after the file is back = %+v", known)
	}
}

// TestLookUpstreamOlder checks that an app does not go back, for example to a release that
// repairs an older version.
func TestLookUpstreamOlder(t *testing.T) {
	w, a := newWeb()
	w.release("v2.0.0", composeWith("      CURRENCY: CHF"))
	w.release("v1.9.5", composeWith())
	app := appFrom("v2.0.0", composeWith("      CURRENCY: CHF"))
	if found := look(t, a, app, Upstream{}); found.Changed(app) {
		t.Errorf("change = %+v", found.Change(app))
	}
}

func TestLookUpstreamFails(t *testing.T) {
	w, a := newWeb()
	w.release("v1.0.0", composeWith())
	app := appFrom("v1.0.0", composeWith())
	w.limited = true
	if _, err := a.LookUpstream(t.Context(), app, Upstream{}); !errors.Is(err, github.ErrLimited) {
		t.Errorf("without more requests: %v", err)
	}
	w.limited = false
	clear(w.answers) // Without its token, a private repository does not seem to exist.
	if _, err := a.LookUpstream(t.Context(), app, Upstream{}); !errors.Is(err, github.ErrNotFound) {
		t.Errorf("without the token: %v", err)
	}
}

// changeOf returns what is new for an app if its repository goes from one file to another.
func changeOf(t *testing.T, before, after, own string, images map[string]string) *SourceChange {
	t.Helper()
	app := appFrom("v1.0.0", own)
	change := Upstream{From: app.Source, Base: before, Ref: "v1.1.0", Compose: after, Images: images}.Change(app)
	if change == nil {
		t.Fatal("there is no change")
	}
	if _, err := Parse(change.Compose); err != nil {
		t.Errorf("%v:\n%s", err, change.Compose)
	}
	return change
}

func TestChange(t *testing.T) {
	const (
		web      = "services:\n  web:\n    image: ghcr.io/example/photos:2.4.0\n"
		ports    = "    ports: [\"8080:8080\"]\n"
		db       = "\n  db:\n    image: postgres:18.1\n"
		cache    = "\n  cache:\n    image: ghcr.io/example/cache:1.0.0\n"
		volumes  = "\nvolumes:\n  data:\n"
		building = "services:\n  web:\n    build: .\n  worker:\n    build: .\n    image: ghcr.io/example/worker:1.0.0\n"
	)
	// closed is the file as Nodekeep writes it for a new app.
	closed := func(content string) string {
		file := parse(t, content)
		file.ClosePorts(map[string][]int{"web": {8080}})
		return file.String()
	}
	for _, test := range []struct {
		name, before, after, own string
		images                   map[string]string
		has, conflicts           []string
		hasNot                   string
	}{
		{
			name: "CRLF", before: strings.ReplaceAll(web+volumes, "\n", "\r\n"), after: strings.ReplaceAll(web+cache+volumes, "\n", "\r\n"), own: web + volumes,
			has: []string{cache}, hasNot: "\r",
		},
		{name: "CRLF in the app", before: web, after: web + cache, own: strings.ReplaceAll(web, "\n", "\r\n"), has: []string{cache}, hasNot: "\r"},
		{name: "no newline at the end", before: strings.TrimSpace(web), after: strings.TrimSpace(web + cache), own: web, has: []string{cache}},
		{
			name: "empty lines that Nodekeep has not kept", before: web + ports + db + volumes, after: web + ports + db + cache + volumes, own: closed(web + ports + db + volumes),
			has: []string{"  cache:\n", "expose:"}, hasNot: "ports:",
		},
		{
			name: "a new port", before: web + ports, after: web + ports + cache + "    ports: [\"9000:9000\"]\n", own: closed(web + ports),
			has: []string{"  cache:\n"}, hasNot: "9000", conflicts: []string{"+  cache:", `+    ports: ["9000:9000"]`},
		},
		{name: "a new port of an app that opens some", before: web + ports, after: web + ports + cache + "    ports: [\"9000:9000\"]\n", own: web + ports, has: []string{"8080:8080", "9000:9000"}},
		{
			name: "images that the repository builds", before: building, after: strings.ReplaceAll(building, "1.0.0", "2.0.0") + "  job:\n    build: .\n",
			own:    "services:\n  web:\n    image: ghcr.io/example/photos:2.4.0\n  worker:\n    image: ghcr.io/example/worker:1.0.0\n",
			images: map[string]string{"web": "ghcr.io/example/photos:3.0.0", "worker": "ghcr.io/example/worker:2.0.0", "job": "ghcr.io/example/photos:3.0.0"},
			has:    []string{"web:\n    image: ghcr.io/example/photos:2.4.0", "worker:2.0.0", "job:\n    image: ghcr.io/example/photos:3.0.0"}, hasNot: "build",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			change := changeOf(t, test.before, test.after, test.own, test.images)
			for _, want := range test.has {
				if !strings.Contains(change.Compose, want) {
					t.Errorf("%q is missing in\n%s", want, change.Compose)
				}
			}
			if test.hasNot != "" && strings.Contains(change.Compose, test.hasNot) {
				t.Errorf("%q is in\n%s", test.hasNot, change.Compose)
			}
			if !slices.Equal(change.Conflicts, test.conflicts) {
				t.Errorf("conflicts = %q, want %q", change.Conflicts, test.conflicts)
			}
		})
	}
}

// TestNotes checks that no image can lead to another place than a release on GitHub.
func TestNotes(t *testing.T) {
	for _, test := range []struct{ image, source, version, want string }{
		{"registry.example.net/photos:2.4.1", "https://github.com/example/photos", "", "/releases/tag/v2.4.1"},
		{"registry.example.net/photos:2.4.1-alpine", "https://github.com/example/photos.git", "", "/releases/tag/v2.4.1"},
		{"registry.example.net/photos:latest", "git@github.com:example/photos", "2.4.1", "/releases/tag/v2.4.1"},
		{"ghcr.io/example/photos:2.4.1", "", "24.04", "/releases/tag/v2.4.1"}, // The version is that of the image below it.
		{"registry.example.net/photos:2.4.1", "", "", ""},
		{"registry.example.net/photos:3.0.0", "https://github.com/example/photos", "", ""},
		{"registry.example.net/photos:latest", "https://github.com/example/photos", "../../../evil", ""},
		{"registry.example.net/photos:2.4.1", "https://evil.example.net/github.com/example/photos", "", ""},
		{"registry.example.net/photos:2.4.1", "https://github.com.evil.example.net/example/photos", "", ""},
		{"registry.example.net/photos:2.4.1", "https://github.com@evil.example.net/example/photos", "", ""},
		{"registry.example.net/photos:2.4.1", "javascript:alert(1)//github.com/example/photos", "", ""},
		{"registry.example.net/photos:2.4.1", "https://github.com/../photos", "", ""},
		{"registry.example.net/photos:2.4.1", "https://github.com/example/..", "", ""},
	} {
		w, a := newWeb()
		w.answers[photos+"/releases/tags/v2.4.1"] = "{}"
		r, err := registry.Parse(test.image)
		if err != nil {
			t.Fatal(err)
		}
		digest := "sha256:" + strings.Repeat("a", 64)
		w.answers["/v2/"+r.Repository+"/manifests/"+r.Tag] = fmt.Sprintf(`{"config":{"digest":%q}}`, digest)
		w.answers["/v2/"+r.Repository+"/blobs/"+digest] = fmt.Sprintf(`{"architecture":%q,"config":{"Labels":{"org.opencontainers.image.source":%q,"org.opencontainers.image.version":%q}}}`, runtime.GOARCH, test.source, test.version)
		want := test.want
		if want != "" {
			want = "https://github.com/example/photos" + want
		}
		if got, err := a.Notes(t.Context(), test.image); err != nil || got != want {
			t.Errorf("Notes(%s from %q) = %q, %v, want %q", test.image, test.source, got, err, want)
		}
	}
}

// TestLookUpstreamBack checks that a change which nobody has looked at is still there after the app has
// followed another repository for a while.
func TestLookUpstreamBack(t *testing.T) {
	w, a := newWeb()
	w.put("main", composeWith())
	app := appFrom("main", composeWith())
	known := look(t, a, app, Upstream{})
	w.put("main", composeWith("      CURRENCY: CHF"))
	known = look(t, a, app, known)

	other := Upstream{From: Source{Repository: "example/wiki", Ref: "main"}, Base: "wiki", Left: known.in("example/wiki").Left}
	if got := known.in("example/wiki"); got.Base != "" || got.Compose != "" {
		t.Errorf("the other repository begins with %+v", got)
	}
	if other.Changed(app) {
		t.Error("the file of the other repository counts for this one")
	}
	back := look(t, a, app, other)
	if change := back.Change(app); change == nil || !slices.Equal(change.Changes, []string{"+      CURRENCY: CHF"}) {
		t.Errorf("after the way back = %+v", change)
	}
	if len(back.Left) != 1 || back.Left["example/wiki"].Base != "wiki" {
		t.Errorf("left = %+v", back.Left)
	}
}

// TestLookUpstreamFile checks that the name of the file comes also for a release that is known without it.
func TestLookUpstreamFile(t *testing.T) {
	w, a := newWeb()
	w.release("v1.0.0", composeWith())
	app := appFrom("v1.0.0", composeWith())
	known := look(t, a, app, Upstream{From: app.Source, Base: composeWith(), Ref: "v1.0.0", Compose: composeWith()})
	if known.File != "compose.yaml" || known.Changed(app) {
		t.Errorf("found = %+v", known)
	}
}
