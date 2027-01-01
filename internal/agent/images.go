package agent

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factImagesUsed is when something has used each image last, by its ID.
	factImagesUsed = "images-used"
	// usedAgain is how much later a use is before it is worth a new note.
	usedAgain  = time.Hour
	imagesLock = "images"
	// serverImages are the names of the images with the web interface, which each version of Nodekeep
	// makes itself.
	serverImages = "nodekeep-server"
)

const (
	roleInUse     = nodekeepv1.ImageRole_IMAGE_ROLE_IN_USE
	roleOneBack   = nodekeepv1.ImageRole_IMAGE_ROLE_ONE_BACK
	roleOld       = nodekeepv1.ImageRole_IMAGE_ROLE_OLD
	roleUnused    = nodekeepv1.ImageRole_IMAGE_ROLE_UNUSED
	roleBuiltHere = nodekeepv1.ImageRole_IMAGE_ROLE_BUILT_HERE
)

// nodeImage is an image with what it is for.
type nodeImage struct {
	docker.Image
	role nodekeepv1.ImageRole
	// title is what the user calls it, and owner the title of what it belongs to. workload is the name
	// of that if it is an app or a service.
	title, owner, workload string
	containers, keptFor    []string
	// until is how long the removed app that needs it is kept, or zero.
	until   time.Time
	lastUse time.Time
	patched bool
}

// imageNeed says that an app or a service needs an image, or has needed it.
type imageNeed struct {
	role            nodekeepv1.ImageRole
	workload, title string
	// image is what the user calls it.
	image string
	// last is when the next version has taken its place.
	last, until time.Time
}

// imageNeeds are all needs by the name of the image, as sameImage has it, or by its repository if it
// is not clear which of its images are meant.
type imageNeeds struct {
	byName, byRepository map[string][]imageNeed
	// families are the needs of any image of a repository.
	families map[string]imageNeed
}

func (n imageNeeds) add(reference string, need imageNeed) {
	repository := repositoryOf(reference)
	if before, known := n.families[repository]; !known || need.role < before.role {
		n.families[repository] = need
	}
	// Only Docker Compose knows the value of a variable. Until then it can be any of them.
	if strings.Contains(reference, "$") {
		n.byRepository[repository] = append(n.byRepository[repository], need)
		return
	}
	n.byName[sameImage(reference)] = append(n.byName[sameImage(reference)], need)
}

// of returns what needs an image, the most important first.
func (n imageNeeds) of(image docker.Image) []imageNeed {
	var found []imageNeed
	for _, name := range slices.Concat(image.Names, image.Digests) {
		found = append(found, n.byName[sameImage(name)]...)
		found = append(found, n.byRepository[repositoryOf(name)]...)
	}
	slices.SortStableFunc(found, func(a, b imageNeed) int { return cmp.Compare(a.role, b.role) })
	return found
}

// sameImage returns the name of an image in the form that all others of it have too.
func sameImage(name string) string {
	r, err := registry.Parse(name)
	if err != nil {
		return name
	}
	if r.Digest != "" { // Docker ignores the tag then.
		return r.Registry + "/" + r.Repository + "@" + r.Digest
	}
	return r.Registry + "/" + r.Repository + ":" + r.Tag
}

// repositoryOf returns where all versions of an image are. The name can have variables in its version.
func repositoryOf(name string) string {
	name, _, _ = strings.Cut(name, "$")
	r, err := registry.Parse(strings.TrimRight(name, ":@"))
	if err != nil {
		return name
	}
	return r.Registry + "/" + r.Repository
}

// imageUse is an image that a version of an app or a service starts with.
type imageUse struct{ reference, image string }

// imageVersions remembers the images of versions, which never change.
type imageVersions struct{ known sync.Map }

func (v *imageVersions) of(document store.Document) ([]imageUse, error) {
	type key struct {
		kind, name string
		version    int
	}
	id := key{document.Kind, document.Name, document.Version}
	if uses, ok := v.known.Load(id); ok {
		return uses.([]imageUse), nil
	}
	pins := map[string]platform.Pin{}
	if document.Kind == platform.KindService {
		release, err := store.Decode[platform.Release](document)
		if err != nil {
			return nil, err
		}
		if release.Image != "" {
			pins[release.Image] = release.Pin
		}
	} else {
		app, err := store.Decode[apps.App](document)
		if err != nil {
			return nil, err
		}
		pins = imagesOfApp(app)
	}
	uses := usesOf(pins)
	v.known.Store(id, uses)
	return uses, nil
}

