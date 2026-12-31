// Package apps runs what the user hosts. An app is a Compose file, to which Nodekeep adds
// what the file cannot know: the names of the containers, the network to Traefik, and the
// secrets from OpenBao.
package apps

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/github"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
)

// GitHub is the name of the secret with the access to GitHub.
const GitHub = "github"

// Names of the tokens in it.
const (
	RepositoriesToken = "TOKEN"
	PackagesToken     = "PACKAGES_TOKEN"
)

// App is what the user has said about an app.
type App struct {
	Title   string `json:"title"`
	Compose string `json:"compose"`
	Source  Source `json:"source,omitzero"`
	// Template is the name of the template with which the app has begun, if there was one.
	Template string `json:"template,omitempty"`
	// Images say exactly which image a name in the Compose file stands for.
	Images map[string]platform.Pin `json:"images,omitempty"`
}

// Source is the repository on GitHub that has the Compose file.
type Source struct {
	Repository string `json:"repository,omitempty"`
	Ref        string `json:"ref,omitempty"`
	// Compose is the file there with which the user has compared that of the app. It is empty
	// if it is still the one of Ref with which the app has begun.
	Compose string `json:"compose,omitempty"`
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
	// Joins is called with the networks of others that an app is about to join. It may be nil.
	Joins func(ctx context.Context, name string, networks []string) error
	// Backups returns where on this node the backups are. It may be nil.
	Backups func(ctx context.Context) ([]BackupFolder, error)
	// Email returns how an app reaches the relay for its emails. It may be nil if no app may send.
	Email func(ctx context.Context, name string) (platform.EmailAccess, error)
	// Volumes returns the folders for volumes that have moved. It may be nil.
	Volumes func(ctx context.Context) ([]VolumesFolder, error)

	resolved resolutions
}

// New returns apps that use the parts of the platform.
func New(p *platform.Platform) *Apps {
	a := &Apps{resolved: newResolutions(), Store: p.Store, Docker: p.Docker, Compose: p.Compose, Vault: p.Vault, Platform: p}
	a.GitHub = github.New(func(ctx context.Context) (string, error) { return a.gitHub(ctx, RepositoriesToken) })
	a.Registry = registry.New(a.Logins)
	p.Compose.Access = a.Logins
	return a
}

// gitHub returns a token of GitHub, or an empty text. Everything public also works without
// one, for example while OpenBao does not run.
func (a *Apps) gitHub(ctx context.Context, name string) (string, error) {
	values, err := a.Vault.Values(ctx, vault.Service(GitHub))
	if errors.Is(err, vault.ErrNotReady) || errors.Is(err, vault.ErrUnreachable) || errors.Is(err, vault.ErrSealed) {
		return "", nil
	}
	return values[name], err
}

// Logins returns the accounts for registries. GitHub has a kind of token of its own for
// images: the fine-grained ones for repositories do not work there.
func (a *Apps) Logins(ctx context.Context) (map[string]registry.Login, error) {
	token, err := a.gitHub(ctx, PackagesToken)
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
	app, _, err := store.LoadVersion[App](ctx, a.Store, platform.KindApp, name, version)
	return app, err
}

// check refuses what a Compose file can do before Compose itself describes it: read other files of
// the node, or of the internet. define looks at everything else.
func (f *File) check() error {
	if err := checkKeys(f.root); err != nil {
		return err
	}
	// Decoding follows aliases and merged mappings like Compose does.
	type container struct {
		EnvFile   any `yaml:"env_file"`
		LabelFile any `yaml:"label_file"`
	}
	var file struct {
		Include, Jobs any
		Services      map[string]struct {
			Extends   any
			container `yaml:",inline"`
			PreStart  []container `yaml:"pre_start"`
		}
	}
	if err := f.root.Decode(&file); err != nil {
		return fault.New(strings.TrimPrefix(err.Error(), "yaml: "))
	}
	if file.Include != nil {
		return fault.New("include is not possible, because an app is one file")
	}
	if file.Jobs != nil {
		return fault.New("jobs are not possible, because Nodekeep runs services only")
	}
	for _, name := range slices.Sorted(maps.Keys(file.Services)) {
		service := file.Services[name]
		if service.Extends != nil && !isInFile(service.Extends) {
			return fault.Newf("%s extends another file, but an app is one file", name)
		}
		for _, c := range append(service.PreStart, service.container) {
			if c.EnvFile != nil && !isDotenv(c.EnvFile) {
				return fault.Newf("%s may read .env only, which has the secrets of the app", name)
			}
			if c.LabelFile != nil {
				return fault.Newf("%s reads labels from another file, but an app is one file", name)
			}
		}
	}
	return f.checkKnown()
}

