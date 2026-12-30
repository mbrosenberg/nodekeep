package fake

import (
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// loadTime is how long the stand-in for Traefik takes to use a new file.
const loadTime = 50 * time.Millisecond

// Traefik answers on the port for checks like Traefik does: it knows the paths in its file,
// but only some time after that has changed.
func Traefik(file string) http.Handler {
	var (
		mu         sync.Mutex
		seen, used string
		since      time.Time
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		content, _ := os.ReadFile(file) // It may not exist yet.
		if string(content) != seen {
			seen, since = string(content), time.Now()
		}
		if time.Since(since) > loadTime {
			used = seen
		}
		if !strings.Contains(used, "Path(`"+r.URL.Path+"`)") {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/ping", http.StatusFound)
	})
}