// imagesOfApp returns the pins of all images of an app, which are empty for most of them.
func imagesOfApp(app apps.App) map[string]platform.Pin {
	pins := maps.Clone(app.Images)
	if pins == nil {
		pins = map[string]platform.Pin{}
	}
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return pins
	}
	for _, image := range file.Images() {
		if _, ok := pins[image]; !ok {
			pins[image] = platform.Pin{}
		}
	}
	return pins
}

// usesOf returns the images that pins stand for. One with newer packages is made of that of the
// registry, which the next patch needs too.
func usesOf(pins map[string]platform.Pin) []imageUse {
	var uses []imageUse
	for image, pin := range pins {
		uses = append(uses, imageUse{pin.Reference(image), image}, imageUse{pin.Base().Reference(image), image})
	}
	slices.SortFunc(uses, func(a, b imageUse) int { return cmp.Compare(a.reference, b.reference) })
	return slices.Compact(uses)
}

// imageVersion is what an app or a service has started with from a time on.
type imageVersion struct {
	uses []imageUse
	from time.Time
}

// addVersions adds what the versions of an app or a service need, the newest first. A version with the
// same images as the one after it, such as one with another setting, is no step back for them.
func (n imageNeeds) addVersions(need imageNeed, versions []imageVersion) {
	var replaced time.Time
	back := 0
	for i, version := range versions {
		if i > 0 && !slices.Equal(version.uses, versions[i-1].uses) {
			back++
			replaced = versions[i-1].from
		}
		need.last = replaced
		switch back {
		case 0:
			need.role = roleInUse
		case 1:
			need.role = roleOneBack
		default:
			need.role = roleOld
		}
		for _, use := range version.uses {
			need.image = use.image
			n.add(use.reference, need)
		}
	}
}

// imageNeeds returns what all apps and services need, and have needed.
func (s *service) imageNeeds(ctx context.Context) (imageNeeds, error) {
	needs := imageNeeds{map[string][]imageNeed{}, map[string][]imageNeed{}, map[string]imageNeed{}}
	versions := func(kind, name string) ([]imageVersion, error) {
		documents, err := s.Store.Versions(ctx, kind, name, -1)
		if err != nil {
			return nil, err
		}
		var list []imageVersion
		for _, document := range documents {
			uses, err := s.imageVersions.of(document)
			if err != nil {
				return nil, err
			}
			list = append(list, imageVersion{uses, document.CreatedAt})
		}
		return list, nil
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return needs, err
	}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		list, err := versions(platform.KindApp, name)
		if err != nil {
			return needs, err
		}
		needs.addVersions(imageNeed{workload: name, title: all[name].Title}, list)
	}
	for _, service := range platform.Services {
		need := imageNeed{workload: service.Name, title: service.Title}
		if service.Image == "" {
			need.role = roleOld
			needs.families[repositoryOf(serverImages)] = need
			continue
		}
		list, err := versions(platform.KindService, service.Name)
		if err != nil {
			return needs, err
		}
		release, _, err := s.Platform.Release(ctx, service)
		if err != nil {
			return needs, err
		}
		own := usesOf(map[string]platform.Pin{service.Image: {}})
		current := usesOf(map[string]platform.Pin{release.Image: release.Pin})
		if len(list) == 0 || !slices.Equal(list[0].uses, current) { // A newer Nodekeep comes with a newer one.
			list = slices.Insert(list, 0, imageVersion{uses: current})
		}
		if !slices.Equal(list[len(list)-1].uses, own) {
			list = append(list, imageVersion{uses: own})
		}
		needs.addVersions(need, list)
	}
	kept, err := s.kept(ctx)
	if err != nil {
		return needs, err
	}
	for _, id := range slices.Sorted(maps.Keys(kept)) {
		thing := kept[id]
		if thing.App == nil || thing.State == keptEnding {
			continue
		}
		for _, use := range usesOf(imagesOfApp(thing.App.Record.App)) {
			needs.add(use.reference, imageNeed{role: roleOneBack, workload: thing.Key, title: thing.Title, image: use.image, last: thing.At, until: thing.Until})
		}
	}
	return needs, nil
}

