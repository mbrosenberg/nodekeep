package platform

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/attack"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/choices"
)

// Who can open the address of an app.
const (
	// AccessGroups admits the members of some groups, after a sign-in at Pocket ID.
	AccessGroups = "groups"
	// AccessEveryone admits everyone who has an account.
	AccessEveryone = "everyone"
	// AccessPublic asks for no sign-in.
	AccessPublic = "public"
)

// Route leads from an address to a container of an app.
type Route struct {
	// Host is the full name of the address.
	Host      string `json:"host"`
	App       string `json:"app"`
	Container string `json:"container"`
	Port      int    `json:"port"`
	// Scheme is how the container speaks: http or https.
	Scheme string `json:"scheme,omitempty"`
	Access string `json:"access"`
	// Groups are the names of the groups for AccessGroups.
	Groups []string `json:"groups,omitempty"`
	// Internet admits visitors from outside of the home network.
	Internet bool `json:"internet,omitempty"`
	// AppSignsIn lets the app ask for the sign-in itself, for example because programs use it
	// that cannot open a page. It has an effect only while the app has a single sign-on.
	AppSignsIn bool `json:"appSignsIn,omitempty"`
	// SignOn tells whether the app has a single sign-on.
	SignOn bool `json:"-"`
}

// Open reports whether visitors reach the app without a sign-in at Nodekeep.
func (r Route) Open() bool { return r.Access == AccessPublic || r.LeavesSignIn() }

// LeavesSignIn reports whether the app itself asks for the sign-in that the address needs.
func (r Route) LeavesSignIn() bool { return r.AppSignsIn && r.SignOn }

// backend returns where the app answers. host stands for its container.
func (r Route) backend(host string) string {
	return cmp.Or(r.Scheme, "http") + "://" + net.JoinHostPort(host, strconv.Itoa(r.Port))
}

// Admits reports whether a member of some groups can open the address.
func (r Route) Admits(groups []string) bool {
	return r.Access != AccessGroups || slices.ContainsFunc(r.Groups, func(group string) bool { return slices.Contains(groups, group) })
}

// Check returns what is wrong with a route, in words that fit for users.
func (r *Route) Check(s Settings) error {
	r.Host = s.Below(r.Host)
	name, below := strings.CutSuffix(r.Host, "."+s.Domain)
	switch {
	case !ValidName(r.Host):
		return fault.Newf("%q is not an address such as photos.%s", r.Host, s.Domain)
	case slices.Contains(s.hosts(), r.Host):
		return fault.Newf("%s belongs to Nodekeep", r.Host)
	case below && strings.Contains(name, "."), !below && s.Certificate.Method != choices.CertificateHTTPS:
		return fault.Newf("the certificate of this node covers addresses such as photos.%s only", s.Domain)
	case r.Port < 1 || r.Port > 65535:
		return fault.Newf("%d is not a port", r.Port)
	case r.Scheme != "" && r.Scheme != "http" && r.Scheme != "https":
		return fault.Newf("%q is neither http nor https", r.Scheme)
	}
	switch r.Access {
	case AccessGroups:
		if len(r.Groups) == 0 {
			return fault.Newf("choose at least one group that can open %s", r.Host)
		}
		slices.Sort(r.Groups)
		r.Groups = slices.Compact(r.Groups)
	case AccessEveryone:
		r.Groups = nil
	case AccessPublic: // There is no sign-in that the app could ask for.
		r.Groups, r.AppSignsIn = nil, false
	default:
		return fault.Newf("choose who can open %s", r.Host)
	}
	return nil
}

// FacesInternet reports whether somebody on the internet has to reach Traefik.
func (s Settings) FacesInternet(routes []Route) bool {
	return slices.ContainsFunc(slices.Concat(routes, s.Routes(routes)), func(r Route) bool { return r.Internet })
}

