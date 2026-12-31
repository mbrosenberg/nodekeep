package platform

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/choices"
)

func settings() Settings {
	return Settings{Domain: "home.example.dev", Address: "192.168.1.10", Resolver: "quad9", Certificate: Certificate{Method: choices.CertificateDNS, Email: "alex@example.com", Provider: "cloudflare"}}
}

func TestCheckSettings(t *testing.T) {
	good := settings()
	good.Domain, good.Resolver = " Home.Example.dev. ", ""
	if err := good.Check(); err != nil || good.Domain != "home.example.dev" || good.Resolver != "quad9" {
		t.Errorf("Check() = %v with %+v", err, good)
	}
	for name, change := range map[string]func(*Settings){
		"no domain":             func(s *Settings) { s.Domain = "" },
		"single name":           func(s *Settings) { s.Domain = "home" },
		"domain with injection": func(s *Settings) { s.Domain = "home.example.dev\n  privileged: true" },
		"public address":        func(s *Settings) { s.Address = "203.0.113.7" },
		"loopback":              func(s *Settings) { s.Address = "127.0.0.1" },
		"unknown resolver":      func(s *Settings) { s.Resolver = "evil }" },
		"unknown method":        func(s *Settings) { s.Certificate.Method = "" },
		"unknown provider":      func(s *Settings) { s.Certificate.Provider = "nobody" },
		"no email":              func(s *Settings) { s.Certificate.Email = "" },
		"email with injection":  func(s *Settings) { s.Certificate.Email = "\"a\\\nb\"@example.com" },
		"record of Nodekeep":    func(s *Settings) { s.Records = []Record{{"id.home.example.dev", "192.168.1.11"}} },
		"move away from id":     func(s *Settings) { s.Previous = "id." + s.Domain },
		"record without target": func(s *Settings) { s.Records = []Record{{"printer.home.example.dev", "printer"}} },
	} {
		s := settings()
		change(&s)
		if err := s.Check(); err == nil {
			t.Errorf("%s: Check() accepts it", name)
		}
	}
}

func TestCheckRoute(t *testing.T) {
	route := Route{Host: "Photos", App: "photos", Container: "photos-web", Port: 8080, Access: AccessGroups, Groups: []string{"friends", "family", "family"}}
	if err := route.Check(settings()); err != nil || route.Host != "photos.home.example.dev" || strings.Join(route.Groups, ",") != "family,friends" {
		t.Errorf("Check() = %v with %+v", err, route)
	}
	for name, change := range map[string]func(*Route){
		"address of Nodekeep":      func(r *Route) { r.Host = "home.example.dev" },
		"address of Pocket ID":     func(r *Route) { r.Host = "id.home.example.dev" },
		"rule in the name":         func(r *Route) { r.Host = "x`) || Host(`id" },
		"without a certificate":    func(r *Route) { r.Host = "a.b.home.example.dev" },
		"another domain":           func(r *Route) { r.Host = "photos.example.com" },
		"no port":                  func(r *Route) { r.Port = 0 },
		"nobody can open it":       func(r *Route) { r.Groups = nil },
		"no decision about access": func(r *Route) { r.Access = "" },
	} {
		r := route
		change(&r)
		if err := r.Check(settings()); err == nil {
			t.Errorf("%s: Check() accepts it", name)
		}
	}
}

func TestCertificatesDuringMove(t *testing.T) {
	s := settings()
	for previous, want := range map[string]bool{"": false, "old.example.dev": true} {
		s.Previous = previous
		if config, err := dynamicConfig(s, nil, nil); err != nil || strings.Contains(config, "own.crt") != want {
			t.Errorf("with the domain %q from before, the certificate of this node is there: %v, %v", previous, !want, err)
		}
	}
}

