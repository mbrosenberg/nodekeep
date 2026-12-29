// Package platform runs the services that every app needs: OpenBao for secrets, CoreDNS
// for names at home, Pocket ID for people, Traefik for addresses and certificates, and
// the web interface of Nodekeep. All their files come from the settings, so nobody has
// to edit one.
package platform

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/pocketid"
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

const (
	// Kinds of documents.
	KindSettings = "platform"
	KindService  = "service"
	KindRoute    = "route"
	KindApp      = "app"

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
	// Container is the name of its container.
	Container string
	// UID is the user of the container, or 0 if its image decides.
	UID int
	// Essential services cannot be stopped, because Nodekeep could not start them again.
	Essential bool
	// Front services are between the browser and the agent.
	Front bool
}

// Services are all services in the order in which they start.
var Services = []Service{
	{OpenBao, "OpenBao", "All secrets", "openbao", openbaoUID, false, false},
	{CoreDNS, "CoreDNS", "Names at home", "coredns", 0, false, false},
	{PocketID, "Pocket ID", "People and sign-in", "pocket-id", pocketUID, true, false},
	{Traefik, "Traefik", "Addresses and certificates", "traefik", traefikUID, true, true},
	{Nodekeep, "Nodekeep", "This interface", "nodekeep-server", ServerUID, true, true},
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
var ErrNoSettings = errors.New("this node is not set up yet")

// serviceDocument is what a user has changed about a service.
type serviceDocument struct {
	Image string `json:"image"`
}

// Platform runs the services.
type Platform struct {
	// Dir has the data of the services and the keys. Only root can list it.
	Dir string
	// Server is the program nodekeep-server, from which the image of the web interface
	// is made, and Version its version.
	Server, Version string
	// SocketDir has the socket of the agent, and SocketGID is the group that may open it.
	SocketDir string
	SocketGID int

	Store   *store.Store
	Docker  *docker.Client
	Compose *compose.Compose
	Runner  command.Runner
	Vault   *vault.Client
	People  *pocketid.Client
}

// New completes p with clients for OpenBao and Pocket ID.
func New(p Platform) *Platform {
	p.Vault = vault.New(vault.Address, filepath.Join(p.keys(), "agent.json"), p.Docker.DialContext)
	p.People = pocketid.New(InternalPocketID, func(ctx context.Context) (string, error) {
		values, err := p.Vault.Values(ctx, vault.Service(PocketID))
		return values["API_KEY"], err
	}, p.Docker.DialContext)
	return &p
}

func (p *Platform) keys() string               { return filepath.Join(p.Dir, "keys") }
func (p *Platform) data(service string) string { return filepath.Join(p.Dir, "data", service) }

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
	routes := make([]Route, 0, len(byHost))
	for _, route := range byHost {
		routes = append(routes, route)
	}
	slices.SortFunc(routes, func(a, b Route) int { return strings.Compare(a.Host, b.Host) })
	return routes, nil
}

// view is what the templates see.
type view struct {
	Settings
	UID, GID      int
	Data, Keys    string
	Version       string
	Socket        string
	Networks      []string
	TokenVariable string
	Records       []dnsRecord
	Resolver      choices.Resolver
	HomeNetworks  []string
	PocketID      string // address within the networks of Docker
	ClientID      string
}

type dnsRecord struct{ Name, Type, Value string }

// Stack returns the files and values of a service.
func (p *Platform) Stack(ctx context.Context, name string) (compose.Stack, error) {
	service, ok := Find(name)
	if !ok {
		return compose.Stack{}, fmt.Errorf("there is no service %s", name)
	}
	settings, err := p.Settings(ctx)
	if err != nil {
		return compose.Stack{}, err
	}
	routes, err := p.Routes(ctx)
	if err != nil {
		return compose.Stack{}, err
	}
	override, _, err := store.Load[serviceDocument](ctx, p.Store, KindService, name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return compose.Stack{}, err
	}
	stack := compose.Stack{Name: name, Files: map[string]string{}}
	v := view{
		Settings: settings, UID: service.UID, GID: p.SocketGID, Data: p.data(name), Keys: p.keys(), Version: p.Version, Socket: p.SocketDir,
		Records: dnsRecords(settings, routes), HomeNetworks: homeNetworks, PocketID: InternalPocketID, ClientID: ClientID,
	}
	if v.Resolver, err = settings.resolver(); err != nil {
		return compose.Stack{}, err
	}
	switch name {
	case OpenBao:
		v.Networks, err = p.vaultNetworks(ctx)
	case PocketID:
		stack.Values, err = p.pocketIDValues(ctx)
	case Traefik:
		v.Networks = networks(routes)
		if stack.Files[routesFile], err = dynamicConfig(settings, routes); err != nil {
			return compose.Stack{}, err
		}
		if provider, ok := settings.Certificate.provider(); ok && settings.Certificate.Method == choices.CertificateDNS {
			v.TokenVariable = provider.Variable
			stack.Values, err = p.Vault.Values(ctx, vault.Service(Traefik))
		}
	}
	if err != nil {
		return compose.Stack{}, err
	}
	return stack, render(stack, v, override.Image)
}

