package platform

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// Pin says exactly which image a name stands for. Without one, that is the image which has
// the name on this node.
type Pin struct {
	Digest string `json:"digest,omitempty"`
	// Packages are those of the distribution in the image that this node has brought to
	// their newest version, with Tool, at a time.
	Packages []string  `json:"packages,omitempty"`
	Tool     string    `json:"tool,omitempty"`
	At       time.Time `json:"at,omitzero"`
}

const buildTimeout = 30 * time.Minute

// patchedPrefix is in front of the names of the images that this node has made.
const patchedPrefix = "nodekeep-patched/"

// Reference returns the name of the image that a container starts with.
func (p Pin) Reference(image string) string {
	if len(p.Packages) > 0 {
		data, _ := json.Marshal([]any{image, p})
		sum := sha256.Sum256(data)
		name, _, _ := strings.Cut(image[strings.LastIndexByte(image, '/')+1:], "@")
		name, _, _ = strings.Cut(name, ":")
		return patchedPrefix + strings.ToLower(name) + ":" + hex.EncodeToString(sum[:8])
	}
	if p.Digest == "" || strings.Contains(image, "@") {
		return image
	}
	return image + "@" + p.Digest
}

// validPackage matches the name of a package. The names come from images, and end up in a
// command.
var validPackage = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+._-]*$`)

// PrepareImage makes the image of a pin with newer packages, if this node does not have it.
// Docker downloads all others itself.
func (p *Platform) PrepareImage(ctx context.Context, image string, pin Pin, log func(string)) (err error) {
	if len(pin.Packages) == 0 {
		return nil
	}
	target, base := pin.Reference(image), Pin{Digest: pin.Digest}.Reference(image)
	if _, err := p.Docker.Image(ctx, target); !errors.Is(err, docker.ErrNotFound) {
		return err
	}
	install := map[string]string{
		"apt-get": "export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get install --yes --only-upgrade --no-install-recommends " + strings.Join(pin.Packages, " ") + " && rm -rf /var/lib/apt/lists/*",
		"apk":     "apk upgrade --no-cache " + strings.Join(pin.Packages, " "),
	}[pin.Tool]
	if install == "" || slices.ContainsFunc(pin.Packages, func(name string) bool { return !validPackage.MatchString(name) }) {
		return fault.New("the packages of this image cannot be patched one by one")
	}
	env, cleanup, err := p.Compose.ProvideLogins(ctx, "patch")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cleanup()) }()
	found, err := p.Docker.Image(ctx, base)
	if errors.Is(err, docker.ErrNotFound) {
		if err := p.pull(ctx, base, env, log); err != nil {
			return err
		}
		found, err = p.Docker.Image(ctx, base)
	}
	if err != nil {
		return err
	}
	return p.Runner.Stream(ctx, command.Command{
		// There is no context, because the new image needs nothing from this node.
		Args:  []string{"docker", "build", "--progress", "plain", "--tag", target, "-"},
		Stdin: "FROM " + base + "\nUSER root\nRUN " + install + "\nUSER " + cmp.Or(found.User, "root") + "\n",
		Env:   env, Timeout: buildTimeout,
	}, log)
}

// FetchImage gets the image of a pin, while the container with the old one still runs.
func (p *Platform) FetchImage(ctx context.Context, image string, pin Pin, log func(string)) error {
	if len(pin.Packages) > 0 {
		return p.PrepareImage(ctx, image, pin, log)
	}
	name := pin.Reference(image)
	if _, err := p.Docker.Image(ctx, name); !errors.Is(err, docker.ErrNotFound) {
		return err
	}
	return p.pull(ctx, name, nil, log)
}

func (p *Platform) pull(ctx context.Context, name string, env []string, log func(string)) error {
	return p.Runner.Stream(ctx, command.Command{Args: []string{"docker", "pull", "--quiet", name}, Env: env, Timeout: buildTimeout}, log)
}

// Release is which image a service runs, if that is not what Nodekeep comes with.
type Release struct {
	Image string `json:"image,omitempty"`
	Pin   Pin    `json:"pin,omitzero"`
}

// Release returns the image that a service has to run, and the number of the version in
// which it was chosen, which is zero if nobody has chosen one.
func (p *Platform) Release(ctx context.Context, service Service) (Release, int, error) {
	release, version, err := store.Load[Release](ctx, p.Store, KindService, service.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return Release{}, 0, err
	}
	// A newer Nodekeep comes with newer services.
	if !Follows(service.Image, release.Image) {
		release = Release{Image: service.Image}
	}
	return release, version, nil
}

// Follows reports whether an image can replace another one: the same version, or a newer one
// with the same first number.
func Follows(old, new string) bool {
	if old == new {
		return true
	}
	from, err := registry.Parse(old)
	to, otherErr := registry.Parse(new)
	return err == nil && otherErr == nil && from.Registry == to.Registry && from.Repository == to.Repository && registry.After(from.Tag, []string{to.Tag}).Same != ""
}

// SaveRelease stores which image a service runs. Deploy starts it.
func (p *Platform) SaveRelease(ctx context.Context, actor, service string, release Release) error {
	return store.Save(ctx, p.Store, actor, KindService, service, release)
}

// override returns the second file of a service, with what the pin of its image needs.
func override(service string, release Release) (string, error) {
	services := map[string]any{}
	if !release.Pin.Equal(Pin{}) {
		services[service] = map[string]any{"image": release.Pin.Reference(release.Image), "labels": map[string]string{docker.ImageLabel: release.Image}}
	}
	data, err := json.MarshalIndent(map[string]any{"services": services}, "", "  ")
	return string(data) + "\n", err
}

// Equal reports whether two pins stand for the same image.
func (p Pin) Equal(other Pin) bool {
	return p.Digest == other.Digest && slices.Equal(p.Packages, other.Packages) && p.At.Equal(other.At)
}
