package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/postgres"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	factVersions = "versions" // a versionCheck, by the name of an image
	factLooked   = "looked"   // when Nodekeep has looked for images the last time
	// unknownFor is how long a registry can be without an answer until that is worth a word. Most
	// of the time, it is only the connection to the internet. minFailures are the times that
	// Nodekeep has asked until then, because the node can also have been off.
	unknownFor  = 24 * time.Hour
	minFailures = 3
	// maxTold is how many versions of an image in an app stay known after a message.
	maxTold = 20
)

// Why Nodekeep does not know whether there is a newer version.
const (
	failedRefused = "refused"
	failedMissing = "missing"
	failedAnswer  = "answer" // which can be another one in an hour
)

// versionCheck is what Nodekeep knows about the versions of an image.
type versionCheck struct {
	// At is when the registry has answered last.
	At time.Time `json:"at,omitzero"`
	// Local tells that the image was built on the node.
	Local bool `json:"local,omitempty"`
	// Unclear says why the tag cannot be compared with others.
	Unclear string `json:"unclear,omitempty"`
	// OtherData says that there is a version that the data of a database does not fit.
	OtherData string `json:"other_data,omitempty"`
	// Majors are the best tags of a PostgreSQL with another first number, the newest one last.
	Majors []string `json:"majors,omitempty"`

	// Since is when the registry has not answered for the first time since then. Failures counts
	// how often, and Why and Problem say what was wrong the last time.
	Since    time.Time `json:"since,omitzero"`
	Failures int       `json:"failures,omitempty"`
	Why      string    `json:"why,omitempty"`
	Problem  string    `json:"problem,omitempty"`
}

// passing reports whether the problem may solve itself soon, so that what was known before still
// counts.
func (c versionCheck) passing() bool {
	return c.Why == failedAnswer && !c.At.IsZero() && time.Since(c.Since) < unknownFor
}

// lasts reports whether the registry has not answered for a long time.
func (c versionCheck) lasts() bool {
	return !c.Since.IsZero() && time.Since(c.Since) >= unknownFor && c.Failures >= minFailures
}

// failed returns the check after another one without an answer.
func (c versionCheck) failed(r registry.Reference, err error) versionCheck {
	if c.Since.IsZero() {
		c.Since = time.Now().UTC()
	}
	c.Failures++
	c.Why, c.Problem = failedAnswer, "Nodekeep could not ask for it. Its log says why."
	var public *fault.Error
	switch {
	case errors.Is(err, registry.ErrRefused) && r.Registry == "ghcr.io":
		c.Why, c.Problem = failedRefused, "GitHub refuses the token for images. It may have ended."
	case errors.Is(err, registry.ErrRefused):
		c.Why, c.Problem = failedRefused, text.Sentence(err.Error())
	case errors.Is(err, registry.ErrNotFound):
		c.Why, c.Problem = failedMissing, text.Sentence(err.Error())
	case errors.Is(err, registry.ErrLimited):
		c.Problem = nameOfRegistry(r) + " accepts no more requests for now."
	case errors.Is(err, registry.ErrSilent):
		c.Problem = nameOfRegistry(r) + " does not answer."
	case errors.As(err, &public):
		c.Problem = text.Sentence(err.Error())
	}
	return c
}

// nameOfRegistry returns the name by which people know a registry.
func nameOfRegistry(r registry.Reference) string {
	switch r.Registry {
	case registry.Hub:
		return "Docker Hub"
	case "ghcr.io":
		return "The registry of GitHub"
	}
	return "The registry " + r.Registry
}

// proto returns the check for the page of an image.
func (c versionCheck) proto(image string) *nodekeepv1.VersionCheck {
	result := &nodekeepv1.VersionCheck{State: nodekeepv1.VersionState_VERSION_STATE_COMPARED, OtherData: c.OtherData, Movable: c.OtherData != "" && len(c.Majors) > 0}
	if !c.At.IsZero() {
		result.CheckTime = timestamppb.New(c.At)
	}
	switch {
	case c.At.IsZero() && c.Since.IsZero():
		result.State = nodekeepv1.VersionState_VERSION_STATE_NEW
	case !c.Since.IsZero() && !c.passing():
		result.State, result.Reason, result.FailTime = nodekeepv1.VersionState_VERSION_STATE_UNCHECKED, c.Problem, timestamppb.New(c.Since)
		result.Token = readImage(image).Registry == "ghcr.io" && (c.Why == failedRefused || c.Why == failedMissing)
	case c.Local:
		result.State = nodekeepv1.VersionState_VERSION_STATE_LOCAL
	case c.Unclear != "":
		result.State, result.Reason = nodekeepv1.VersionState_VERSION_STATE_INCOMPARABLE, c.Unclear
	}
	return result
}