// render adds the files of the templates to a stack. image replaces the version that
// Nodekeep comes with, unless it is empty.
func render(stack compose.Stack, v view, image string) error {
	root := "services/" + stack.Name
	return fs.WalkDir(templates, root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		source, err := templates.ReadFile(path)
		if err != nil {
			return err
		}
		page, err := template.New(path).Delims("[[", "]]").Option("missingkey=error").Funcs(template.FuncMap{
			"join": strings.Join,
			"image": func(standard string) string {
				if image != "" {
					return image
				}
				return standard
			},
		}).Parse(string(source))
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

func dnsRecords(settings Settings, routes []Route) []dnsRecord {
	records := []dnsRecord{{settings.Domain, "A", settings.Address}}
	add := func(name, value string) {
		kind := "A"
		if strings.Contains(value, ":") {
			kind = "AAAA"
		}
		records = append(records, dnsRecord{name, kind, value})
	}
	for _, route := range routes {
		// Names below the domain have an answer already.
		if !strings.HasSuffix(route.Host, "."+settings.Domain) {
			add(route.Host, settings.Address)
		}
	}
	for _, record := range settings.Records {
		add(record.Name, record.Address)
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
	stack, err := p.Stack(ctx, name)
	if err != nil {
		return err
	}
	if err := p.prepare(ctx, name, log); err != nil {
		return err
	}
	return p.Compose.Up(ctx, stack, log)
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
// of Traefik, and the names of CoreDNS. It also connects Traefik with the apps that have
// an address.
func (p *Platform) Refresh(ctx context.Context) error {
	settings, err := p.Settings(ctx)
	if err != nil {
		return err
	}
	routes, err := p.Routes(ctx)
	if err != nil {
		return err
	}
	for _, network := range networks(routes) {
		if err := p.Docker.EnsureNetwork(ctx, network, false); err != nil {
			return err
		}
		if err := p.Docker.Join(ctx, network, "traefik", settings.hosts()...); err != nil {
			return err
		}
	}
	for _, name := range []string{Traefik, CoreDNS} {
		stack, err := p.Stack(ctx, name)
		if err != nil {
			return err
		}
		if err := p.Compose.Write(stack); err != nil {
			return err
		}
	}
	return nil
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
		for _, network := range networks {
			if err := p.Docker.EnsureNetwork(ctx, network, true); err != nil {
				return err
			}
		}
		return errors.Join(p.ownDir(name+"/storage", openbaoUID), p.ownDir(name+"/audit", openbaoUID))
	case PocketID:
		return errors.Join(p.ownDir(name, pocketUID), p.Docker.EnsureNetwork(ctx, ControlNetwork, false))
	case Traefik:
		if err := errors.Join(p.ownDir(name, traefikUID), p.Docker.EnsureNetwork(ctx, ControlNetwork, false)); err != nil {
			return err
		}
		return p.ownCertificate(ctx)
	case Nodekeep:
		return p.buildServer(ctx, log)
	}
	return nil
}

// vaultNetworks returns the networks in which apps reach OpenBao themselves.
func (p *Platform) vaultNetworks(ctx context.Context) ([]string, error) {
	apps, err := store.LoadAll[struct {
		Direct []string `json:"direct"`
	}](ctx, p.Store, KindApp)
	if err != nil {
		return nil, err
	}
	var names []string
	for name, app := range apps {
		if len(app.Direct) > 0 {
			names = append(names, VaultNetwork(name))
		}
	}
	slices.Sort(names)
	return names, nil
}

// OpenVault connects OpenBao with the network in which an app reaches it.
func (p *Platform) OpenVault(ctx context.Context, app string) error {
	if err := p.Docker.EnsureNetwork(ctx, VaultNetwork(app), true); err != nil {
		return err
	}
	return p.Docker.Join(ctx, VaultNetwork(app), "openbao")
}

// ownDir creates a directory for the data of a service, which only its user can open.
func (p *Platform) ownDir(name string, uid int) error {
	path := p.data(name)
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return os.Chown(path, uid, uid)
}

// buildServer makes an image that contains nodekeep-server alone.
func (p *Platform) buildServer(ctx context.Context, log func(string)) error {
	dockerfile := fmt.Sprintf("FROM scratch\nCOPY --chmod=0755 %s /nodekeep-server\nEXPOSE 8080\nUSER %d:%d\nENTRYPOINT [\"/nodekeep-server\"]\n", filepath.Base(p.Server), ServerUID, ServerUID)
	return p.Runner.Stream(ctx, command.Command{
		// Docker reads only the file that the image needs from the directory.
		Args:  []string{"docker", "build", "--quiet", "--tag", "nodekeep-server:" + p.Version, "--file", "-", filepath.Dir(p.Server)},
		Stdin: dockerfile, Timeout: 5 * time.Minute,
	}, log)
}