func testPlatform(t *testing.T) *Platform {
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	dir := t.TempDir()
	// The engine has no containers.
	docker := engine(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "[]") })
	return &Platform{Docker: docker, gateway: &atomic.Bool{}, routing: &sync.Mutex{}, onNode: &sync.Map{}, Home: func(context.Context) ([]netip.Prefix, error) {
		return []netip.Prefix{netip.MustParsePrefix("192.168.0.0/16")}, nil
	}, Runner: tools{"28.0.0\n", "2.33.1\n"}, Dir: dir, Version: "1.2.3", SocketDir: "/run/nodekeep", Store: db, Compose: &compose.Compose{Dir: filepath.Join(dir, "stacks"), RuntimeDir: dir}}
}

// engine returns a client for an engine of Docker that answers like a function.
func engine(t *testing.T, answer http.HandlerFunc) *docker.Client {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(answer)
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	return docker.NewClient(socket, 0)
}

// tools are the versions of Docker and of Compose.
type tools struct{ docker, compose string }

func (t tools) Output(_ context.Context, c command.Command) ([]byte, error) {
	if c.Args[1] == "compose" {
		return []byte(t.compose), nil
	}
	return []byte(t.docker), nil
}

func (tools) Stream(context.Context, command.Command, func(string)) error { return nil }

func (tools) Pipe(context.Context, command.Command, io.Writer) error { return nil }

func TestChoosesGateway(t *testing.T) {
	p := testPlatform(t)
	for versions, want := range map[tools]bool{
		{"27.5.1\n", "2.40.0\n"}: false, {"28.0.0\n", "2.33.0\n"}: false, {"", ""}: false,
		{"28.0.0-1~debian.13\n", "v2.33.1\n"}: true, {"29.1\n", "5.0.0\n"}: true,
	} {
		p.Runner = versions
		if got, err := p.ChoosesGateway(t.Context()); err != nil || got != want {
			t.Errorf("ChoosesGateway() with %+q = %v, %v", versions, got, err)
		}
		p.gateway.Store(false)
	}
}

// Without CoreDNS, the names at home keep their addresses, and the internet knows the others.
func TestFindName(t *testing.T) {
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := &Platform{Store: db, LookUp: func(_ context.Context, server, name string) ([]string, error) {
		return []string{"from " + server + " for " + name}, nil
	}}
	settings := Settings{Domain: "home.example.dev", Address: "192.168.1.20", Records: []Record{{"kuma.home.example.dev", "192.168.1.31"}}}
	if err := p.SaveSettings(t.Context(), "alex", settings); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"Kuma.home.example.dev": "192.168.1.31",
		"wiki.home.example.dev": "192.168.1.20",
		"home.example.dev":      "192.168.1.20",
		"signs.example.com":     "from " + settings.PublicResolver() + " for signs.example.com",
	} {
		if got, err := p.FindName(t.Context(), name); err != nil || !slices.Equal(got, []string{want}) {
			t.Errorf("%s has %q, err = %v", name, got, err)
		}
	}
}

