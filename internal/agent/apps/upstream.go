package apps

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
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
	Ref string `json:"ref"`
	// Releases tells that it is a release, and not a branch. File is the name of the file there.
	Releases bool   `json:"releases,omitempty"`
	File     string `json:"file,omitempty"`
	Compose  string `json:"compose"`
	// Images are those of the services that the newest file builds.
	Images map[string]string `json:"images,omitempty"`
	// Left is what the user has known of other repositories that the app followed before, by their
	// names. An undo can lead back to one.
	Left map[string]Origin `json:"left,omitempty"`
}

// Origin is where the user has got an app, and the file there.
type Origin struct {
	From Source `json:"from"`
	Base string `json:"base"`
}

// in returns what is known about a repository, which can be another one than before.
func (u Upstream) in(repository string) Upstream {
	if u.From.Repository == repository {
		return u
	}
	left := maps.Clone(u.Left)
	if left == nil {
		left = map[string]Origin{}
	}
	if u.From.Repository != "" {
		left[u.From.Repository] = Origin{From: u.From, Base: u.Base}
	}
	again := left[repository]
	delete(left, repository)
	return Upstream{From: again.From, Base: again.Base, Left: left}
}

// LookUpstream looks for the newest Compose file of an app. known is what it has found before.
func (a *Apps) LookUpstream(ctx context.Context, app App, known Upstream) (Upstream, error) {
	name := app.Source.Repository
	known = known.in(name)
	source, release, err := a.newest(ctx, name)
	if err != nil {
		return Upstream{}, err
	}
	// The latest release can be one for an older version, and an app never goes back by itself.
	if own := app.Source.Ref; registry.IsVersion(release) && registry.After(release, []string{own}) != (registry.Newer{}) {
		source.Ref, release = own, own
	}
	found := Upstream{From: Source{Repository: name, Ref: app.Source.Ref}, Ref: source.Ref, Releases: release != "", Left: known.Left}
	if release != "" && known.File != "" && known.Ref == release {
		// The file of a release stays the same, and without a token GitHub answers only a few
		// requests in an hour.
		found.Compose, found.File = known.Compose, known.File
	}
	if found.Compose == "" {
		if found.Compose, found.File, err = a.composeFile(ctx, name, found.Ref); err != nil {
			return Upstream{}, err
		}
	}
	if found.Compose == "" { // It can come back, and only known has the file before that.
		known.Compose = ""
		return known, nil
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
		if found.Base, _, err = a.composeFile(ctx, name, found.From.Ref); err != nil {
			return Upstream{}, err
		}
		found.Base = cmp.Or(found.Base, found.Compose)
	}
	if found.Compose == cmp.Or(app.Source.Compose, found.Base) {
		if found.Compose == known.Compose { // An undo needs them again.
			found.Images = known.Images
		}
		return found, nil
	}
	file, err := Parse(found.Compose)
	if err != nil {
		return Upstream{}, err
	}
	found.Images, _, err = a.imagesFor(ctx, name, release, file)
	return found, err
}

// composeFile returns the Compose file at the top of a repository and its name, or empty texts.
func (a *Apps) composeFile(ctx context.Context, name, ref string) (content, file string, err error) {
	files, err := a.GitHub.Files(ctx, name, ref)
	file = composeIn(files)
	if err != nil || file == "" {
		return "", "", err
	}
	content, err = a.GitHub.File(ctx, name, file, ref)
	return content, file, err
}

// SourceIn returns the newest source in a repository, which must have a Compose file.
func (a *Apps) SourceIn(ctx context.Context, repository string) (Source, error) {
	name, err := github.Name(repository)
	if err != nil {
		return Source{}, err
	}
	source, _, err := a.newest(ctx, name)
	if err != nil {
		return Source{}, err
	}
	content, _, err := a.composeFile(ctx, name, source.Ref)
	if err == nil && content == "" {
		err = fault.Newf("%s has no Compose file", name)
	}
	return source, err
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

// seen returns the file of the repository at which the user has last looked, or an empty text
// if that is not known.
func (u Upstream) seen(app App) string {
	switch {
	case u.From.Repository != app.Source.Repository:
		return ""
	case app.Source.Compose == "" && u.From == app.Source:
		return u.Base
	}
	return app.Source.Compose
}

// Changed reports whether there is something new for an app.
func (u Upstream) Changed(app App) bool {
	seen := u.seen(app)
	return seen != "" && u.Compose != "" && !text.Same(seen, u.Compose)
}

// Change returns what is new for an app, or nil.
func (u Upstream) Change(app App) *SourceChange {
	if !u.Changed(app) {
		return nil
	}
	change := &SourceChange{
		ID:      fmt.Sprintf("%x", sha256.Sum256([]byte(u.Compose)))[:16],
		Source:  Source{Repository: u.From.Repository, Ref: u.Ref, Compose: u.Compose},
		Changes: text.Diff(u.seen(app), u.Compose),
	}
	change.Compose, change.Conflicts = u.merge(u.seen(app), app.Compose)
	return change
}

// merge makes the changes since a file of the repository in that of the app.
func (u Upstream) merge(seen, own string) (merged string, conflicts []string) {
	before, err := Parse(seen)
	after, afterErr := Parse(u.Compose)
	mine, ownErr := Parse(own)
	if errors.Join(err, afterErr, ownErr) != nil {
		return text.Merge(seen, u.Compose, own)
	}
	// The file of the app names the images that GitHub has built from the repository, and an
	// update changes them there. Others change with the file of the repository.
	named := map[string]bool{}
	for _, service := range after.building() {
		image := after.image(service)
		named[service] = image != "" && image == u.Images[service]
	}
	anew := false
	for _, file := range []*File{before, after} {
		for _, service := range file.building() {
			anew = true
			image := cmp.Or(mine.image(service), u.Images[service])
			if named[service] {
				image = cmp.Or(file.image(service), image)
			}
			if image != "" {
				_ = file.SetImage(service, image) // If not, the check of the Compose file says so.
			}
		}
	}
	// Whoever has not agreed to open ports must not get some.
	var ports []string
	if !mine.opens() && (before.opens() || after.opens()) {
		anew, ports = true, text.Diff(before.ports(), after.ports())
		before.ClosePorts(mine.exposed())
		after.ClosePorts(mine.exposed())
	}
	// Nodekeep may have written the file of the app anew, for example to close its ports. All
	// three then need this form, because lines that only look different would be conflicts.
	if !anew && text.Distance(before.String(), own) >= text.Distance(seen, own) {
		return text.Merge(seen, u.Compose, own)
	}
	merged, conflicts = text.Merge(before.String(), after.String(), mine.String())
	return merged, append(conflicts, ports...)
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
	// The label can come from the image on which this one is built.
	for _, tag := range []string{r.Tag, config.Labels["org.opencontainers.image.version"]} {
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
