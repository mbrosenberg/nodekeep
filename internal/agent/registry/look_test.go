package registry

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRefusedSignIn checks that a refused account is not the same as an image that is not there.
func TestRefusedSignIn(t *testing.T) {
	account := func(context.Context) (map[string]Login, error) {
		return map[string]Login{"ghcr.io": {"nodekeep", "fake"}}, nil
	}
	for name, test := range map[string]struct {
		access    func(context.Context) (map[string]Login, error)
		service   int // the answer of the service for tokens
		registry  int // the answer of the registry to its token
		body      string
		want      error
		reference string
	}{
		"the token has ended":          {access: account, service: http.StatusForbidden, want: ErrRefused},
		"the service says so":          {access: account, service: http.StatusUnauthorized, want: ErrRefused},
		"it may not read images":       {access: account, service: http.StatusOK, registry: http.StatusForbidden, body: `{"errors":[{"code":"DENIED","message":"permission_denied: The token provided does not match expected scopes."}]}`, want: ErrRefused},
		"the image is not there":       {access: account, service: http.StatusOK, registry: http.StatusNotFound, want: ErrNotFound},
		"somebody else may see it":     {access: account, service: http.StatusOK, registry: http.StatusForbidden, body: `{"errors":[{"code":"DENIED","message":"denied"}]}`, want: ErrNotFound},
		"without an account":           {service: http.StatusForbidden, want: ErrNotFound},
		"an account for another place": {access: account, service: http.StatusForbidden, reference: "registry.example.com/photos:1", want: ErrNotFound},
		"the service is down":          {access: account, service: http.StatusBadGateway, want: ErrAnswer},
		"the service has a limit":      {access: account, service: http.StatusTooManyRequests, want: ErrLimited},
	} {
		if test.reference == "" {
			test.reference = "ghcr.io/example/photos:1"
		}
		r := reference(t, test.reference)
		client := &Client{Access: test.access, HTTP: &http.Client{Transport: answers(func(request *http.Request) (int, http.Header, string) {
			switch {
			case request.URL.Path == "/token":
				return test.service, nil, `{"token":"pass"}`
			case request.Header.Get("Authorization") == "":
				return http.StatusUnauthorized, http.Header{"Www-Authenticate": {`Bearer realm="https://` + r.Registry + `/token"`}}, ""
			}
			return test.registry, nil, test.body
		})}}
		if _, err := client.Tags(t.Context(), r); !errors.Is(err, test.want) {
			t.Errorf("%s: Tags() = %v, want %v", name, err, test.want)
		}
	}
}

// TestLook checks that a look at many images is gentle with the registries.
func TestLook(t *testing.T) {
	requests, status, header := 0, http.StatusOK, http.Header{}
	transport := answers(func(r *http.Request) (int, http.Header, string) {
		requests++
		if status == http.StatusOK && r.Header.Get("If-None-Match") == `"one"` {
			return http.StatusNotModified, nil, ""
		}
		return status, header, `{"tags":["1.0"]}`
	})
	client := New(nil)
	client.HTTP = &http.Client{Transport: transport}
	photos, wiki := reference(t, "ghcr.io/example/photos:1"), reference(t, "ghcr.io/example/wiki:1")
	ask := func(client *Client, r Reference, want error, wanted int) {
		t.Helper()
		requests = 0
		tags, err := client.Tags(t.Context(), r)
		if !errors.Is(err, want) || requests != wanted || err == nil && !slices.Equal(tags, []string{"1.0"}) {
			t.Errorf("Tags(%s) = %v, %v with %d requests, want %v with %d", r.Repository, tags, err, requests, want, wanted)
		}
	}
	look := client.Look()
	ask(look, photos, nil, 1)
	ask(look, photos, nil, 0) // Another app has the same image.
	ask(client, photos, nil, 1)

	header.Set("Etag", `"one"`)
	ask(client.Look(), photos, nil, 1)
	ask(client.Look(), photos, nil, 1) // The registry only says that nothing is new.

	status = http.StatusTooManyRequests
	header.Set("Retry-After", "7200")
	look = client.Look()
	ask(look, wiki, ErrLimited, 1)
	ask(look, photos, ErrLimited, 0)
	status = http.StatusOK
	ask(client.Look(), photos, ErrLimited, 0) // The registry wants to be left alone for two hours.
	ask(client, photos, nil, 1)               // But somebody who is waiting may try.
}

