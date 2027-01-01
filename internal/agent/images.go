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
	// guessed tells that only the repository says what it belongs to.
	guessed bool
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

// imageNeeds are all needs by the name of the image, as sameImage has it.
type imageNeeds struct {
	byName map[string][]imageNeed
	// open are the needs of images of which nobody knows the whole name.
	open []openNeed
	// past are what has run with other images before, and no version says with which.
	past []openNeed
	// families are the needs of any image of a repository.
	families map[string]imageNeed
}

// openNeed is a need of one of several images.
type openNeed struct {
	imageNeed
	fits func(name string) bool
}

func (o openNeed) fitsOne(image docker.Image) bool {
	return slices.ContainsFunc(slices.Concat(image.Names, image.Digests), o.fits)
}

func newImageNeeds() *imageNeeds {
	return &imageNeeds{byName: map[string][]imageNeed{}, families: map[string]imageNeed{}}
}

func (n *imageNeeds) add(reference string, need imageNeed) {
	repository := repositoryOf(reference)
	if before, known := n.families[repository]; !known || need.role < before.role {
		n.families[repository] = need
	}
	n.byName[sameImage(reference)] = append(n.byName[sameImage(reference)], need)
}

// of returns what needs an image, the most important first.
func (n *imageNeeds) of(image docker.Image) []imageNeed {
	var found []imageNeed
	for _, name := range slices.Concat(image.Names, image.Digests) {
		found = append(found, n.byName[sameImage(name)]...)
	}
	for _, need := range n.open {
		if need.fitsOne(image) {
			found = append(found, need.imageNeed)
		}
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

// repositoryOf returns where all versions of an image are.
func repositoryOf(name string) string {
	r, err := registry.Parse(name)
	if err != nil {
		return name
	}
	return r.Registry + "/" + r.Repository
}

// imageUse is an image that a version of an app or a service starts with.
type imageUse struct {
	reference, image string
	// named tells that the file names it. Otherwise it only has a pin, because its name has variables.
	named bool
}

// imageVersion is what an app or a service has started with from a time on.
type imageVersion struct {
	uses []imageUse
	// variable are the images that have variables in their names, as the file has them.
	variable []string
	from     time.Time
}

func (v imageVersion) same(other imageVersion) bool {
	return slices.Equal(v.uses, other.uses) && slices.Equal(v.variable, other.variable)
}

// imageVersions remembers the images of versions, which never change.
type imageVersions struct{ known sync.Map }

// of returns the images of a version, whose document may come without its content.
func (v *imageVersions) of(ctx context.Context, db *store.Store, document store.Document) (imageVersion, error) {
	type key struct {
		kind, name string
		version    int
	}
	id := key{document.Kind, document.Name, document.Version}
	if version, ok := v.known.Load(id); ok {
		return version.(imageVersion), nil
	}
	var version imageVersion
	if document.Kind == platform.KindService {
		release, _, err := store.LoadVersion[platform.Release](ctx, db, document.Kind, document.Name, document.Version)
		if err != nil {
			return version, err
		}
		if release.Image != "" {
			version.uses = usesOf(release.Image, release.Pin)
		}
	} else {
		app, _, err := store.LoadVersion[apps.App](ctx, db, document.Kind, document.Name, document.Version)
		if err != nil {
			return version, err
		}
		version = imagesOfApp(app)
	}
	version.from = document.CreatedAt
	v.known.Store(id, version)
	return version, nil
}

func imagesOfApp(app apps.App) imageVersion {
	var version imageVersion
	var names []string
	if file, err := apps.Parse(app.Compose); err == nil {
		names = file.Images()
	}
	for _, name := range names {
		if strings.Contains(name, "$") {
			version.variable = append(version.variable, name)
		} else {
			version.uses = append(version.uses, usesOf(name, app.Images[name])...)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(app.Images)) {
		if !slices.Contains(names, name) {
			for _, use := range usesOf(name, app.Images[name]) {
				use.named = false
				version.uses = append(version.uses, use)
			}
		}
	}
	return version
}

// usesOf returns the images that a pin stands for. One with newer packages is made of that of the
// registry, which the next patch needs too.
func usesOf(image string, pin platform.Pin) []imageUse {
	return slices.Compact([]imageUse{{pin.Reference(image), image, true}, {pin.Base().Reference(image), image, true}})
}

// imageValues are what the variables of an app stand for. They are not known while OpenBao does not
// answer.
type imageValues struct {
	values map[string]string
	known  bool
}

// addVariable adds the images that have variables in their names, and returns these names. It returns
// none if one of them is not clear. Then each image that could be meant counts.
func (n *imageNeeds) addVariable(need imageNeed, version imageVersion, values imageValues) []string {
	var names []string
	all := true
	for _, raw := range version.variable {
		name, _, ok := apps.ImageName(raw, values.values)
		if !ok || !values.known {
			need.image, all = "", false
			if need.role != roleOld {
				n.open = append(n.open, openNeed{need, apps.ImagePattern(raw).MatchString})
			}
			continue
		}
		names = append(names, name)
		// One with a pin has its own name then.
		if !slices.ContainsFunc(version.uses, func(use imageUse) bool { return use.image == name }) {
			need.image = name
			n.add(name, need)
		}
	}
	if !all {
		return nil
	}
	return names
}

// addVersions adds what the versions of an app or a service need, the newest first. A version with the
// same images as the one after it, such as one with another setting, is no step back for them.
func (n *imageNeeds) addVersions(need imageNeed, versions []imageVersion, values imageValues) {
	var replaced time.Time
	back, spare := 0, false
	for i, version := range versions {
		if i > 0 && !version.same(versions[i-1]) {
			back++
			replaced = versions[i-1].from
		}
		need.role, need.last = [...]nodekeepv1.ImageRole{roleInUse, roleOneBack, roleOld}[min(back, 2)], replaced
		// Nobody knows which value a secret had at that time, so an older version has that of today.
		names := n.addVariable(need, version, values)
		if i == 0 {
			for _, raw := range version.variable {
				if _, stored, ok := apps.ImageName(raw, values.values); ok && stored {
					n.past = append(n.past, openNeed{need, apps.ImagePattern(raw).MatchString})
				}
			}
		}
		for _, use := range version.uses {
			need := need
			need.image = use.image
			if !use.named {
				if i == 0 && len(names) > 0 && !slices.Contains(names, use.image) {
					// The way back only changes the secret, so the version has the image of before too.
					need.role, need.last, spare = roleOneBack, version.from, true
				} else if i > 0 && spare {
					need.role = roleOld
				}
			}
			n.add(use.reference, need)
		}
	}
}

// imageNeeds returns what all apps and services need, and have needed.
func (s *service) imageNeeds(ctx context.Context, all map[string]apps.App) (*imageNeeds, error) {
	needs := newImageNeeds()
	versions := func(kind, name string) ([]imageVersion, error) {
		documents, err := s.Store.VersionNumbers(ctx, kind, name)
		if err != nil {
			return nil, err
		}
		var list []imageVersion
		for _, document := range documents {
			version, err := s.imageVersions.of(ctx, s.Store, document)
			if err != nil {
				return nil, err
			}
			list = append(list, version)
		}
		return list, nil
	}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		list, err := versions(platform.KindApp, name)
		if err != nil {
			return nil, err
		}
		values := imageValues{known: true}
		if slices.ContainsFunc(list, func(version imageVersion) bool { return len(version.variable) > 0 }) {
			values.values, err = s.Apps.Values(ctx, name)
			values.known = err == nil
		}
		needs.addVersions(imageNeed{workload: name, title: all[name].Title}, list, values)
	}
	for _, service := range platform.Services {
		repository, need := repositoryOf(serverImages), imageNeed{role: roleOld, workload: service.Name, title: service.Title}
		if service.Image == "" {
			needs.families[repository] = need
		} else {
			list, err := versions(platform.KindService, service.Name)
			if err != nil {
				return nil, err
			}
			release, _, err := s.Platform.Release(ctx, service)
			if err != nil {
				return nil, err
			}
			own, current := imageVersion{uses: usesOf(service.Image, platform.Pin{})}, imageVersion{uses: usesOf(release.Image, release.Pin)}
			if len(list) == 0 || !list[0].same(current) { // A newer Nodekeep comes with a newer one.
				list = slices.Insert(list, 0, current)
			}
			if !list[len(list)-1].same(own) {
				list = append(list, own)
			}
			needs.addVersions(need, list, imageValues{known: true})
			repository = repositoryOf(release.Image)
		}
		// Only Nodekeep itself knows what came with the version of it before.
		needs.past = append(needs.past, openNeed{need, func(name string) bool { return repositoryOf(name) == repository }})
	}
	kept, err := s.kept(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range slices.Sorted(maps.Keys(kept)) {
		thing := kept[id]
		if thing.App == nil || thing.State == keptEnding {
			continue
		}
		version, values := imagesOfApp(thing.App.Record.App), imageValues{known: true}
		need := imageNeed{role: roleOneBack, workload: thing.Key, title: thing.Title, last: thing.At, until: thing.Until}
		if len(version.variable) > 0 {
			values = s.valuesOfKept(ctx, id, thing)
		}
		needs.addVariable(need, version, values)
		for _, use := range version.uses {
			need.image = use.image
			needs.add(use.reference, need)
		}
	}
	return needs, nil
}

// valuesOfKept returns what the variables of a removed app stand for. Its secrets have gone with it only
// if its data has.
func (s *service) valuesOfKept(ctx context.Context, id string, thing keptThing) imageValues {
	hidden, err := s.hiddenOf(ctx, id, thing)
	if err == nil && len(hidden.Values) == 0 {
		hidden.Values, err = s.Apps.Values(ctx, thing.Key)
	}
	return imageValues{hidden.Values, err == nil}
}

// imageLook is all that says what images are for.
type imageLook struct {
	containers []docker.Container
	needs      *imageNeeds
	all        map[string]apps.App
}

func (s *service) lookAtImages(ctx context.Context) (look imageLook, err error) {
	if look.containers, err = s.Docker.List(ctx); err != nil {
		return look, err
	}
	if look.all, err = s.Apps.All(ctx); err != nil {
		return look, err
	}
	look.needs, err = s.imageNeeds(ctx, look.all)
	return look, err
}

// describe says who needs an image. One that nobody needs has no role, or is an old version.
func (l imageLook) describe(image docker.Image) nodeImage {
	item := nodeImage{Image: image, title: image.Title()}
	for _, container := range l.containers {
		if container.ImageID != image.ID {
			continue
		}
		item.containers = append(item.containers, container.Name)
		if item.owner == "" {
			item.owner, item.workload = container.Name, container.Stack
			if app, ok := l.all[container.Stack]; ok {
				item.owner = app.Title
			} else if service, ok := platform.Find(container.Stack); ok {
				item.owner = service.Title
			} else {
				item.workload = ""
			}
		}
	}
	for i, need := range l.needs.of(image) {
		if i == 0 {
			item.role, item.title, item.until = need.role, cmp.Or(need.image, item.title), need.until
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
	return item
}

// needed reports whether something has to have the image.
func (i nodeImage) needed() bool {
	return i.role != nodekeepv1.ImageRole_IMAGE_ROLE_UNSPECIFIED && i.role != roleOld
}

// images returns all images with what they are for, the largest first, and how much space they take
// together.
func (s *service) images(ctx context.Context) ([]nodeImage, uint64, error) {
	images, space, err := s.Docker.Images(ctx)
	if err != nil {
		return nil, 0, err
	}
	look, err := s.lookAtImages(ctx)
	if err != nil {
		return nil, 0, err
	}
	used, err := store.OptionalFact[map[string]time.Time](ctx, s.Store, factImagesUsed, "all")
	if err != nil {
		return nil, 0, err
	}
	list := make([]nodeImage, 0, len(images))
	for _, image := range images {
		item := look.describe(image)
		if last := used[image.ID]; last.After(item.lastUse) {
			item.lastUse = last
		}
		if !item.needed() {
			if err := s.judge(ctx, &item, look.needs); err != nil {
				return nil, 0, err
			}
		}
		list = append(list, item)
	}
	look.needs.keepLast(list)
	return list, space, nil
}

// judge tells what an image is that nothing needs.
func (s *service) judge(ctx context.Context, item *nodeImage, needs *imageNeeds) error {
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
			item.guessed = true
			return nil
		}
	}
	return nil
}

// familyOfPatched finds out whose image with newer packages has a name, which only has the last part of
// the name of the other one.
func familyOfPatched(name string, needs *imageNeeds) (imageNeed, bool) {
	base, _, _ := strings.Cut(strings.TrimPrefix(name, docker.PatchedPrefix), ":")
	for _, repository := range slices.Sorted(maps.Keys(needs.families)) {
		if strings.HasSuffix(repository, "/"+base) {
			return needs.families[repository], true
		}
	}
	return imageNeed{}, false
}

// keepLast keeps the image that something has used before its one of today, where no version says which
// one that was: the one that was in use last.
func (n *imageNeeds) keepLast(images []nodeImage) {
	for _, past := range n.past {
		last := -1
		for i, image := range images {
			if !past.fitsOne(image.Image) {
				continue
			}
			stays := image.role == roleOneBack && slices.Contains(image.keptFor, past.title)
			mayBe := image.goes() && (image.workload == "" || image.guessed || image.workload == past.workload)
			if !stays && !mayBe {
				continue
			}
			if last < 0 || cmp.Or(image.lastUse.Compare(images[last].lastUse), image.CreatedAt.Compare(images[last].CreatedAt)) > 0 {
				last = i
			}
		}
		if last < 0 || images[last].role == roleOneBack {
			continue
		}
		images[last].role, images[last].owner, images[last].workload = roleOneBack, past.title, past.workload
		if _, ok := platform.Find(past.workload); !ok { // Undo does not bring back what a version of Nodekeep comes with.
			images[last].keptFor = []string{past.title}
		}
	}
}

// goes reports whether a clean-up takes the image.
func (i nodeImage) goes() bool { return i.role == roleOld || i.role == roleUnused }

// appChanges reports whether an app or a service changes right now. It can have just got the image that
// it is about to start with, and only says so in the end.
func (s *service) appChanges() bool {
	return s.Changes.Claimed(func(lock string) bool { return strings.HasPrefix(lock, workloadLock("")) })
}

var errAppChanges = fault.New("An app is changing right now, and may need an old image. Try again after that.")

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

func cleaningOf(images []nodeImage, sizes sizing) cleaning {
	var c cleaning
	c.old = only(images, func(image nodeImage) bool { return image.role == roleOld })
	c.unused = only(images, func(image nodeImage) bool { return image.role == roleUnused })
	_, c.oldBytes = sizes.together(c.old)
	_, all := sizes.together(slices.Concat(c.old, c.unused))
	c.unusedBytes = all - min(all, c.oldBytes)
	return c
}

func (s *service) ListImages(ctx context.Context, _ *connect.Request[nodekeepv1.ListImagesRequest]) (*connect.Response[nodekeepv1.ListImagesResponse], error) {
	images, space, err := s.images(ctx)
	if err != nil {
		return nil, err
	}
	sizes, err := s.sizing(ctx, images)
	if err != nil {
		return nil, err
	}
	clean := cleaningOf(images, sizes)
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
		_, removable := sizes.together(only(members, nodeImage.goes))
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
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	images, err := s.Docker.ImageIDs(ctx)
	if err != nil {
		return err
	}
	now, changed := map[string]time.Time{}, false
	for _, id := range images {
		last := before[id]
		isUsed := slices.ContainsFunc(containers, func(c docker.Container) bool { return c.ImageID == id })
		if isUsed && time.Since(last) > usedAgain {
			last, changed = time.Now(), true
		}
		if !last.IsZero() {
			now[id] = last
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
	case image.role == roleOneBack && len(image.keptFor) == 0:
		return fault.New("Nodekeep goes back to this image if an update fails.")
	case image.role == roleOneBack:
		return fault.Newf("Undo of %s needs this image.", image.keptFor[0])
	case s.appChanges():
		return errAppChanges
	}
	return nil
}

// unneededImage returns an image that can go.
func (s *service) unneededImage(ctx context.Context, id string) (nodeImage, error) {
	images, _, err := s.images(ctx)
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
		rests = append(rests, rest{title, nodekeepv1.StorageUseKind_STORAGE_USE_KIND_IMAGES, size, func(ctx context.Context, _ *change.Run) (uint64, error) {
			return s.removeUnneeded(ctx, images)
		}})
	}
	add("Old versions of images", clean.old, clean.oldBytes)
	add("Images that nothing uses", clean.unused, clean.unusedBytes)
	return rests
}

// removeUnneeded removes images, and returns how much space that has freed. Something can need one in
// the meantime, so it looks again before each of them.
func (s *service) removeUnneeded(ctx context.Context, chosen []nodeImage) (uint64, error) {
	now, _, err := s.images(ctx)
	if err != nil {
		return 0, err
	}
	images := map[string]docker.Image{}
	var ids []string
	for _, image := range now {
		if image.goes() && slices.ContainsFunc(chosen, func(other nodeImage) bool { return other.ID == image.ID }) {
			images[image.ID], ids = image.Image, append(ids, image.ID)
		}
	}
	return s.Docker.RemoveImages(ctx, ids, func(ctx context.Context, id string) (bool, error) {
		if s.appChanges() {
			return false, nil
		}
		look, err := s.lookAtImages(ctx)
		// An app that has begun in the meantime may need it too.
		return err == nil && !look.describe(images[id]).needed() && !s.appChanges(), err
	})
}
