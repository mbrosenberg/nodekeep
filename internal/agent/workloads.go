package agent

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// workload is an app or a service of the platform.
type workload struct {
	name, title string
	service     *platform.Service // nil for an app
	containers  []docker.Container
}

func (w workload) canStop() bool { return w.service == nil || !w.service.Essential }

// group sorts containers into workloads. The platform comes in the order of its start,
// and the rest by name. Nobody manages a container that belongs to neither.
func (s *service) group(ctx context.Context, containers []docker.Container) (apps, services []workload, unmanaged []docker.Container, err error) {
	known, err := s.Apps.All(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	projects := map[string][]docker.Container{}
	for _, container := range containers {
		_, isApp := known[container.Stack]
		if _, isService := platform.Find(container.Stack); !isApp && !isService {
			unmanaged = append(unmanaged, container)
			continue
		}
		projects[container.Stack] = append(projects[container.Stack], container)
	}
	for i := range platform.Services {
		service := &platform.Services[i]
		// Also without a container, because each of them should have one.
		services = append(services, workload{service.Name, service.Title, service, projects[service.Name]})
	}
	for name, app := range known {
		apps = append(apps, workload{name: name, title: app.Title, containers: projects[name]})
	}
	slices.SortFunc(apps, func(a, b workload) int { return cmp.Compare(a.name, b.name) })
	return apps, services, unmanaged, nil
}

// titleOf makes a title from the name of a project, such as "Travel log" from
// "travel-log".
func titleOf(name string) string {
	return text.Capitalize(strings.NewReplacer("-", " ", "_", " ").Replace(name))
}

func (s *service) ListWorkloads(ctx context.Context, _ *connect.Request[nodekeepv1.ListWorkloadsRequest]) (*connect.Response[nodekeepv1.ListWorkloadsResponse], error) {
	containers, err := s.Docker.Containers(ctx)
	if err != nil {
		return nil, err
	}
	apps, services, unmanaged, err := s.group(ctx, containers)
	if err != nil {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListWorkloadsResponse{Unmanaged: containersToProto(unmanaged)}
	for _, app := range apps {
		item := workloadToProto(app)
		for _, route := range routes {
			if route.App == app.name {
				item.Hosts = append(item.Hosts, route.Host)
			}
		}
		response.Apps = append(response.Apps, item)
	}
	for _, service := range services {
		response.Platform = append(response.Platform, workloadToProto(service))
	}
	return connect.NewResponse(response), nil
}

func workloadToProto(w workload) *nodekeepv1.Workload {
	result := &nodekeepv1.Workload{Name: w.name, Title: w.title, Containers: containersToProto(w.containers), CanStop: w.canStop()}
	if w.service != nil {
		result.Description = w.service.Description
	}
	return result
}

var containerStates = map[string]nodekeepv1.ContainerState{
	"created":    nodekeepv1.ContainerState_CONTAINER_STATE_CREATED,
	"running":    nodekeepv1.ContainerState_CONTAINER_STATE_RUNNING,
	"paused":     nodekeepv1.ContainerState_CONTAINER_STATE_PAUSED,
	"restarting": nodekeepv1.ContainerState_CONTAINER_STATE_RESTARTING,
	"removing":   nodekeepv1.ContainerState_CONTAINER_STATE_REMOVING,
	"exited":     nodekeepv1.ContainerState_CONTAINER_STATE_EXITED,
	"dead":       nodekeepv1.ContainerState_CONTAINER_STATE_DEAD,
}

var containerHealth = map[string]nodekeepv1.ContainerHealth{
	"none":      nodekeepv1.ContainerHealth_CONTAINER_HEALTH_NONE,
	"starting":  nodekeepv1.ContainerHealth_CONTAINER_HEALTH_STARTING,
	"healthy":   nodekeepv1.ContainerHealth_CONTAINER_HEALTH_HEALTHY,
	"unhealthy": nodekeepv1.ContainerHealth_CONTAINER_HEALTH_UNHEALTHY,
}

func containersToProto(containers []docker.Container) []*nodekeepv1.Container {
	list := make([]*nodekeepv1.Container, 0, len(containers))
	for _, container := range containers {
		list = append(list, &nodekeepv1.Container{
			Id: container.ID, Name: container.Name, Image: container.Image, Status: container.Status,
			State: containerStates[container.State], Health: containerHealth[container.Health],
			CreateTime:  timestamppb.New(container.CreatedAt),
			MemoryBytes: container.MemoryBytes, MemoryLimitBytes: container.MemoryLimit, CpuPercent: container.CPUPercent,
		})
	}
	return list
}

// find returns the workload of a target with the containers that the target means, and
// how to name them.
func (s *service) find(ctx context.Context, target *nodekeepv1.WorkloadTarget) (workload, string, error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return workload{}, "", err
	}
	apps, services, unmanaged, err := s.group(ctx, containers)
	if err != nil {
		return workload{}, "", err
	}
	found := workload{containers: unmanaged}
	if name := target.GetWorkload(); name != "" {
		all := append(apps, services...)
		i := slices.IndexFunc(all, func(w workload) bool { return w.name == name })
		if i < 0 {
			return workload{}, "", change.Refusef("There is no app or service named %s.", name)
		}
		found = all[i]
	} else if target.GetContainer() == "" {
		return workload{}, "", change.Refusal("The request names no app and no container.")
	}
	if name := target.GetContainer(); name != "" {
		i := slices.IndexFunc(found.containers, func(c docker.Container) bool { return c.Name == name })
		if i < 0 {
			return workload{}, "", change.Refusef("There is no container named %s here.", name)
		}
		found.containers = found.containers[i : i+1]
		return found, name, nil
	}
	return found, found.title, nil
}

func (s *service) registerWorkloads() {
	s.Changes.Handle("restart", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		w, name, err := s.find(ctx, c.GetRestart())
		if err != nil {
			return nil, err
		}
		// Docker would also start those that do not run, such as one that has done its job.
		if running := inState(w.containers, true); len(running) > 0 {
			w.containers = running
		}
		plan := workloadPlan("Restart "+name, w)
		plan.Downtime = name + " is not reachable for a few seconds."
		if w.service != nil && w.service.Front {
			plan.Downtime = "This page loses its connection for a few seconds, and then comes back by itself."
		}
		outdated, err := s.outdated(ctx, w)
		if err != nil {
			return nil, err
		}
		if len(outdated) > 0 {
			// Docker starts a container again with the values that it had before.
			app, _, err := s.loadApp(ctx, w.name)
			if err != nil {
				return nil, err
			}
			plan.Steps = append(plan.Steps, s.appStep("Start "+strings.Join(outdated, " and ")+" with the current secrets", w.name, app, nil))
		}
		for _, container := range w.containers {
			if slices.Contains(outdated, container.Name) {
				continue
			}
			restart := s.control(s.Docker.Restart, container)
			if w.service != nil && w.service.Front {
				restart = afterPageLoad(restart)
			}
			plan.Steps = append(plan.Steps, change.Step{Title: "Restart " + container.Name, Do: restart}, s.testStep(container))
		}
		plan.Summary = name + " works again."
		return plan, nil
	})
	s.Changes.Handle("stop", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		w, name, err := s.find(ctx, c.GetStop())
		if err != nil {
			return nil, err
		}
		if !w.canStop() {
			return nil, change.Refusef("Without %s you could not use Nodekeep, and so not start it again. You can restart it.", w.title)
		}
		all := len(w.containers)
		w.containers = inState(w.containers, true)
		if len(w.containers) == 0 {
			return nil, change.Refusef("%s does not run.", name)
		}
		plan := workloadPlan("Stop "+name, w)
		plan.Downtime = name + " is not reachable until you start it again."
		for _, container := range w.containers {
			plan.Steps = append(plan.Steps, change.Step{Title: "Stop " + container.Name, Do: s.control(s.Docker.Stop, container), Undo: s.control(s.Docker.Start, container)})
		}
		if target := undoTarget(w, all); target != nil {
			plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: target}}
		}
		plan.Summary = name + " is stopped."
		return plan, nil
	})
	s.Changes.Handle("start", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		w, name, err := s.find(ctx, c.GetStart())
		if err != nil {
			return nil, err
		}
		all := len(w.containers)
		w.containers = inState(w.containers, false)
		if len(w.containers) == 0 {
			return nil, change.Refusef("%s runs already.", name)
		}
		plan := workloadPlan("Start "+name, w)
		for _, container := range w.containers {
			begin, end := s.Docker.Start, s.Docker.Stop
			if container.State == "paused" { // Docker does not start such a container.
				begin, end = s.Docker.Unpause, s.Docker.Pause
			}
			plan.Steps = append(plan.Steps, change.Step{Title: "Start " + container.Name, Do: s.control(begin, container), Undo: s.control(end, container)})
		}
		// All of them run before the first test, because one may need another.
		for _, container := range w.containers {
			plan.Steps = append(plan.Steps, s.testStep(container))
		}
		if target := undoTarget(w, all); target != nil {
			plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: target}}
		}
		plan.Summary = name + " works."
		return plan, nil
	})
}