// TestLookWithoutLimit checks that a registry cannot fill the memory with what it sends.
func TestLookWithoutLimit(t *testing.T) {
	long, page := strings.Repeat("a", 200<<10), 0
	client := New(nil)
	client.HTTP = &http.Client{Transport: answers(func(*http.Request) (int, http.Header, string) {
		page++
		size := 200 << 10
		if page%4 == 0 {
			size = 2 * maxKeptBytes
		}
		return http.StatusOK, http.Header{"Etag": {`"one"`}, "X-Long": {long}, "Link": {"</v2/x?page=" + strconv.Itoa(page) + `>; rel="next"`}}, `{"tags":["1.0"]}` + strings.Repeat(" ", size)
	})}
	look := client.Look()
	for _, name := range []string{"photos", "wiki", "notes", "recipes"} {
		if _, all, err := look.TagsAfter(t.Context(), reference(t, "registry.example.com/"+name+":1.0")); err != nil || all {
			t.Fatalf("TagsAfter(%s) = %v, %v", name, all, err)
		}
	}
	size := 0
	for question, answer := range look.look.answers {
		size += len(question) + len(answer.body)
		for _, values := range answer.header {
			size += len(values[0])
		}
	}
	if size < maxLookBytes/2 || size+look.look.room > maxLookBytes || look.look.room < 0 {
		t.Errorf("a look keeps %d bytes, with room for %d", size, look.look.room)
	}
	for _, page := range client.kept.pages {
		if len(page.header.Get("X-Long"))+len(page.body) > maxKeptBytes {
			t.Error("an answer stays with all of its header")
		}
	}
}

// TestTags checks what of the answer of a registry counts.
func TestTags(t *testing.T) {
	long := "2.0-" + strings.Repeat("1.", 1000)
	page := 0
	client := &Client{HTTP: &http.Client{Transport: answers(func(r *http.Request) (int, http.Header, string) {
		if r.URL.Query().Get("last") != "" {
			return http.StatusOK, nil, `{"tags":["1.19","1.20","1.21"]}`
		}
		page++
		return http.StatusOK, http.Header{"Link": {`</v2/example/wiki/tags/list?n=1000>; rel="next"`}}, `{"tags":["1.` + strconv.Itoa(page) + `","` + long + `","a tag",""]}`
	})}}
	tags, err := client.Tags(t.Context(), reference(t, "ghcr.io/example/wiki:1.18"))
	var want []string
	for i := range maxPages + 1 {
		want = append(want, "1."+strconv.Itoa(i+1)) // Each one is there once.
	}
	if err != nil || !slices.Equal(tags, want) {
		t.Errorf("Tags() = %.300q, %v", tags, err)
	}
}

// TestSilentRegistry checks that a look does not wait again and again for the same registry.
func TestSilentRegistry(t *testing.T) {
	requests := 0
	client := New(nil)
	client.HTTP = &http.Client{Transport: fails(func() { requests++ })}
	look := client.Look()
	for _, image := range []string{"ghcr.io/example/photos:1", "ghcr.io/example/wiki:1", "postgres:17"} {
		if _, err := look.Tags(t.Context(), reference(t, image)); !errors.Is(err, ErrSilent) || !strings.HasSuffix(err.Error(), "does not answer") {
			t.Errorf("Tags(%s) = %v", image, err)
		}
	}
	if requests != 2 {
		t.Errorf("%d requests for two registries", requests)
	}
}

type fails func()

func (f fails) RoundTrip(*http.Request) (*http.Response, error) {
	f()
	return nil, errors.New("no route to host")
}

func TestRest(t *testing.T) {
	for wanted, want := range map[string]time.Duration{
		"": pause, "120": 2 * time.Minute, "nonsense": pause, "-5": pause, "999999999": maxPause,
		time.Now().Add(3 * time.Hour).UTC().Format(http.TimeFormat): 3 * time.Hour,
	} {
		k := newKept()
		k.rest("ghcr.io", wanted)
		if got := time.Until(k.until["ghcr.io"]); got > want+time.Second || got < want-2*time.Second {
			t.Errorf("rest(%q) = %s, want %s", wanted, got, want)
		}
	}
}

// TestChoice checks which tags somebody can choose.
func TestChoice(t *testing.T) {
	client := &Client{Architecture: "arm64", HTTP: &http.Client{Transport: answers(func(r *http.Request) (int, http.Header, string) {
		switch {
		case r.URL.Host == "hub.docker.com" && r.URL.Path == "/v2/namespaces/library/repositories/wiki/tags":
			if r.URL.Query().Get("page") == "1" {
				return http.StatusOK, nil, `{"next":"x","results":[{"name":"3.0","images":[{"architecture":"amd64","os":"linux"}]},{"name":"2.0","images":[{"architecture":"arm64","os":"linux"}]}]}`
			}
			return http.StatusTooManyRequests, nil, ""
		case strings.HasSuffix(r.URL.Path, "/tags/list"):
			return http.StatusOK, nil, `{"tags":["1.0","2.0","3.0","edge","latest","2.0-amd64"]}`
		case strings.HasSuffix(r.URL.Path, "/manifests/3.0"):
			return http.StatusOK, nil, `{"manifests":[{"digest":"x","platform":{"os":"linux","architecture":"amd64"}}]}`
		}
		return http.StatusNotFound, nil, ""
	})}}
	for image, want := range map[string]string{"wiki:1.0": "2.0 1.0 edge latest", "ghcr.io/example/wiki:1.0": "2.0 1.0 latest edge"} {
		tags, err := client.Choice(t.Context(), reference(t, image))
		if got := strings.Join(tags, " "); err != nil || got != want {
			t.Errorf("Choice(%s) = %q, %v, want %q", image, got, err, want)
		}
	}
}
