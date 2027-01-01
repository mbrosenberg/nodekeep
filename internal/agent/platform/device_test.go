package platform

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// signer makes certificates in the name of an authority. Without one, they sign themselves.
type signer struct {
	authority *x509.Certificate
	key       *ecdsa.PrivateKey
}

func newSigner(t *testing.T) signer {
	t.Helper()
	authority, key, err := parsePair(newAuthority())
	if err != nil {
		t.Fatal(err)
	}
	return signer{authority, key}
}

// certificate makes one for names or addresses that ends after a time.
func (s signer) certificate(t *testing.T, life time.Duration, names ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	wanted := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "device"}, NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(life)}
	for _, name := range names {
		if address := net.ParseIP(name); address != nil {
			wanted.IPAddresses = append(wanted.IPAddresses, address)
		} else {
			wanted.DNSNames = append(wanted.DNSNames, name)
		}
	}
	parent, by := wanted, key
	if s.authority != nil {
		parent, by = s.authority, s.key
	}
	raw, err := x509.CreateCertificate(rand.Reader, wanted, parent, &key.PublicKey, by)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: key}
}

func remembered(certificate tls.Certificate, public bool) *DeviceCertificate {
	return &DeviceCertificate{PEM: string(encodeCertificate(certificate.Certificate[0])), Public: public}
}

// device is one at 192.168.1.30, which answers as the functions say.
type device struct {
	page  http.HandlerFunc
	shows func(name string) tls.Certificate
	// newest is the last version of TLS that it knows.
	newest uint16
	off    bool
}

// platformAtHome is a node that is set up, with one device next to it.
func platformAtHome(t *testing.T, d *device) *Platform {
	t.Helper()
	p := testPlatform(t)
	if err := p.SaveSettings(t.Context(), "alex", settings()); err != nil {
		t.Fatal(err)
	}
	if d == nil {
		return p
	}
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.page != nil {
			d.page(w, r)
		}
	})
	server := httptest.NewUnstartedServer(page)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	if d.shows == nil {
		server.Start()
	} else {
		server.TLS = &tls.Config{MaxVersion: d.newest, MinVersion: tls.VersionTLS10, GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			return &tls.Config{MaxVersion: d.newest, MinVersion: tls.VersionTLS10, Certificates: []tls.Certificate{d.shows(hello.ServerName)}}, nil
		}}
		server.StartTLS()
	}
	t.Cleanup(server.Close)
	p.DialHome = func(ctx context.Context, network, address string) (net.Conn, error) {
		if d.off {
			return nil, errors.New("no route to host")
		}
		if address != "192.168.1.30:5001" {
			t.Errorf("Nodekeep goes to %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return p
}

func nas(scheme string, certificate *DeviceCertificate) Route {
	return Route{Host: "nas.home.example.dev", Port: 5001, Scheme: scheme, Access: AccessEveryone, Device: &Device{Address: "192.168.1.30", Certificate: certificate}}
}

func TestCheckDevice(t *testing.T) {
	p := platformAtHome(t, nil)
	p.Home = func(context.Context) ([]netip.Prefix, error) {
		return []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.168.0.0/16")}, nil
	}
	for address, want := range map[string]string{
		"192.168.1.30": "", " 10.1.2.3 ": "", "::ffff:192.168.1.30": "",
		"nas.lan": "not an IP address", "192.168.1.30:5001": "not an IP address", "": "not an IP address",
		"fd00::30": "over IPv4 only", "fe80::1%eth0": "over IPv4 only", "::1": "over IPv4 only",
		"127.0.0.1": "this node itself", "0.0.0.0": "this node itself", "192.168.1.10": "this node itself",
		"203.0.113.7": "not an address of a home network", "100.100.1.2": "not an address of a home network", "169.254.169.254": "not an address of a home network",
		"172.18.0.5": "in a network of Docker",
	} {
		err := p.CheckDevice(t.Context(), Device{Address: address})
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("CheckDevice(%q) = %v, want %q", address, err, want)
		}
	}
	if own, err := HomeAddress(); err == nil {
		if err := p.CheckDevice(t.Context(), Device{Address: own}); err == nil {
			t.Error("an address of this host can be a device")
		}
	}
	route := nas("http", &DeviceCertificate{PEM: "x"})
	if err := route.Check(settings()); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("Check() of a broken certificate = %v", err)
	}
	route = nas("http", remembered(signer{}.certificate(t, time.Hour), false))
	if err := route.Check(settings()); err != nil || route.Device.Certificate != nil {
		t.Errorf("without HTTPS, a certificate stays: %v", err)
	}
	named := settings()
	named.Records = []Record{{"nas.home.example.dev", "192.168.1.30"}}
	if err := CheckNetwork(&named, []Route{nas("http", nil)}); err == nil || !strings.Contains(err.Error(), "under Network, Names") {
		t.Errorf("CheckNetwork() = %v for a name that leads to the device already", err)
	}
}

