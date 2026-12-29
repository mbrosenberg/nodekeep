// Package apps runs what the user hosts. An app is a Compose file, to which Nodekeep adds
// what the file cannot know: the names of the containers, the network to Traefik, and the
// secrets from OpenBao.
package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/github"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
)

// GitHub is the name of the secret with the access to GitHub.
const GitHub = "github"

// App is what the user has said about an app.
type App struct {
	Title   string `json:"title"`
	Compose string `json:"compose"`
	Source  Source `json:"source,omitzero"`
	// Direct are the services that ask OpenBao themselves, and Write lets them change
	// secrets too.
	Direct []string `json:"direct,omitempty"`
	Write  bool     `json:"write,omitempty"`
}

// Source is the repository on GitHub that has the Compose file.
type Source struct {
	Repository string `json:"repository,omitempty"`
	Ref        string `json:"ref,omitempty"`
}

// Apps runs apps.
type Apps struct {
	Store    *store.Store
	Docker   *docker.Client
	Compose  *compose.Compose
	Vault    *vault.Client
	Platform *platform.Platform
	Registry *registry.Client
	GitHub   *github.Client
}

// New returns apps that use the parts of the platform.
func New(p *platform.Platform) *Apps {
	a := &Apps{Store: p.Store, Docker: p.Docker, Compose: p.Compose, Vault: p.Vault, Platform: p}
	a.GitHub = github.New(a.gitHubToken)
	a.Registry = registry.New(a.Logins)
	p.Compose.Access = a.Logins
	return a
}

// gitHubToken returns the access to GitHub, or an empty text. Everything public also works
// without one, for example while OpenBao does not run.
func (a *Apps) gitHubToken(ctx context.Context) (string, error) {
	values, err := a.Vault.Values(ctx, vault.Service(GitHub))
	if errors.Is(err, vault.ErrNotReady) || errors.Is(err, vault.ErrUnreachable) || errors.Is(err, vault.ErrSealed) {
		return "", nil
	}
	return values["TOKEN"], err
}

// Logins returns the accounts for registries.
func (a *Apps) Logins(ctx context.Context) (map[string]registry.Login, error) {
	token, err := a.gitHubToken(ctx)
	if err != nil || token == "" {
		return nil, err
	}
	// GitHub looks at the token alone.
	return map[string]registry.Login{"ghcr.io": {Username: "nodekeep", Password: token}}, nil
}

// Load returns an app and the number of its version, or store.ErrNotFound.
func (a *Apps) Load(ctx context.Context, name string) (App, int, error) {
	return store.Load[App](ctx, a.Store, platform.KindApp, name)
}

// All returns all apps by name.
func (a *Apps) All(ctx context.Context) (map[string]App, error) {
	return store.LoadAll[App](ctx, a.Store, platform.KindApp)
}

// Version returns an older version of an app.
func (a *Apps) Version(ctx context.Context, name string, version int) (App, error) {
	var app App
	document, err := a.Store.Document(ctx, platform.KindApp, name, version)
	if err != nil {
		return app, err
	}
	err = json.Unmarshal([]byte(document.Content), &app)
	return app, err
}

