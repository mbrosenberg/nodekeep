// Package platform runs the services that every app needs: OpenBao for secrets, CoreDNS
// for names at home, Pocket ID for people, Traefik for addresses and certificates, and
// the web interface of Nodekeep. All their files come from the settings, so nobody has
// to edit one.
package platform

import (
	"context"
	"crypto/x509"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"text/template"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
	"github.com/mbrosenberg/nodekeep/internal/agent/pocketid"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/choices"
)

//go:embed services
var templates embed.FS

// Names of the services, which are the names of their stacks too.
const (
	OpenBao  = "openbao"
	CoreDNS  = "coredns"
	PocketID = "pocket-id"
	Traefik  = "traefik"
	Nodekeep = "nodekeep"
)

// InternalPocketID is where Pocket ID answers in the networks of Docker. Nodekeep goes
// there directly, so it depends neither on DNS, nor on Traefik, nor on a certificate.
const InternalPocketID = "http://pocket-id:1411"

const pocketIDPort = 1411

// serverPort is where the web interface answers in its container.
const serverPort = 8080

// debianAuthorities has those that Debian trusts, without the ones that somebody has added.
const debianAuthorities = "/usr/share/ca-certificates/mozilla"

const (
	// Kinds of documents.
	KindSettings = "platform"
	KindService  = "service"
	KindRoute    = "route"
	KindApp      = "app"
	KindAccess   = "access"
	KindSignOn   = "sign-on"
	KindOutgoing = "outgoing"
	KindEmail    = "email"

	// Names of secrets of the services.
	DNSToken           = "DNS_TOKEN"
	PocketIDAccess     = "API_KEY"
	PocketIDEncryption = "ENCRYPTION_KEY"

	// ControlNetwork connects Traefik, Pocket ID, and the web interface. An app must
	// never be in it.
	ControlNetwork = "nodekeep"
	// SecretsNetwork has OpenBao alone.
	SecretsNetwork = "nodekeep-secrets"

	// ServerUID is the user of the web interface, the only one besides root that the
	// agent answers.
	ServerUID  = 65532
	pocketUID  = 65531
	openbaoUID = 65530
	traefikUID = 65529

	startTimeout = 3 * time.Minute
)

// Service is a part of the platform.
type Service struct {
	Name, Title, Description string
	// Image is the version that Nodekeep comes with. A user can choose a newer one.
	Image string
	// Container is the name of its container.
	Container string
	// UID is the user of the container, or 0 if its image decides.
	UID int
	// Essential services cannot be stopped, because Nodekeep could not start them again.
	Essential bool
	// Front services are between the browser and the agent.
	Front bool
	// Stateful services have data that nobody else could give them again.
	Stateful bool
}

// Services are all services in the order in which they start.
var Services = []Service{
	{OpenBao, "OpenBao", "All secrets", "openbao/openbao:2.7.4", "openbao", openbaoUID, false, false, true},
	{CoreDNS, "CoreDNS", "Names at home", "coredns/coredns:1.15.0", "coredns", 0, false, false, false},
	{PocketID, "Pocket ID", "People and sign-in", "ghcr.io/pocket-id/pocket-id:v3.5.0", "pocket-id", pocketUID, true, false, true},
	{Traefik, "Traefik", "Addresses and certificates", "traefik:v3.8.3", "traefik", traefikUID, true, true, false},
	{Nodekeep, "Nodekeep", "This interface and its agent", "", "nodekeep-server", ServerUID, true, true, false},
}

// Find returns the service with a name.
func Find(name string) (Service, bool) {
	i := slices.IndexFunc(Services, func(s Service) bool { return s.Name == name })
	if i < 0 {
		return Service{}, false
	}
	return Services[i], true
}

// ErrNoSettings means that nobody has set up the node yet.
var ErrNoSettings = fault.New("this node is not set up yet")

