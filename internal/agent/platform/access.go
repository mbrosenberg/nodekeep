package platform

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// Access lets an app ask OpenBao itself, instead of getting its secrets when it starts.
type Access struct {
	// Services are the services of the app that may ask.
	Services []string `json:"services"`
	// Write lets them change the secrets of the app too.
	Write bool `json:"write,omitempty"`
}

// Network is the name of the network in which Traefik reaches an app.
func Network(app string) string { return app + "-web" }

// VaultNetwork is the name of the network in which an app reaches OpenBao.
func VaultNetwork(app string) string { return app + "-secrets" }

// OwnsNetwork reports whether a network belongs to Nodekeep. An app that joined one by
// itself could reach the platform, or another app.
func OwnsNetwork(name string) bool {
	if strings.Contains(name, "_") { // Compose has made it for the app alone.
		return false
	}
	return name == ControlNetwork || strings.HasSuffix(name, Network("")) || strings.HasSuffix(name, VaultNetwork(""))
}

// ownDomain is that of the names under which Traefik finds containers. Compose also gives
// each container the name of its service, so without a domain of its own, an app could take
// the place of Nodekeep or of another app: Traefik is in the networks of all of them.
const ownDomain = "nodekeep.internal"

// Alias is the name of a container in the network that it shares with Traefik.
func Alias(container string) string { return container + "." + ownDomain }

// OwnsName reports whether no app may use a name in a network.
func OwnsName(name string) bool {
	return strings.HasSuffix(strings.TrimRight(strings.ToLower(name), "."), ownDomain)
}

// OwnsContainer reports whether the name of a container belongs to Nodekeep.
func OwnsContainer(name string) bool {
	return slices.ContainsFunc(Services, func(s Service) bool { return s.Container == name })
}

// Access returns the access of an app to OpenBao. An app without one has the zero value.
func (p *Platform) Access(ctx context.Context, app string) (Access, error) {
	access, _, err := store.Load[Access](ctx, p.Store, KindAccess, app)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return access, err
}

// AllAccess returns the access of each app that has one.
func (p *Platform) AllAccess(ctx context.Context) (map[string]Access, error) {
	return store.LoadAll[Access](ctx, p.Store, KindAccess)
}

// SaveAccess says how an app gets its secrets when it starts again, and makes credentials if
// it asks OpenBao itself. Those that it had before work until EndOldAccess, so that the
// running app is not cut off.
func (p *Platform) SaveAccess(ctx context.Context, actor, app string, access Access) error {
	if len(access.Services) > 0 {
		if err := p.Vault.Grant(ctx, app, access.Write); err != nil {
			return err
		}
		return store.Save(ctx, p.Store, actor, KindAccess, app, access)
	}
	if _, _, err := store.Load[Access](ctx, p.Store, KindAccess, app); errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	return store.Remove(ctx, p.Store, actor, KindAccess, app)
}

// EndOldAccess ends all credentials of an app that it does not need any more.
func (p *Platform) EndOldAccess(ctx context.Context, app string) error {
	access, err := p.Access(ctx, app)
	if err != nil {
		return err
	}
	if len(access.Services) > 0 {
		return p.Vault.EndOld(ctx, app)
	}
	return p.Vault.Revoke(ctx, app)
}

// EndAccess ends the access of an app to OpenBao.
func (p *Platform) EndAccess(ctx context.Context, actor, app string) error {
	if err := p.SaveAccess(ctx, actor, app, Access{}); err != nil {
		return err
	}
	return p.EndOldAccess(ctx, app)
}

// vaultNetworks returns the networks in which apps reach OpenBao themselves.
func (p *Platform) vaultNetworks(ctx context.Context) ([]string, error) {
	all, err := p.AllAccess(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for app := range all {
		names = append(names, VaultNetwork(app))
	}
	slices.Sort(names)
	return names, nil
}

// Disconnect removes the networks in which the platform reaches an app.
func (p *Platform) Disconnect(ctx context.Context, app string) error {
	return errors.Join(
		p.Docker.Leave(ctx, Network(app), Traefik), p.Docker.RemoveNetwork(ctx, Network(app)),
		p.Docker.Leave(ctx, VaultNetwork(app), OpenBao), p.Docker.RemoveNetwork(ctx, VaultNetwork(app)),
	)
}

// Connect brings Traefik and OpenBao into the networks of those apps that they serve, and
// takes them out of all others.
func (p *Platform) Connect(ctx context.Context) error {
	routes, err := p.Routes(ctx)
	if err != nil {
		return err
	}
	if err := p.ensureNetworks(ctx, networks(routes), false); err != nil {
		return err
	}
	if err := p.HoldHome(ctx); err != nil {
		return err
	}
	return p.join(ctx, networks(routes))
}

// join does what Connect does, once the networks for Traefik are there and it knows them.
func (p *Platform) join(ctx context.Context, apps []string) error {
	settings, err := p.Settings(ctx)
	if err != nil {
		return err
	}
	vaults, err := p.vaultNetworks(ctx)
	if err != nil {
		return err
	}
	if err := p.connect(ctx, Traefik, apps, Network(""), settings.hosts()...); err != nil {
		return err
	}
	if err := p.ensureNetworks(ctx, vaults, true); err != nil {
		return err
	}
	return p.connect(ctx, OpenBao, vaults, VaultNetwork(""))
}

func (p *Platform) ensureNetworks(ctx context.Context, names []string, internal bool) error {
	for _, name := range names {
		if err := p.Docker.EnsureNetwork(ctx, name, internal); err != nil {
			return err
		}
	}
	return nil
}

// connect puts a container into the wanted networks, and takes it out of the others whose
// name has the suffix.
func (p *Platform) connect(ctx context.Context, container string, wanted []string, suffix string, aliases ...string) error {
	current, err := p.Docker.NetworksOf(ctx, container)
	if errors.Is(err, docker.ErrNotFound) {
		return nil // It joins them when it starts.
	}
	if err != nil {
		return err
	}
	for _, network := range wanted {
		if slices.Contains(current, network) {
			continue
		}
		if err := p.Docker.Join(ctx, network, container, aliases...); err != nil {
			return err
		}
	}
	for _, network := range current {
		// Without its own network, OpenBao could not be reached at all.
		if network != SecretsNetwork && strings.HasSuffix(network, suffix) && !slices.Contains(wanted, network) {
			if err := p.Docker.Leave(ctx, network, container); err != nil {
				return err
			}
		}
	}
	return nil
}
