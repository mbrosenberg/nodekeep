package apps

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/templates"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Draft is a proposal how to run something.
type Draft struct {
	Name string
	App  App
	// Service and Port are where the app answers. Port is zero if that is not known.
	Service string
	Port    int
	// Workflow is a file for the repository with which GitHub builds the image. It is
	// empty if there is an image.
	Workflow string
}

var (
	composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}
	unfit        = regexp.MustCompile(`[^a-z0-9]+`)
)

// defaultMemory is the limit for an app that says nothing about it.
const defaultMemory = "256m"

// fitting makes a name for Docker Compose from a text, or returns an empty one.
func fitting(text string) string {
	return strings.Trim(unfit.ReplaceAllString(strings.ToLower(text), "-"), "-")
}

// NameFrom makes a short name from a text, or returns the other one if nothing is left of it.
func NameFrom(text, otherwise string) string {
	name := fitting(text)
	return cmp.Or(strings.TrimRight(name[:min(len(name), 30)], "-"), otherwise)
}

func draft(name string) Draft {
	name = NameFrom(name, "app")
	return Draft{Name: name, App: App{Title: text.Capitalize(strings.ReplaceAll(name, "-", " "))}}
}

// FromCompose makes a draft from a Compose file.
func (a *Apps) FromCompose(ctx context.Context, content string) (Draft, error) {
	file, err := Parse(content)
	if err != nil {
		return Draft{}, err
	}
	d := draft(cmp.Or(file.Name(), file.Services()[0]))
	d.App.Compose = content
	a.findPort(ctx, &d, file)
	return d, nil
}

// versionTimeout is how long the registries may take to say what is new. Without their answer, a
// template keeps the versions that are in its file.
const versionTimeout = 15 * time.Second