func TestStacks(t *testing.T) {
	p := testPlatform(t)
	if _, err := p.Stack(t.Context(), CoreDNS); err != ErrNoSettings { //nolint:errorlint // It must not be wrapped.
		t.Fatalf("Stack() without settings = %v", err)
	}
	s := settings()
	s.Certificate = Certificate{Method: choices.CertificateHTTPS, Email: "alex@example.com"}
	s.Records = []Record{{"printer.home.example.dev", "192.168.1.11"}, {"nas", "fd00::1"}}
	if err := p.SaveSettings(t.Context(), "alex", s); err != nil {
		t.Fatal(err)
	}
	for _, route := range []Route{
		{Host: "photos.home.example.dev", App: "photos", Container: "photos-web", Port: 80, Access: AccessGroups, Groups: []string{"family"}},
		{Host: "blog.example.com", App: "blog", Container: "blog", Port: 443, Scheme: "https", Access: AccessPublic, Internet: true},
		{Host: "notes.home.example.dev", App: "notes", Container: "notes-web", Port: 80, Access: AccessEveryone, AppSignsIn: true},
		{Host: "wiki.home.example.dev", App: "wiki", Container: "wiki-web", Port: 80, Access: AccessEveryone, AppSignsIn: true},
	} {
		if err := store.Save(t.Context(), p.Store, "alex", KindRoute, route.Host, route); err != nil {
			t.Fatal(err)
		}
	}
	// Only notes has a single sign-on, so Nodekeep still asks in front of the wiki.
	if err := p.SaveSignOn(t.Context(), "alex", "notes", &SignOn{Callbacks: []string{"/callback"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(t.Context(), p.Store, "alex", KindService, CoreDNS, Release{Image: "coredns/coredns:1.99.0"}); err != nil {
		t.Fatal(err)
	}

	dns, err := p.Stack(t.Context(), CoreDNS)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dns.Files["compose.yaml"], "image: coredns/coredns:1.99.0\n") {
		t.Error("the version that the user has installed is not used")
	}
	for _, want := range []string{
		`{{ .Name }} 300 IN A 192.168.1.10`, "blog.example.com:53 {", "nas:53 {", `{{ .Name }} 300 IN AAAA fd00::1`,
		"forward . tls://9.9.9.9 tls://149.112.112.112 {",
	} {
		if !strings.Contains(dns.Files["config/Corefile"], want) {
			t.Errorf("the Corefile lacks %q:\n%s", want, dns.Files["config/Corefile"])
		}
	}

	traefik, err := p.Stack(t.Context(), Traefik)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tlschallenge=true", "aliasheadersstrategy=delete", "readtimeout=1h", "queryparameters.defaultmode=drop", "names.Sec-Fetch-Site=keep", "names.Cf-Ray=redact", "names.Tailscale-Funnel-Request=redact", "      photos-web:\n        aliases: *names", "  blog-web:\n    external: true", "gw_priority: 1"} {
		if !strings.Contains(traefik.Files["compose.yaml"], want) {
			t.Errorf("the stack of Traefik lacks %q:\n%s", want, traefik.Files["compose.yaml"])
		}
	}
	// Older ones would not start Traefik with it.
	p.Runner = tools{"27.5.1", "2.32.0"}
	p.gateway.Store(false)
	if old, err := p.Stack(t.Context(), Traefik); err != nil || strings.Contains(old.Files["compose.yaml"], "gw_priority") {
		t.Errorf("the stack of Traefik for an old Docker: %v\n%s", err, old.Files["compose.yaml"])
	}

	people := compose.Stack{Name: PocketID, Files: map[string]string{}}
	if err := render(people, view{Settings: s, Image: "ghcr.io/pocket-id/pocket-id:v3.5.0", UID: pocketUID, Data: p.data(PocketID), PocketID: InternalPocketID}); err != nil {
		t.Fatal(err)
	}
	if file := people.Files["compose.yaml"]; strings.Contains(file, "INTERNAL_APP_URL") || !strings.Contains(file, "APP_URL: https://id.home.example.dev\n") {
		t.Errorf("Pocket ID does not publish the public issuer alone:\n%s", file)
	}
	web := compose.Stack{Name: Nodekeep, Files: map[string]string{}}
	if err := render(web, view{Settings: s, UID: ServerUID, GID: ServerUID, Version: p.Version, Socket: p.SocketDir, PocketID: InternalPocketID}); err != nil {
		t.Fatal(err)
	}
	if file := web.Files["compose.yaml"]; !strings.Contains(file, "NODEKEEP_OIDC_ISSUER: https://id.home.example.dev\n") || !strings.Contains(file, "NODEKEEP_OIDC_ADDRESS: "+InternalPocketID+"\n") {
		t.Errorf("the web interface does not reach Pocket ID directly:\n%s", file)
	}
	for name, want := range map[string]string{
		"photos.home.example.dev": "192.168.1.10:53", "home.example.dev": "192.168.1.10:53", "blog.example.com": "192.168.1.10:53", "nas": "192.168.1.10:53",
		"example.dev": "", "api.example.com": "",
	} {
		if got := p.OwnServer(t.Context(), name); got != want {
			t.Errorf("OwnServer(%s) = %q, want %q", name, got, want)
		}
	}
	var config struct {
		HTTP struct {
			Routers map[string]struct {
				Rule        string
				Middlewares []string
			}
		}
	}
	if err := json.Unmarshal([]byte(traefik.Files["dynamic/routes.yaml"]), &config); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"app-home_example_dev": "Host(`home.example.dev`) home", "app-photos_home_example_dev": "Host(`photos.home.example.dev`) home sign-in",
		"app-blog_example_com": "Host(`blog.example.com`) limit no-user", "app-notes_home_example_dev": "Host(`notes.home.example.dev`) home no-user",
		"app-wiki_home_example_dev":  "Host(`wiki.home.example.dev`) home sign-in",
		"unlimited-blog_example_com": "Host(`blog.example.com`) && " + unlimited + " no-user", "unlimited-wiki_home_example_dev": " ",
		// Whoever comes through a tunnel is not at home, wherever its program runs.
		"tunnel-photos_home_example_dev": "Host(`photos.home.example.dev`) && " + tunnelled + " nobody", "tunnel-blog_example_com": " ",
		"apps-of-people": "Host(`id.home.example.dev`) && " + forApps + " home-and-containers", "device": "Host(`id.home.example.dev`) && Path(`/.nodekeep/device`) home",
	} {
		router := config.HTTP.Routers[name]
		if got := router.Rule + " " + strings.Join(router.Middlewares, " "); got != want {
			t.Errorf("router %s = %q, want %q", name, got, want)
		}
	}
}

