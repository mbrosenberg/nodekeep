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
		"logo.svg":             {Data: []byte("<svg/>")},
		"favicon.ico":          {Data: []byte("\x00\x00\x01\x00")},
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
		{"/logo.svg", 200, "<svg/>", "image/svg+xml", ""},
		{"/favicon.ico", 200, "\x00\x00\x01\x00", "image/", ""},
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

func TestCompression(t *testing.T) {
	handler := Handler(fstest.MapFS{"assets/index-abc1.js": {Data: []byte(strings.Repeat("run();", 100))}})
	for _, accept := range []string{"", "br, gzip"} {
		request := httptest.NewRequest(http.MethodGet, "/assets/index-abc1.js", nil)
		request.Header.Set("Accept-Encoding", accept)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		packed := response.Header().Get("Content-Encoding") == "gzip"
		if packed != (accept != "") || packed == (response.Body.Len() == 600) || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/javascript") {
			t.Errorf("Accept-Encoding %q: %d bytes with %v", accept, response.Body.Len(), response.Header())
		}
	}
}
