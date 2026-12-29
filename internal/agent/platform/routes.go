package platform

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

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
}

// Check returns what is wrong with a route, in words that fit for users.
func (r *Route) Check(s Settings) error {
	r.Host = strings.ToLower(strings.Trim(r.Host, ". "))
	if !strings.Contains(r.Host, ".") {
		r.Host += "." + s.Domain
	}
	name, below := strings.CutSuffix(r.Host, "."+s.Domain)
	switch {
	case !validDomain.MatchString(r.Host):
		return fmt.Errorf("%q is not an address such as photos.%s", r.Host, s.Domain)
	case slices.Contains(s.hosts(), r.Host):
		return fmt.Errorf("%s belongs to Nodekeep", r.Host)
	case below && strings.Contains(name, "."), !below && s.Certificate.Method != choices.CertificateHTTPS:
		return fmt.Errorf("the certificate of this node covers addresses such as photos.%s only", s.Domain)
	case r.Port < 1 || r.Port > 65535:
		return fmt.Errorf("%d is not a port", r.Port)
	case r.Scheme != "" && r.Scheme != "http" && r.Scheme != "https":
		return fmt.Errorf("%q is neither http nor https", r.Scheme)
	}
	switch r.Access {
	case AccessGroups:
		if len(r.Groups) == 0 {
			return fmt.Errorf("choose at least one group that can open %s", r.Host)
		}
		slices.Sort(r.Groups)
		r.Groups = slices.Compact(r.Groups)
	case AccessEveryone, AccessPublic:
		r.Groups = nil
	default:
		return fmt.Errorf("choose who can open %s", r.Host)
	}
	return nil
}

// Network is the name of the network in which Traefik reaches an app.
func Network(app string) string { return app + "-web" }

// VaultNetwork is the name of the network in which an app reaches OpenBao.
func VaultNetwork(app string) string { return app + "-secrets" }

// networks returns the networks that Traefik has to be in.
func networks(routes []Route) []string {
	var names []string
	for _, route := range routes {
		names = append(names, Network(route.App))
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// homeNetworks are the addresses that count as home.
var homeNetworks = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7", "fe80::/10"}

type object = map[string]any

// dynamicConfig returns the routes as Traefik reads them. JSON is valid YAML, and has no
// special cases in names that come from users.
func dynamicConfig(s Settings, routes []Route) (string, error) {
	routers, services := object{}, object{}
	add := func(name, host, backend string, middlewares ...string) {
		routers[name] = object{"rule": "Host(`" + host + "`)", "entryPoints": []string{"websecure"}, "service": name, "middlewares": middlewares}
		services[name] = object{"loadBalancer": object{"servers": []object{{"url": backend}}}}
	}
	scope := func(internet bool) []string {
		if internet {
			return []string{}
		}
		return []string{"home"}
	}
	add("nodekeep", s.Host(), "http://nodekeep-server:8080", scope(s.Internet)...)
	add("pocket-id", s.PeopleHost(), InternalPocketID, scope(s.Internet)...)
	for _, route := range routes {
		middlewares := scope(route.Internet)
		if route.Access != AccessPublic {
			middlewares = append(middlewares, "sign-in")
		} else {
			middlewares = append(middlewares, "no-user")
		}
		scheme := route.Scheme
		if scheme == "" {
			scheme = "http"
		}
		name := "app-" + strings.ReplaceAll(route.Host, ".", "-")
		add(name, route.Host, fmt.Sprintf("%s://%s:%d", scheme, route.Container, route.Port), middlewares...)
		if scheme == "https" {
			// The certificate inside of the network of an app has no public name.
			services[name].(object)["loadBalancer"].(object)["serversTransport"] = "own-certificate"
		}
	}
	// The app learns who the visitor is from these headers, so nobody else may set them.
	user := []string{"Remote-User", "Remote-Name", "Remote-Email", "Remote-Groups"}
	unset := object{}
	for _, header := range user {
		unset[header] = ""
	}
	config := object{
		"http": object{
			"routers": routers, "services": services,
			"serversTransports": object{"own-certificate": object{"insecureSkipVerify": true}},
			"middlewares": object{
				"headers": object{"headers": object{"stsSeconds": 31536000, "contentTypeNosniff": true, "referrerPolicy": "same-origin"}},
				"home":    object{"ipAllowList": object{"sourceRange": homeNetworks}},
				"no-user": object{"headers": object{"customRequestHeaders": unset}},
				"sign-in": object{"forwardAuth": object{"address": "http://nodekeep-server:8080/auth/visit", "authResponseHeaders": user}},
			},
		},
		"tls": object{"options": object{"default": object{"minVersion": "VersionTLS12", "sniStrict": false}}},
	}
	if s.Certificate.Method == choices.CertificateOwn {
		pair := object{"certFile": "/data/own.crt", "keyFile": "/data/own.key"}
		config["tls"].(object)["certificates"] = []object{pair}
		config["tls"].(object)["stores"] = object{"default": object{"defaultCertificate": pair}}
	}
	data, err := json.MarshalIndent(config, "", "  ")
	return string(data) + "\n", err
}
