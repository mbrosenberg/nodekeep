// Package waivers reads waivers.yaml, the list of known vulnerabilities that the
// administrators of a host have decided to accept, and tells which findings of a
// scan it covers.
//
// The file is at the root of the configuration repository, so that every waiver
// is reviewed, has an author, and can be taken back like any other change:
//
//	version: 1
//	waivers:
//	  - cve_id: CVE-2026-10001
//	    image: demo/budget          # optional: this image only, with or without a tag
//	    stack: budget               # optional: this stack only
//	    reason: The vulnerable function is not reachable in our configuration.
//	    expires_at: 2027-03-31      # optional: a day, or a time as in RFC 3339
//
// A waiver hides nothing. A finding that it covers is still reported, marked as
// waived, and counted. When the waiver has expired, the finding counts as before,
// and still shows the waiver.
package waivers

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/yamlfile"
)

const (
	// version is the supported version of the file.
	version = 1
	// MaxWaivers bounds the entries of the file, and MaxReasonBytes the reason of
	// each.
	MaxWaivers     = 500
	MaxReasonBytes = 500
)

var (
	// validID matches the identifiers of the databases that Trivy uses, such as
	// CVE-2026-10001, GHSA-xxxx-xxxx-xxxx, and DSA-5000-1.
	validID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{1,15}-[A-Za-z0-9][A-Za-z0-9.:_-]{0,63}$`)
	// validImage matches a reference to an image, and validStack the name of a
	// stack.
	validImage = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,511}$`)
	validStack = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// Waiver is the decision to accept one vulnerability.
type Waiver struct {
	// ID is the identifier of the vulnerability, for example "CVE-2026-10001".
	ID string
	// Image limits the waiver to an image, and Stack to a stack. Empty means no
	// limit.
	Image, Stack string
	Reason       string
	// ExpiresAt is the time from which the waiver no longer holds. The zero
	// value means that it never expires.
	ExpiresAt time.Time
}

// Expired reports whether the waiver no longer holds at now.
func (w Waiver) Expired(now time.Time) bool {
	return !w.ExpiresAt.IsZero() && !now.Before(w.ExpiresAt)
}

// repository returns a reference to an image without its tag and digest.
func repository(image string) string {
	image, _, _ = strings.Cut(image, "@")
	// A colon before the last slash belongs to the port of a registry.
	if colon := strings.LastIndexByte(image, ':'); colon > strings.LastIndexByte(image, '/') {
		image = image[:colon]
	}
	return image
}

// Covers reports whether the waiver names a finding, whether or not it has
// expired. A waiver for an image without a tag covers every version of it.
func (w Waiver) Covers(id, image, stack string) bool {
	if !strings.EqualFold(w.ID, id) {
		return false
	}
	if w.Stack != "" && w.Stack != stack {
		return false
	}
	return w.Image == "" || w.Image == image || w.Image == repository(image)
}

// Find returns the position in list of the waiver that names a finding, or -1
// if there is none. One that still holds wins over one that has expired, and
// among those the first of the file.
func Find(list []Waiver, id, image, stack string, now time.Time) int {
	expired := -1
	for index, candidate := range list {
		if !candidate.Covers(id, image, stack) {
			continue
		}
		if !candidate.Expired(now) {
			return index
		}
		if expired < 0 {
			expired = index
		}
	}
	return expired
}

// parseExpiry reads a day, which the waiver holds until its end in UTC, or a
// time.
func parseExpiry(text string) (time.Time, error) {
	if day, err := time.Parse(time.DateOnly, text); err == nil {
		return day.AddDate(0, 0, 1), nil
	}
	if at, err := time.Parse(time.RFC3339, text); err == nil {
		return at.UTC(), nil
	}
	return time.Time{}, errors.New("expires_at must be a day such as 2027-03-31, or a time such as 2027-03-31T12:00:00Z")
}

// Parse reads a waivers.yaml. The waivers keep the order of the file. An error
// names an entry by its position.
func Parse(content []byte) ([]Waiver, error) {
	var file struct {
		Version int `yaml:"version"`
		Waivers []struct {
			ID        string `yaml:"cve_id"`
			Image     string `yaml:"image"`
			Stack     string `yaml:"stack"`
			Reason    string `yaml:"reason"`
			ExpiresAt string `yaml:"expires_at"`
		} `yaml:"waivers"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(content)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		return nil, yamlfile.Error(err)
	}
	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("contains several YAML documents")
	}
	if file.Version != version {
		return nil, fmt.Errorf("version must be %d", version)
	}
	if len(file.Waivers) > MaxWaivers {
		return nil, fmt.Errorf("more than %d waivers are not supported", MaxWaivers)
	}
	list := make([]Waiver, 0, len(file.Waivers))
	seen := map[[3]string]bool{}
	for i, item := range file.Waivers {
		entry := fmt.Sprintf("waiver %d", i+1)
		waiver := Waiver{ID: strings.ToUpper(item.ID), Image: item.Image, Stack: item.Stack, Reason: strings.TrimSpace(runs.CleanText(item.Reason))}
		switch {
		case !validID.MatchString(item.ID):
			return nil, fmt.Errorf("%s: cve_id must be the identifier of a vulnerability, such as CVE-2026-10001", entry)
		case item.Image != "" && (!validImage.MatchString(item.Image) || strings.Contains(item.Image, "..")):
			return nil, fmt.Errorf("%s: image must be a reference to an image", entry)
		case item.Stack != "" && !validStack.MatchString(item.Stack):
			return nil, fmt.Errorf("%s: stack must be the name of a stack", entry)
		case waiver.Reason == "":
			return nil, fmt.Errorf("%s: a waiver needs a reason", entry)
		case len(waiver.Reason) > MaxReasonBytes:
			return nil, fmt.Errorf("%s: the reason has more than %d bytes", entry, MaxReasonBytes)
		}
		if item.ExpiresAt != "" {
			expiry, err := parseExpiry(item.ExpiresAt)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", entry, err)
			}
			waiver.ExpiresAt = expiry
		}
		key := [3]string{waiver.ID, waiver.Image, waiver.Stack}
		if seen[key] {
			return nil, fmt.Errorf("%s repeats an earlier one", entry)
		}
		seen[key] = true
		list = append(list, waiver)
	}
	return list, nil
}