// Routes returns the addresses of Nodekeep itself, next to those of the apps.
func (s Settings) Routes(routes []Route) []Route {
	server, _ := Find(Nodekeep)
	people, _ := Find(PocketID)
	own := []Route{
		// Whoever is no administrator sees only the page with their apps.
		{Host: s.Host(), App: Nodekeep, Container: server.Container, Port: serverPort, Access: AccessEveryone, Internet: s.Internet},
		// Nobody can sign in to an app from outside if the sign-in cannot be reached.
		{Host: s.PeopleHost(), App: PocketID, Container: people.Container, Port: pocketIDPort, Access: AccessPublic, Internet: s.Internet || slices.ContainsFunc(routes, func(r Route) bool {
			return r.Internet && (r.Access != AccessPublic || r.SignOn)
		})},
	}
	if s.Previous != "" {
		previous := own[0]
		previous.Host = s.previous().Host()
		own = append(own, previous)
	}
	return own
}

// networks returns the networks that Traefik has to be in.
func networks(routes []Route) []string {
	var names []string
	for _, route := range routes {
		names = append(names, Network(route.App))
	}
	slices.Sort(names)
	return slices.Compact(names)
}

type object = map[string]any

// unlimited is the rule for visitors without a limit: devices at home, which may copy many
// files at once, and the proxy of Cloudflare, which many visitors share.
var unlimited = "(ClientIP(`" + strings.Join(slices.Concat(homenet.Networks, attack.Cloudflare), "`) || ClientIP(`") + "`))"

// serviceOf returns the name that an address has in the configuration of Traefik.
func serviceOf(host string) string { return "app-" + strings.ReplaceAll(host, ".", "_") }

// tunnelled is the rule for visitors who come through a tunnel of Cloudflare or Tailscale. Its
// program can run on the node itself or on another device at home, and has an address from there.
const tunnelled = "(HeaderRegexp(`Cf-Ray`, `.`) || HeaderRegexp(`Tailscale-Funnel-Request`, `.`))"

// forApps is the rule for what an app asks Pocket ID itself, from its container: how the sign-in
// works, who has signed in, and what their picture is.
const forApps = "(PathPrefix(`/.well-known/`) || PathPrefix(`/api/oidc/`) || PathRegexp(`^/api/users/[^/]+/profile-picture`))"

// Traefik prefers the longer rule, unless one has a priority.
const (
	devicePriority = 10_000
	tunnelPriority = 20_000
)