// checkKeys refuses keys that are not simply a text. Compose reads one with a tag of its own, or
// in the form of an alias, as the text that it stands for, but nothing here would find it.
func checkKeys(node *yaml.Node) error {
	for i, child := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 {
			tag := child.ShortTag()
			if child.Kind != yaml.ScalarNode || tag != "!!str" && (tag != "!!merge" || child.Value != "<<") {
				return fault.Newf("the file has a key in line %d that is not a simple text", child.Line)
			}
		}
		if err := checkKeys(child); err != nil {
			return err
		}
	}
	return nil
}

// isInFile reports whether the value of extends names a service of the same file, and nothing else.
func isInFile(extends any) bool {
	if options, ok := extends.(map[string]any); ok && len(options) == 1 {
		extends = options["service"]
	}
	_, ok := extends.(string)
	return ok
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

// Define says what a Compose file describes, or why no app can have it. Variables without a value
// count as zero.
func (a *Apps) Define(ctx context.Context, name, text string, values map[string]string) (*File, Definition, error) {
	return a.defineWith(ctx, name, text, values, nil)
}

func (a *Apps) defineWith(ctx context.Context, name, text string, values, interim map[string]string) (*File, Definition, error) {
	file, definition, err := a.describe(ctx, name, text, values, interim)
	if err == nil {
		err = definition.refused
	}
	return file, definition, err
}

func (a *Apps) describe(ctx context.Context, name, text string, values, interim map[string]string) (*File, Definition, error) {
	file, data, err := a.resolve(ctx, name, text, values)
	if err != nil {
		return nil, Definition{}, err
	}
	waiting, err := file.waiting(values)
	if err != nil {
		return nil, Definition{}, err
	}
	placement, err := a.Placement(ctx, name)
	if err != nil {
		return nil, Definition{}, err
	}
	data, moved, err := placement.apply(data, interim)
	if err != nil {
		return nil, Definition{}, err
	}
	places, err := a.places(ctx, placement, interim)
	if err != nil {
		return nil, Definition{}, err
	}
	definition, err := define(name, data, a.Compose.Path(name), places, a.local(ctx), waiting, nil)
	definition.Placement, definition.moved = placement, moved
	for i, volume := range definition.Volumes {
		if folder := placement.Volumes[volume.Name]; folder != "" && !volume.External {
			// The file itself does not say it, so another volume has other data.
			definition.Volumes[i].Folder, definition.Volumes[i].Placed = folder, false
		}
	}
	return file, definition, err
}

// Resolve returns what Compose makes of a file, in JSON. It contains secrets, and paths from the
// folder of the app.
func (a *Apps) Resolve(ctx context.Context, name, text string, values map[string]string) ([]byte, error) {
	_, data, err := a.resolve(ctx, name, text, values)
	return data, err
}

func (a *Apps) resolve(ctx context.Context, name, text string, values map[string]string) (*File, []byte, error) {
	file, err := Parse(text)
	if err == nil {
		err = file.check()
	}
	if err != nil {
		return nil, nil, err
	}
	filled := map[string]string{}
	for _, item := range file.References() {
		if value, ok := values[item.Name]; ok {
			filled[item.Name] = value
		} else if !item.Default {
			filled[item.Name] = "0"
		}
	}
	data, err := a.resolved.of(ctx, a.Compose, compose.Stack{Name: name, Files: map[string]string{compose.FileName: text}, Values: filled})
	return file, data, err
}

// places returns the folders of the node that matter for what an app may see. Nothing starts with
// interim folders, which are among those that no app may see, and what the containers get after that
// is checked again.
func (a *Apps) places(ctx context.Context, own Placement, interim map[string]string) (found places, err error) {
	found.own = own
	if a.Backups != nil {
		if found.backups, err = a.Backups(ctx); err != nil {
			return found, err
		}
	}
	if interim != nil {
		return found, nil
	}
	found.protected = a.Platform.Protected()
	if a.Volumes != nil {
		found.volumes, err = a.Volumes(ctx)
	}
	return found, err
}

// local returns the networks of the node itself, without those of Docker.
func (a *Apps) local(ctx context.Context) func() []netip.Prefix {
	return func() []netip.Prefix {
		// Without an answer, those with a name of their own count as networks of the node, and
		// Docker cannot start an app either.
		bridges, _ := a.Docker.Bridges(ctx)
		return homenet.Local(bridges)
	}
}

// Definition returns what an app consists of, with the values that it has now. An app that runs
// already has one even if it must not start again, so that its data gets into the backups.
func (a *Apps) Definition(ctx context.Context, name string, app App) (Definition, error) {
	values, err := a.Values(ctx, name)
	if err != nil {
		return Definition{}, err
	}
	_, definition, err := a.describe(ctx, name, app.Compose, values, nil)
	return definition, err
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

// stack returns the files of an app: that of the user, and what Nodekeep adds to it. check is for
// what Compose makes of both.
func (a *Apps) stack(ctx context.Context, name string, app App) (stack compose.Stack, definition Definition, check compose.Check, err error) {
	return a.stackWith(ctx, name, app, nil)
}

func (a *Apps) stackWith(ctx context.Context, name string, app App, interim map[string]string) (stack compose.Stack, definition Definition, check compose.Check, err error) {
	values, err := a.Values(ctx, name)
	if err != nil {
		return stack, definition, nil, err
	}
	// The plan has shown what the file means with these values. Compose knows more at the start, and
	// whatever that changes must not go unnoticed.
	file, definition, err := a.defineWith(ctx, name, app.Compose, values, interim)
	if err != nil {
		return stack, definition, nil, err
	}
	if missing := Missing(file, values); len(missing) > 0 {
		return stack, definition, nil, fault.Newf("%s has no value", strings.Join(missing, ", "))
	}
	routes, err := a.Platform.RoutesOf(ctx, name)
	if err != nil {
		return stack, definition, nil, err
	}
	access, err := a.Platform.Access(ctx, name)
	if err != nil {
		return stack, definition, nil, err
	}
	signOn, _, err := a.Platform.SignOn(ctx, name)
	if err != nil {
		return stack, definition, nil, err
	}
	server, err := a.NamesServer(ctx, name)
	if err != nil {
		return stack, definition, nil, err
	}
	email, err := a.emailEnvironment(ctx, name, app, file)
	if err != nil {
		return stack, definition, nil, err
	}
	credentials := map[string]string{}
	if len(access.Services) > 0 {
		stored, err := a.Vault.Values(ctx, vault.Access(name))
		if err != nil {
			return stack, definition, nil, err
		}
		credentials[vault.RoleID], credentials[vault.SecretID] = stored[vault.RoleID], stored[vault.SecretID]
	}
	services, networks, given := object{}, object{}, map[string][]string{}
	for _, service := range definition.Services {
		add := object{"container_name": service.Container}
		if !service.restart {
			add["restart"] = "unless-stopped"
		}
		if !service.logging {
			// It has a limit, so that no app fills the disk with messages.
			add["logging"] = object{"driver": "local"}
		}
		labels := map[string]string{}
		if pin, ok := app.Images[service.Image]; ok {
			add["image"], labels[docker.ImageLabel] = pin.Reference(service.Image), service.Image
			// It is here already, and a patched one exists in no registry.
			add["pull_policy"] = "missing"
		}
		environment := email(service.Name)
		hashes := used(file, service.Name, values)
		for _, value := range environment {
			if strings.Contains(value, "${"+platform.EmailPassword+"}") {
				hashes[platform.EmailPassword] = Hash(values[platform.EmailPassword])
			}
		}
		if len(hashes) > 0 {
			label, err := json.Marshal(hashes)
			if err != nil {
				return stack, definition, nil, err
			}
			labels[docker.SecretsLabel] = string(label)
		}
		if server != "" {
			labels[docker.NamesLabel] = server
			if service.Joins() && !service.dns {
				add["dns"] = []string{server}
			}
		}
		if len(labels) > 0 {
			add["labels"] = labels
		}
		joined := object{}
		asksVault := slices.Contains(access.Services, service.Name)
		// The name of the sign-in may exist at home only, and then the DNS server of the node
		// does not know it. Traefik has it in this network.
		signsIn := signOn != nil && len(routes) > 0 && (asksVault || file.UsesAny(platform.SignOnNames, service.Name))
		if signsIn || slices.ContainsFunc(routes, func(r platform.Route) bool { return r.Container == service.Container }) {
			network, alias := platform.Network(name), platform.Alias(service.Container)
			joined[network] = object{"aliases": []string{alias}}
			given[service.Name] = append(given[service.Name], network, alias)
		}
		if asksVault {
			joined[platform.VaultNetwork(name)] = nil
			given[service.Name] = append(given[service.Name], platform.VaultNetwork(name))
			maps.Copy(environment, map[string]string{"OPENBAO_ADDR": vault.Address, vault.RoleID: "${" + vault.RoleID + "}", vault.SecretID: "${" + vault.SecretID + "}"})
		}
		if len(environment) > 0 {
			add["environment"] = environment
		}
		if service.Joins() && len(joined) > 0 {
			for network := range joined {
				networks[network] = object{"external": true}
			}
			// A service with networks of its own is not in the usual one any more.
			for _, network := range service.networks {
				joined[network] = nil
			}
			add["networks"] = joined
		}
		if mounts := definition.moved[service.Name]; len(mounts) > 0 {
			add["volumes"] = mounts // Compose replaces those with the same target.
		}
		services[service.Name] = add
	}
	extra := object{"services": services}
	if len(networks) > 0 {
		extra["networks"] = networks
	}
	if volumes := definition.Placement.options(definition.Volumes); len(volumes) > 0 {
		extra["volumes"] = volumes
	}
	data, err := json.MarshalIndent(extra, "", "  ")
	if err != nil {
		return stack, definition, nil, err
	}
	stack = compose.Stack{Name: name, Values: values, Environment: credentials, Files: map[string]string{
		compose.FileName: app.Compose, compose.OverrideName: string(data) + "\n",
	}}
	check = func(data []byte) error {
		if err := checkCredentials(data, access.Services, credentials); err != nil {
			return err
		}
		return a.checkStart(ctx, name, data, definition, given, interim)
	}
	return stack, definition, check, nil
}

// checkStart checks what really starts. given are the names of networks and in them that Nodekeep
// has added, by service. Everything else has to be like in the definition that the user has seen.
func (a *Apps) checkStart(ctx context.Context, name string, data []byte, seen Definition, given map[string][]string, interim map[string]string) error {
	places, err := a.places(ctx, seen.Placement, interim)
	if err != nil {
		return err
	}
	definition, err := define(name, data, a.Compose.Path(name), places, a.local(ctx), nil, given)
	if err == nil {
		err = cmp.Or(definition.refused, definition.lost)
	}
	if err != nil {
		return err
	}
	for _, warning := range definition.Warnings {
		if !slices.Contains(seen.Warnings, warning) {
			return fault.Newf("the Compose file means something else at the start than in the check: %s", warning)
		}
	}
	return nil
}

// checkCredentials refuses a start with which the credentials for OpenBao get to anything but the
// environment of the services with access. data has all values filled in, so it does not matter
// how the file asks for them. A block that begins with "x-" gets to no container by itself, and what
// refers to it has the values too.
func checkCredentials(data []byte, services []string, credentials map[string]string) error {
	secrets := slices.DeleteFunc(slices.Collect(maps.Values(credentials)), func(secret string) bool { return secret == "" })
	var project map[string]any
	if err := json.Unmarshal(bytes.ReplaceAll(data, []byte("$$"), []byte("$")), &project); err != nil {
		return fault.New("Docker Compose did not answer properly")
	}
	maps.DeleteFunc(project, func(key string, _ any) bool { return strings.HasPrefix(key, "x-") })
	for _, kind := range slices.Sorted(maps.Keys(project)) {
		parts, ok := project[kind].(map[string]any)
		if !ok {
			parts = map[string]any{kind: project[kind]}
		}
		for _, name := range slices.Sorted(maps.Keys(parts)) {
			options, _ := parts[name].(map[string]any)
			allowed := kind == "services" && slices.Contains(services, name)
			if allowed {
				delete(options, "environment")
			}
			if !contains(parts[name], secrets) {
				continue
			}
			if allowed {
				return fault.Newf("%s can have %s and %s in its environment only", name, vault.RoleID, vault.SecretID)
			}
			return fault.Newf("%s has no access to the secrets of the app in OpenBao, so it must not get %s or %s", name, vault.RoleID, vault.SecretID)
		}
	}
	return nil
}

// contains reports whether one of some texts is anywhere in a value of JSON.
func contains(value any, texts []string) bool {
	switch value := value.(type) {
	case string:
		return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(value, text) })
	case []any:
		return slices.ContainsFunc(value, func(item any) bool { return contains(item, texts) })
	case map[string]any:
		for key, item := range value {
			if contains(key, texts) || contains(item, texts) {
				return true
			}
		}
	}
	return false
}

