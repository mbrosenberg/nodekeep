package registry

import (
	"cmp"
	"path"
	"regexp"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// Hub is the registry of an image whose name has none.
const Hub = "registry-1.docker.io"

// ErrReference means that a text does not name an image.
var ErrReference = fault.New("this does not name an image, such as ghcr.io/example/app:1.2")

var (
	validTag        = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	validDigest     = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	validHost       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*(:[0-9]{1,5})?$`)
	validRepository = regexp.MustCompile(`^[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*$`)
)

// Reference names an image.
type Reference struct {
	// Registry is a host, such as "ghcr.io", or Hub.
	Registry string
	// Repository is the path within the registry, such as "library/nginx".
	Repository string
	// Tag is "latest" if the text has neither a tag nor a digest.
	Tag, Digest string
	// name is what stands in front of the tag, as it was written.
	name string
}

// Parse reads the name of an image like Docker does.
func Parse(text string) (Reference, error) {
	name, digest, pinned := strings.Cut(strings.TrimSpace(text), "@")
	r := Reference{Digest: digest}
	if colon := strings.LastIndexByte(name, ':'); colon > strings.LastIndexByte(name, '/') {
		name, r.Tag = name[:colon], name[colon+1:]
		if !validTag.MatchString(r.Tag) {
			return Reference{}, ErrReference
		}
	} else if !pinned {
		r.Tag = "latest"
	}
	r.name = name
	host, repository, found := strings.Cut(name, "/")
	if !found || !strings.ContainsAny(host, ".:") && host != "localhost" {
		host, repository = Hub, name
	}
	if host == "docker.io" || host == "index.docker.io" {
		host = Hub
	}
	if host == Hub && !strings.Contains(repository, "/") {
		repository = "library/" + repository
	}
	if pinned && !validDigest.MatchString(digest) || len(name) > 255 || !validHost.MatchString(host) || !validRepository.MatchString(repository) {
		return Reference{}, ErrReference
	}
	r.Registry, r.Repository = host, repository
	return r, nil
}

// Name returns the image without its version, as it was written.
func (r Reference) Name() string { return r.name }

// Base returns the last part of the name, such as "nginx".
func (r Reference) Base() string { return path.Base(r.Repository) }

// Version returns the tag, or the start of the digest if there is none.
func (r Reference) Version() string { return cmp.Or(r.Tag, r.Digest[:min(len(r.Digest), 19)]) }

// With returns the image with another tag, written like the first one.
func (r Reference) With(tag string) string { return r.name + ":" + tag }