// check refuses what a Compose file can do before Compose itself describes it: read other
// files of the node, and run programs there.
func (f *File) check() error {
	// Decoding follows aliases and merged mappings like Compose does.
	var file struct {
		Include  any
		Services map[string]struct {
			Extends   any
			EnvFile   any  `yaml:"env_file"`
			LabelFile any  `yaml:"label_file"`
			Provider  any  `yaml:"provider"`
			APISocket bool `yaml:"use_api_socket"`
		}
		Configs, Secrets map[string]struct{ File any }
	}
	if err := f.root.Decode(&file); err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), "yaml: "))
	}
	if file.Include != nil {
		return errors.New("include is not possible, because an app is one file")
	}
	for _, name := range slices.Sorted(maps.Keys(file.Services)) {
		service := file.Services[name]
		if extends, ok := service.Extends.(map[string]any); ok && extends["file"] != nil {
			return fmt.Errorf("%s extends another file, but an app is one file", name)
		}
		if service.EnvFile != nil && !isDotenv(service.EnvFile) {
			return fmt.Errorf("%s may read .env only, which has the secrets of the app", name)
		}
		if service.LabelFile != nil {
			return fmt.Errorf("%s reads labels from another file, but an app is one file", name)
		}
		if service.Provider != nil {
			return fmt.Errorf("%s runs a program of the node, but apps are containers", name)
		}
		if service.APISocket {
			return fmt.Errorf("%s must not have access to Docker, because it could then control the node", name)
		}
	}
	for kind, items := range map[string]map[string]struct{ File any }{"configs": file.Configs, "secrets": file.Secrets} {
		for _, item := range items {
			if item.File != nil {
				return fmt.Errorf("%s come from files, but an app is one file; use content or environment", kind)
			}
		}
	}
	return nil
}

// isDotenv reports whether the value of env_file names .env alone.
func isDotenv(value any) bool {
	switch value := value.(type) {
	case string:
		return value == ".env" || value == "./.env"
	case []any:
		return len(value) == 1 && isDotenv(value[0])
	case map[string]any:
		return isDotenv(value["path"])
	}
	return false
}

// Define says what a Compose file describes. Variables without a value count as zero.
func (a *Apps) Define(ctx context.Context, name, text string, values map[string]string) (*File, Definition, error) {
	file, err := Parse(text)
	if err == nil {
		err = file.check()
	}
	if err != nil {
		return nil, Definition{}, err
	}
	filled := map[string]string{}
	for _, item := range file.References() {
		if value, ok := values[item.Name]; ok {
			filled[item.Name] = value
		} else if !item.Default {
			filled[item.Name] = "0"
		}
	}
	data, err := a.Compose.Resolve(ctx, compose.Stack{Name: name, Files: map[string]string{compose.FileName: text}, Values: filled})
	if err != nil {
		return nil, Definition{}, err
	}
	definition, err := define(name, data, a.Compose.Path(name), a.Platform.Dir)
	return file, definition, err
}

// Values returns what the variables of an app stand for.
func (a *Apps) Values(ctx context.Context, name string) (map[string]string, error) {
	return a.Vault.Values(ctx, vault.App(name))
}

// Missing returns the variables that have no value.
func Missing(file *File, values map[string]string) []string {
	var missing []string
	for _, item := range file.References() {
		if _, ok := values[item.Name]; !ok && !item.Default {
			missing = append(missing, item.Name)
		}
	}
	return missing
}

type object = map[string]any

// stack returns the files of an app: that of the user, and what Nodekeep adds to it.
func (a *Apps) stack(ctx context.Context, name string, app App) (compose.Stack, Definition, error) {
	values, err := a.Values(ctx, name)
	if err != nil {
		return compose.Stack{}, Definition{}, err
	}
	file, definition, err := a.Define(ctx, name, app.Compose, values)
	if err != nil {
		return compose.Stack{}, Definition{}, err
	}
	if missing := Missing(file, values); len(missing) > 0 {
		return compose.Stack{}, Definition{}, fmt.Errorf("%s has no value", strings.Join(missing, ", "))
	}
	routes, err := a.Platform.Routes(ctx)
	if err != nil {
		return compose.Stack{}, Definition{}, err
	}
	if len(app.Direct) > 0 {
		access, err := a.Vault.Values(ctx, vault.Access(name))
		if err != nil {
			return compose.Stack{}, Definition{}, err
		}
		for key, value := range access {
			values[key] = value
		}
	}
	services, networks := object{}, object{}
	for _, service := range definition.Services {
		add := object{"container_name": service.Container}
		if !service.restart {
			add["restart"] = "unless-stopped"
		}
		if hashes := used(file, service.Name, values); len(hashes) > 0 {
			label, err := json.Marshal(hashes)
			if err != nil {
				return compose.Stack{}, Definition{}, err
			}
			add["labels"] = object{docker.SecretsLabel: string(label)}
		}
		joined := object{}
		if slices.ContainsFunc(routes, func(r platform.Route) bool { return r.App == name && r.Container == service.Container }) {
			joined[platform.Network(name)] = nil
		}
		if slices.Contains(app.Direct, service.Name) {
			joined[platform.VaultNetwork(name)] = nil
			add["environment"] = object{"OPENBAO_ADDR": vault.Address, "OPENBAO_ROLE_ID": "${OPENBAO_ROLE_ID}", "OPENBAO_SECRET_ID": "${OPENBAO_SECRET_ID}"}
		}
		if service.joins && len(joined) > 0 {
			for network := range joined {
				networks[network] = object{"external": true}
			}
			// A service with networks of its own is not in the usual one any more.
			for _, network := range service.networks {
				joined[network] = nil
			}
			add["networks"] = joined
		}
		services[service.Name] = add
	}
	extra := object{"services": services}
	if len(networks) > 0 {
		extra["networks"] = networks
	}
	data, err := json.MarshalIndent(extra, "", "  ")
	if err != nil {
		return compose.Stack{}, Definition{}, err
	}
	return compose.Stack{Name: name, Values: values, Files: map[string]string{
		compose.FileName: app.Compose, "compose.override.yaml": string(data) + "\n",
	}}, definition, nil
}