// FromTemplate makes a draft from a template, with the newest versions that have the same first
// number: only those are sure to work with the file, and with the data of a database.
func (a *Apps) FromTemplate(ctx context.Context, template templates.Template) (Draft, error) {
	file, err := Parse(template.Compose)
	if err != nil {
		return Draft{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	content := template.Compose
	for before, after := range a.newestImages(ctx, file.Images()) {
		content = strings.ReplaceAll(content, "image: "+before+"\n", "image: "+after+"\n")
	}
	return Draft{Name: template.Name, App: App{Title: template.Title, Compose: content}, Service: template.Name, Port: template.Port}, nil
}

// SecretsOf returns the variables of a template to which Nodekeep gives random values.
func SecretsOf(template templates.Template) ([]string, error) {
	file, err := Parse(template.Compose)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, item := range file.References() {
		if item.Name != HostVariable && !platform.ForSignOn(item.Name) {
			names = append(names, item.Name)
		}
	}
	return names, nil
}

// newestImages returns the images that have a newer version with the same first number, and what
// comes after each of them.
func (a *Apps) newestImages(ctx context.Context, images []string) map[string]string {
	// Images of one project with the same version belong together.
	groups := map[string][]registry.Reference{}
	for _, image := range images {
		if r, err := registry.Parse(image); err == nil && registry.IsVersion(r.Tag) {
			key := r.Registry + "/" + path.Dir(r.Repository) + ":" + r.Tag
			groups[key] = append(groups[key], r)
		}
	}
	newest := map[string]string{}
	var mutex sync.Mutex
	var group sync.WaitGroup
	for _, references := range groups {
		group.Go(func() {
			tag := a.newestTag(ctx, references)
			if tag == "" {
				return
			}
			mutex.Lock()
			defer mutex.Unlock()
			for _, r := range references {
				newest[r.With(r.Tag)] = r.With(tag)
			}
		})
	}
	group.Wait()
	return newest
}

// newestTag returns the newest version with the same first number that each of the images has for
// this node, or an empty text.
func (a *Apps) newestTag(ctx context.Context, references []registry.Reference) string {
	all := make([][]string, len(references))
	var group sync.WaitGroup
	for i, r := range references {
		// Without an answer, there is no version that all of them have.
		group.Go(func() { all[i], _ = a.Registry.Tags(ctx, r) })
	}
	group.Wait()
	// There can be thousands of other tags.
	common := slices.DeleteFunc(all[0], func(tag string) bool { return !registry.IsVersion(tag) })
	for _, tags := range all[1:] {
		common = slices.DeleteFunc(common, func(tag string) bool { return !slices.Contains(tags, tag) })
	}
	tag := registry.After(references[0].Tag, common).Same
	if tag == "" {
		return ""
	}
	for _, r := range references {
		r.Tag = tag
		if _, err := a.Registry.Config(ctx, r); err != nil {
			return ""
		}
	}
	return tag
}

// Name returns the name that a Compose file gives itself, or an empty text.
func (f *File) Name() string {
	if name := value(f.root.Content[0], "name"); name != nil && len(references(name.Value)) == 0 {
		return name.Value
	}
	return ""
}

// image returns the image of a service as the file names it, or an empty text.
func (f *File) image(service string) string {
	node, err := f.service(service)
	if err != nil {
		return ""
	}
	image := value(node, "image")
	if image != nil && image.Alias != nil {
		image = image.Alias
	}
	if image == nil {
		return ""
	}
	return image.Value
}

// findPort finds out where an app answers: from its Compose file, or from its images.
func (a *Apps) findPort(ctx context.Context, d *Draft, file *File) {
	var services []string
	for _, name := range file.Services() {
		if databaseOf(file.image(name)) == nil {
			services = append(services, name)
		}
	}
	if len(services) == 0 {
		return
	}
	d.Service = services[0]
	_, definition, err := a.Define(ctx, d.Name, file.String(), nil)
	if err != nil {
		return
	}
	for _, name := range services {
		if service := definition.Service(name); service != nil && len(service.Ports) > 0 {
			d.Service, d.Port = name, service.Ports[0]
			return
		}
	}
	for _, name := range services {
		r, err := registry.Parse(file.image(name))
		if err != nil {
			continue
		}
		if config, err := a.Registry.Config(ctx, r); err == nil && len(config.ExposedPorts) > 0 {
			d.Service, d.Port = name, lowestPort(config)
			return
		}
	}
}

func lowestPort(config registry.Config) int {
	lowest := 0
	for port := range config.ExposedPorts {
		number, protocol, _ := strings.Cut(port, "/")
		value, err := strconv.Atoi(number)
		if err == nil && protocol != "udp" && (lowest == 0 || value < lowest) {
			lowest = value
		}
	}
	return lowest
}

// FromImage makes a draft for a single image.
func (a *Apps) FromImage(ctx context.Context, image string) (Draft, error) {
	r, err := registry.Parse(image)
	if err != nil {
		return Draft{}, err
	}
	config, err := a.Registry.Config(ctx, r)
	if err != nil {
		return Draft{}, err
	}
	d := draft(r.Base())
	d.Service, d.Port = d.Name, lowestPort(config)
	d.App.Compose = composeFor(d.Name, image, slices.Sorted(maps.Keys(config.Volumes)))
	return d, nil
}

// composeFor writes the Compose file for one image.
func composeFor(name, image string, volumes []string) string {
	var content, names strings.Builder
	fmt.Fprintf(&content, "services:\n  %s:\n    image: %s\n    mem_limit: %s\n    security_opt: [\"no-new-privileges:true\"]\n", name, image, defaultMemory)
	for i, folder := range volumes {
		if i == 0 {
			content.WriteString("    volumes:\n")
			names.WriteString("\nvolumes:\n")
		}
		volume := cmp.Or(fitting(path.Base(folder)), "data")
		if strings.Contains(names.String(), "  "+volume+":\n") {
			volume = fmt.Sprintf("%s-%d", volume, i+1)
		}
		fmt.Fprintf(&content, "      - %s:%s\n", volume, folder)
		fmt.Fprintf(&names, "  %s:\n", volume)
	}
	return content.String() + names.String()
}

// FromRepository makes a draft from a repository on GitHub.
func (a *Apps) FromRepository(ctx context.Context, name string) (Draft, error) {
	source, release, err := a.newest(ctx, name)
	if err != nil {
		return Draft{}, err
	}
	files, err := a.GitHub.Files(ctx, name, source.Ref)
	if err != nil {
		return Draft{}, err
	}
	d := draft(path.Base(name))
	d.App.Source = source
	file := composeIn(files)
	if file == "" {
		if !slices.Contains(files, "Dockerfile") {
			return Draft{}, fault.Newf("%s has neither a Compose file nor a Dockerfile", name)
		}
		image, built, err := a.builtImage(ctx, name, release)
		if err != nil {
			return Draft{}, err
		}
		if built {
			d, err = a.FromImage(ctx, image)
			d.App.Source = source
			return d, err
		}
		d.Service, d.App.Compose, d.Workflow = d.Name, composeFor(d.Name, image, nil), workflow
		return d, nil
	}
	content, err := a.GitHub.File(ctx, name, file, source.Ref)
	if err != nil {
		return Draft{}, err
	}
	parsed, err := Parse(content)
	if err != nil {
		return Draft{}, fault.Newf("%s: %w", file, err)
	}
	d.App.Compose = content
	if len(parsed.building()) > 0 {
		images, built, err := a.imagesFor(ctx, name, release, parsed)
		if err != nil {
			return Draft{}, err
		}
		if !built {
			d.Workflow = workflow
		}
		for service, image := range images {
			if err := parsed.SetImage(service, image); err != nil {
				return Draft{}, err
			}
		}
		d.App.Compose = parsed.String()
	}
	a.findPort(ctx, &d, parsed)
	return d, nil
}

// composeIn returns the name of the Compose file among those at the top of a repository, or an
// empty text.
func composeIn(files []string) string {
	for _, name := range composeNames {
		if slices.Contains(files, name) {
			return name
		}
	}
	return ""
}

// newest returns the latest release of a repository as a source, or else its default branch.
// release is empty if there is none.
func (a *Apps) newest(ctx context.Context, name string) (source Source, release string, err error) {
	release, err = a.GitHub.LatestRelease(ctx, name)
	if err != nil || release != "" {
		return Source{Repository: name, Ref: release}, release, err
	}
	repository, err := a.GitHub.Repository(ctx, name)
	return Source{Repository: name, Ref: repository.DefaultBranch}, "", err
}

// imagesFor returns the images of the services that a Compose file builds. GitHub has built
// them, and the node builds none. built is false if there is no image of the repository yet.
func (a *Apps) imagesFor(ctx context.Context, repository, release string, file *File) (images map[string]string, built bool, err error) {
	images, built = map[string]string{}, true
	var unnamed []string
	for _, service := range file.building() {
		images[service] = file.image(service)
		if other, err := a.published(ctx, repository, images[service]); err != nil {
			return nil, false, err
		} else if !other {
			unnamed = append(unnamed, service)
		}
	}
	if len(unnamed) == 0 {
		return images, true, nil
	}
	image, built, err := a.builtImage(ctx, repository, release)
	for _, service := range unnamed {
		images[service] = image
	}
	return images, built, err
}

// building returns the services whose image Compose would build.
func (f *File) building() []string {
	return slices.DeleteFunc(f.Services(), func(name string) bool {
		node, err := f.service(name)
		return err != nil || value(node, "build") == nil
	})
}

// usualValue is a variable with the value that it has if nobody chooses another one.
var usualValue = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*:?-([^}]*)\}`)

// published reports whether a registry has the image that a Compose file names next to its
// build, and which is not the one of the repository itself. A repository can have several of
// them. A name without an owner is only for the computer that builds it.
func (a *Apps) published(ctx context.Context, repository, image string) (bool, error) {
	r, err := registry.Parse(usualValue.ReplaceAllString(image, "$1"))
	if err != nil || !strings.Contains(image, "/") || r.Registry == "ghcr.io" && strings.EqualFold(r.Repository, repository) {
		return false, nil
	}
	if _, err = a.Registry.Digest(ctx, r); errors.Is(err, registry.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// builtImage returns the image that GitHub has built for a release, or the newest one. ok
// is false if there is none yet.
func (a *Apps) builtImage(ctx context.Context, repository, release string) (image string, ok bool, err error) {
	name := "ghcr.io/" + strings.ToLower(repository)
	tags := []string{"latest", "main"}
	if release != "" {
		tags = append([]string{strings.TrimPrefix(release, "v"), release}, tags...)
	}
	r, err := registry.Parse(name)
	if err != nil {
		return "", false, err
	}
	tag, err := a.Registry.First(ctx, r, tags)
	if errors.Is(err, registry.ErrNotFound) {
		return name + ":" + tags[0], false, nil
	}
	return name + ":" + tag, true, err
}

// workflow lets GitHub build the image of a repository for each release.
const workflow = `name: Image
on:
  release:
    types: [published]
  workflow_dispatch:
permissions:
  contents: read
  packages: write
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v6
      - uses: docker/setup-qemu-action@v4
      - uses: docker/setup-buildx-action@v4
      - uses: docker/login-action@v4
        with:
          registry: ghcr.io
          username: ${{ github.actor }}
          password: ${{ github.token }}
      - id: meta
        uses: docker/metadata-action@v6
        with:
          images: ghcr.io/${{ github.repository }}
          tags: |
            type=semver,pattern={{version}}
            type=raw,value=latest
      - uses: docker/build-push-action@v7
        with:
          platforms: linux/amd64,linux/arm64
          push: true
          tags: ${{ steps.meta.outputs.tags }}
`
