package registry

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type answers func(r *http.Request) (status int, header http.Header, body string)

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	status, header, body := a(r)
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func reference(t *testing.T, text string) Reference {
	t.Helper()
	r, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParse(t *testing.T) {
	for text, want := range map[string]string{
		"postgres":                             "library/postgres latest",
		"example/photos:2.4":                   "example/photos 2.4",
		"ghcr.io/example/photos:2.4":           "example/photos 2.4",
		"registry.example.net:5000/a/b/c:1-rc": "a/b/c 1-rc",
	} {
		r := reference(t, text)
		if got := r.Repository + " " + r.version(); got != want {
			t.Errorf("Parse(%q) = %q, want %q", text, got, want)
		}
	}
	for _, text := range []string{"", "Photos", "a b", "a:", "https://ghcr.io/a", "a@sha256:1", "ghcr.io/../x"} {
		if r, err := Parse(text); err == nil {
			t.Errorf("Parse(%q) = %+v", text, r)
		}
	}
}

func TestAfter(t *testing.T) {
	tags := []string{"latest", "2.4", "2.4.0", "2.4.2", "2.10.0", "2.11.0-rc1", "3.0.0", "3.0.0-alpine", "2.4.2-alpine", "v9", "20251201"}
	for tag, want := range map[string]Newer{
		"2.4.0":        {Same: "2.10.0", Major: "3.0.0"},
		"2.10.0":       {Major: "3.0.0"},
		"2.4.0-alpine": {Same: "2.4.2-alpine", Major: "3.0.0-alpine"},
		"3.0.0":        {},
		"latest":       {},
	} {
		if got := After(tag, tags); got != want {
			t.Errorf("After(%q) = %+v, want %+v", tag, got, want)
		}
	}
}

// TestPasswordStaysAtItsRegistry checks that another server cannot ask for it.
func TestPasswordStaysAtItsRegistry(t *testing.T) {
	password := base64.StdEncoding.EncodeToString([]byte("nodekeep:fake"))
	for _, realm := range []string{"https://ghcr.io/token", "https://attacker.example/token"} {
		sent := false
		client := &Client{
			Access: func(context.Context) (map[string]Login, error) {
				return map[string]Login{"ghcr.io": {"nodekeep", "fake"}}, nil
			},
			HTTP: &http.Client{Transport: answers(func(r *http.Request) (int, http.Header, string) {
				switch {
				case r.URL.Path == "/token":
					sent = sent || strings.Contains(r.Header.Get("Authorization"), password)
					return http.StatusOK, nil, `{"token":"pass"}`
				case r.Header.Get("Authorization") != "Bearer pass":
					return http.StatusUnauthorized, http.Header{"Www-Authenticate": {`Bearer realm="` + realm + `",service="ghcr.io"`}}, ""
				}
				return http.StatusOK, nil, `{"tags":["1.0"]}`
			})},
		}
		tags, err := client.Tags(t.Context(), reference(t, "ghcr.io/example/photos"))
		if err != nil || len(tags) != 1 {
			t.Errorf("Tags() = %v, %v", tags, err)
		}
		if want := realm == "https://ghcr.io/token"; sent != want {
			t.Errorf("%s got the password: %v, want %v", realm, sent, want)
		}
	}
}

func TestConfig(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	architecture := runtime.GOARCH
	client := &Client{HTTP: &http.Client{Transport: answers(func(r *http.Request) (int, http.Header, string) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/manifests/1"):
			return http.StatusOK, nil, `{"manifests":[{"digest":"` + digest + `","platform":{"os":"linux","architecture":"` + architecture + `"}}]}`
		case strings.HasSuffix(r.URL.Path, "/manifests/"+digest):
			return http.StatusOK, nil, `{"config":{"digest":"` + digest + `"}}`
		case strings.HasSuffix(r.URL.Path, "/blobs/"+digest):
			return http.StatusOK, nil, `{"architecture":"` + architecture + `","config":{"ExposedPorts":{"8080/tcp":{}},"Volumes":{"/data":{}}}}`
		}
		return http.StatusNotFound, nil, ""
	})}}
	config, err := client.Config(t.Context(), reference(t, "example/photos:1"))
	if err != nil || len(config.ExposedPorts) != 1 || len(config.Volumes) != 1 {
		t.Errorf("Config() = %+v, %v", config, err)
	}
	architecture = "s390x"
	if _, err := client.Config(t.Context(), reference(t, "example/photos:1")); !errors.Is(err, ErrArchitecture) {
		t.Errorf("Config() for another processor = %v", err)
	}
	if _, err := client.Config(t.Context(), reference(t, "example/photos:2")); !errors.Is(err, ErrNotFound) {
		t.Errorf("Config() of an unknown tag = %v", err)
	}
}

// TestTagsOfALongList checks that the newest versions are found even if there are more tags than
// Nodekeep reads.
func TestTagsOfALongList(t *testing.T) {
	client := &Client{HTTP: &http.Client{Transport: answers(func(r *http.Request) (int, http.Header, string) {
		if r.URL.Query().Get("last") == "v2.0.0" {
			return http.StatusOK, nil, `{"tags":["v2.1.0"]}`
		}
		return http.StatusOK, http.Header{"Link": {"<" + r.URL.Path + `?n=1000&last=other>; rel="next"`}}, `{"tags":["other"]}`
	})}}
	for image, want := range map[string]bool{"ghcr.io/example/photos:v2.0.0": true, "example/photos:v2.0.0": false} {
		tags, err := client.Tags(t.Context(), reference(t, image))
		if err != nil || slices.Contains(tags, "v2.1.0") != want {
			t.Errorf("Tags(%s) = %v, %v", image, tags, err)
		}
	}
}