// used returns a hash of each secret that a service gets.
func used(file *File, service string, values map[string]string) map[string]string {
	names, all := file.Uses(service)
	hashes := map[string]string{}
	for name, value := range values {
		if all || slices.Contains(names, name) {
			hashes[name] = Hash(value)
		}
	}
	return hashes
}

// Hash returns what tells two values of a secret apart.
func Hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:6])
}

// Pull downloads the images of an app.
func (a *Apps) Pull(ctx context.Context, name string, app App, log func(string)) error {
	stack, _, err := a.stack(ctx, name, app)
	if err != nil {
		return err
	}
	return a.Compose.Pull(ctx, stack, log)
}

// Deploy starts an app, or brings it to a new version, and waits until it works.
func (a *Apps) Deploy(ctx context.Context, name string, app App, log func(string)) error {
	stack, definition, err := a.stack(ctx, name, app)
	if err != nil {
		return err
	}
	if err := a.Docker.EnsureNetwork(ctx, platform.Network(name), false); err != nil {
		return err
	}
	if len(app.Direct) > 0 {
		if err := a.Platform.OpenVault(ctx, name); err != nil {
			return err
		}
	}
	if err := a.Compose.Up(ctx, stack, log); err != nil {
		return err
	}
	for _, service := range definition.Services {
		container, err := a.Docker.Named(ctx, service.Container)
		if errors.Is(err, docker.ErrNotFound) {
			continue // belongs to a profile that is not active
		}
		if err == nil {
			err = a.Docker.WaitHealthy(ctx, container.ID)
		}
		if err != nil {
			return fmt.Errorf("the container %s does not work: %w", service.Container, err)
		}
	}
	return nil
}

// Save stores a new version of an app.
func (a *Apps) Save(ctx context.Context, actor, name string, app App) error {
	return store.Save(ctx, a.Store, actor, platform.KindApp, name, app)
}

// Remove removes the containers of an app and its networks. Its volumes stay unless
// data is set.
func (a *Apps) Remove(ctx context.Context, name string, data bool, log func(string)) error {
	if err := a.Compose.Down(ctx, name, data, log); err != nil {
		return err
	}
	for network, member := range map[string]string{platform.Network(name): "traefik", platform.VaultNetwork(name): "openbao"} {
		if err := errors.Join(a.Docker.Leave(ctx, network, member), a.Docker.RemoveNetwork(ctx, network)); err != nil {
			return err
		}
	}
	if !data {
		return nil
	}
	return a.Compose.Delete(name)
}

// Folder returns the directory of an app, which has the folders that its Compose file
// names with a relative path.
func (a *Apps) Folder(name string) string { return filepath.Join(a.Compose.Dir, name) }