type traefikConfig struct {
	HTTP struct {
		Routers  map[string]struct{ Middlewares []string }
		Services map[string]struct {
			LoadBalancer struct {
				Servers          []struct{ URL string }
				ServersTransport string
			}
		}
		ServersTransports map[string]struct {
			ServerName         string
			RootCAs            []string
			InsecureSkipVerify bool
		}
	}
}

func TestDeviceRoutes(t *testing.T) {
	named, old, nameless := signer{}.certificate(t, time.Hour, "*.lan"), signer{}.certificate(t, -time.Hour, "nas.lan"), signer{}.certificate(t, time.Hour)
	attack := signer{}.certificate(t, time.Hour, "{{env `DNS_TOKEN`}}", "*.{{env `DNS_TOKEN`}}", "nas lan")
	route := func(host, scheme string, certificate *DeviceCertificate, change func(*Route)) Route {
		r := nas(scheme, certificate)
		r.Host = host + ".home.example.dev"
		if change != nil {
			change(&r)
		}
		return r
	}
	text, err := dynamicConfig(settings(), []Route{
		route("plain", "http", nil, nil),
		route("open", "http", nil, func(r *Route) { r.Access, r.Internet = AccessPublic, true }),
		route("named", "https", remembered(named, false), nil),
		route("public", "https", remembered(named, true), nil),
		route("old", "https", remembered(old, false), nil),
		route("nameless", "https", remembered(nameless, false), nil),
		route("attack", "https", remembered(attack, false), nil),
		route("shut", "https", remembered(named, false), func(r *Route) { r.Shut = true }),
		route("docker", "http", nil, func(r *Route) { r.Device.Address = "172.18.0.5" }),
		{Host: "assistant.home.example.dev", App: "assistant", Container: "assistant", Port: 8123, Access: AccessEveryone, OnNode: true},
	}, []netip.Prefix{netip.MustParsePrefix("192.168.0.0/16")})
	if err != nil {
		t.Fatal(err)
	}
	var config traefikConfig
	if err := json.Unmarshal([]byte(text), &config); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]struct {
		url, name       string
		pinned, trusted bool
	}{
		"plain": {url: "http://192.168.1.30:5001", trusted: true}, "open": {url: "http://192.168.1.30:5001", trusted: true},
		"named":  {"https://192.168.1.30:5001", "device.lan", true, false},
		"public": {url: "https://192.168.1.30:5001", name: "device.lan"},
		// Traefik cannot compare these, so Nodekeep does.
		"old": {url: "https://192.168.1.30:5001", name: "nas.lan", trusted: true}, "nameless": {url: "https://192.168.1.30:5001", trusted: true}, "attack": {url: "https://192.168.1.30:5001", trusted: true},
		"shut": {name: "device.lan", pinned: true}, "docker": {trusted: true},
		"assistant": {url: "http://192.168.1.10:8123", trusted: true},
	} {
		service := config.HTTP.Services["app-"+host+"_home_example_dev"].LoadBalancer
		url := ""
		if len(service.Servers) > 0 {
			url = service.Servers[0].URL
		}
		transport, encrypted := config.HTTP.ServersTransports[service.ServersTransport]
		if url != want.url || transport.ServerName != want.name || len(transport.RootCAs) > 0 != want.pinned || encrypted && transport.InsecureSkipVerify != want.trusted {
			t.Errorf("%s leads to %q with %+v", host, url, transport)
		}
	}
	for router, want := range map[string]string{
		"app-plain_home_example_dev": "home device no-user", "app-open_home_example_dev": "limit device no-user", "unlimited-open_home_example_dev": "device no-user",
		"tunnel-plain_home_example_dev": "nobody", "app-assistant_home_example_dev": "home sign-in",
	} {
		if got := strings.Join(config.HTTP.Routers[router].Middlewares, " "); got != want {
			t.Errorf("router %s = %q, want %q", router, got, want)
		}
	}
	if names := networks([]Route{nas("http", nil)}); len(names) > 0 {
		t.Errorf("Traefik joins %q for a device", names)
	}
}