// saveCheck stores what a look at the registry has said about the versions of an image.
func (s *service) saveCheck(ctx context.Context, image string, check versionCheck, problem error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if problem != nil {
		before, err := store.OptionalFact[versionCheck](ctx, s.Store, factVersions, image)
		if err != nil {
			return err
		}
		check = before.failed(readImage(image), problem)
	} else {
		check.At = time.Now().UTC()
	}
	return s.Store.SaveFact(ctx, factVersions, image, check)
}

// newerImage returns the image that can replace that of a target, or none, and what it has found
// out about others.
func (s *service) newerImage(ctx context.Context, asked *registry.Client, target *target) (newer newerImage, check versionCheck, err error) {
	reference, digests, err := s.digestsOf(ctx, target)
	if err != nil {
		return newer, check, err
	}
	if len(digests) == 0 {
		return newer, versionCheck{Local: true}, nil
	}
	// Nodekeep chooses the versions of the platform itself.
	choosable := target.kind == nodekeepv1.TargetKind_TARGET_KIND_APP
	listed := registry.IsVersion(reference.Tag) || choosable && !registry.IsChannel(reference.Tag)
	var tags []string
	all := true
	if listed {
		if tags, all, err = asked.TagsAfter(ctx, reference); err != nil {
			return newer, check, err
		}
	}
	after := registry.After(reference.Tag, tags)
	next := after.Same
	if choosable && after.Major != "" {
		if hasDatabase(target.image) {
			check.OtherData = otherData(target.image, registry.First(after.Major))
		} else {
			next = cmp.Or(next, after.Major)
		}
	}
	if choosable && listed {
		if check.Majors = postgres.Newer(target.image, tags); len(check.Majors) > 0 {
			check.OtherData = otherData(target.image, majorOf(target.image, check.Majors[len(check.Majors)-1]))
		}
	}
	if next != "" {
		wanted, err := registry.Parse(reference.With(next))
		if err != nil {
			return newer, check, err
		}
		digest, err := asked.Digest(ctx, wanted)
		return newerImage{Image: reference.With(next), Digest: digest}, check, err
	}
	if choosable && listed && check.OtherData == "" {
		check.Unclear = unclear(reference.Tag, tags, all)
	}
	if reference.Tag == "" {
		return newer, check, nil
	}
	pinned := reference.Digest != ""
	reference.Digest = ""
	digest, err := asked.Digest(ctx, reference)
	switch {
	case errors.Is(err, registry.ErrNotFound) && len(tags) > 0 && choosable:
		check.Unclear = "The registry does not have it any more." + newestOf(reference.Tag, tags, " %s is the newest one.", "")
		return newer, check, nil
	case err != nil || slices.Contains(digests, digest):
		return newer, check, err
	case pinned: // Somebody wants exactly this one.
		check.Unclear = cmp.Or(check.Unclear, "It names one exact build, and "+reference.Tag+" stands for another one now.")
		return newer, check, nil
	}
	return newerImage{Image: target.image, Digest: digest}, check, nil
}

// otherData says that there is a version of a database with another first number.
func otherData(image string, major int) string {
	title := fmt.Sprintf("%s %d", apps.DatabaseTitle(image), major)
	if (apps.Service{Image: image}).Database() == apps.Postgres {
		return title + " is there. Its data does not fit."
	}
	return title + " is there. Read its release notes before you change to it."
}

// unclear says why a tag that nothing follows cannot be compared with others, or nothing. all tells
// that these are all that the registry has.
func unclear(tag string, tags []string, all bool) string {
	switch {
	case tag == "":
		return newestOf(tag, tags, "It names only a digest. %s is the newest version.", "It names only a digest, and no version.")
	case registry.IsTest(tag) && strings.ContainsAny(tag, "0123456789"):
		return newestOf(tag, tags, "It names no finished version. %s is the newest one.", "It names no finished version.")
	case !registry.IsVersion(tag):
		return newestOf(tag, tags, "It names no version. %s is the newest one that does.", "It names no version.")
	}
	if beyond := registry.Beyond(tag, tags, time.Now()); beyond != "" {
		return beyond + " is there, but it has another form."
	}
	if !all {
		return "The registry has more versions than Nodekeep can read."
	}
	return ""
}

// newestOf puts the newest version among tags into a sentence, or returns the other one if there
// is none.
func newestOf(tag string, tags []string, sentence, without string) string {
	if newest := registry.Newest(tag, tags, time.Now()); newest != "" {
		return fmt.Sprintf(sentence, newest)
	}
	return without
}

// ListImageTags returns the versions of an image of an app that somebody can choose.
func (s *service) ListImageTags(ctx context.Context, req *connect.Request[nodekeepv1.ListImageTagsRequest]) (*connect.Response[nodekeepv1.ListImageTagsResponse], error) {
	title, images, err := s.imagesOf(ctx, req.Msg.GetApp(), req.Msg.GetService())
	if err != nil {
		return nil, err
	}
	image, err := choosableImage(req.Msg.GetApp(), title, images)
	if err != nil {
		return nil, err
	}
	reference := readImage(image)
	tags, err := s.Apps.Registry.Choice(ctx, reference)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListImageTagsResponse{Image: reference.Name(), Tags: tags, Database: hasDatabase(image)}
	if reference.Digest == "" { // With one, the tag can stand for another image now.
		response.Tag = reference.Tag
	}
	return connect.NewResponse(response), nil
}

