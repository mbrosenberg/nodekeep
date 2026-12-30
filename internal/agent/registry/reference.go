package registry

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strconv"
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
	// versionTag matches a tag that counts up. A number has at most five digits, because a
	// date such as "20260115" would otherwise always be the highest.
	versionTag = regexp.MustCompile(`^(v?)([0-9]{1,5})(?:\.([0-9]{1,5}))?(?:\.([0-9]{1,5}))?(-[A-Za-z0-9._-]+)?$`)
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

// Newer are the versions of an image that can replace one.
type Newer struct {
	// Same is the newest with the same first number, or empty.
	Same string
	// Major is the newest of all if its first number is higher, or empty. The data of a
	// database, for example, does not fit it.
	Major string
}

type version struct {
	prefix, suffix string
	numbers        []int
}

func parseVersion(tag string) (version, bool) {
	match := versionTag.FindStringSubmatch(tag)
	if match == nil {
		return version{}, false
	}
	v := version{prefix: match[1], suffix: match[5]}
	for _, digits := range match[2:5] {
		if digits != "" {
			number, _ := strconv.Atoi(digits)
			v.numbers = append(v.numbers, number)
		}
	}
	return v, true
}

// IsVersion reports whether a tag stands for a version, and not for something like "latest".
func IsVersion(tag string) bool {
	_, ok := parseVersion(tag)
	return ok
}

// After returns the versions among tags that follow a tag: with the same form, so that
// "17-alpine" is followed by "18-alpine", and neither by "18" nor by "17.4-alpine".
func After(tag string, tags []string) Newer {
	current, ok := parseVersion(tag)
	if !ok {
		return Newer{}
	}
	var newer Newer
	same, major := current, current
	for _, other := range tags {
		v, ok := parseVersion(other)
		if !ok || v.prefix != current.prefix || v.suffix != current.suffix || len(v.numbers) != len(current.numbers) {
			continue
		}
		if v.numbers[0] == current.numbers[0] {
			if slices.Compare(v.numbers, same.numbers) > 0 {
				same, newer.Same = v, other
			}
		} else if slices.Compare(v.numbers, major.numbers) > 0 {
			major, newer.Major = v, other
		}
	}
	return newer
}