// dynamicConfig returns the routes as Traefik reads them. JSON is valid YAML, and has no
// special cases in names that come from users. home are the networks that count as home.
//
// The limit is for visitors from the internet alone. Containers have none, because many
// visitors of a tunnel seem to come from the same one.
func dynamicConfig(s Settings, routes []Route, home []string) (string, error) {
	server, _ := Find(Nodekeep)
	routers, services := object{}, object{}
	add := func(route Route, middlewares ...string) string {
		name, rule := serviceOf(route.Host), "Host(`"+route.Host+"`)"
		host := strings.TrimPrefix(name, "app-")
		router := func(id, rule string, scope ...string) {
			routers[id] = object{"rule": rule, "entryPoints": []string{"websecure"}, "service": name, "middlewares": append(append([]string{}, scope...), middlewares...)}
		}
		if route.Internet {
			router(name, rule, "limit")
			router("unlimited-"+host, rule+" && "+unlimited)
		} else {
			router(name, rule, "home")
			router("tunnel-"+host, rule+" && "+tunnelled, "nobody")
			routers["tunnel-"+host].(object)["priority"] = tunnelPriority
		}
		services[name] = object{"loadBalancer": object{"servers": []object{{"url": route.backend(Alias(route.Container))}}}}
		return name
	}
	own := map[string]Route{}
	for _, route := range s.Routes(routes) { // They ask for the sign-in themselves.
		add(route)
		own[route.Host] = route
	}
	people, scope := own[s.PeopleHost()], "limit"
	if !people.Internet {
		scope = "home"
		routers["apps-of-people"] = object{"rule": "Host(`" + people.Host + "`) && " + forApps, "entryPoints": []string{"websecure"}, "service": serviceOf(people.Host), "middlewares": []string{"home-and-containers"}}
	}
	// Everyone signs in at the address of Pocket ID, so Nodekeep recognizes their browser there.
	routers["device"] = object{
		"rule": "Host(`" + people.Host + "`) && Path(`" + agentclient.DevicePath + "`)", "priority": devicePriority,
		"entryPoints": []string{"websecure"}, "service": serviceOf(s.Host()), "middlewares": []string{scope},
	}
	for _, route := range routes {
		access := "sign-in"
		if route.Open() {
			access = "no-user"
		}
		name := add(route, access)
		if route.Scheme == "https" {
			// The certificate inside of the network of an app has no public name.
			services[name].(object)["loadBalancer"].(object)["serversTransport"] = "own-certificate"
		}
	}
	// The app learns who the visitor is from these headers, so nobody else may set them.
	user := []string{agentclient.UserHeader, agentclient.NameHeader, agentclient.EmailHeader, agentclient.GroupsHeader}
	unset := object{}
	for _, header := range user {
		unset[header] = ""
	}
	config := object{
		"http": object{
			"routers": routers, "services": services,
			"serversTransports": object{"own-certificate": object{"insecureSkipVerify": true}},
			"middlewares": object{
				"headers": object{"headers": object{
					"stsSeconds": 31536000, "contentTypeNosniff": true, "referrerPolicy": "same-origin",
					// Some apps believe this one too, and Nodekeep never sets it.
					"customRequestHeaders": object{"X-WebAuth-User": ""},
				}},
				// The page of an app can have hundreds of pictures, but nobody needs that many every second.
				"limit":               object{"rateLimit": object{"average": 100, "burst": 500}},
				"home":                object{"ipAllowList": object{"sourceRange": home}},
				"home-and-containers": object{"ipAllowList": object{"sourceRange": homenet.Networks}},
				"nobody":              object{"ipAllowList": object{"sourceRange": []string{"255.255.255.255/32"}}},
				"no-user":             object{"headers": object{"customRequestHeaders": unset}},
				"sign-in":             object{"forwardAuth": object{"address": fmt.Sprintf("http://%s:%d/auth/visit", Alias(server.Container), serverPort), "authResponseHeaders": user}},
			},
		},
		"tls": object{"options": object{"default": object{"minVersion": "VersionTLS12", "sniStrict": false}}},
	}
	pair := object{"certFile": "/data/own.crt", "keyFile": "/data/own.key"}
	if s.Certificate.Method == choices.CertificateOwn || s.Previous != "" {
		// The domain from before may still need it. Traefik ignores a file that is missing.
		config["tls"].(object)["certificates"] = []object{pair}
	}
	if s.Certificate.Method == choices.CertificateOwn {
		config["tls"].(object)["stores"] = object{"default": object{"defaultCertificate": pair}}
	}
	return withMark(config, routers)
}

// markPrefix is where Traefik answers on its port for checks, which the node does not
// publish. A path there exists only while Traefik uses the file that contains it.
const markPrefix = "/loaded/"

// routesTimeout is how long Traefik may take to use new addresses.
const routesTimeout = 15 * time.Second

var mark = regexp.MustCompile(markPrefix + `[0-9a-f]+`)

// withMark returns the configuration with a path of its own that depends on the rest of it.
func withMark(config, routers object) (string, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	routers["loaded"] = object{"rule": "Path(`" + markPrefix + hex.EncodeToString(sum[:8]) + "`)", "entryPoints": []string{"traefik"}, "service": "noop@internal", "middlewares": []string{"loaded"}}
	config["http"].(object)["middlewares"].(object)["loaded"] = object{"redirectRegex": object{"regex": ".*", "replacement": "/ping"}}
	data, err = json.MarshalIndent(config, "", "  ")
	return string(data) + "\n", err
}

// waitForRoutes returns when Traefik uses a configuration, which takes up to some seconds
// after it was written. A Traefik that does not run reads it when it starts.
func (p *Platform) waitForRoutes(ctx context.Context, config string) error {
	client := rest.NewClient(p.Dial)
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for deadline := time.Now().Add(routesTimeout); ; {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://traefik:8080"+mark.FindString(config), nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err != nil {
			return ctx.Err()
		}
		if err := response.Body.Close(); err != nil {
			return err
		}
		switch {
		case response.StatusCode != http.StatusNotFound:
			return nil
		case time.Now().After(deadline):
			return fault.New("Traefik does not use the new addresses. Its log says why.")
		}
		if err := wait.For(ctx, 100*time.Millisecond); err != nil {
			return err
		}
	}
}
