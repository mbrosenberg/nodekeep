package fake

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

const (
	tailscalePackage = "tailscale"
	tailscaleService = "tailscaled.service"
	// signInLink is where the user signs the node in to the VPN.
	signInLink = "https://login.tailscale.com/a/0123456789abcd"
	// signInLifetime is how long a sign-in lasts.
	signInLifetime = 180 * 24 * time.Hour
)

// Tailscale answers like the LocalAPI of its service.
type Tailscale struct {
	mu   sync.Mutex
	node VPNNode
}

// VPNNode is the node as Tailscale sees it.
type VPNNode struct {
	// Runs tells that the service of Tailscale answers.
	Runs     bool
	SignedIn bool
	// SignInEnd is when the node has to sign in again. Zero for never.
	SignInEnd time.Time
	// SignInTime is how long the user takes to open the link. Nobody does if it is negative.
	SignInTime time.Duration
	// Unapproved tells that an administrator still has to let the node in.
	Unapproved bool
	// RouteAllowed and NamesKnown are what the user decides in the settings of the network.
	RouteAllowed, NamesKnown bool
	// Offline tells that the service has not reached its servers since its start. It then knows
	// nothing about the network.
	Offline bool
	// Old tells that it is a version that does not say who knows the names.
	Old      bool
	Settings VPNSettings

	link string
	// signsIn is when the user has opened the link.
	signsIn time.Time
}

// VPNSettings are those that the service keeps, with their names.
type VPNSettings struct {
	WantRunning     bool
	AdvertiseRoutes []string
	CorpDNS         bool
	AutoUpdate      struct {
		Check bool
		Apply *bool
	}
}

// newVPNNode is what the node has after the installation.
func newVPNNode(runs bool, signInTime time.Duration) VPNNode {
	node := VPNNode{Runs: runs, SignInTime: signInTime}
	node.Settings.CorpDNS, node.Settings.AutoUpdate.Check = true, true
	return node
}

// NewTailscale returns the one of a node on which it is not installed yet.
func NewTailscale() *Tailscale { return &Tailscale{node: newVPNNode(false, 2*time.Second)} }

// Node returns what Tailscale knows now.
func (t *Tailscale) Node() VPNNode {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.settle()
	return t.node
}

// Change changes what Tailscale knows.
func (t *Tailscale) Change(edit func(*VPNNode)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.settle()
	edit(&t.node)
}

// reset forgets everything, such as after the package was removed.
func (t *Tailscale) reset(runs bool) {
	t.Change(func(node *VPNNode) { *node = newVPNNode(runs, node.SignInTime) })
}

// Open opens the link to sign the node in, and reports whether it still works.
func (t *Tailscale) Open() bool {
	works := false
	t.Change(func(node *VPNNode) {
		if works = node.link != ""; works {
			node.signsIn = time.Now()
		}
	})
	return works
}

// service starts or stops the service, which then forgets an open link.
func (t *Tailscale) service(runs bool) {
	t.Change(func(node *VPNNode) { node.Runs, node.link, node.signsIn = runs, "", time.Time{} })
}

// settle signs the node in if the user has opened the link by now. The caller holds t.mu.
func (t *Tailscale) settle() {
	node := &t.node
	if node.signsIn.IsZero() || time.Now().Before(node.signsIn) {
		return
	}
	node.SignedIn, node.SignInEnd, node.Settings.WantRunning, node.Offline = true, node.signsIn.Add(signInLifetime), true, false
	node.link, node.signsIn = "", time.Time{}
}

func (n VPNNode) expired() bool { return !n.SignInEnd.IsZero() && time.Now().After(n.SignInEnd) }

func (n VPNNode) state() string {
	switch {
	case !n.SignedIn:
		return "NeedsLogin"
	case !n.Settings.WantRunning:
		return "Stopped"
	case n.expired():
		return "NeedsLogin"
	case n.Offline:
		return "NoState"
	case n.Unapproved:
		return "NeedsMachineAuth"
	}
	return "Running"
}