// outdated returns the names of the containers that run with an older value of a secret.
func (s *service) outdated(ctx context.Context, w workload) ([]string, error) {
	if w.name == "" || w.service != nil || !slices.ContainsFunc(w.containers, func(c docker.Container) bool { return len(c.Secrets) > 0 }) {
		return nil, nil
	}
	values, err := s.Apps.Values(ctx, w.name)
	if err != nil {
		return nil, say(err)
	}
	var names []string
	for _, container := range w.containers {
		for name, hash := range container.Secrets {
			if value, ok := values[name]; ok && hash != apps.Hash(value) {
				names = append(names, container.Name)
				break
			}
		}
	}
	return names, nil
}

// undoTarget names the containers of w, which a change affects, for the change that takes
// it back. all is how many the target of the change has. It returns nil if a target cannot
// name them: the others were in the wanted state before, and have to stay in it.
func undoTarget(w workload, all int) *nodekeepv1.WorkloadTarget {
	switch len(w.containers) {
	case 1:
		return &nodekeepv1.WorkloadTarget{Workload: w.name, Container: w.containers[0].Name}
	case all:
		return &nodekeepv1.WorkloadTarget{Workload: w.name}
	}
	return nil
}

// workloadLock keeps two runs from changing the same workload at once.
func workloadLock(name string) string { return "workload/" + name }

