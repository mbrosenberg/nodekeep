package agent

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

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

func (s *service) GetVolumeSizes(ctx context.Context, req *connect.Request[nodekeepv1.GetVolumeSizesRequest]) (*connect.Response[nodekeepv1.GetVolumeSizesResponse], error) {
	var sizes map[string]uint64
	var err error
	if app := req.Msg.GetApp(); app != "" {
		sizes, err = s.sizesOfApp(ctx, app)
	} else {
		sizes, err = s.sizesOfVolumes(ctx)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.GetVolumeSizesResponse{Sizes: sizes}), nil
}

// sizesOfApp returns how large the volumes and the folders of an app are, without a look at those of the
// others. Folders of the system are missing, because it takes long to look at all of their files.
func (s *service) sizesOfApp(ctx context.Context, name string) (map[string]uint64, error) {
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	definition, err := s.Apps.Definition(ctx, name, app)
	if err != nil {
		return nil, err
	}
	sizes := map[string]uint64{}
	for _, volume := range definition.Volumes {
		found, err := s.Docker.Volume(ctx, volume.Name)
		if err != nil || found.Folder == "" { // It does not exist yet, or its files are not on this node.
			continue
		}
		if size, err := s.folderSize(ctx, found.Folder); err == nil {
			sizes[volume.Name] = size
		}
	}
	for _, service := range definition.Services {
		for _, mount := range service.Mounts {
			own := host.Within(mount.Folder, s.Platform.Compose.Path(name))
			if mount.Folder == "" || !own && s.ofNode(mount.Folder) {
				continue
			}
			if size, err := s.folderSize(ctx, mount.Folder); err == nil {
				sizes[mount.Folder] = size
			}
		}
	}
	return sizes, nil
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
	plan.Steps = []change.Step{s.keptStep(user, "Remove "+name, id, thing, func(ctx context.Context, run *change.Run) (*keptSecrets, error) {
		volume, err := s.findVolume(ctx, name)
		if err != nil {
			return nil, err
		}
		options, err := s.keepVolumes(ctx, id, thing, []docker.Volume{volume}, run.Warn)
		if err != nil || len(options) == 0 {
			return nil, err
		}
		return &keptSecrets{Options: options}, nil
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

// fileLock is for one path that somebody changes under Storage, Files.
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