// Platform runs the services.
type Platform struct {
	// Dir has the data of the services and the keys. Only root can list it.
	Dir string
	// Server is the program nodekeep-server, from which the image of the web interface
	// is made, and Version its version.
	Server, Version string
	// SocketDir has the socket of the agent.
	SocketDir string

	Store   *store.Store
	Docker  *docker.Client
	Compose *compose.Compose
	Runner  command.Runner
	Vault   *vault.Client
	People  *pocketid.Client
	// Dial connects to a container by its name, and Internet to the rest of the world.
	Dial rest.Dial
	// DialIn is Dial for the address that a container has in one network of Docker.
	DialIn   func(within string) rest.Dial
	Internet *http.Client
	// Home returns the networks from which devices at home reach Traefik.
	Home func(context.Context) ([]netip.Prefix, error)
	// DialHome connects to a device at home, or to a port of the node itself.
	DialHome rest.Dial
	// Roots are the authorities that everyone trusts. One that somebody has added to this node is
	// none of them, because Traefik does not know it in its container.
	Roots *x509.CertPool
	// LookUp asks a DNS server for the addresses of a name.
	LookUp func(ctx context.Context, server, name string) ([]string, error)

	// record keeps the job for the record on the internet apart from a run that removes it.
	record *sync.Mutex
	// clients is held while Pocket ID hears who signs people in.
	clients *sync.Mutex
	// routing is held from the look at the routes until Traefik has them.
	routing *sync.Mutex
	// gateway tells that Docker is new enough for ChoosesGateway. It does not get older.
	gateway *atomic.Bool
	// onNode has the containers that used the network of the node when they were there last.
	onNode *sync.Map
	// networks are the last ones that Docker had.
	networks *atomic.Pointer[[]docker.Network]
}

// New completes p with clients for OpenBao and Pocket ID.
func New(p Platform) *Platform {
	p.record, p.clients, p.routing, p.gateway, p.onNode, p.networks = &sync.Mutex{}, &sync.Mutex{}, &sync.Mutex{}, &atomic.Bool{}, &sync.Map{}, &atomic.Pointer[[]docker.Network]{}
	p.Dial, p.Internet, p.LookUp = p.Docker.DialContext, &http.Client{Timeout: 20 * time.Second}, lookUp
	p.Home, p.DialHome, p.Roots = p.home, (&net.Dialer{}).DialContext, authorities(debianAuthorities)
	p.DialIn = func(within string) rest.Dial { return p.Docker.DialIn(within) }
	p.Vault = vault.New(vault.Address, filepath.Join(p.keys(), "agent.json"), p.Dial)
	p.People = pocketid.New(InternalPocketID, func(ctx context.Context) (string, error) {
		values, err := p.Vault.Values(ctx, vault.Service(PocketID))
		return values[PocketIDAccess], err
	}, p.Dial)
	return &p
}

func (p *Platform) keys() string               { return filepath.Join(p.Dir, "keys") }
func (p *Platform) data(service string) string { return filepath.Join(p.Dir, "data", service) }

// Protected returns the directories that no app may see, because it could then control the
// node.
func (p *Platform) Protected() []string {
	return []string{p.Dir, "/run/docker.sock", "/run/containerd", p.SocketDir, p.Compose.RuntimeDir, "/var/lib/docker", "/var/lib/containerd"}
}

// Settings returns the settings, or ErrNoSettings.
func (p *Platform) Settings(ctx context.Context) (Settings, error) {
	settings, _, err := store.Load[Settings](ctx, p.Store, KindSettings, "settings")
	if errors.Is(err, store.ErrNotFound) {
		return settings, ErrNoSettings
	}
	return settings, err
}

// SaveSettings stores new settings. Deploy brings them into effect.
func (p *Platform) SaveSettings(ctx context.Context, actor string, settings Settings) error {
	return store.Save(ctx, p.Store, actor, KindSettings, "settings", settings)
}

// Routes returns the addresses of all apps, sorted by name.
func (p *Platform) Routes(ctx context.Context) ([]Route, error) {
	byHost, err := store.LoadAll[Route](ctx, p.Store, KindRoute)
	if err != nil {
		return nil, err
	}
	signOns, err := p.SignOns(ctx)
	if err != nil {
		return nil, err
	}
	routes := make([]Route, 0, len(byHost))
	for _, route := range byHost {
		_, route.SignOn = signOns[route.App]
		routes = append(routes, route)
	}
	slices.SortFunc(routes, func(a, b Route) int { return strings.Compare(a.Host, b.Host) })
	return routes, nil
}

// Route returns the address of an app with a host, or store.ErrNotFound.
func (p *Platform) Route(ctx context.Context, host string) (Route, error) {
	route, _, err := store.Load[Route](ctx, p.Store, KindRoute, host)
	if err != nil {
		return route, err
	}
	signOn, _, err := p.SignOn(ctx, route.App)
	route.SignOn = signOn != nil
	return route, err
}

