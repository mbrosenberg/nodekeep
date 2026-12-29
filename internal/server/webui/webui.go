// Package webui serves the built web interface.
package webui

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"mime"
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
	server, packed := http.FileServerFS(files), compress(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		info, err := fs.Stat(files, name)
		switch {
		case err == nil && info.Mode().IsRegular() && name != "index.html" && !strings.HasPrefix(path.Base(name), "."):
			// The build puts a hash of the content in the names of its assets.
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			if data, ok := packed[name]; ok {
				w.Header().Set("Vary", "Accept-Encoding")
				if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
					w.Header().Set("Content-Encoding", "gzip")
					w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
					_, _ = w.Write(data)
					return
				}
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

// compress packs the scripts and styles once, because phones load them over slow
// connections.
func compress(files fs.FS) map[string][]byte {
	packed := map[string][]byte{}
	for _, pattern := range []string{"assets/*.js", "assets/*.css"} {
		names, _ := fs.Glob(files, pattern) // The patterns are valid.
		for _, name := range names {
			data, err := fs.ReadFile(files, name)
			if err != nil {
				continue
			}
			var buffer bytes.Buffer
			writer := gzip.NewWriter(&buffer)
			_, _ = writer.Write(data) // A buffer takes everything.
			_ = writer.Close()
			packed[name] = buffer.Bytes()
		}
	}
	return packed
}