// NamesServer returns the address of the node if an app may only connect to some names, and
// nothing otherwise. Docker would ask for the app, and Nodekeep would not hear for whom. The
// firewall leads the questions to the agent, wherever they go. While it is off, CoreDNS is
// there.
func (a *Apps) NamesServer(ctx context.Context, name string) (string, error) {
	limit, _, err := a.Platform.Outgoing(ctx, name)
	if err != nil || !limit.Named() {
		return "", err
	}
	settings, err := a.Platform.Settings(ctx)
	return settings.Address, err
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
	stack, definition, check, err := a.stack(ctx, name, app)
	if err != nil {
		return err
	}
	if err := a.ensureImages(ctx, app, definition, log); err != nil {
		return err
	}
	return a.Compose.Pull(ctx, stack, check, log)
}

// ensureImages gets the images that have a pin.
func (a *Apps) ensureImages(ctx context.Context, app App, definition Definition, log func(string)) error {
	for _, service := range definition.Services {
		if pin, ok := app.Images[service.Image]; ok {
			if err := a.Platform.EnsureImage(ctx, service.Image, pin, log); err != nil {
				return err
			}
		}
	}
	return nil
}

// prepare makes what the containers of an app need from others.
func (a *Apps) prepare(ctx context.Context, name string, app App, definition Definition, log func(string)) error {
	// Compose expects the networks of the platform to exist.
	if err := a.Platform.Connect(ctx); err != nil {
		return err
	}
	if err := a.ensureImages(ctx, app, definition, log); err != nil || a.Joins == nil {
		return err
	}
	return a.Joins(ctx, name, definition.Shared)
}

