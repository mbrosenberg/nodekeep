// Package vpn manages Tailscale, with which the devices of the user reach the node from
// anywhere, without an open port of the router.
package vpn

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

// key signs the packages of Tailscale. Its fingerprint is
// 2596 A99E AAB3 3821 893C 0A79 458C A832 957F 5868.
//
//go:embed tailscale.asc
var key []byte

const (
	// Service is what systemd runs.
	Service = "tailscaled"
	name    = "tailscale"
	// socket is where the service of Tailscale answers.
	socket = "/run/tailscale/tailscaled.sock"
	// api is the only name of a host to which the service answers.
	api = "http://local-tailscaled.sock/localapi/v0/"
	// startTimeout is how long the service may take to answer after its start.
	startTimeout = 30 * time.Second
	pollInterval = time.Second
)

var source = debian.Source{Name: name, URL: "https://pkgs.tailscale.com/stable", Component: "main", Key: key}

var (
	// ErrMissing means that Tailscale is not installed.
	ErrMissing = errors.New("Tailscale is not installed")
	// ErrBroken means that its service does not answer.
	ErrBroken = rest.ErrUnreachable
)

// Tailscale is the program on the node.
type Tailscale struct {
	Runner command.Runner
	// Root has the files of the node.
	Root string
	// Dial connects to the service. The default is its socket.
	Dial rest.Dial
}

// State is how far the node is in the network.
type State int

// The states.
const (
	// SignedOut means that somebody has to sign the node in, for the first time or again.
	SignedOut State = iota
	// Unapproved means that an administrator of the network has to let the node in.
	Unapproved
	Off
	Connecting
	On
)

// states are the names that Tailscale has for them.
var states = map[string]State{"NeedsLogin": SignedOut, "NeedsMachineAuth": Unapproved, "Stopped": Off, "Running": On}

// Status is what Tailscale says about the node.
type Status struct {
	State State
	// Known tells that somebody has signed the node in once. It has a place in the network
	// then, also after its sign-in has ended.
	Known bool
	// Link is where the user signs the node in. Empty if Tailscale has none now.
	Link    string
	Self    Device
	Network string
	Devices []Device
}

// Device is one of the network.
type Device struct {
	Name, Address, System, Account string
	Online                         bool
	// LastSeen and SignInEnd may be zero.
	LastSeen, SignInEnd time.Time
	// leads are the networks to which others may go through it.
	leads []netip.Prefix
}

// Leads reports whether others reach an address through the device.
func (d Device) Leads(address netip.Addr) bool { return covers(d.leads, address) }

// covers reports whether an address is in one of the networks. The whole internet does not
// count, because that is only for those who ask for it.
func covers(networks []netip.Prefix, address netip.Addr) bool {
	return slices.ContainsFunc(networks, func(network netip.Prefix) bool { return network.Bits() > 0 && network.Contains(address) })
}

// Install installs Tailscale, and starts it.
func (t Tailscale) Install(ctx context.Context, log func(string)) error {
	if err := source.Add(t.Root); err != nil {
		return err
	}
	return t.packages().Install(ctx, log, name)
}

// Uninstall removes Tailscale with all that it knows.
func (t Tailscale) Uninstall(ctx context.Context, log func(string)) error {
	if err := t.packages().Purge(ctx, log, name); err != nil {
		return err
	}
	return source.Remove(t.Root)
}

// Gone reports whether nothing of Tailscale is on the node. While apt updates it, it is only
// missing.
func (t Tailscale) Gone(ctx context.Context) (bool, error) { return t.packages().Gone(ctx, name) }

func (t Tailscale) packages() debian.Packages { return debian.Packages{Runner: t.Runner} }

// Start starts the service, now and with the node, and waits until it answers.
func (t Tailscale) Start(ctx context.Context) error {
	if _, err := t.Runner.Output(ctx, command.Command{Args: []string{"systemctl", "enable", "--now", Service + ".service"}, Timeout: startTimeout}); err != nil {
		return err
	}
	return t.Wait(ctx)
}

// Wait waits until the service answers.
func (t Tailscale) Wait(ctx context.Context) error {
	for end := time.Now().Add(startTimeout); ; {
		_, err := t.Status(ctx)
		if err == nil || !errors.Is(err, ErrBroken) || time.Now().After(end) {
			return err
		}
		if err := wait.For(ctx, pollInterval); err != nil {
			return err
		}
	}
}

// ask makes a request to the service, and reads the answer into result, unless that is nil.
func (t Tailscale) ask(ctx context.Context, method, path string, body, result any) error {
	dial := t.Dial
	if dial == nil {
		dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}
	}
	client := rest.NewClient(dial)
	defer client.CloseIdleConnections()
	status, answer, err := rest.Send(ctx, client, method, api+path, nil, body)
	if errors.Is(err, ErrBroken) {
		if missing, lookErr := t.packages().Missing(ctx, []string{name}); lookErr == nil && len(missing) > 0 {
			return ErrMissing
		}
	}
	if err != nil {
		return err
	}
	if status >= 300 {
		return fmt.Errorf("Tailscale answers %d: %.200s", status, strings.TrimSpace(string(answer)))
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(answer, result)
}

// node is how Tailscale describes a device.
type node struct {
	HostName, DNSName, OS string
	UserID                int64
	TailscaleIPs          []netip.Addr
	AllowedIPs            []netip.Prefix
	Online                bool
	LastSeen              time.Time
	KeyExpiry             *time.Time
	Tags                  []string
	ShareeNode            bool
}

