// Package attack finds visitors from the internet who guess passwords or look for gaps, in
// what Traefik says about the requests that have failed.
package attack

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
)

// What somebody does.
const (
	// Guess is to try many passwords.
	Guess = "guess"
	// Probe is to look for programs with known gaps, or for files that nobody should see.
	Probe = "probe"
	// Flood is to send so many requests that Traefik refuses most of them.
	Flood = "flood"
)

const (
	// Window is how long a failed request counts.
	Window = 10 * time.Minute
	// maxVisitors bounds the memory. Whoever was quiet for the longest time is forgotten.
	maxVisitors = 10_000
)

// limits is how often somebody may do something within the Window. An app on a phone with an
// old password tries it a few times too, but nobody looks for known gaps by mistake.
var limits = map[string]int{Guess: 20, Probe: 3, Flood: 1000}

// maxSections is how many parts of an address that do not exist somebody may ask for. An app
// has only a few, such as /api, and may miss many files there.
const maxSections = 12

// Request is one that has failed.
type Request struct {
	Address netip.Addr
	Host    string
	Method  string
	Path    string
	Status  int
	Time    time.Time
}

// Parse reads a line of the access log of Traefik from a time. Its other lines are no requests.
func Parse(line string, at time.Time) (Request, bool) {
	var entry struct {
		ClientHost, RequestHost, RequestMethod, RequestPath string
		DownstreamStatus                                    int
	}
	if json.Unmarshal([]byte(line), &entry) != nil {
		return Request{}, false
	}
	address, err := netip.ParseAddr(entry.ClientHost)
	target, _, _ := strings.Cut(entry.RequestPath, "?")
	return Request{Address: address.Unmap(), Host: strings.ToLower(entry.RequestHost), Method: entry.RequestMethod, Path: strings.ToLower(target), Status: entry.DownstreamStatus, Time: at}, err == nil
}

// Attack is why somebody should be blocked.
type Attack struct {
	Address netip.Addr
	// Kind is Guess, Probe, or Flood.
	Kind string
	// Host is the address that the visitor has asked for last. It can be any text.
	Host string
}

// Finder counts the failed requests of each visitor. It is safe for concurrent use.
type Finder struct {
	// AsksForPassword tells whether the app at an address checks passwords itself. Nobody can
	// guess a passkey, so everything else that answers "not signed in" is no guess.
	AsksForPassword func(host string) bool

	mu       sync.Mutex
	visitors map[netip.Addr]*visitor
}

type visitor struct {
	last time.Time
	// failed are the times of what counts, by its kind.
	failed map[string][]time.Time
	// sections are the first parts of paths that do not exist, with the time of the last try.
	sections map[string]time.Time
}

// Add counts a request, and returns the attack that it completes. The count begins anew then.
func (f *Finder) Add(r Request) (Attack, bool) {
	if homenet.Contains(r.Address) {
		return Attack{}, false
	}
	kind, section := f.kind(r), missingSection(r)
	if kind == "" && section == "" {
		return Attack{}, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.visitor(r.Address)
	v.last = r.Time
	old := r.Time.Add(-Window)
	if section != "" {
		v.sections[section] = r.Time
		maps.DeleteFunc(v.sections, func(_ string, last time.Time) bool { return last.Before(old) })
		if len(v.sections) >= maxSections {
			delete(f.visitors, r.Address)
			return Attack{Address: r.Address, Kind: Probe, Host: r.Host}, true
		}
	}
	if kind != "" {
		times := slices.DeleteFunc(v.failed[kind], func(t time.Time) bool { return t.Before(old) })
		if v.failed[kind] = append(times, r.Time); len(v.failed[kind]) >= limits[kind] {
			delete(f.visitors, r.Address)
			return Attack{Address: r.Address, Kind: kind, Host: r.Host}, true
		}
	}
	return Attack{}, false
}

// visitor returns what is known about an address, and makes space for a new one.
func (f *Finder) visitor(address netip.Addr) *visitor {
	if v := f.visitors[address]; v != nil {
		return v
	}
	if f.visitors == nil {
		f.visitors = map[netip.Addr]*visitor{}
	}
	if len(f.visitors) >= maxVisitors {
		f.forgetOldest()
	}
	v := &visitor{failed: map[string][]time.Time{}, sections: map[string]time.Time{}}
	f.visitors[address] = v
	return v
}

// forgetOldest makes space for another visitor.
func (f *Finder) forgetOldest() {
	var oldest netip.Addr
	for address, v := range f.visitors {
		if !oldest.IsValid() || v.last.Before(f.visitors[oldest].last) {
			oldest = address
		}
	}
	delete(f.visitors, oldest)
}

var (
	// signIn are parts of the paths where apps take passwords.
	signIn = []string{"login", "signin", "sign-in", "sign_in", "auth", "token", "session", "password"}
	// gaps are files and programs that scanners look for. An app that has one of them answers
	// without an error, so the request does not count.
	gaps = []string{
		"/.env", "/.git/", "/.aws/", "/.ssh/", "/.svn/", "/.vscode/", "/.htpasswd", "/wp-login.php", "/wp-admin", "/wp-content/", "/wp-includes/", "/xmlrpc.php", "/phpmyadmin", "/phpinfo",
		"/cgi-bin/", "/vendor/phpunit", "/eval-stdin.php", "/boaform", "/etc/passwd", "/actuator/", "/hnap1", "/autodiscover", "/owa/",
	}
	// files are kinds of files that apps have, and that can be missing after an update.
	files = []string{".js", ".mjs", ".css", ".map", ".png", ".jpg", ".jpeg", ".webp", ".avif", ".gif", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".mp4", ".webm", ".mp3", ".webmanifest"}
)

// kind says what a request could be a part of. It is empty for one that is no attack.
func (f *Finder) kind(r Request) string {
	contains := func(parts []string) bool {
		return slices.ContainsFunc(parts, func(part string) bool { return strings.Contains(r.Path, part) })
	}
	switch r.Status {
	case http.StatusTooManyRequests:
		return Flood
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
	default:
		return ""
	}
	switch {
	case contains(gaps):
		return Probe
	case r.Method == http.MethodPost && r.Status != http.StatusNotFound && r.Status != http.StatusMethodNotAllowed && contains(signIn) && f.AsksForPassword(r.Host):
		return Guess
	}
	return ""
}

// missingSection returns the first part of a path that does not exist, such as "admin" for
// /admin/setup. It is empty for all other requests.
func missingSection(r Request) string {
	if r.Status != http.StatusNotFound || slices.Contains(files, path.Ext(r.Path)) {
		return ""
	}
	section, _, _ := strings.Cut(strings.TrimLeft(r.Path, "/"), "/")
	return section
}