// TestAttached checks which files of an image Nodekeep reads, whatever a registry has there.
func TestAttached(t *testing.T) {
	const fileType, tag = "application/x-signature", "/manifests/sha256-"
	number := func(i int) string { return fmt.Sprintf("sha256:%064d", i) }
	image := number(0)
	// The list has files 1 to n, with a manifest and a content of the same number.
	entry := func(i int, more string) string { return fmt.Sprintf(`{"digest":%q%s}`, number(i), more) }
	list := func(entries ...string) string { return `{"manifests":[` + strings.Join(entries, ",") + `]}` }
	many := make([]string, 0, 2*maxAttached)
	for i := range 2 * maxAttached {
		many = append(many, entry(i+1, ""))
	}
	layers := strings.Repeat(`{"mediaType":"`+fileType+`","digest":"`+number(1)+`"},`, 2*maxAttached)
	for name, test := range map[string]struct {
		referrers int // the status, if that is not 200
		pages     []string
		broken    map[string]int // the status of other addresses
		layers    string
		files     int
		requests  int
		err       error
	}{
		"nothing":                       {pages: []string{list()}, requests: 1},
		"two files":                     {pages: []string{list(entry(1, ""), entry(2, `,"artifactType":"`+fileType+`"`))}, files: 2, requests: 5},
		"a list with two pages":         {pages: []string{list(entry(1, "")), list(entry(2, ""))}, files: 2, requests: 6},
		"files of another kind":         {pages: []string{list(entry(1, `,"artifactType":"application/x-sbom"`), entry(2, `,"annotations":{"kind":"scan"}`), `{"digest":"../x"}`)}, requests: 1},
		"a registry without referrers":  {referrers: http.StatusNotFound, pages: []string{list(entry(1, ""))}, files: 1, requests: 4},
		"it calls the request wrong":    {referrers: http.StatusBadRequest, pages: []string{list(entry(1, ""))}, files: 1, requests: 4},
		"a page instead of a list":      {pages: []string{"<html>"}, requests: 2},
		"one of the files is gone":      {pages: []string{list(entry(1, ""), entry(2, ""))}, broken: map[string]int{"/manifests/" + number(1): http.StatusNotFound}, files: 1, requests: 4},
		"no more requests":              {referrers: http.StatusTooManyRequests, requests: 1, err: ErrLimited},
		"no more requests after a file": {pages: []string{list(entry(1, ""), entry(2, ""), entry(3, ""))}, broken: map[string]int{"/manifests/" + number(2): http.StatusTooManyRequests}, files: 1, requests: 4, err: ErrLimited},
		"too many files":                {pages: []string{list(many...)}, files: maxAttached, requests: 1 + 2*maxAttached, err: ErrTooMany},
		"too many files in one":         {pages: []string{list(entry(1, ""))}, layers: strings.TrimSuffix(layers, ","), files: maxAttached, requests: 2 + maxAttached, err: ErrTooMany},
		"a file that is too large":      {pages: []string{list(entry(1, ""))}, layers: fmt.Sprintf(`{"mediaType":%q,"digest":%q,"size":%d}`, fileType, number(1), maxFile+1), requests: 2},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			client := &Client{HTTP: &http.Client{Transport: answers(func(r *http.Request) (int, http.Header, string) {
				requests++
				path := strings.TrimPrefix(r.URL.Path, "/v2/example/photos")
				page := 0
				if r.URL.Query().Get("page") == "2" {
					page = 1
				}
				switch {
				case test.broken[path] != 0:
					return test.broken[path], nil, ""
				case strings.HasPrefix(path, "/referrers/") && test.referrers != 0:
					return test.referrers, nil, ""
				case path == "/referrers/"+image, path == tag+strings.TrimPrefix(image, "sha256:"):
					header := http.Header{}
					if page+1 < len(test.pages) {
						header.Set("Link", `<`+r.URL.Path+`?page=2>; rel="next"`)
					}
					return http.StatusOK, header, test.pages[page]
				case strings.HasPrefix(path, "/manifests/") && test.layers != "":
					return http.StatusOK, nil, `{"layers":[` + test.layers + `]}`
				case strings.HasPrefix(path, "/manifests/"):
					return http.StatusOK, nil, `{"layers":[{"mediaType":"` + fileType + `","digest":"` + strings.TrimPrefix(path, "/manifests/") + `"}]}`
				}
				return http.StatusOK, nil, "signature"
			})}}
			files := 0
			var problem error
			for file, err := range client.Attached(t.Context(), reference(t, "ghcr.io/example/photos"), image, fileType, func(annotations map[string]string) bool { return annotations["kind"] == "" }) {
				if problem = err; err == nil && string(file) == "signature" {
					files++
				}
			}
			if files != test.files || requests != test.requests || !errors.Is(problem, test.err) {
				t.Errorf("%d files with %d requests, %v; want %d with %d, %v", files, requests, problem, test.files, test.requests, test.err)
			}
		})
	}
}
