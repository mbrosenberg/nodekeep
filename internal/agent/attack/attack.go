// Package attack finds visitors from the internet who guess passwords or look for gaps, in
// what Traefik says about the requests that have failed.
package attack

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strings"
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
	// maxCounts bounds the memory.
	maxCounts = 10_000
)

// limits is how often somebody may do something within the Window. An app on a phone with an
// old password tries it a few times too, and a program that copies many files is refused now
// and then.
var limits = map[string]int{Guess: 20, Probe: 3, Flood: 10_000}

// Cloudflare are the networks of the proxy of Cloudflare, as in https://www.cloudflare.com/ips-v4.
// All visitors of a node behind it come from there.
var Cloudflare = []string{
	"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
	"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13", "104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
}

// Request is one that has failed.
type Request struct {
	Address netip.Addr
	Host    string
	Method  string
	Path    string
	Status  int
	Time    time.Time
	// Answered tells whether the answer comes from an app, and not from Traefik.
	Answered bool
	// Embedded tells whether a page made the browser send it, for example for a picture.
	Embedded bool
	// Proxied tells whether it says that it comes through the proxy of Cloudflare.
	Proxied bool
	// Tunnelled tells whether it says that it comes through Funnel.
	Tunnelled bool
	// Browser tells whether a browser has sent it.
	Browser bool
}

// Parse reads a line of the access log of Traefik from a time. Its other lines are no requests.
func Parse(line string, at time.Time) (Request, bool) {
	// ClientHost can come from a header, which anybody could set. ClientAddr cannot.
	var entry struct {
		ClientAddr, RequestHost, RequestMethod, RequestPath string
		DownstreamStatus, OriginStatus                      int

		Site   string `json:"request_Sec-Fetch-Site"`
		Ray    string `json:"request_Cf-Ray"`
		Funnel string `json:"request_Tailscale-Funnel-Request"`
	}
	if json.Unmarshal([]byte(line), &entry) != nil {
		return Request{}, false
	}
	client, err := netip.ParseAddrPort(entry.ClientAddr)
	return Request{
		Address: client.Addr().Unmap(),
		// Traefik leads a name with a dot at its end to the same app.
		Host:   strings.TrimSuffix(strings.ToLower(entry.RequestHost), "."),
		Method: entry.RequestMethod, Path: strings.ToLower(entry.RequestPath), Status: entry.DownstreamStatus, Time: at,
		Answered: entry.OriginStatus != 0, Embedded: entry.Site != "" && entry.Site != "none", Proxied: entry.Ray != "", Tunnelled: entry.Funnel != "", Browser: entry.Site != "",
	}, err == nil
}

// Attack is why somebody should be blocked.
type Attack struct {
	Address netip.Addr
	// Kind is Guess, Probe, or Flood.
	Kind string
	// Host is the address that the visitor has asked for last. It can be any text.
	Host string
}

// Finder counts the failed requests of each visitor.
type Finder struct {
	// AsksForPassword tells whether the app at an address checks passwords itself. Nobody can
	// guess a passkey, so everything else that answers "not signed in" is no guess.
	AsksForPassword func(host string) bool

	counts map[key]count
}

type key struct {
	address netip.Addr
	kind    string
}

type count struct {
	first    time.Time
	requests int
}

// Add counts a request, and returns the attack that it completes. The count begins anew then.
func (f *Finder) Add(r Request) (Attack, bool) {
	if homenet.Contains(r.Address) || r.Proxied && fromCloudflare(r.Address) {
		return Attack{}, false
	}
	kind := f.kind(r)
	if kind == "" {
		return Attack{}, false
	}
	k := key{r.Address, kind}
	c, known := f.counts[k]
	if !known && len(f.counts) >= maxCounts || f.counts == nil {
		f.counts = map[key]count{} // Whoever goes on is soon known again.
	}
	if r.Time.Sub(c.first) > Window {
		c = count{first: r.Time}
	}
	if c.requests++; c.requests >= limits[kind] {
		delete(f.counts, k)
		return Attack{Address: r.Address, Kind: kind, Host: r.Host}, true
	}
	f.counts[k] = c
	return Attack{}, false
}

func fromCloudflare(address netip.Addr) bool {
	return slices.ContainsFunc(Cloudflare, func(network string) bool { return netip.MustParsePrefix(network).Contains(address) })
}

var (
	// signIns are the ends of paths where apps take passwords. Others with such words belong to
	// apps that are signed in already, and go on with an old token for hours.
	signIns = []string{
		"/login", "/signin", "/sign-in", "/sign_in", "/sign-in/email", "/sign-in/username", "/authenticate", "/authenticatebyname", "/callback/credentials",
		"/auth", "/auth/local", "/auth-with-password", "/session", "/sessions", "/connect/token", "/api/token", "/api/auth/token", "/auth-token", "/api-token-auth",
	}
	// secrets are the beginnings of files that no app has for its visitors.
	secrets = []string{"/.env", "/.git/", "/.aws/", "/.ssh/", "/.svn/", "/.vscode/", "/.htpasswd", "/etc/passwd"}
	// programs are the beginnings of paths that programs with known gaps have. An app that has
	// one of them can refuse a request there, but it does not say that nothing is there.
	programs = []string{
		"/wp-login.php", "/wp-admin", "/wp-includes/wlwmanifest.xml", "/xmlrpc.php", "/phpmyadmin", "/phpinfo", "/cgi-bin/", "/vendor/phpunit", "/lib/phpunit", "/phpunit",
		"/boaform", "/hnap1", "/actuator/env", "/actuator/gateway", "/actuator/heapdump", "/geoserver", "/solr/admin", "/manager/html", "/_ignition", "/server-status",
	}
)

// kind says what a request could be a part of. It is empty for one that is no attack.
func (f *Finder) kind(r Request) string {
	switch r.Status {
	case http.StatusTooManyRequests:
		if r.Answered { // The app slows its own visitors down.
			return ""
		}
		return Flood
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity:
		if r.Method == http.MethodPost && signsIn(r.Path) && f.AsksForPassword(r.Host) {
			return Guess
		}
	case http.StatusNotFound:
		if looksFor(programs, r) {
			return Probe
		}
	default:
		return ""
	}
	if looksFor(secrets, r) {
		return Probe
	}
	return ""
}

func signsIn(path string) bool {
	path = strings.TrimSuffix(path, "/")
	return slices.ContainsFunc(signIns, func(end string) bool { return strings.HasSuffix(path, end) })
}

// looksFor reports whether somebody asks for one of some paths, at the top or in a folder
// there. Programs that copy files ask for any path too, but deeper or with other methods. A
// page could embed such a path to get its readers blocked.
func looksFor(paths []string, r Request) bool {
	if r.Embedded || r.Method != http.MethodGet && r.Method != http.MethodPost {
		return false
	}
	_, inside, _ := strings.Cut(strings.TrimPrefix(r.Path, "/"), "/")
	return slices.ContainsFunc(paths, func(path string) bool { return strings.HasPrefix(r.Path, path) || strings.HasPrefix("/"+inside, path) })
}
