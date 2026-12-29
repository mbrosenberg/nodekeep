package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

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
	return r.Registry + "/" + r.Repository + ":" + r.Tag + r.Digest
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
			if document.Removed {
				break
			}
			version, err := store.Decode[apps.App](document)
			if err != nil {
				return nil, err
			}
			file, err := apps.Parse(version.Compose)
			if err != nil {
				continue
			}
			for _, image := range file.Images() {
				kept[sameImage(image)] = append(kept[sameImage(image)], app.Title)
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
		for _, name := range image.Names {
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
func (s *service) volumeOwner(all map[string]apps.App, volume docker.Volume, containers []docker.Container) string {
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
			Name: volume.Name, App: s.volumeOwner(all, volume, users), Containers: namesOf(users), SizeBytes: volume.Size,
			CreateTime: timestamppb.New(volume.CreatedAt), HasFiles: volume.Folder != "",
		})
	}
	return connect.NewResponse(response), nil
}

func (s *service) registerDocker() {
	s.Changes.Handle("remove_images", s.planRemoveImages)
	s.Changes.Handle("remove_volume", s.planRemoveVolume)
	s.Changes.Handle("remove_container", s.planRemoveContainer)
}

func (s *service) planRemoveImages(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	images, err := s.images(ctx)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Remove the images that nobody needs", Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_DOCKER}, Locks: []string{"images"},
		OnFailure: "The images that are removed already stay removed. Nodekeep downloads them again if an app needs them.",
	}
	ids := c.GetRemoveImages().GetIds()
	var freed uint64
	for _, image := range images {
		if len(ids) > 0 && !slices.Contains(ids, image.ID) || len(ids) == 0 && image.needed() {
			continue
		}
		if len(image.containers) > 0 {
			return nil, fault.Newf("%s runs with this image.", image.containers[0])
		}
		if len(image.keptFor) > 0 {
			plan.Warnings = append(plan.Warnings, "To go back to the version before, "+strings.Join(image.keptFor, " and ")+" would have to download it again.")
		}
		freed += image.Own
		plan.Steps = append(plan.Steps, change.Step{Title: "Remove " + image.title(), Do: func(ctx context.Context, _ *change.Run) error {
			if err := s.Docker.RemoveImage(ctx, image.ID); err != nil && !errors.Is(err, docker.ErrNotFound) {
				return err
			}
			return nil
		}})
	}
	switch {
	case len(plan.Steps) == 0 && len(ids) > 0:
		return nil, fault.New("This image is not here any more.")
	case len(plan.Steps) == 0:
		return nil, fault.New("There is nothing to clean up. All images are in use, or kept to go back to.")
	case len(ids) == 1:
		plan.Title = plan.Steps[0].Title
	}
	plan.Differences = []*nodekeepv1.Difference{{Label: "Free again", After: text.Size(freed)}}
	plan.Summary = text.Size(freed) + " are free again."
	return plan, nil
}

// findVolume returns a volume with the containers that use it.
func (s *service) findVolume(ctx context.Context, name string) (docker.Volume, []docker.Container, error) {
	volume, err := s.Docker.Volume(ctx, name)
	if errors.Is(err, docker.ErrNotFound) {
		return docker.Volume{}, nil, fault.Newf("There is no volume named %s.", name)
	}
	if err != nil {
		return docker.Volume{}, nil, err
	}
	containers, err := s.Docker.List(ctx)
	return volume, usersOf(name, containers), err
}

func (s *service) planRemoveVolume(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRemoveVolume().GetName()
	volume, users, err := s.findVolume(ctx, name)
	if err != nil {
		return nil, err
	}
	if len(users) > 0 {
		return nil, fault.Newf("%s uses this volume.", users[0].Name)
	}
	plan := &change.Plan{
		Title: "Remove the volume " + name, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_DOCKER}, Locks: []string{volumeLock(name)},
		Warnings: []string{"Its files are deleted. Only a backup can bring them back."}, Summary: "The volume and its files are deleted.",
		Steps: []change.Step{{Title: "Delete " + name, Do: func(ctx context.Context, _ *change.Run) error { return s.Docker.RemoveVolume(ctx, name) }}},
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	if owner := s.volumeOwner(all, volume, nil); owner != "" {
		plan.Warnings = append(plan.Warnings, owner+" begins without data if it uses this volume again.")
	}
	return plan, nil
}

func volumeLock(name string) string { return "volume/" + name }

// unmanaged returns a container that nobody manages, with all others of its Compose
// project.
func (s *service) unmanaged(ctx context.Context, name string) ([]docker.Container, error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	_, _, unmanaged, err := s.group(ctx, containers)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(unmanaged, func(c docker.Container) bool { return c.Name == name })
	if i < 0 {
		return nil, fault.Newf("There is no container named %s that nobody manages.", name)
	}
	found := unmanaged[i]
	if found.Stack == "" {
		return []docker.Container{found}, nil
	}
	return slices.DeleteFunc(unmanaged, func(c docker.Container) bool { return c.Stack != found.Stack }), nil
}

func (s *service) planRemoveContainer(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRemoveContainer().GetName()
	group, err := s.unmanaged(ctx, name)
	if err != nil {
		return nil, err
	}
	container := group[slices.IndexFunc(group, func(c docker.Container) bool { return c.Name == name })]
	plan := &change.Plan{
		Title: "Remove " + name, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_DOCKER}, Locks: []string{"container/" + name},
		Warnings: []string{"Nodekeep does not know how it was started, so it cannot bring it back. Its volumes stay."}, Summary: name + " is removed.",
		Steps: []change.Step{{Title: "Remove " + name, Do: s.control(s.Docker.Remove, container)}},
	}
	if container.State == "running" {
		plan.Downtime = name + " is gone."
	}
	return plan, nil
}