// RoutesOf returns the addresses of one app.
func (p *Platform) RoutesOf(ctx context.Context, app string) ([]Route, error) {
	routes, err := p.Routes(ctx)
	return slices.DeleteFunc(routes, func(r Route) bool { return r.App != app }), err
}

// view is what the templates see.
type view struct {
	Settings
	Image         string
	UID, GID      int
	Data, Keys    string
	Version       string
	Socket        string
	Networks      []string
	TokenVariable string
	Gateway       bool // Docker lets Traefik choose its way out.
	Records       []dnsRecord
	Resolver      choices.Resolver
	HomeNetworks  []string
	PocketID      string // address within the networks of Docker
}

type dnsRecord struct{ Name, Type, Value string }

// Stack returns the files and values of a service.
func (p *Platform) Stack(ctx context.Context, name string) (compose.Stack, error) {
	stack, _, err := p.stack(ctx, name)
	return stack, err
}

func (p *Platform) stack(ctx context.Context, name string) (compose.Stack, Release, error) {
	service, ok := Find(name)
	if !ok {
		return compose.Stack{}, Release{}, fmt.Errorf("there is no service %s", name)
	}
	settings, err := p.Settings(ctx)
	if err != nil {
		return compose.Stack{}, Release{}, err
	}
	routes, err := p.Routes(ctx)
	if err != nil {
		return compose.Stack{}, Release{}, err
	}
	release, _, err := p.Release(ctx, service)
	if err != nil {
		return compose.Stack{}, Release{}, err
	}
	extra, err := override(name, release)
	if err != nil {
		return compose.Stack{}, Release{}, err
	}
	stack := compose.Stack{Name: name, Files: map[string]string{compose.OverrideName: extra}}
	v := view{
		Image:    release.Image,
		Settings: settings, UID: service.UID, GID: ServerUID, Data: p.data(name), Keys: p.keys(), Version: p.Version, Socket: p.SocketDir,
		Records: dnsRecords(settings, routes), HomeNetworks: homenet.Networks, PocketID: InternalPocketID,
	}
	if v.Resolver, err = settings.resolver(); err != nil {
		return compose.Stack{}, Release{}, err
	}
	switch name {
	case OpenBao:
		v.Networks, err = p.vaultNetworks(ctx)
	case PocketID:
		stack.Values, err = p.pocketIDValues(ctx)
	case Traefik:
		v.Networks = networks(routes)
		if v.Gateway, err = p.ChoosesGateway(ctx); err != nil {
			return compose.Stack{}, Release{}, err
		}
		if stack.Files[routesFile], err = p.config(ctx, settings, routes); err != nil {
			return compose.Stack{}, Release{}, err
		}
		if provider, ok := settings.Certificate.provider(); ok && settings.Certificate.Method == choices.CertificateDNS {
			v.TokenVariable = provider.Variable
			stack.Values, err = p.Vault.Values(ctx, vault.Service(Traefik))
		}
	}
	if err != nil {
		return compose.Stack{}, Release{}, err
	}
	return stack, release, render(stack, v)
}

// render adds the files of the templates to a stack.
func render(stack compose.Stack, v view) error {
	root := "services/" + stack.Name
	return fs.WalkDir(templates, root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		source, err := templates.ReadFile(path)
		if err != nil {
			return err
		}
		page, err := template.New(path).Delims("[[", "]]").Option("missingkey=error").Funcs(template.FuncMap{"join": strings.Join}).Parse(string(source))
		if err != nil {
			return err
		}
		var text strings.Builder
		if err := page.Execute(&text, v); err != nil {
			return err
		}
		stack.Files[strings.TrimPrefix(path, root+"/")] = text.String()
		return nil
	})
}

// OwnNames returns the names at home that lead to the node itself. A star stands for all
// names below a domain.
func OwnNames(settings Settings, routes []Route) []Record {
	var names []Record
	for _, name := range ownNames(settings) {
		names = append(names, Record{Name: name, Address: settings.Address})
	}
	for _, route := range routes {
		// Names below the domain have an answer already.
		if !strings.HasSuffix(route.Host, "."+settings.Domain) {
			names = append(names, Record{Name: route.Host, Address: settings.Address})
		}
	}
	return names
}

