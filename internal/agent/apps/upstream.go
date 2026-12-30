package apps

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/github"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Upstream is the newest Compose file in the repository of an app.
type Upstream struct {
	// From is where the user has got the app, and Base is the file there.
	From Source `json:"from"`
	Base string `json:"base"`
	// Ref is where the newest file is.
	Ref     string `json:"ref"`
	Compose string `json:"compose"`
	// Images are those of the services that the newest file builds.
	Images map[string]string `json:"images,omitempty"`
}

// LookUpstream looks for the newest Compose file of an app. known is what it has found before.
// Without a Compose file in the repository, the result is empty.
func (a *Apps) LookUpstream(ctx context.Context, app App, known Upstream) (Upstream, error) {
	name := app.Source.Repository
	source, release, err := a.newest(ctx, name)
	if err != nil {
		return Upstream{}, err
	}
	found := Upstream{From: Source{Repository: name, Ref: app.Source.Ref}, Ref: source.Ref}
	if found.Compose, err = a.composeFile(ctx, name, found.Ref); err != nil || found.Compose == "" {
		return Upstream{}, err
	}
	switch {
	case app.Source.Compose != "":
		// An undo can lead back to where the app comes from.
		if known.From.Repository == name {
			found.From, found.Base = known.From, known.Base
		}
	case known.From == found.From && known.Base != "":
		found.Base = known.Base
	case found.Ref == found.From.Ref:
		found.Base = found.Compose
	default:
		// Without the older file, for example because its branch is gone, nobody can say what is new.
		if found.Base, err = a.composeFile(ctx, name, found.From.Ref); err != nil {
			return Upstream{}, err
		}
		found.Base = cmp.Or(found.Base, found.Compose)
	}
	if found.Compose == cmp.Or(app.Source.Compose, found.Base) {
		return found, nil
	}
	file, err := Parse(found.Compose)
	if err != nil {
		return Upstream{}, err
	}
	found.Images, _, err = a.imagesFor(ctx, name, release, file)
	return found, err
}

// composeFile returns the Compose file at the top of a repository, or an empty text.
func (a *Apps) composeFile(ctx context.Context, name, ref string) (string, error) {
	files, err := a.GitHub.Files(ctx, name, ref)
	if err != nil {
		return "", err
	}
	found := slices.IndexFunc(composeNames, func(name string) bool { return slices.Contains(files, name) })
	if found < 0 {
		return "", nil
	}
	content, err := a.GitHub.File(ctx, name, composeNames[found], ref)
	return strings.ReplaceAll(content, "\r\n", "\n"), err
}

// SourceChange is what is new in the Compose file in the repository of an app.
type SourceChange struct {
	ID string
	// Source is the one of the app after the change.
	Source Source
	// Changes are the lines that differ there. Compose is the file of the app with them, except
	// for Conflicts, where the app has something else.
	Changes   []string
	Compose   string
	Conflicts []string
}

// changes returns the lines that are new since the user has last looked, and that file.
func (u Upstream) changes(app App) (lines []string, base string) {
	base = app.Source.Compose
	if base == "" && u.From == app.Source {
		base = u.Base
	}
	if base == "" || u.Compose == "" || u.From.Repository != app.Source.Repository {
		return nil, base
	}
	return text.Diff(base, u.Compose), base
}

// Changed reports whether there is something new for an app.
func (u Upstream) Changed(app App) bool {
	lines, _ := u.changes(app)
	return len(lines) > 0
}

// Change returns what is new for an app, or nil.
func (u Upstream) Change(app App) *SourceChange {
	lines, base := u.changes(app)
	if len(lines) == 0 {
		return nil
	}
	change := &SourceChange{
		ID:     fmt.Sprintf("%x", sha256.Sum256([]byte(u.Compose)))[:16],
		Source: Source{Repository: u.From.Repository, Ref: u.Ref, Compose: u.Compose}, Changes: lines,
	}
	before, after := u.prepare(base, app.Compose), u.prepare(u.Compose, app.Compose)
	change.Compose, change.Conflicts = text.Merge(before, after, app.Compose)
	return change
}

// prepare writes a file of the repository like that of the app: with images instead of what
// it builds, and in the form of Nodekeep if the app has that.
func (u Upstream) prepare(content, own string) string {
	file, err := Parse(content)
	if err != nil {
		return content
	}
	mine, err := Parse(own)
	if err != nil {
		return content
	}
	building := file.building()
	for _, service := range building {
		if image := cmp.Or(mine.image(service), u.Images[service]); image != "" {
			_ = file.SetImage(service, image) // If not, the check of the Compose file says so.
		}
	}
	written := file.String()
	if len(building) > 0 || len(text.Diff(written, own)) < len(text.Diff(content, own)) {
		return written
	}
	return content
}

// Notes returns the address of the page that says what is new in an image, or an empty text if
// there is none on GitHub.
func (a *Apps) Notes(ctx context.Context, image string) (string, error) {
	r, err := registry.Parse(image)
	if err != nil {
		return "", err
	}
	config, err := a.Registry.Config(ctx, r)
	if err != nil {
		return "", err
	}
	source := config.Labels["org.opencontainers.image.source"]
	if source == "" && r.Registry == "ghcr.io" {
		source = "github.com/" + r.Repository
	}
	if !strings.Contains(source, "github.com") {
		return "", nil
	}
	name, err := github.Name(source)
	if err != nil {
		return "", nil //nolint:nilerr // The label can have anything.
	}
	var tags []string
	for _, tag := range []string{config.Labels["org.opencontainers.image.version"], r.Tag} {
		// Some images have a suffix, such as "-alpine", which the release does not have.
		number, _, _ := strings.Cut(strings.TrimPrefix(tag, "v"), "-")
		if registry.IsVersion(number) && !slices.Contains(tags, number) {
			tags = append(tags, "v"+number, number)
		}
	}
	page, err := a.GitHub.ReleasePage(ctx, name, tags...)
	if errors.Is(err, github.ErrDenied) { // The token is for something else.
		return "", nil
	}
	return page, err
}
