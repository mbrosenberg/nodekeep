package fake

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
)

// Token is the access to GitHub that the fake accepts.
const Token = "fake-github-token"

// Image is an image in a fake registry.
type Image struct {
	Tags    []string
	Ports   []string
	Volumes []string
}

// Internet answers for GitHub and the registries. It is an [http.RoundTripper], so that
// nothing leaves this computer.
type Internet struct {
	// Files are those of repositories, by "example/photos/compose.yaml".
	Files map[string]string
	// Releases are the latest ones by repository.
	Releases map[string]string
	// Images are in registries, by "ghcr.io/example/photos".
	Images map[string]Image
}

// NewInternet returns two repositories, and the images of the apps.
func NewInternet() *Internet {
	return &Internet{
		Files: map[string]string{
			"example/budget/compose.yaml": "name: budget\nservices:\n  web:\n    build: .\n    ports: [\"8080:8080\"]\n    mem_limit: 256m\n    environment:\n      DATABASE_URL: postgres://budget:${DB_PASSWORD}@db/budget\n  db:\n    image: postgres:18.1\n    mem_limit: 256m\n    environment:\n      POSTGRES_USER: budget\n      POSTGRES_PASSWORD: ${DB_PASSWORD}\n    volumes: [data:/var/lib/postgresql]\nvolumes:\n  data:\n",
			"example/budget/Dockerfile":   "FROM scratch\n",
			"example/notes/Dockerfile":    "FROM scratch\n",
		},
		Releases: map[string]string{"example/budget": "v1.2.0"},
		Images: map[string]Image{
			"ghcr.io/example/photos":     {Tags: []string{"2.4.0", "2.4.1", "3.0.0"}, Ports: []string{"8080/tcp"}},
			"ghcr.io/example/budget":     {Tags: []string{"1.2.0"}, Ports: []string{"8080/tcp"}},
			"ghcr.io/example/links":      {Tags: []string{"1.0.0"}, Ports: []string{"9090/tcp"}, Volumes: []string{"/data"}},
			"docker.io/library/postgres": {Tags: []string{"18.1", "18.2"}, Ports: []string{"5432/tcp"}},
		},
	}
}

// RoundTrip implements [http.RoundTripper].
func (n *Internet) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := httptest.NewRecorder()
	if r.URL.Host == "api.github.com" {
		n.github(answer, r)
	} else {
		n.registry(answer, r)
	}
	response := answer.Result()
	response.Request = r
	return response, nil
}

func (n *Internet) github(w http.ResponseWriter, r *http.Request) {
	if token := r.Header.Get("Authorization"); token != "" && token != "Bearer "+Token {
		http.Error(w, "Bad credentials", http.StatusUnauthorized)
		return
	}
	repository := func(name string) map[string]any {
		return map[string]any{"full_name": name, "description": "An example", "private": name == "example/budget", "pushed_at": "2026-12-20T10:00:00Z", "default_branch": "main"}
	}
	path := strings.TrimPrefix(r.URL.Path, "/repos/")
	switch {
	case r.URL.Path == "/user":
		respond(w, http.StatusOK, map[string]string{"login": "example"})
		return
	case r.URL.Path == "/user/repos":
		respond(w, http.StatusOK, []any{repository("example/budget"), repository("example/notes")})
		return
	}
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	name := parts[0] + "/" + parts[1]
	var files []map[string]string
	for file := range n.Files {
		if rest, ok := strings.CutPrefix(file, name+"/"); ok {
			files = append(files, map[string]string{"name": rest, "type": "file"})
		}
	}
	rest := ""
	if len(parts) == 3 {
		rest = parts[2]
	}
	switch file, isFile := strings.CutPrefix(rest, "contents/"); {
	case len(files) == 0:
		http.NotFound(w, r)
	case rest == "":
		respond(w, http.StatusOK, repository(name))
	case rest == "releases/latest" && n.Releases[name] != "":
		respond(w, http.StatusOK, map[string]string{"tag_name": n.Releases[name]})
	case isFile && file == "":
		respond(w, http.StatusOK, files)
	case isFile && n.Files[name+"/"+file] != "":
		_, _ = w.Write([]byte(n.Files[name+"/"+file]))
	default:
		http.NotFound(w, r)
	}
}

func digest(text string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(text))) }

func (n *Internet) registry(w http.ResponseWriter, r *http.Request) {
	path, ok := strings.CutPrefix(r.URL.Path, "/v2/")
	host := r.URL.Host
	if host == "registry-1.docker.io" {
		host = "docker.io"
	}
	name, rest := "", ""
	for _, kind := range []string{"/tags/", "/manifests/", "/blobs/"} {
		if i := strings.LastIndex(path, kind); i > 0 {
			name, rest = path[:i], path[i:]
		}
	}
	image, known := n.Images[host+"/"+name]
	if !ok || !known {
		http.NotFound(w, r)
		return
	}
	config := map[string]any{"architecture": runtime.GOARCH, "config": map[string]any{"ExposedPorts": set(image.Ports), "Volumes": set(image.Volumes)}}
	switch reference := rest[strings.LastIndex(rest, "/")+1:]; {
	case strings.HasPrefix(rest, "/tags/"):
		respond(w, http.StatusOK, map[string]any{"tags": image.Tags})
	case strings.HasPrefix(rest, "/blobs/"):
		respond(w, http.StatusOK, config)
	default:
		found := strings.HasPrefix(reference, "sha256:")
		for _, tag := range image.Tags {
			found = found || tag == reference
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Content-Digest", digest(name+reference))
		respond(w, http.StatusOK, map[string]any{"config": map[string]string{"digest": digest("config of " + name)}})
	}
}

func set(items []string) map[string]any {
	all := map[string]any{}
	for _, item := range items {
		all[item] = struct{}{}
	}
	return all
}
