// Package webui serves the built web interface.
package webui

import (
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// placeholder is served if the program was built without the web interface,
// which is normal for "go run" and tests in a fresh checkout.
const placeholder = `<!doctype html>
<html lang="en">
<title>Nodekeep</title>
<h1>Nodekeep</h1>
<p>This build does not include the web interface. Run "make build-all" to add it.</p>
</html>
`

// Handler serves files, which holds the output of the web build. Paths that
// belong to no file get the application itself, which has its own routes.
func Handler(files fs.FS) http.Handler {
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		index = []byte(placeholder)
	}
	server := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		info, err := fs.Stat(files, name)
		switch {
		case err == nil && info.Mode().IsRegular() && name != "index.html" && !strings.HasPrefix(path.Base(name), "."):
			// The build puts a hash of the content in the names of its assets.
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			server.ServeHTTP(w, r)
		case strings.HasPrefix(name, "assets/"):
			// An asset of another version. HTML would only confuse the browser.
			http.NotFound(w, r)
		case err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrInvalid):
			http.Error(w, "cannot read file", http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(index)
		}
	})
}