// OwnServer returns the address and the port of CoreDNS if a name is one of the node, or
// nothing. The DNS servers that the node asks itself may not know it.
func (p *Platform) OwnServer(ctx context.Context, name string) string {
	settings, err := p.Settings(ctx)
	if err != nil {
		return ""
	}
	routes, err := p.Routes(ctx)
	if err != nil {
		return ""
	}
	own := name == settings.Domain || strings.HasSuffix(name, "."+settings.Domain)
	if !own && !slices.ContainsFunc(append(OwnNames(settings, routes), settings.Records...), func(r Record) bool { return r.Name == name }) {
		return ""
	}
	return net.JoinHostPort(settings.Address, "53")
}

func dnsRecords(settings Settings, routes []Route) []dnsRecord {
	var records []dnsRecord
	for _, record := range append(OwnNames(settings, routes), settings.Records...) {
		if strings.HasPrefix(record.Name, "*.") {
			continue // CoreDNS answers with the record of the domain for all names below it.
		}
		kind := "A"
		if strings.Contains(record.Address, ":") {
			kind = "AAAA"
		}
		records = append(records, dnsRecord{record.Name, kind, record.Address})
	}
	return records
}

// Deploy brings a service to the state that the settings describe, and waits until it
// works.
func (p *Platform) Deploy(ctx context.Context, name string, log func(string)) error {
	if err := p.start(ctx, name, log); err != nil {
		return err
	}
	return p.wait(ctx, name)
}

func (p *Platform) start(ctx context.Context, name string, log func(string)) error {
	stack, release, err := p.stack(ctx, name)
	if err != nil {
		return err
	}
	if err := p.prepare(ctx, name, log); err != nil {
		return err
	}
	if !release.Pin.Equal(Pin{}) {
		if err := p.EnsureImage(ctx, release.Image, release.Pin, log); err != nil {
			return err
		}
	}
	return p.Compose.Up(ctx, stack, nil, log)
}

func (p *Platform) wait(ctx context.Context, name string) error {
	service, _ := Find(name)
	container, err := p.Docker.Named(ctx, service.Container)
	if err != nil {
		return fmt.Errorf("find the container of %s: %w", service.Title, err)
	}
	if err := p.Docker.WaitHealthy(ctx, container.ID); err != nil {
		return fmt.Errorf("%s: %w", service.Title, err)
	}
	return nil
}

// Refresh writes the files that a service loads by itself, without a restart: the routes
// of Traefik, and the names of CoreDNS. It connects Traefik with the apps that have an
// address, tells Pocket ID who signs people in, and returns when all is in use.
func (p *Platform) Refresh(ctx context.Context) error {
	routes, err := p.Routes(ctx)
	if err != nil {
		return err
	}
	// Traefik hears of the networks of new apps before it is in them. Until then, it would take
	// their containers for devices at home.
	if err := p.ensureNetworks(ctx, networks(routes), false); err != nil {
		return err
	}
	return errors.Join(p.refreshFiles(ctx), p.join(ctx, networks(routes)))
}

func (p *Platform) refreshFiles(ctx context.Context) error {
	p.routing.Lock()
	defer p.routing.Unlock()
	var config string
	for _, name := range []string{Traefik, CoreDNS} {
		stack, err := p.Stack(ctx, name)
		if err != nil {
			return err
		}
		if err := p.Compose.Write(stack); err != nil {
			return err
		}
		if name == Traefik {
			config = stack.Files[routesFile]
		}
	}
	return errors.Join(p.saveClients(ctx, false), p.waitForRoutes(ctx, config))
}

// HoldHome tells Traefik which networks Docker has now, because their containers are not at home. It
// also tells which containers use the network of the node, and which devices show another certificate.
func (p *Platform) HoldHome(ctx context.Context) error {
	p.routing.Lock()
	defer p.routing.Unlock()
	settings, err := p.Settings(ctx)
	if errors.Is(err, ErrNoSettings) {
		return nil
	}
	if err != nil {
		return err
	}
	routes, err := p.Routes(ctx)
	if err != nil {
		return err
	}
	config, err := p.config(ctx, settings, routes)
	if err != nil {
		return err
	}
	return p.Compose.Write(compose.Stack{Name: Traefik, Files: map[string]string{routesFile: config}})
}