// TestNoTemplates checks that Traefik, which fills in templates in its file, finds none in there.
func TestNoTemplates(t *testing.T) {
	const name = "{{{env `DNS_TOKEN`}}}"
	text, err := withMark(object{"http": object{"middlewares": object{}}, "name": name}, object{})
	if err != nil || strings.Contains(text, "{{") {
		t.Errorf("withMark() = %s, %v", text, err)
	}
	var config struct{ Name string }
	if err := json.Unmarshal([]byte(text), &config); err != nil || config.Name != name {
		t.Errorf("the name is %q, %v", config.Name, err)
	}
}

// TestPrivateAuthority checks that one that somebody has added to the node is not public. Traefik
// does not know it.
func TestPrivateAuthority(t *testing.T) {
	public, private := newSigner(t), newSigner(t)
	dir := t.TempDir()
	write := func(name string, authority *x509.Certificate) string {
		path := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, encodeCertificate(authority.Raw), 0o600)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("mozilla/Example.crt", public.authority)
	t.Setenv("SSL_CERT_FILE", write("ca-certificates.crt", private.authority))
	for by, want := range map[signer]bool{public: true, private: false} {
		certificate := by.certificate(t, time.Hour, "nas.lan")
		p := platformAtHome(t, &device{shows: func(string) tls.Certificate { return certificate }})
		p.Roots = authorities(filepath.Join(dir, "mozilla"))
		if got, err := p.FindCertificate(t.Context(), nas("https", nil)); err != nil || got.Public != want || !got.EachTime() {
			t.Errorf("FindCertificate() = %+v, %v, want public = %v", got, err, want)
		}
	}
	if p := New(Platform{Docker: engine(t, nil)}); p.Roots == nil {
		t.Error("the authorities of the node count as public")
	}
}

