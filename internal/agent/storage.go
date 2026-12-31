package agent

import (
	"context"
	"errors"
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

// keptVersions is of how many versions of an app the images stay: that which runs, and
// the one before, to go back to.
const keptVersions = 2

// usedImage is an image with the containers and the apps that need it.
type usedImage struct {
	docker.Image
	containers, keptFor []string
}

func (i usedImage) needed() bool { return len(i.containers) > 0 || len(i.keptFor) > 0 }

// title names an image for the user.
func (i usedImage) title() string {
	if len(i.Names) > 0 {
		return i.Names[0]
	}
	return strings.TrimPrefix(i.ID, "sha256:")[:12]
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

func (s *service) images(ctx context.Context) ([]usedImage, error) {
	images, err := s.Docker.Images(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	kept := map[string][]string{} // titles of apps by the name of the image
	for name, app := range all {
		versions, err := s.Store.Versions(ctx, platform.KindApp, name, keptVersions)
		if err != nil {
			return nil, err
		}
		for _, document := range versions {
			version, err := store.Decode[apps.App](document)
			if err != nil {
				return nil, err
			}
			file, err := apps.Parse(version.Compose)
			if err != nil {
				continue
			}
			for _, image := range file.Images() {
				names := []string{image}
				if pin, ok := version.Images[image]; ok {
					names = []string{pin.Reference(image), pin.Base().Reference(image)}
				}
				for _, name := range names {
					kept[sameImage(name)] = append(kept[sameImage(name)], app.Title)
				}
			}
		}
	}
	list := make([]usedImage, 0, len(images))
	for _, image := range images {
		item := usedImage{Image: image}
		for _, container := range containers {
			if container.ImageID == image.ID {
				item.containers = append(item.containers, container.Name)
			}
		}
		for _, name := range slices.Concat(image.Names, image.Digests) {
			item.keptFor = append(item.keptFor, kept[sameImage(name)]...)
		}
		slices.Sort(item.keptFor)
		item.keptFor = slices.Compact(item.keptFor)
		list = append(list, item)
	}
	return list, nil
}

func (s *service) ListImages(ctx context.Context, _ *connect.Request[nodekeepv1.ListImagesRequest]) (*connect.Response[nodekeepv1.ListImagesResponse], error) {
	images, err := s.images(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListImagesResponse{}
	for _, image := range images {
		response.Images = append(response.Images, &nodekeepv1.Image{
			Id: image.ID, Names: image.Names, CreateTime: timestamppb.New(image.CreatedAt), SizeBytes: image.Size, OwnBytes: image.Own,
			Containers: image.containers, KeptFor: image.keptFor,
		})
	}
	return connect.NewResponse(response), nil
}

// volumeOwner returns the title of what a volume belongs to, or an empty text.
func volumeOwner(all map[string]apps.App, volume docker.Volume, containers []docker.Container) string {
	projects := []string{volume.Project}
	for _, container := range containers {
		projects = append(projects, container.Stack)
	}
	for _, project := range projects {
		if app, ok := all[project]; ok {
			return app.Title
		}
		if service, ok := platform.Find(project); ok {
			return service.Title
		}
	}
	return ""
}

func usersOf(volume string, containers []docker.Container) []docker.Container {
	return slices.DeleteFunc(slices.Clone(containers), func(c docker.Container) bool { return !slices.Contains(c.Volumes, volume) })
}

func namesOf(containers []docker.Container) []string {
	var names []string
	for _, container := range containers {
		names = append(names, container.Name)
	}
	return names
}

func (s *service) ListVolumes(ctx context.Context, _ *connect.Request[nodekeepv1.ListVolumesRequest]) (*connect.Response[nodekeepv1.ListVolumesResponse], error) {
	volumes, err := s.Docker.Volumes(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListVolumesResponse{}
	for _, volume := range volumes {
		users := usersOf(volume.Name, containers)
		response.Volumes = append(response.Volumes, &nodekeepv1.Volume{
			Name: volume.Name, App: volumeOwner(all, volume, users), Containers: namesOf(users), HasFiles: volume.Folder != "",
		})
	}
	return connect.NewResponse(response), nil
}

// volumeSizes remembers for a while how large the volumes are, because the engine reads all
// their folders to find out.
type volumeSizes struct {
	mu    sync.Mutex
	sizes map[string]uint64
	at    time.Time
}

const volumeSizesAge = 10 * time.Minute

func (s *service) GetVolumeSizes(ctx context.Context, _ *connect.Request[nodekeepv1.GetVolumeSizesRequest]) (*connect.Response[nodekeepv1.GetVolumeSizesResponse], error) {
	sizes, err := s.sizesOfVolumes(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.GetVolumeSizesResponse{Sizes: sizes}), nil
}

func (s *service) sizesOfVolumes(ctx context.Context) (map[string]uint64, error) {
	known := &s.volumeSizes
	known.mu.Lock()
	defer known.mu.Unlock()
	if time.Since(known.at) > volumeSizesAge {
		ctx = context.WithoutCancel(ctx) // It goes on if the user does not wait, so that it is there the next time.
		sizes, err := s.Docker.VolumeSizes(ctx)
		if err != nil {
			return nil, err
		}
		volumes, err := s.Docker.Volumes(ctx)
		if err != nil {
			return nil, err
		}
		for _, volume := range volumes {
			if !volume.Moved() { // Docker does not look into folders that are not its own.
				continue
			}
			if size, err := s.sizeOf(ctx, volume.Device); err == nil {
				sizes[volume.Name] = size
			} else {
				delete(sizes, volume.Name)
			}
		}
		known.sizes, known.at = sizes, time.Now()
	}
	return known.sizes, nil
}

func (s *service) registerDocker() {
	s.Changes.Handle("remove_image", s.planRemoveImage)
	s.Changes.Handle("remove_volume", s.planRemoveVolume)
	s.Changes.Handle("remove_container", s.planRemoveContainer)
}

func (s *service) planRemoveImage(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	image, err := s.unusedImage(ctx, c.GetRemoveImage().GetId())
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Remove " + image.title(), Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_DOCKER}, Locks: []string{imagesLock},
		Differences: []*nodekeepv1.Difference{{Label: "Free again", After: text.Size(image.Own)}}, Summary: text.Size(image.Own) + " are free again.",
		Steps: []change.Step{{Title: "Remove " + image.title(), Do: func(ctx context.Context, _ *change.Run) error {
			_, err := s.unusedImage(ctx, image.ID)
			if err != nil { // Docker would take away its other names before it refuses the last one.
				return err
			}
			return s.Docker.RemoveImage(ctx, image.ID)
		}}},
	}
	if len(image.keptFor) > 0 {
		plan.Warnings = []string{"To go back to the version before, " + strings.Join(image.keptFor, " and ") + " would have to download it again."}
	}
	return plan, nil
}

const imagesLock = "images"

// unusedImage returns an image if no container uses it.
func (s *service) unusedImage(ctx context.Context, id string) (usedImage, error) {
	images, err := s.images(ctx)
	if err != nil {
		return usedImage{}, err
	}
	i := slices.IndexFunc(images, func(image usedImage) bool { return image.ID == id })
	if i < 0 {
		return usedImage{}, fault.New("This image is not here any more.")
	}
	if len(images[i].containers) > 0 {
		return usedImage{}, fault.Newf("%s runs with this image.", images[i].containers[0])
	}
	return images[i], nil
}

// unusedImages are those that neither a container nor a version of an app needs, if there
// are any.
func (s *service) unusedImages(use storageUse) []rest {
	if use.unused == 0 {
		return nil
	}
	return []rest{{"Images that nobody needs", use.images, func(ctx context.Context, _ *change.Run) error {
		images, err := s.images(ctx) // Somebody can need one in the meantime.
		if err != nil {
			return err
		}
		for _, image := range images {
			if image.needed() {
				continue
			}
			if err := s.Docker.RemoveImage(ctx, image.ID); err != nil && !errors.Is(err, docker.ErrNotFound) {
				return err
			}
		}
		return nil
	}}}
}

func (s *service) findVolume(ctx context.Context, name string) (docker.Volume, error) {
	volume, err := s.Docker.Volume(ctx, name)
	if errors.Is(err, docker.ErrNotFound) {
		return docker.Volume{}, fault.Missing("There is no volume named %s.", name)
	}
	return volume, err
}

func (s *service) planRemoveVolume(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRemoveVolume().GetName()
	volume, err := s.findVolume(ctx, name)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	used := func(_, container string) error { return fault.Newf("%s uses this volume.", container) }
	if users := usersOf(name, containers); len(users) > 0 {
		return nil, used(name, users[0].Name)
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	owner := volumeOwner(all, volume, nil)
	thing := &keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_VOLUME, Title: name, Place: owner, Key: name}
	plan := &change.Plan{Title: "Remove the volume " + name, Topics: thing.topics(), Locks: []string{volumeLock(name)}, Summary: "The volume is removed."}
	if owner != "" {
		plan.Warnings = []string{owner + " begins without data if it uses this volume again."}
	}
	if !canKeep(volume) {
		plan.Final = true
		plan.Warnings = append(plan.Warnings, "Nodekeep cannot keep its files, because the driver "+volume.Driver+" has them. Nobody can bring them back.")
		plan.Steps = []change.Step{{Title: "Remove " + name, Do: func(ctx context.Context, _ *change.Run) error { return s.Docker.RemoveVolume(ctx, name) }}}
		return plan, nil
	}
	id := change.NewID()
	if _, _, err := s.keepVolume(ctx, id, volume); err != nil { // Its disk can be missing.
		return nil, err
	}
	plan.Undo, plan.Locks = restoreKept(id), append(plan.Locks, keptLock(id))
	plan.Steps = []change.Step{s.keptStep(user, "Remove "+name, id, thing, func(ctx context.Context, _ *change.Run) (*keptSecrets, error) {
		volume, err := s.findVolume(ctx, name)
		if err != nil {
			return nil, err
		}
		kept, options, err := s.keepVolume(ctx, id, volume)
		thing.Volumes = []keptVolume{kept}
		if err != nil || len(options) == 0 {
			return nil, err
		}
		return &keptSecrets{Options: map[string]map[string]string{name: options}}, nil
	}, func(ctx context.Context, _ *change.Run) error {
		if err := s.volumesAside(ctx, user.Actor(), id, thing, used); err != nil {
			return err
		}
		return s.isKept(ctx, id, thing)
	})}
	return plan, nil
}

func volumeLock(name string) string { return "volume/" + name }

// dataLock keeps the files in a folder as they are while the data of an app moves from there, or to there.
func dataLock(folder string) string { return "data/" + folder }

// fileLock is for one path that somebody changes under Files.
func fileLock(path string) string { return "file/" + path }

func (s *service) planRemoveContainer(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	target := c.GetRemoveContainer().GetName()
	// Without a workload, only those that nobody manages are found.
	w, name, err := s.find(ctx, &nodekeepv1.WorkloadTarget{Container: target})
	if err != nil {
		return nil, err
	}
	plan := workloadPlan("Remove "+name, w)
	plan.Final, plan.Topics = true, append(plan.Topics, nodekeepv1.Topic_TOPIC_DOCKER)
	plan.Warnings = []string{"Nodekeep does not know how it was started, so it cannot bring it back. Its volumes stay."}
	plan.Steps = []change.Step{{Title: "Remove " + name, Do: s.control(s.Docker.Remove, w.containers[0])}}
	plan.Summary = name + " is removed."
	if runs(w.containers[0]) {
		plan.Downtime = name + " is gone."
	}
	return plan, nil
}