// images returns all images with what they are for, the largest first.
func (s *service) images(ctx context.Context) ([]nodeImage, error) {
	images, err := s.Docker.Images(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	needs, err := s.imageNeeds(ctx)
	if err != nil {
		return nil, err
	}
	used, err := store.OptionalFact[map[string]time.Time](ctx, s.Store, factImagesUsed, "all")
	if err != nil {
		return nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	list := make([]nodeImage, 0, len(images))
	for _, image := range images {
		item := nodeImage{Image: image, title: image.Title(), lastUse: used[image.ID]}
		found := needs.of(image)
		for _, container := range containers {
			if container.ImageID != image.ID {
				continue
			}
			item.containers = append(item.containers, container.Name)
			if item.owner == "" {
				item.owner, item.workload = container.Name, container.Stack
				if app, ok := all[container.Stack]; ok {
					item.owner = app.Title
				} else if service, ok := platform.Find(container.Stack); ok {
					item.owner = service.Title
				} else {
					item.workload = ""
				}
			}
		}
		for i, need := range found {
			if i == 0 {
				item.role, item.title, item.until = need.role, need.image, need.until
				if item.owner == "" {
					item.owner, item.workload = need.title, need.workload
				}
			}
			if need.role != roleOld && !slices.Contains(item.keptFor, need.title) {
				item.keptFor = append(item.keptFor, need.title)
			}
			if need.last.After(item.lastUse) {
				item.lastUse = need.last
			}
		}
		if len(item.containers) > 0 {
			item.role, item.keptFor, item.until = roleInUse, nil, time.Time{}
		}
		item.patched = slices.ContainsFunc(image.Names, func(name string) bool { return strings.HasPrefix(name, docker.PatchedPrefix) })
		if item.role == nodekeepv1.ImageRole_IMAGE_ROLE_UNSPECIFIED || item.role == roleOld {
			if err := s.judge(ctx, &item, needs); err != nil {
				return nil, err
			}
		}
		list = append(list, item)
	}
	s.keepLastServer(list)
	return list, nil
}

// judge tells what an image is that nothing needs.
func (s *service) judge(ctx context.Context, item *nodeImage, needs imageNeeds) error {
	ours := item.patched || slices.ContainsFunc(item.Names, func(name string) bool { return repositoryOf(name) == repositoryOf(serverImages) })
	if len(item.Names) > 0 && !ours {
		local, err := s.Docker.BuiltHere(ctx, item.Image)
		if err != nil && !errors.Is(err, docker.ErrNotFound) {
			return err
		}
		if local {
			item.role = roleBuiltHere
			return nil
		}
	}
	if item.role == roleOld {
		return nil
	}
	item.role = roleUnused
	for _, name := range slices.Concat(item.Names, item.Digests) {
		family, known := needs.families[repositoryOf(name)]
		if item.patched {
			family, known = familyOfPatched(name, needs)
		}
		if known {
			item.role, item.owner, item.workload = roleOld, family.title, family.workload
			return nil
		}
	}
	return nil
}

// familyOfPatched finds out whose image with newer packages has a name, which only has the last part of
// the name of the other one.
func familyOfPatched(name string, needs imageNeeds) (imageNeed, bool) {
	base, _, _ := strings.Cut(strings.TrimPrefix(name, docker.PatchedPrefix), ":")
	for _, repository := range slices.Sorted(maps.Keys(needs.families)) {
		if strings.HasSuffix(repository, "/"+base) {
			return needs.families[repository], true
		}
	}
	return imageNeed{}, false
}

// keepLastServer keeps the web interface of the version of Nodekeep before this one.
func (s *service) keepLastServer(images []nodeImage) {
	last := -1
	for i, image := range images {
		if image.role == roleOld && image.workload == platform.Nodekeep && (last < 0 || image.CreatedAt.After(images[last].CreatedAt)) {
			last = i
		}
	}
	if last >= 0 {
		images[last].role, images[last].keptFor = roleOneBack, []string{images[last].owner}
	}
}

// goesWithCleanUp reports whether a clean-up takes an image. While an app changes, it can have just got the
// image that it is about to start with.
func (s *service) goesWithCleanUp(image nodeImage) bool {
	if image.role != roleOld && image.role != roleUnused {
		return false
	}
	return !s.Changes.Claimed(func(lock string) bool {
		name, ok := strings.CutPrefix(lock, workloadLock(""))
		return ok && (image.workload == "" || name == image.workload)
	})
}

// imageLayers remembers the layers of images, which never change.
type imageLayers struct{ known sync.Map }

func (l *imageLayers) of(ctx context.Context, client *docker.Client, image docker.Image) ([]docker.Layer, error) {
	if layers, ok := l.known.Load(image.ID); ok {
		return layers.([]docker.Layer), nil
	}
	layers, err := client.Layers(ctx, image.ID, image.Size)
	if errors.Is(err, docker.ErrNotFound) { // It has just gone.
		return nil, nil
	}
	if err == nil {
		l.known.Store(image.ID, layers)
	}
	return layers, err
}

// sizing counts how much space images take together.
type sizing struct {
	layers map[string][]docker.Layer // by the ID of the image
	holds  map[string]int            // how many images have a layer
}

func (s *service) sizing(ctx context.Context, images []nodeImage) (sizing, error) {
	result := sizing{map[string][]docker.Layer{}, map[string]int{}}
	for _, image := range images {
		if image.Own >= image.Size { // It shares nothing.
			continue
		}
		layers, err := s.imageLayers.of(ctx, s.Docker, image.Image)
		if err != nil {
			return result, err
		}
		result.layers[image.ID] = layers
		for _, layer := range layers {
			result.holds[layer.Chain]++
		}
	}
	return result, nil
}

// together returns how much space images take, and how much of that the removal of all of them frees.
func (s sizing) together(images []nodeImage) (size, freed uint64) {
	held, sizes := map[string]int{}, map[string]uint64{}
	for _, image := range images {
		size, freed = size+image.Own, freed+image.Own
		for _, layer := range s.layers[image.ID] {
			held[layer.Chain]++
			sizes[layer.Chain] = max(sizes[layer.Chain], layer.Size)
		}
	}
	for chain, count := range held {
		if s.holds[chain] < 2 { // It is a part of what the image has alone.
			continue
		}
		size += sizes[chain]
		if s.holds[chain] == count {
			freed += sizes[chain]
		}
	}
	return size, freed
}

func only(images []nodeImage, keep func(nodeImage) bool) []nodeImage {
	return slices.DeleteFunc(slices.Clone(images), func(image nodeImage) bool { return !keep(image) })
}

// cleaning is what a clean-up does with the images.
type cleaning struct {
	old, unused           []nodeImage
	oldBytes, unusedBytes uint64
}

func (s *service) cleaning(images []nodeImage, sizes sizing) cleaning {
	var c cleaning
	c.old = only(images, func(image nodeImage) bool { return image.role == roleOld && s.goesWithCleanUp(image) })
	c.unused = only(images, func(image nodeImage) bool { return image.role == roleUnused && s.goesWithCleanUp(image) })
	_, c.oldBytes = sizes.together(c.old)
	_, all := sizes.together(slices.Concat(c.old, c.unused))
	c.unusedBytes = all - min(all, c.oldBytes)
	return c
}

func (s *service) ListImages(ctx context.Context, _ *connect.Request[nodekeepv1.ListImagesRequest]) (*connect.Response[nodekeepv1.ListImagesResponse], error) {
	images, err := s.images(ctx)
	if err != nil {
		return nil, err
	}
	sizes, err := s.sizing(ctx, images)
	if err != nil {
		return nil, err
	}
	space, err := s.Docker.LayersSize(ctx)
	if err != nil {
		return nil, err
	}
	clean := s.cleaning(images, sizes)
	response := &nodekeepv1.ListImagesResponse{SizeBytes: space, OldBytes: clean.oldBytes, UnusedBytes: clean.unusedBytes}
	type group struct {
		owner string
		built bool
	}
	groups := map[group][]nodeImage{}
	for _, image := range images {
		signers, err := store.OptionalFact[[]string](ctx, s.Store, factSigners, image.ID)
		if err != nil {
			return nil, err
		}
		item := &nodekeepv1.Image{
			Id: image.ID, Names: image.Names, CreateTime: timestamppb.New(image.CreatedAt), SizeBytes: image.Size, OwnBytes: image.Own,
			Containers: image.containers, KeptFor: image.keptFor, Role: image.role, Owner: image.owner, Title: image.title, Patched: image.patched, Signers: signers,
		}
		if image.role != roleInUse && !image.lastUse.IsZero() {
			item.LastUseTime = timestamppb.New(image.lastUse)
		}
		if !image.until.IsZero() {
			item.KeepUntil = timestamppb.New(image.until)
		}
		if image.role != roleBuiltHere && !image.patched && len(image.Digests) > 0 {
			_, item.Digest, _ = strings.Cut(image.Digests[0], "@")
		}
		response.Images = append(response.Images, item)
		key := group{image.owner, image.role == roleBuiltHere}
		groups[key] = append(groups[key], image)
	}
	for key, members := range groups {
		size, _ := sizes.together(members)
		_, removable := sizes.together(only(members, s.goesWithCleanUp))
		response.Groups = append(response.Groups, &nodekeepv1.ImageGroup{Owner: key.owner, SizeBytes: size, RemovableBytes: removable, BuiltHere: key.built})
	}
	slices.SortFunc(response.Groups, func(a, b *nodekeepv1.ImageGroup) int {
		return cmp.Or(cmp.Compare(b.GetRemovableBytes(), a.GetRemovableBytes()), cmp.Compare(b.GetSizeBytes(), a.GetSizeBytes()), strings.Compare(a.GetOwner(), b.GetOwner()))
	})
	return connect.NewResponse(response), nil
}

// noteImages remembers when something has used each image last. It only writes what is new by an hour.
func (s *service) noteImages(ctx context.Context) error {
	before, err := store.OptionalFact[map[string]time.Time](ctx, s.Store, factImagesUsed, "all")
	if err != nil {
		return err
	}
	images, err := s.images(ctx)
	if err != nil {
		return err
	}
	now, changed := map[string]time.Time{}, false
	for _, image := range images {
		last := before[image.ID]
		if len(image.containers) > 0 && time.Since(last) > usedAgain {
			last, changed = time.Now(), true
		}
		if !last.IsZero() {
			now[image.ID] = last
		}
	}
	if !changed && len(now) == len(before) {
		return nil
	}
	return s.Store.SaveFact(ctx, factImagesUsed, "all", now)
}

// needsImage says why an image has to stay, or returns nil.
func (s *service) needsImage(image nodeImage) error {
	switch {
	case len(image.containers) > 0:
		return fault.Newf("%s runs with this image.", image.containers[0])
	case image.role == roleInUse:
		return fault.Newf("%s starts with this image.", image.keptFor[0])
	case image.role == roleOneBack && image.workload == platform.Nodekeep:
		return fault.New("Nodekeep goes back to this image if an update fails.")
	case image.role == roleOneBack:
		return fault.Newf("Undo of %s needs this image.", image.keptFor[0])
	case image.role != roleBuiltHere && !s.goesWithCleanUp(image):
		return fault.New("An app is changing right now, and may need this image. Try again after that.")
	}
	return nil
}

// unneededImage returns an image that can go.
func (s *service) unneededImage(ctx context.Context, id string) (nodeImage, error) {
	images, err := s.images(ctx)
	if err != nil {
		return nodeImage{}, err
	}
	i := slices.IndexFunc(images, func(image nodeImage) bool { return image.ID == id })
	if i < 0 {
		return nodeImage{}, fault.New("This image is not here any more.")
	}
	return images[i], s.needsImage(images[i])
}

func (s *service) planRemoveImage(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	image, err := s.unneededImage(ctx, c.GetRemoveImage().GetId())
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Remove " + image.title, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_DOCKER}, Locks: []string{imagesLock}, Final: image.role == roleBuiltHere,
		Differences: []*nodekeepv1.Difference{{Label: "Free again", After: text.Size(image.Own)}},
		Steps: []change.Step{{Title: "Remove " + image.title, Do: func(ctx context.Context, run *change.Run) error {
			// Docker would take away its other names before it refuses the last one.
			if _, err := s.unneededImage(ctx, image.ID); err != nil {
				return err
			}
			freed, err := s.Docker.RemoveImages(ctx, []string{image.ID}, func(context.Context, string) (bool, error) { return true, nil })
			run.SetSummary("Freed " + text.Size(freed) + ".")
			return err
		}}},
	}
	if image.role == roleBuiltHere {
		plan.Warnings = []string{"It was built here, and no registry has it. Nobody can bring it back."}
	}
	return plan, nil
}

// imageRests are the images that a clean-up removes.
func (s *service) imageRests(clean cleaning) []rest {
	var rests []rest
	add := func(title string, images []nodeImage, size uint64) {
		if len(images) == 0 { // Those that share all they have with others take no space of their own.
			return
		}
		var ids []string
		for _, image := range images {
			ids = append(ids, image.ID)
		}
		rests = append(rests, rest{title, nodekeepv1.StorageUseKind_STORAGE_USE_KIND_IMAGES, size, func(ctx context.Context, _ *change.Run) (uint64, error) {
			return s.Docker.RemoveImages(ctx, ids, func(ctx context.Context, id string) (bool, error) {
				images, err := s.images(ctx) // Something can need one in the meantime.
				if err != nil {
					return false, err
				}
				i := slices.IndexFunc(images, func(image nodeImage) bool { return image.ID == id })
				return i >= 0 && s.goesWithCleanUp(images[i]), nil
			})
		}})
	}
	add("Old versions of images", clean.old, clean.oldBytes)
	add("Images that nothing uses", clean.unused, clean.unusedBytes)
	return rests
}