func TestUnsealKeyIsNeverReplaced(t *testing.T) {
	p := testPlatform(t)
	storage := filepath.Join(p.data(OpenBao), "storage")
	if err := os.MkdirAll(storage, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storage, "vault.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.unsealKey(); err == nil {
		t.Error("a new key was made for data that needs the old one")
	}
}

func TestAuthority(t *testing.T) {
	authority, key, err := parsePair(newAuthority())
	if err != nil || key == nil || !authority.IsCA {
		t.Fatalf("parsePair() = %v", err)
	}
	if _, _, err := parsePair(""); err == nil {
		t.Error("parsePair() accepts nothing")
	}
	block, _ := pem.Decode(encodeCertificate(authority.Raw))
	if parsed, err := x509.ParseCertificate(block.Bytes); err != nil || parsed.CheckSignatureFrom(authority) != nil {
		t.Errorf("the authority has not signed itself: %v", err)
	}
}

func TestUsername(t *testing.T) {
	for name, want := range map[string]string{"Alex Example": "alex-example", " Zoë!": "zoe", "a--b": "a-b", strings.Repeat("a", 60): strings.Repeat("a", 40), strings.Repeat("a", 39) + " b": strings.Repeat("a", 39)} {
		if got := Username(name); got != want {
			t.Errorf("Username(%q) = %q, want %q", name, got, want)
		}
	}
	if got := Username("李"); !strings.HasPrefix(got, "user-") {
		t.Errorf("Username() of a name without Latin letters = %q", got)
	}
}