// config returns the routes as Traefik reads them, for how the node and the home are now.
func (p *Platform) config(ctx context.Context, settings Settings, routes []Route) (string, error) {
	home, err := p.Home(ctx)
	if err != nil {
		return "", err
	}
	containers, err := p.Docker.List(ctx)
	if err != nil {
		return "", err
	}
	if routes, err = p.Situate(ctx, routes, containers); err != nil {
		return "", err
	}
	return dynamicConfig(settings, routes, home)
}

// Situate returns routes with what Nodekeep has found out about where they lead. containers are those
// of this moment. One that is not there, because it starts anew, counts as what it was before.
func (p *Platform) Situate(ctx context.Context, routes []Route, containers []docker.Container) ([]Route, error) {
	routes = slices.Clone(routes)
	for _, container := range containers {
		p.onNode.Store(container.Name, container.HostNetwork)
	}
	others, err := p.OtherCertificates(ctx, routes)
	if err != nil {
		return nil, err
	}
	for i := range routes {
		onNode, _ := p.onNode.Load(routes[i].Container)
		routes[i].OnNode = onNode == true && routes[i].Device == nil
		_, routes[i].Shut = others[routes[i].Host]
	}
	return routes, nil
}

// home returns the networks that count as home for Traefik. Nobody but Docker makes networks for
// containers, so while it does not answer, there are none but the last ones that it had.
func (p *Platform) home(ctx context.Context) ([]netip.Prefix, error) {
	all, err := p.Docker.Networks(ctx)
	if err == nil {
		p.networks.Store(&all)
	} else if last := p.networks.Load(); last != nil {
		all = *last
	} else {
		return nil, err
	}
	var containers []netip.Prefix
	var bridges []string
	for _, network := range all {
		containers = append(containers, network.Subnets...)
		if network.Interface != "" {
			bridges = append(bridges, network.Interface)
		}
	}
	return homenet.WithoutNode(containers, homenet.Local(bridges)), nil
}

// prepare creates what a service needs before its first start. It changes nothing that
// exists.
func (p *Platform) prepare(ctx context.Context, name string, log func(string)) error {
	switch name {
	case OpenBao:
		if err := p.unsealKey(); err != nil {
			return err
		}
		networks, err := p.vaultNetworks(ctx)
		if err != nil {
			return err
		}
		if err := p.ensureNetworks(ctx, networks, true); err != nil {
			return err
		}
		return errors.Join(p.ownDir(name+"/storage", openbaoUID), p.ownDir(name+"/audit", openbaoUID))
	case PocketID:
		return errors.Join(p.ownDir(name, pocketUID), p.Docker.EnsureNetwork(ctx, ControlNetwork, false))
	case Traefik:
		if err := errors.Join(p.ownDir(name, traefikUID), p.Docker.EnsureNetwork(ctx, ControlNetwork, false)); err != nil {
			return err
		}
		routes, err := p.Routes(ctx)
		if err != nil {
			return err
		}
		if err := p.ensureNetworks(ctx, networks(routes), false); err != nil {
			return err
		}
		return errors.Join(p.saveAuthority(ctx), p.ownCertificate(ctx))
	case Nodekeep:
		return p.buildServer(ctx, log)
	}
	return nil
}

// ownDir creates a directory for the data of a service, which only its user can open.
func (p *Platform) ownDir(name string, uid int) error {
	path := p.data(name)
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return owner.Set(path, uid, uid)
}

// ServerImage returns the name of the image with the web interface of this version.
func (p *Platform) ServerImage() string { return "nodekeep-server:" + p.Version }

// buildServer makes an image that contains nodekeep-server alone.
func (p *Platform) buildServer(ctx context.Context, log func(string)) error {
	dockerfile := fmt.Sprintf("FROM scratch\nCOPY --chmod=0755 %s /nodekeep-server\nEXPOSE 8080\nUSER %d:%d\nENTRYPOINT [\"/nodekeep-server\"]\n", filepath.Base(p.Server), ServerUID, ServerUID)
	return p.Runner.Stream(ctx, command.Command{
		// Docker reads only the file that the image needs from the directory.
		Args:  []string{"docker", "build", "--quiet", "--tag", p.ServerImage(), "--file", "-", filepath.Dir(p.Server)},
		Stdin: dockerfile, Timeout: 5 * time.Minute,
	}, log)
}
