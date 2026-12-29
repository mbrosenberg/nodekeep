package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandler(t *testing.T) {
	built := Handler(fstest.MapFS{
		"index.html":           {Data: []byte("<title>App</title>")},
		"favicon.svg":          {Data: []byte("<svg/>")},
		"assets/index-abc1.js": {Data: []byte("run()")},
		".gitkeep":             {},
	})
	tests := []struct {
		path      string
		code      int
		body      string
		mediaType string
		cache     string
	}{
		{"/", 200, "<title>App</title>", "text/html", "no-cache"},
		{"/index.html", 200, "<title>App</title>", "text/html", "no-cache"},
		{"/admin/host", 200, "<title>App</title>", "text/html", "no-cache"},
		{"/assets", 200, "<title>App</title>", "text/html", "no-cache"},
		{"/.gitkeep", 200, "<title>App</title>", "text/html", "no-cache"},
		{"/../../etc/passwd", 200, "<title>App</title>", "text/html", "no-cache"},
		{"/favicon.svg", 200, "<svg/>", "image/svg+xml", ""},
		{"/assets/index-abc1.js", 200, "run()", "text/javascript", "public, max-age=31536000, immutable"},
		{"/assets/index-old.js", 404, "404", "text/plain", ""},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = tt.path
		built.ServeHTTP(rec, req)
		if rec.Code != tt.code || !strings.Contains(rec.Body.String(), tt.body) ||
			!strings.HasPrefix(rec.Header().Get("Content-Type"), tt.mediaType) || rec.Header().Get("Cache-Control") != tt.cache {
			t.Errorf("%s = %d %q %v", tt.path, rec.Code, rec.Body, rec.Header())
		}
	}
}

func TestHandlerWithoutBuild(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler(fstest.MapFS{".gitkeep": {}}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "make build-all") {
		t.Errorf("placeholder = %d %q", rec.Code, rec.Body)
	}
}