func TestRotateVaultLog(t *testing.T) {
	p := testPlatform(t)
	if err := p.RotateVaultLog(t.Context()); err != nil {
		t.Errorf("without a log: %v", err)
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(p.VaultLog()), 0o700), os.WriteFile(p.VaultLog(), []byte("{}\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := p.RotateVaultLog(t.Context()); err != nil {
		t.Errorf("with a small log: %v", err)
	}
	if _, err := os.Stat(p.OldVaultLog()); err == nil {
		t.Error("a small log was replaced")
	}

	// If OpenBao does not get the signal, it still writes into the old log, so the next try
	// has to send it again.
	signals := 0
	p.Docker = engine(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/kill") {
			fmt.Fprintf(w, `[{"Id":%q,"Names":["/openbao"],"State":"running"}]`, strings.Repeat("a", 64))
		} else if signals++; signals == 1 {
			http.Error(w, `{"message":"timeout"}`, http.StatusInternalServerError)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	if err := os.Truncate(p.VaultLog(), maxVaultLog); err != nil {
		t.Fatal(err)
	}
	if err := p.RotateVaultLog(t.Context()); err == nil {
		t.Error("RotateVaultLog() does not say that the signal has failed")
	}
	if err := p.RotateVaultLog(t.Context()); err != nil || signals != 2 {
		t.Errorf("RotateVaultLog() = %v after %d signals", err, signals)
	}
	if info, err := os.Stat(p.OldVaultLog()); err != nil || info.Size() != maxVaultLog {
		t.Errorf("the old log is gone: %v", err)
	}
}

// TestDynamicConfigNames checks that Traefik goes to no name that an app can give to one of
// its services.
func TestDynamicConfigNames(t *testing.T) {
	config, err := dynamicConfig(Settings{Domain: "home.example.dev"}, []Route{{Host: "photos.home.example.dev", App: "photos", Container: "photos-web", Port: 80, Access: AccessEveryone}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, container := range []string{"nodekeep-server", "pocket-id", "photos-web"} {
		if !strings.Contains(config, `"http://`+container+`.nodekeep.internal:`) || strings.Contains(config, `"http://`+container+`:`) {
			t.Errorf("Traefik goes to %s in\n%s", container, config)
		}
	}
}

// TestWaitForRoutes checks that a change ends only when Traefik uses the new addresses.
func TestWaitForRoutes(t *testing.T) {
	config, err := dynamicConfig(Settings{Domain: "home.example.dev"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := dynamicConfig(Settings{Domain: "home.example.org"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := mark.FindString(config)
	if path == "" || path == mark.FindString(other) {
		t.Fatalf("path = %q, and %q for other addresses", path, mark.FindString(other))
	}
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked++; asked < 3 || r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/ping", http.StatusFound)
	}))
	defer server.Close()
	p := testPlatform(t)
	p.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	if err := p.waitForRoutes(t.Context(), config); err != nil || asked != 3 {
		t.Errorf("error = %v after %d requests, want none after 3", err, asked)
	}
	server.Close()
	if err := p.waitForRoutes(t.Context(), config); err != nil {
		t.Errorf("Traefik does not run: %v", err)
	}
}

func TestAsk(t *testing.T) {
	status := http.StatusOK
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "photos.home.example.dev" {
			t.Errorf("host = %s", r.Host)
		}
		w.Header().Set("Location", "/login")
		w.WriteHeader(status)
	})
	plain, encrypted := httptest.NewServer(handler), httptest.NewTLSServer(handler)
	defer plain.Close()
	defer encrypted.Close()
	server := plain
	p := testPlatform(t)
	p.DialIn = func(within string) rest.Dial {
		return func(ctx context.Context, network, address string) (net.Conn, error) {
			if within != "photos-web" || address != "photos-web:2342" {
				t.Errorf("address = %s in %s", address, within)
			}
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}
	}
	route := Route{App: "photos", Host: "photos.home.example.dev", Container: "photos-web", Port: 2342}
	for _, status = range []int{http.StatusOK, http.StatusFound, http.StatusUnauthorized, http.StatusNotFound} {
		if err := p.Ask(t.Context(), route); err != nil {
			t.Errorf("%d: %v", status, err)
		}
	}
	status = http.StatusInternalServerError
	if err := p.Ask(t.Context(), route); err == nil || !strings.Contains(err.Error(), "500 Internal Server Error") {
		t.Errorf("error = %v", err)
	}
	status = http.StatusOK
	route.Scheme, server = "https", encrypted
	if err := p.Ask(t.Context(), route); err != nil {
		t.Errorf("over TLS: %v", err)
	}
	route.Scheme = ""
	encrypted.Close()
	if err := p.Ask(t.Context(), route); err == nil || !strings.Contains(err.Error(), "Nothing answers on port 2342 of photos-web") {
		t.Errorf("error = %v", err)
	}
}