// Deploy starts an app, or brings it to a new version, and waits until it works. If the
// caller names services, the others stay as they are.
func (a *Apps) Deploy(ctx context.Context, name string, app App, log func(string), services ...string) error {
	stack, definition, check, err := a.stack(ctx, name, app)
	if err != nil {
		return err
	}
	if err := a.prepare(ctx, name, app, definition, log); err != nil {
		return err
	}
	if err := a.Compose.Up(ctx, stack, check, log, services...); err != nil {
		return err
	}
	containers, err := a.Docker.List(ctx)
	if err != nil {
		return err
	}
	// All of them have started already. A service without a container belongs to a profile
	// that is not active.
	var wait sync.WaitGroup
	problems := make([]error, len(definition.Services))
	for i, service := range definition.Services {
		if len(services) > 0 && !slices.Contains(services, service.Name) {
			continue
		}
		found := slices.IndexFunc(containers, func(c docker.Container) bool { return c.Name == service.Container })
		if found < 0 {
			continue
		}
		wait.Go(func() {
			if err := a.Docker.WaitHealthy(ctx, containers[found].ID); err != nil {
				problems[i] = fault.Newf("the container %s does not work: %w", service.Container, err)
			}
		})
	}
	wait.Wait()
	return errors.Join(problems...)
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
	if err := a.Platform.Disconnect(ctx, name); err != nil {
		return err
	}
	if !data {
		return nil
	}
	return a.Compose.Delete(name)
}