func TestFindCertificate(t *testing.T) {
	authority := newSigner(t)
	named, first, public := signer{}.certificate(t, time.Hour, "nas.lan"), signer{}.certificate(t, time.Hour), authority.certificate(t, time.Hour, "nas.example.net")
	for name, test := range map[string]struct {
		device device
		want   *DeviceCertificate
		err    string
	}{
		"one with a name": {device: device{shows: func(string) tls.Certificate { return named }}, want: remembered(named, false)},
		"one without":     {device: device{shows: func(string) tls.Certificate { return first }}, want: remembered(first, false)},
		// It shows another one to a browser that asks for its name.
		"several": {device: device{shows: func(name string) tls.Certificate {
			if name == "nas.lan" {
				return public
			}
			return named
		}}, err: "another certificate each time"},
		"from an authority":  {device: device{shows: func(string) tls.Certificate { return public }}, want: remembered(public, true)},
		"always a new one":   {device: device{shows: func(string) tls.Certificate { return signer{}.certificate(t, time.Hour) }}, err: "another certificate each time"},
		"no HTTPS":           {device: device{}, err: "does not speak HTTPS on port 5001"},
		"an HTTPS from 2005": {device: device{shows: func(string) tls.Certificate { return named }, newest: tls.VersionTLS11}, err: "safe today"},
		"off":                {device: device{off: true}, err: "Nothing answers on port 5001"},
	} {
		p := platformAtHome(t, &test.device)
		p.Roots = x509.NewCertPool()
		p.Roots.AddCert(authority.authority)
		got, err := p.FindCertificate(t.Context(), nas("https", nil))
		if test.err != "" {
			if err == nil || !strings.Contains(err.Error(), test.err) {
				t.Errorf("%s: error = %v", name, err)
			}
			continue
		}
		if err != nil || *got != *test.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestWatchDevice(t *testing.T) {
	authority := newSigner(t)
	before, after := signer{}.certificate(t, time.Hour, "nas.lan"), signer{}.certificate(t, time.Hour, "nas.lan")
	shown := before
	box := &device{shows: func(string) tls.Certificate { return shown }}
	p := platformAtHome(t, box)
	p.Roots = x509.NewCertPool()
	p.Roots.AddCert(authority.authority)
	route := nas("https", remembered(before, false))
	shut := func(route Route) bool {
		t.Helper()
		routes, err := p.Situate(t.Context(), []Route{route}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return routes[0].Shut
	}
	home := []netip.Prefix{netip.MustParsePrefix("192.168.0.0/16")}
	watch := func(route Route) error { return p.WatchDevice(t.Context(), route, home) }
	if err := watch(route); err != nil || shut(route) {
		t.Errorf("the same certificate: %v", err)
	}
	shown = after
	if err := watch(route); err == nil || !strings.Contains(err.Error(), "another certificate") || !shut(route) {
		t.Errorf("another certificate: %v", err)
	}
	// It writes to the disk only once.
	saved := time.Now()
	if err := watch(route); err == nil || !shut(route) {
		t.Errorf("another certificate for the second time: %v", err)
	}
	if err := p.Store.ForgetFacts(t.Context(), factOther, saved); err != nil || shut(route) {
		t.Errorf("the same certificate is saved again: %v", err)
	}
	if err := watch(route); err == nil || !shut(route) {
		t.Errorf("another certificate for the third time: %v", err)
	}
	// Nobody knows more while it is off.
	box.off = true
	if err := watch(route); err == nil || !shut(route) {
		t.Errorf("off: %v", err)
	}
	box.off = false
	others, err := p.OtherCertificates(t.Context(), []Route{route})
	if other := others[route.Host]; err != nil || other != *remembered(after, false) {
		t.Errorf("OtherCertificates() = %+v, %v", others, err)
	}
	accepted, moved := nas("https", remembered(after, false)), nas("https", remembered(before, false))
	if moved.Port = 5002; shut(accepted) || shut(moved) {
		t.Error("an old look at a device holds for another certificate, or another port")
	}
	renamed := route
	if renamed.Host = "box.home.example.dev"; !shut(renamed) {
		t.Error("another name opens the way to the device")
	}
	if err := watch(accepted); err != nil {
		t.Errorf("after it was accepted: %v", err)
	}
	if err := p.ForgetCertificates(t.Context(), []Route{route}); err != nil || !shut(route) {
		t.Errorf("ForgetCertificates() = %v, and forgets too much", err)
	}
	if err := p.ForgetCertificates(t.Context(), []Route{accepted}); err != nil || shut(route) {
		t.Errorf("ForgetCertificates() = %v, and forgets nothing", err)
	}
	// An authority renews its certificates, but nobody else can.
	first, renewed := authority.certificate(t, time.Hour, "nas.example.net"), authority.certificate(t, 2*time.Hour, "nas.example.net")
	shown = renewed
	if err := watch(nas("https", remembered(first, true))); err != nil {
		t.Errorf("a renewed certificate: %v", err)
	}
	shown = signer{}.certificate(t, time.Hour, "nas.example.net")
	if err := watch(nas("https", remembered(first, true))); err == nil {
		t.Error("anybody can make a certificate in the name of an authority")
	}
	// One that has ended is still that of the device, also after it was renewed some times.
	ended, never := authority.certificate(t, -time.Hour, "nas.example.net"), signer{}.certificate(t, -time.Hour, "nas.example.net")
	for _, known := range []tls.Certificate{ended, first} {
		route := nas("https", remembered(known, true))
		shown = never
		if err := watch(route); err == nil || !strings.Contains(err.Error(), "another certificate") || !shut(route) {
			t.Errorf("an old certificate that no authority has signed: %v", err)
		}
		shown = ended
		if err := watch(route); err == nil || !strings.Contains(err.Error(), "has ended") || shut(route) {
			t.Errorf("a certificate that has ended: %v", err)
		}
	}
}

func TestAskDevice(t *testing.T) {
	certificate := signer{}.certificate(t, time.Hour, "nas.lan")
	redirect := func(to string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusFound)
		}
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	for name, test := range map[string]struct {
		page   http.HandlerFunc
		scheme string
		// speaks tells that the device speaks HTTPS, whatever the address says.
		speaks bool
		want   string
	}{
		"page": {page: func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "nas.home.example.dev" || r.Header.Get("X-Forwarded-For") != "192.168.1.10" || r.Header.Get("X-Forwarded-Proto") != "https" {
				t.Errorf("request to %s with %v", r.Host, r.Header)
			}
		}},
		"page over HTTPS": {scheme: "https", speaks: true}, "sign-in": {page: status(http.StatusUnauthorized)}, "sign-in on a page": {page: redirect("/login")},
		"HTTPS without a word":        {speaks: true, want: "speaks HTTPS on port 5001"},
		"error":                       {page: status(http.StatusBadGateway), want: "The device answers at nas.home.example.dev with the error 502"},
		"unknown proxy":               {page: status(http.StatusBadRequest), want: "trusted proxies, as Home Assistant has, add 192.168.1.10 there"},
		"its own address":             {page: redirect("https://192.168.1.30:5002/"), want: "to https://192.168.1.30:5002, which they do not reach. Enter the port from there, and say that the device speaks HTTPS itself."},
		"another port":                {page: redirect("http://nas.home.example.dev:8080/x"), want: "to http://nas.home.example.dev:8080, which they do not reach. Enter the port from there. If"},
		"the same page":               {page: redirect("https://nas.home.example.dev/"), want: "again and again"},
		"another page":                {page: redirect("https://nas.home.example.dev/login")},
		"the same page after HTTPS":   {scheme: "https", speaks: true, page: redirect("https://nas.home.example.dev/")},
		"a sign-in at another server": {page: redirect("https://sign-in.example.net/")},
	} {
		box := &device{page: test.page}
		if test.speaks {
			box.shows = func(string) tls.Certificate { return certificate }
		}
		var known *DeviceCertificate
		if test.scheme == "https" {
			known = remembered(certificate, false)
		}
		err := platformAtHome(t, box).Ask(t.Context(), nas(test.scheme, known))
		if (err == nil) != (test.want == "") || err != nil && !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Another device can answer between the look at the certificate and the visit.
	box := &device{page: func(http.ResponseWriter, *http.Request) { t.Error("a device with another certificate gets the visit") }, shows: func(string) tls.Certificate { return certificate }}
	known := remembered(signer{}.certificate(t, time.Hour, "nas.lan"), false)
	if err := platformAtHome(t, box).Ask(t.Context(), nas("https", known)); !errors.Is(err, errOtherCertificate) {
		t.Errorf("another certificate: %v", err)
	}
}

// TestAppOnNode checks that Traefik goes to the port of the node for an app without a network of its
// own, also in the moment when its container starts anew.
func TestAppOnNode(t *testing.T) {
	p := platformAtHome(t, nil)
	containers := `[{"Id":"1","Names":["/assistant"],"State":"running","HostConfig":{"NetworkMode":"host"}},{"Id":"2","Names":["/photos-web"],"State":"running"}]`
	p.Docker = engine(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, containers) })
	routes := []Route{{Host: "assistant.home.example.dev", App: "assistant", Container: "assistant", Port: 8123}, {Host: "photos.home.example.dev", App: "photos", Container: "photos-web", Port: 80}, nas("http", nil)}
	onNode := func() []bool {
		found, err := p.Docker.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		situated, err := p.Situate(t.Context(), routes, found)
		if err != nil {
			t.Fatal(err)
		}
		return []bool{situated[0].OnNode, situated[1].OnNode, situated[2].OnNode}
	}
	if got := onNode(); !slices.Equal(got, []bool{true, false, false}) {
		t.Errorf("on the node: %v", got)
	}
	containers = "[]"
	if got := onNode(); !got[0] {
		t.Error("a container that starts anew has a network of its own for a moment")
	}
	containers = `[{"Id":"3","Names":["/assistant"],"State":"running","HostConfig":{"NetworkMode":"assistant_default"}}]`
	if got := onNode(); got[0] {
		t.Error("a container cannot leave the network of the node")
	}
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// Home Assistant refuses it from a proxy that it does not know.
		if r.Header.Get("X-Forwarded-For") != "" {
			t.Error("the app sees a proxy that is not Traefik")
		}
	}))
	defer server.Close()
	p.DialHome = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "192.168.1.10:8123" {
			t.Errorf("Nodekeep goes to %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	route := routes[0]
	route.OnNode = true
	if err := p.Ask(t.Context(), route); err != nil {
		t.Error(err)
	}
}
