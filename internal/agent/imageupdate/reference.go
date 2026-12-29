package imageupdate

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	// hub is the registry of an image whose name has none.
	hub = "registry-1.docker.io"
	// maxHostBytes and maxRepositoryBytes bound the parts of a name.
	maxHostBytes       = 255
	maxRepositoryBytes = 255
	// maxVersionParts is how many numbers a version has at most.
	maxVersionParts = 3
)

// Errors of ParseReference. They complete a sentence about an image.
var (
	ErrReference = errors.New("the image is not named in a form that a registry can be asked about")
	ErrImageID   = errors.New("the image has no name, only an ID")
)

var (
	// validReference matches what a reference consists of. Nothing passes that
	// would garble a list, a log, or an address.
	validReference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,511}$`)
	validTag       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	validDigest    = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	// validHost matches the name or the IPv4 address of a registry, and its port.
	validHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*(:[0-9]{1,5})?$`)
	// validComponent matches one part of the path of a repository, as registries
	// accept it. A part such as ".." does not pass.
	validComponent = regexp.MustCompile(`^[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*$`)
	// imageID matches what the engine shows for an image that has lost its name.
	imageID = regexp.MustCompile(`^(sha256:)?[a-f0-9]{64}$`)
	// versionTag matches a tag that counts up. A number has at most five digits,
	// so a date such as "20260115" is a name and not a version: next to tags
	// such as "17", it would always be the highest.
	versionTag = regexp.MustCompile(`^(v?)([0-9]{1,5})(?:\.([0-9]{1,5}))?(?:\.([0-9]{1,5}))?(-[A-Za-z0-9._-]+)?$`)
)

// Reference is a reference to an image, taken apart.
type Reference struct {
	// Registry is the host that is asked about the image, in lower case and with
	// its port if the reference names one, for example "registry.example.net:5000".
	// For an image of Docker Hub it is "registry-1.docker.io".
	Registry string
	// Repository is the path of the image in the registry, for example
	// "library/nginx".
	Repository string
	// Tag is "latest" if the reference names neither a tag nor a digest, and empty
	// if it names a digest only.
	Tag string
	// Digest is empty, or has the form "sha256:" and 64 hexadecimal digits.
	Digest string
}

// ParseReference takes a reference apart the way the container engine reads it.
// The first part of the name is a registry if it contains a period or a colon, or
// is "localhost". Otherwise the image is one of Docker Hub, where a name of a
// single part stands for "library/" and that part.
func ParseReference(reference string) (Reference, error) {
	if imageID.MatchString(reference) {
		return Reference{}, ErrImageID
	}
	if !validReference.MatchString(reference) {
		return Reference{}, ErrReference
	}
	name, digest, pinned := strings.Cut(reference, "@")
	if pinned && !validDigest.MatchString(digest) {
		return Reference{}, ErrReference
	}
	result := Reference{Digest: digest}
	if colon := tagSeparator(name); colon >= 0 {
		name, result.Tag = name[:colon], name[colon+1:]
		if !validTag.MatchString(result.Tag) {
			return Reference{}, ErrReference
		}
	} else if !pinned {
		result.Tag = "latest"
	}

	host, repository, found := strings.Cut(name, "/")
	if !found || !(strings.ContainsAny(host, ".:") || host == "localhost") {
		host, repository = hub, name
	}
	host = strings.ToLower(host)
	if host == "docker.io" || host == "index.docker.io" {
		host = hub
	}
	if host == hub && !strings.Contains(repository, "/") {
		repository = "library/" + repository
	}
	if !validRegistry(host) || !validRepository(repository) {
		return Reference{}, ErrReference
	}
	result.Registry, result.Repository = host, repository
	return result, nil
}

// tagSeparator returns the position of the colon in front of the tag, or -1. A
// colon further to the left is in front of the port of a registry.
func tagSeparator(name string) int {
	slash := strings.LastIndexByte(name, '/')
	if colon := strings.LastIndexByte(name[slash+1:], ':'); colon >= 0 {
		return slash + 1 + colon
	}
	return -1
}

func validRegistry(host string) bool {
	if len(host) > maxHostBytes || !validHost.MatchString(host) {
		return false
	}
	if _, port, found := strings.Cut(host, ":"); found {
		number, err := strconv.Atoi(port)
		return err == nil && number >= 1 && number <= 65535
	}
	return true
}

func validRepository(repository string) bool {
	if len(repository) > maxRepositoryBytes {
		return false
	}
	for component := range strings.SplitSeq(repository, "/") {
		if !validComponent.MatchString(component) {
			return false
		}
	}
	return true
}

// version is a tag that counts up, such as "1.4.2", "v2.11", or "17-alpine".
type version struct {
	// prefix is "v" or empty.
	prefix string
	// numbers are one to three numbers, the most significant first.
	numbers []int
	// suffix names a variant of the image, such as "-alpine", or is empty.
	suffix string
}

// parseVersion reads a tag, and reports whether it is a version.
func parseVersion(tag string) (version, bool) {
	match := versionTag.FindStringSubmatch(tag)
	if match == nil {
		return version{}, false
	}
	result := version{prefix: match[1], suffix: match[1+maxVersionParts+1]}
	for _, digits := range match[2 : 2+maxVersionParts] {
		if digits == "" {
			break
		}
		number, err := strconv.Atoi(digits)
		if err != nil {
			return version{}, false
		}
		result.numbers = append(result.numbers, number)
	}
	return result, true
}

// follows reports whether other is a later version of the same kind: with the
// same prefix, as many numbers, and the same suffix. Whoever runs "17-alpine"
// is offered "18-alpine", and neither "18" nor "17.4-alpine", and whoever runs
// "1.4.2" is not offered "1.5.0-rc1".
func (v version) follows(other version) bool {
	return v.prefix == other.prefix && v.suffix == other.suffix && len(v.numbers) == len(other.numbers) &&
		slices.Compare(other.numbers, v.numbers) > 0
}

// newest returns the latest of tags that follows v, or an empty string. Of two
// spellings of the same version, such as "1.5" and "1.05", it returns the
// shorter one, and of two that are equally long the first in the order of texts,
// whatever the order of tags.
func (v version) newest(tags []string) string {
	best, name := v, ""
	for _, tag := range tags {
		candidate, ok := parseVersion(tag)
		if !ok || !v.follows(candidate) {
			continue
		}
		order := slices.Compare(candidate.numbers, best.numbers)
		if order > 0 || (order == 0 && name != "" && (len(tag) < len(name) || (len(tag) == len(name) && tag < name))) {
			best, name = candidate, tag
		}
	}
	return name
}