func workloadPlan(title string, w workload) *change.Plan {
	plan := &change.Plan{Title: title, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS}}
	if w.name != "" {
		plan.Locks = append(plan.Locks, workloadLock(w.name))
	}
	for _, container := range w.containers {
		plan.Locks = append(plan.Locks, "container/"+container.Name)
	}
	return plan
}

// inState returns the containers that run, or those that do not.
func inState(containers []docker.Container, running bool) []docker.Container {
	return slices.DeleteFunc(slices.Clone(containers), func(c docker.Container) bool {
		return (c.State == "running" || c.State == "restarting") != running
	})
}

func (s *service) control(action func(context.Context, string) error, container docker.Container) func(context.Context, *change.Run) error {
	return func(ctx context.Context, _ *change.Run) error { return action(ctx, container.ID) }
}

// pageLoadTime is how long a browser has to load the page of a run.
const pageLoadTime = 3 * time.Second

// afterPageLoad delays a step that cuts the connection of the browser. The browser goes to
// the page of the run after it has confirmed the plan. Once that page is there, it
// connects again by itself.
func afterPageLoad(do func(context.Context, *change.Run) error) func(context.Context, *change.Run) error {
	return func(ctx context.Context, run *change.Run) error {
		select {
		case <-time.After(pageLoadTime):
			return do(ctx, run)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// testStep waits until a container works.
func (s *service) testStep(container docker.Container) change.Step {
	return change.Step{Title: "Test " + container.Name, Do: func(ctx context.Context, _ *change.Run) error {
		return s.Docker.WaitHealthy(ctx, container.ID)
	}}
}
