package registry

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"runtime"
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