// ServeHTTP implements [http.Handler].
func (t *Tailscale) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != "local-tailscaled.sock" {
		http.Error(w, "invalid localapi request", http.StatusForbidden)
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.settle()
	node := &t.node
	switch r.Method + " " + r.URL.Path {
	case "GET /localapi/v0/status":
		respond(w, http.StatusOK, node.status())
	case "GET /localapi/v0/prefs":
		respond(w, http.StatusOK, node.Settings)
	case "PATCH /localapi/v0/prefs":
		if err := node.edit(r); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		respond(w, http.StatusOK, node.Settings)
	case "GET /localapi/v0/dns-config":
		if node.Old {
			http.NotFound(w, r)
			return
		}
		if !node.SignedIn || node.Offline {
			http.Error(w, "no netmap", http.StatusServiceUnavailable)
			return
		}
		routes := map[string]any{}
		if node.NamesKnown {
			routes["home.example.dev."] = []any{map[string]string{"Addr": "192.168.1.20"}}
		}
		respond(w, http.StatusOK, map[string]any{"Resolvers": nil, "Routes": routes})
	case "POST /localapi/v0/login-interactive":
		node.link = signInLink
		if node.SignInTime >= 0 {
			node.signsIn = time.Now().Add(node.SignInTime)
		}
		w.WriteHeader(http.StatusNoContent)
	case "POST /localapi/v0/logout":
		if node.SignedIn { // Otherwise, a link still works.
			node.SignedIn, node.SignInEnd, node.Settings.WantRunning = false, time.Time{}, false
			node.link, node.signsIn = "", time.Time{}
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

// edit changes only the settings that the request names.
func (n *VPNNode) edit(r *http.Request) error {
	var wanted struct {
		VPNSettings
		WantRunningSet, AdvertiseRoutesSet, CorpDNSSet bool
		AutoUpdateSet                                  struct{ CheckSet, ApplySet bool }
	}
	if err := json.NewDecoder(r.Body).Decode(&wanted); err != nil {
		return err
	}
	if wanted.WantRunningSet {
		n.Settings.WantRunning = wanted.WantRunning
	}
	if wanted.AdvertiseRoutesSet {
		n.Settings.AdvertiseRoutes = wanted.AdvertiseRoutes
	}
	if wanted.CorpDNSSet {
		n.Settings.CorpDNS = wanted.CorpDNS
	}
	if wanted.AutoUpdateSet.CheckSet {
		n.Settings.AutoUpdate.Check = wanted.AutoUpdate.Check
	}
	if wanted.AutoUpdateSet.ApplySet {
		n.Settings.AutoUpdate.Apply = wanted.AutoUpdate.Apply
	}
	return nil
}

func (n VPNNode) status() any {
	type object = map[string]any
	self := object{"HostName": "node", "OS": "linux", "Online": n.state() == "Running"}
	answer := object{"BackendState": n.state(), "AuthURL": n.link, "HaveNodeKey": n.SignedIn, "Self": self}
	if !n.SignedIn || n.Offline {
		return answer
	}
	const user = 1
	device := func(name, system, address string, seen time.Time) object {
		return object{
			"HostName": name, "DNSName": name + ".example.ts.net.", "OS": system, "UserID": user, "TailscaleIPs": []string{address}, "AllowedIPs": []string{address + "/32"},
			"Online": seen.IsZero(), "LastSeen": seen,
		}
	}
	self["DNSName"], self["UserID"], self["TailscaleIPs"] = "node.example.ts.net.", user, []string{"100.64.0.10", "fd7a:115c:a1e0::a"}
	allowed := []string{"100.64.0.10/32", "fd7a:115c:a1e0::a/128"}
	if n.RouteAllowed {
		allowed = append(allowed, n.Settings.AdvertiseRoutes...)
	}
	self["AllowedIPs"] = allowed
	if !n.SignInEnd.IsZero() {
		self["KeyExpiry"] = n.SignInEnd
	}
	answer["CurrentTailnet"] = object{"Name": "example.com"}
	answer["User"] = object{"1": object{"LoginName": "alex@example.com"}}
	answer["Peer"] = object{
		"nodekey:1": device("phone", "iOS", "100.64.0.11", time.Time{}),
		"nodekey:2": device("laptop", "macOS", "100.64.0.12", time.Time{}),
		"nodekey:3": device("tablet", "android", "100.64.0.13", time.Now().Add(-24*time.Hour)),
	}
	return answer
}