// choosableImage returns the one of the images of an app whose version somebody can choose.
func choosableImage(name, title string, images []string) (string, error) {
	if _, ok := platform.Find(name); ok {
		return "", fault.Newf("Nodekeep chooses the version of %s itself. Only the newest one is possible.", title)
	}
	if len(images) != 1 {
		return "", fault.Newf("%s has several images. Say which service gets the version.", title)
	}
	return images[0], nil
}

// newVersions returns the versions of apps that the last look has found, all in one message. A
// new build of the same version is no news, and neither is one that may be from somebody else.
func (s *service) newVersions(ctx context.Context, known *told) ([]news, error) {
	at, err := store.OptionalFact[time.Time](ctx, s.Store, factLooked, "all")
	if err != nil || at.IsZero() || at.Equal(known.Looked) {
		return nil, err
	}
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	versions := map[string][]string{}
	titles := map[string]string{}
	var lines []string
	for _, target := range view.targets {
		for _, w := range target.workloads {
			if w.service != nil { // Nodekeep brings them itself.
				continue
			}
			name := w.name + " " + readImage(target.image).Name()
			if before, ok := known.Versions[name]; ok && versions[name] == nil { // Also after an update, in case somebody goes back.
				versions[name] = before
			}
			found := target.update
			if found == nil || found.kind != nodekeepv1.PatchKind_PATCH_KIND_VERSION || found.newer.Doubt != "" || slices.Contains(versions[name], found.to) {
				continue
			}
			told := append(slices.Clone(versions[name]), found.to)
			versions[name] = told[max(0, len(told)-maxTold):]
			lines, titles[w.name] = append(lines, titleIn(target, w)+" "+found.to), w.title
		}
	}
	names := slices.Collect(maps.Keys(titles))
	var message messages.Message
	switch {
	case len(lines) == 1:
		message = messages.Message{Title: lines[0] + " is there", Text: "Press Update in Nodekeep to install it.", Link: "/apps/" + names[0]}
	case len(names) == 1:
		message = messages.Message{Title: titles[names[0]] + " has new versions", Text: namedLines(lines), Link: "/apps/" + names[0]}
	case len(names) > 1:
		message = messages.Message{Title: fmt.Sprintf("%d apps have a new version", len(names)), Text: namedLines(lines), Link: "/apps"}
	}
	return []news{{aboutUpdates, message, len(lines) == 0, func() { known.Versions, known.Looked = versions, at }}}, nil
}

// versionProblems returns the registries that have not told the versions of some images for a day,
// and of which one the user knows that has told them since then. The keys start with prefix. Why a
// registry gives no answer can change from one hour to the next, so that is not part of them.
func (s *service) versionProblems(ctx context.Context, prefix string, workloads []workload, known map[string]lasting) (found map[string]problem, answers map[string]bool, err error) {
	checks, err := store.Facts[versionCheck](ctx, s.Store, factVersions)
	if err != nil {
		return nil, nil, err
	}
	found, answers = map[string]problem{}, map[string]bool{}
	failing := map[string]map[string]time.Time{}                          // the images of a registry, and since when
	titles, link := map[string]map[string][]string{}, map[string]string{} // of the apps, by the reason
	for _, w := range workloads {
		for _, image := range slices.Compact(slices.Sorted(slices.Values(imagesOfContainers(w.containers)))) {
			check, ok := checks[image]
			if !ok {
				continue
			}
			key := prefix + readImage(image).Registry
			if _, told := known[key].Of[image]; told && check.Since.IsZero() {
				answers[key] = true
			}
			if !check.lasts() {
				continue
			}
			if failing[key] == nil {
				failing[key], titles[key], link[key] = map[string]time.Time{}, map[string][]string{}, "/apps"
			}
			failing[key][image] = check.Since
			titles[key][check.Problem] = append(titles[key][check.Problem], w.title)
			if check.Why == failedRefused {
				link[key] = "/settings"
			}
		}
	}
	for key, images := range failing {
		var reasons []string
		for _, reason := range slices.Sorted(maps.Keys(titles[key])) {
			names := slices.Compact(slices.Sorted(slices.Values(titles[key][reason])))
			reasons = append(reasons, reason+" For a day, nobody knows whether there is something new for:\n"+namedLines(names))
		}
		found[key] = problem{lasting{Kind: aboutUpdates, Over: "Nodekeep looks for new versions again", Of: images}, messages.Message{
			Title: "Nodekeep cannot look for new versions", Text: strings.Join(reasons, "\n\n"), Link: link[key],
		}}
	}
	return found, answers, nil
}

func imagesOfContainers(containers []docker.Container) []string {
	images := make([]string, 0, len(containers))
	for _, container := range containers {
		images = append(images, container.Image)
	}
	return images
}