// Status asks for the state of the node, and for all devices.
func (t Tailscale) Status(ctx context.Context) (Status, error) {
	var answer struct {
		BackendState, AuthURL string
		HaveNodeKey           bool
		Self                  *node
		Peer                  map[string]node
		CurrentTailnet        *struct{ Name string }
		User                  map[int64]struct{ LoginName string }
	}
	if err := t.ask(ctx, http.MethodGet, "status", nil, &answer); err != nil {
		return Status{}, err
	}
	device := func(n node) Device {
		// The first part of the name is unique in the network, and that of the host is not.
		title, _, _ := strings.Cut(n.DNSName, ".")
		if title == "" {
			title = n.HostName
		}
		d := Device{Name: title, System: n.OS, Online: n.Online, LastSeen: n.LastSeen, leads: n.AllowedIPs}
		if len(n.TailscaleIPs) > 0 {
			d.Address = n.TailscaleIPs[0].String()
		}
		if len(n.Tags) == 0 { // Otherwise, the device belongs to the network, and to nobody.
			d.Account = answer.User[n.UserID].LoginName
		}
		if n.KeyExpiry != nil {
			d.SignInEnd = *n.KeyExpiry
		}
		return d
	}
	state, known := states[answer.BackendState]
	if !known {
		state = Connecting
	}
	status := Status{State: state, Known: answer.HaveNodeKey, Link: answer.AuthURL}
	if answer.Self != nil {
		status.Self = device(*answer.Self)
	}
	if answer.CurrentTailnet != nil {
		status.Network = answer.CurrentTailnet.Name
	}
	for _, peer := range answer.Peer {
		if !peer.ShareeNode { // Nobody reaches the node from it.
			status.Devices = append(status.Devices, device(peer))
		}
	}
	slices.SortFunc(status.Devices, func(a, b Device) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return status, nil
}

// SignIn lets Tailscale make a link with which the user signs the node in.
func (t Tailscale) SignIn(ctx context.Context) error {
	return t.ask(ctx, http.MethodPost, "login-interactive", nil, nil)
}

// SignOut takes the node out of the network.
func (t Tailscale) SignOut(ctx context.Context) error {
	return t.ask(ctx, http.MethodPost, "logout", nil, nil)
}

// Settings are those of Tailscale that matter to Nodekeep.
type Settings struct {
	On bool `json:"WantRunning"`
	// Leads are the networks to which the node offers to lead others.
	Leads []netip.Prefix `json:"AdvertiseRoutes"`
	// Names lets Tailscale answer the node which address a name has.
	Names bool `json:"CorpDNS"`
	// Updates tells how Tailscale updates itself.
	Updates struct {
		Check bool
		Apply *bool
	} `json:"AutoUpdate"`
}

// Leading returns the same settings, with which the node also leads others to one address,
// and not to the one from before any more. Tailscale does nothing else on the node.
func (s Settings) Leading(address, before netip.Addr) Settings {
	s.Leads = slices.DeleteFunc(slices.Clone(s.Leads), func(network netip.Prefix) bool {
		return before.IsValid() && network == netip.PrefixFrom(before, before.BitLen())
	})
	if !covers(s.Leads, address) {
		s.Leads = append(s.Leads, netip.PrefixFrom(address, address.BitLen()))
	}
	// CoreDNS would ask Tailscale, which would ask CoreDNS.
	s.Names, s.On = false, true
	s.Updates.Apply = new(bool)
	return s
}

// Settings returns those of now.
func (t Tailscale) Settings(ctx context.Context) (Settings, error) {
	var settings Settings
	return settings, t.ask(ctx, http.MethodGet, "prefs", nil, &settings)
}

// Set changes the settings.
func (t Tailscale) Set(ctx context.Context, settings Settings) error {
	return t.ask(ctx, http.MethodPatch, "prefs", struct {
		Settings
		OnSet      bool            `json:"WantRunningSet"`
		LeadsSet   bool            `json:"AdvertiseRoutesSet"`
		NamesSet   bool            `json:"CorpDNSSet"`
		UpdatesSet map[string]bool `json:"AutoUpdateSet"`
	}{settings, true, true, true, map[string]bool{"CheckSet": true, "ApplySet": true}}, nil)
}

// KnowsNames reports whether the devices of the network ask a server for the names of a
// domain.
func (t Tailscale) KnowsNames(ctx context.Context, domain string, server netip.Addr) (bool, error) {
	type resolver struct{ Addr string }
	var answer struct {
		Resolvers []resolver
		Routes    map[string][]resolver
	}
	if err := t.ask(ctx, http.MethodGet, "dns-config", nil, &answer); err != nil {
		return false, err
	}
	asked := func(resolvers []resolver) bool {
		return slices.ContainsFunc(resolvers, func(r resolver) bool {
			return r.Addr == server.String() || r.Addr == netip.AddrPortFrom(server, 53).String()
		})
	}
	for suffix, resolvers := range answer.Routes {
		suffix = strings.TrimSuffix(suffix, ".")
		if (domain == suffix || strings.HasSuffix(domain, "."+suffix)) && asked(resolvers) {
			return true, nil
		}
	}
	return asked(answer.Resolvers), nil
}
