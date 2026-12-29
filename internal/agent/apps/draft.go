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

	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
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

func draft(name string) Draft {
	name = strings.Trim(unfit.ReplaceAllString(strings.ToLower(name), "-"), "-")
	name = strings.TrimRight(name[:min(len(name), 30)], "-")
	name = cmp.Or(name, "app")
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

// Name returns the name that a Compose file gives itself, or an empty text.
func (f *File) Name() string {
	if name := value(f.root.Content[0], "name"); name != nil && len(references(name.Value)) == 0 {
		return name.Value
	}
	return ""
}

func (f *File) image(service string) string {
	node, err := f.service(service)
	if err != nil {
		return ""
	}
	if image := value(node, "image"); image != nil {
		return image.Value
	}
	return ""
}

// databases are images that answer to other containers only.
var databases = regexp.MustCompile(`(^|/)(postgres|postgis|pgvector|mariadb|mysql|redis|valkey|mongo|memcached|rabbitmq|elasticsearch)(-[a-z]+)?([:@]|$)`)

// findPort finds out where an app answers: from its Compose file, or from its images.
func (a *Apps) findPort(ctx context.Context, d *Draft, file *File) {
	var services []string
	for _, name := range file.Services() {
		if !databases.MatchString(file.image(name)) {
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
	d := draft(path.Base(r.Repository))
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
		volume := strings.Trim(unfit.ReplaceAllString(strings.ToLower(path.Base(folder)), "-"), "-")
		volume = cmp.Or(volume, "data")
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
	repository, err := a.GitHub.Repository(ctx, name)
	if err != nil {
		return Draft{}, err
	}
	release, err := a.GitHub.LatestRelease(ctx, name)
	if err != nil {
		return Draft{}, err
	}
	ref := cmp.Or(release, repository.DefaultBranch)
	files, err := a.GitHub.Files(ctx, name, "", ref)
	if err != nil {
		return Draft{}, err
	}
	d := draft(path.Base(name))
	d.App.Source = Source{Repository: name, Ref: ref}
	image, built := a.builtImage(ctx, name, release)
	found := slices.IndexFunc(composeNames, func(name string) bool { return slices.Contains(files, name) })
	if found < 0 {
		if !slices.Contains(files, "Dockerfile") {
			return Draft{}, fmt.Errorf("%s has neither a Compose file nor a Dockerfile", name)
		}
		var config registry.Config
		if built {
			if r, err := registry.Parse(image); err == nil {
				if config, err = a.Registry.Config(ctx, r); err != nil {
					return Draft{}, err
				}
			}
		} else {
			d.Workflow = workflow
		}
		d.Service, d.Port = d.Name, lowestPort(config)
		d.App.Compose = composeFor(d.Name, image, slices.Sorted(maps.Keys(config.Volumes)))
		return d, nil
	}
	content, err := a.GitHub.File(ctx, name, composeNames[found], ref)
	if err != nil {
		return Draft{}, err
	}
	file, err := Parse(content)
	if err != nil {
		return Draft{}, fmt.Errorf("%s: %w", composeNames[found], err)
	}
	changed := false
	for _, service := range file.Services() {
		node, err := file.service(service)
		if err != nil {
			return Draft{}, err
		}
		// GitHub has built this image, and the node builds none.
		if value(node, "build") != nil {
			if !built {
				d.Workflow = workflow
			}
			if err := file.SetImage(service, image); err != nil {
				return Draft{}, err
			}
			changed = true
		}
	}
	d.App.Compose = content
	if changed {
		d.App.Compose = file.String()
	}
	a.findPort(ctx, &d, file)
	return d, nil
}

// builtImage returns the image that GitHub has built for a release, or the newest one. ok
// is false if there is none yet.
func (a *Apps) builtImage(ctx context.Context, repository, release string) (image string, ok bool) {
	name := "ghcr.io/" + strings.ToLower(repository)
	tags := []string{"latest", "main"}
	if release != "" {
		tags = append([]string{strings.TrimPrefix(release, "v"), release}, tags...)
	}
	for _, tag := range tags {
		r, err := registry.Parse(name + ":" + tag)
		if err != nil {
			continue
		}
		if _, err := a.Registry.Digest(ctx, r); err == nil {
			return name + ":" + tag, true
		} else if !errors.Is(err, registry.ErrNotFound) {
			break
		}
	}
	return name + ":" + tags[0], false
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
