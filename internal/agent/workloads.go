package agent

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/postgres"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// factStopped is when somebody has stopped a container, by its name.
const factStopped = "stopped"

// workload is an app or a service of the platform.
type workload struct {
	name, title string
	service     *platform.Service // nil for an app
	template    string            // from which somebody has added the app, or empty
	containers  []docker.Container
	// silent says why an address of it does not answer.
	silent string
	// owed is the repair that it waits for, or nil.
	owed *change.Owed
	// stopped is when somebody has stopped it, or zero.
	stopped time.Time
}

// stoppedAt returns when somebody has stopped the last of some containers, from what is known about each
// of them by its name. It is zero if one of them runs, or has ended by itself.
func stoppedAt(containers []docker.Container, known map[string]time.Time) time.Time {
	var last time.Time
	for _, container := range containers {
		at, ok := known[container.Name]
		if !ok || container.State != "exited" || container.Failed {
			return time.Time{}
		}
		if at.After(last) {
			last = at
		}
	}
	return last
}

func (w workload) canStop() bool { return w.service == nil || !w.service.Essential }

// problem says why the workload does not work. It is empty if it does, or if somebody has
// stopped it. crashes are the reasons that crashesOf has found.
func (w workload) problem(crashes map[string]string) string {
	if !w.canStop() && len(w.containers) == 0 {
		return "It has no container."
	}
	for _, container := range w.containers {
		if reason := problemWith(container); reason != "" {
			if blockedByDisk(container) { // Whatever has happened to it comes from that.
				return reason
			}
			return cmp.Or(crashes[container.Name], reason)
		}
		if !w.canStop() && !runs(container) {
			return "The container " + container.Name + " does not run."
		}
	}
	return w.silent
}

// blockedByDisk reports whether a container does not work because of a disk. One that somebody has
// stopped before does not wait for anything.
func blockedByDisk(c docker.Container) bool { return c.Block != nil && (c.Failed || runs(c)) }

// waitsForDisk reports whether a container does not work because its disk does not.
func waitsForDisk(c docker.Container) bool { return blockedByDisk(c) && c.Block.Disk != "" }

// problemWith says why a container does not work although it should. One that has ended
// without an error may have been stopped on purpose.
func problemWith(c docker.Container) string {
	switch {
	case waitsForDisk(c):
		return c.Name + " waits for " + c.Block.Disk + "."
	case blockedByDisk(c):
		return c.Name + " must not start, because " + c.Block.Link + "."
	case c.State == "restarting":
		return c.Name + " keeps restarting."
	case c.State == "dead":
		return "Docker cannot remove " + c.Name + "."
	case runs(c) && c.Health == "unhealthy":
		return c.Name + " does not answer its health check."
	case c.Failed:
		return c.Name + " has ended with an error."
	}
	return ""
}

// group sorts containers into workloads, and finds out which of them have failed. The platform comes in the order of its start,
// and the rest by name. Nobody manages a container that belongs to neither.
func (s *service) group(ctx context.Context, containers []docker.Container) (apps, services []workload, unmanaged []docker.Container, err error) {
	stopped, err := store.Facts[time.Time](ctx, s.Store, factStopped)
	if err != nil {
		return nil, nil, nil, err
	}
	s.Docker.AddFailures(ctx, containers, stopped)
	known, err := s.Apps.All(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	blocks, waits, err := s.blocksOf(ctx, containers, known)
	if err != nil {
		return nil, nil, nil, err
	}
	for i, container := range containers {
		// One that runs may have made the link itself.
		if block := blocks[container.ID]; block != nil && (block.Disk != "" || !runs(container)) {
			containers[i].Block, containers[i].Failed = block, container.Failed || waits[container.ID]
		}
	}
	projects := map[string][]docker.Container{}
	for _, container := range containers {
		if postgres.Owns(container) { // It is there only while Nodekeep moves data.
			continue
		}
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
		services = append(services, workload{name: service.Name, title: service.Title, service: service, containers: projects[service.Name], owed: s.owed(service.Name), stopped: stoppedAt(projects[service.Name], stopped)})
	}
	for name, app := range known {
		apps = append(apps, workload{name: name, title: app.Title, template: app.Template, containers: projects[name], silent: s.answers.byApp(name), owed: s.owed(name), stopped: stoppedAt(projects[name], stopped)})
	}
	slices.SortFunc(apps, func(a, b workload) int { return cmp.Compare(a.name, b.name) })
	return apps, services, unmanaged, nil
}

// titleOf makes a title from the name of a project, such as "Travel log" from
// "travel-log".
func titleOf(name string) string {
	return text.Capitalize(strings.NewReplacer("-", " ", "_", " ").Replace(name))
}

func (s *service) ListWorkloads(ctx context.Context, req *connect.Request[nodekeepv1.ListWorkloadsRequest]) (*connect.Response[nodekeepv1.ListWorkloadsResponse], error) {
	list := s.Docker.List
	if req.Msg.GetUsage() {
		list = s.Docker.Containers
	}
	containers, err := list(ctx)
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
	changed, err := s.changedSources(ctx)
	if err != nil {
		return nil, err
	}
	crashes := s.crashesOf(ctx, containers)
	response := &nodekeepv1.ListWorkloadsResponse{Unmanaged: containersToProto(unmanaged)}
	for _, app := range apps {
		item := workloadToProto(app, crashes)
		item.SourceChanged = changed[app.name]
		for _, route := range routes {
			if route.App == app.name {
				item.Routes = append(item.Routes, routeToProto(route))
			}
		}
		response.Apps = append(response.Apps, item)
	}
	for _, service := range services {
		response.Platform = append(response.Platform, workloadToProto(service, crashes))
	}
	if err := s.addStoppers(ctx, slices.Concat(response.GetApps(), response.GetPlatform())); err != nil {
		return nil, err
	}
	return connect.NewResponse(response), nil
}

// maxStops is among how many of the last stops ListWorkloads looks for who has stopped something.
const maxStops = 200

// addStoppers fills in who has stopped the workloads that do not run.
func (s *service) addStoppers(ctx context.Context, workloads []*nodekeepv1.Workload) error {
	if !slices.ContainsFunc(workloads, func(w *nodekeepv1.Workload) bool { return w.GetStopTime() != nil }) {
		return nil
	}
	stops, err := s.Store.RunsOf(ctx, change.Kind("stop"), maxStops)
	if err != nil {
		return err
	}
	for _, item := range workloads {
		i := slices.IndexFunc(stops, func(run store.Run) bool {
			return run.Status == store.RunSucceeded && slices.Contains(run.About, change.Subject(aboutWorkload, item.GetName()))
		})
		if item.GetStopTime() != nil && i >= 0 {
			item.StoppedBy, item.StoppedByUser = stops[i].Actor, stops[i].Actor == callerFrom(ctx).Actor()
		}
	}
	return nil
}

func workloadToProto(w workload, crashes map[string]string) *nodekeepv1.Workload {
	result := &nodekeepv1.Workload{Name: w.name, Title: w.title, Containers: containersToProto(w.containers), CanStop: w.canStop(), Problem: w.problem(crashes), Interruption: interruptionToProto(w.owed), WaitsForDisk: slices.ContainsFunc(w.containers, waitsForDisk)}
	if !w.stopped.IsZero() {
		result.StopTime = timestamppb.New(w.stopped)
	}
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
			State: containerStates[container.State], Health: containerHealth[container.Health], Failed: container.Failed,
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
			return workload{}, "", fault.Missing("There is no app or service named %s.", name)
		}
		found = all[i]
	} else if target.GetContainer() == "" {
		return workload{}, "", fault.New("The request names no app and no container.")
	}
	if name := target.GetContainer(); name != "" {
		i := slices.IndexFunc(found.containers, func(c docker.Container) bool { return c.Name == name })
		if i < 0 {
			return workload{}, "", fault.Missing("There is no container named %s here.", name)
		}
		found.containers = found.containers[i : i+1]
		return found, name, nil
	}
	if names := target.GetContainers(); len(names) > 0 {
		found.containers = slices.DeleteFunc(slices.Clone(found.containers), func(c docker.Container) bool { return !slices.Contains(names, c.Name) })
		if len(found.containers) != len(names) {
			return workload{}, "", fault.Newf("%s has other containers now.", found.title)
		}
	}
	return found, found.title, nil
}

func (s *service) registerWorkloads() {
	s.Changes.Handle("restart", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		w, name, err := s.find(ctx, c.GetRestart())
		if err != nil {
			return nil, err
		}
		if plan, err := s.planGiven(ctx, user, "Restart", w); plan != nil || err != nil {
			return plan, err
		}
		// Docker would also start those that do not run, such as one that has done its job.
		if running := inState(w.containers, true); len(running) > 0 {
			w.containers = running
		}
		if err := s.checkDisks(ctx, w.containers); err != nil {
			return nil, err
		}
		plan := workloadPlan("Restart "+name, w)
		front := w.service != nil && w.service.Front
		if !front {
			plan.Downtime = name + " is not reachable for a few seconds."
		}
		outdated, err := s.outdated(ctx, w)
		if err != nil {
			return nil, err
		}
		if len(outdated) > 0 {
			// Docker starts a container again with the values that it had before.
			app, version, err := s.loadApp(ctx, w.name)
			if err != nil {
				return nil, err
			}
			plan.Steps = append(plan.Steps, s.appStep("Start "+strings.Join(outdated, " and ")+" with the current settings", w.name, app, nil))
			plan.Expect(func(ctx context.Context) error { return s.sameApp(ctx, w.name, version) })
		}
		for _, container := range w.containers {
			if slices.Contains(outdated, container.Name) {
				continue
			}
			// Compose may have created it again in the first step, such as one that uses the
			// network of an outdated one.
			plan.Steps = append(plan.Steps,
				change.Step{Title: "Restart " + container.Name, Do: s.controlNamed(s.Docker.Restart, container.Name), Disconnects: front},
				change.Step{Title: "Test " + container.Name, Do: s.controlNamed(s.Docker.WaitHealthy, container.Name)},
			)
		}
		if w.name != "" {
			guardAll(plan.Steps, s.restartGuard(w, len(outdated) > 0))
		}
		plan.Summary = name + " works again."
		if plan.Whole = wholeWorkload(c.GetRestart()); plan.Whole && (w.owed == nil || !w.owed.Unsafe) {
			giveUp(plan, w.owed)
		}
		return plan, nil
	})
	s.Changes.Handle("stop", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		w, name, err := s.find(ctx, c.GetStop())
		if err != nil {
			return nil, err
		}
		if !w.canStop() {
			return nil, fault.Newf("Without %s you could not use Nodekeep, and so not start it again. You can restart it.", w.title)
		}
		w.containers = inState(w.containers, true)
		if len(w.containers) == 0 {
			return nil, change.Nothing(name + " does not run.")
		}
		if user.Subject == change.Recoverer {
			return planAtOnce("Stop", name, w, s.stop), nil
		}
		plan := workloadPlan("Stop "+name, w)
		plan.Downtime = name + " is not reachable until you start it again."
		for _, container := range w.containers {
			plan.Steps = append(plan.Steps, change.Step{Title: "Stop " + container.Name, Do: s.stop(container), Undo: s.control(s.Docker.Start, container)})
		}
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: undoTarget(w)}}
		plan.Summary, plan.Whole = name+" is stopped.", wholeWorkload(c.GetStop())
		return plan, nil
	})
	s.Changes.Handle("start", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		w, name, err := s.find(ctx, c.GetStart())
		if err != nil {
			return nil, err
		}
		if w.owed != nil && w.owed.Unsafe {
			if user.Subject == change.Recoverer {
				return nil, fault.Newf("%s waits for its own repair.", name)
			}
			return s.planStartIncomplete(ctx, user, w.name, w.owed)
		}
		if plan, err := s.planGiven(ctx, user, "Start", w); plan != nil || err != nil {
			return plan, err
		}
		w.containers = inState(w.containers, false)
		if len(w.containers) == 0 {
			return nil, change.Nothing(name + " runs already.")
		}
		if err := s.checkDisks(ctx, w.containers); err != nil {
			return nil, err
		}
		if user.Subject == change.Recoverer {
			return planAtOnce("Start", name, w, func(container docker.Container) func(context.Context, *change.Run) error {
				return s.control(s.Docker.Start, container)
			}), nil
		}
		plan := workloadPlan("Start "+name, w)
		renewed, err := s.renewStep(ctx, w, plan)
		if err != nil {
			return nil, err
		}
		others := slices.DeleteFunc(slices.Clone(w.containers), func(c docker.Container) bool { return slices.Contains(renewed, c.Name) })
		for _, container := range others {
			begin, end := s.Docker.Start, s.Docker.Stop
			if container.State == "paused" { // Docker does not start such a container.
				begin, end = s.Docker.Unpause, s.Docker.Pause
			}
			plan.Steps = append(plan.Steps, change.Step{Title: "Start " + container.Name, Do: s.control(begin, container), Undo: s.control(end, container)})
		}
		// All of them run before the first test, because one may need another.
		for _, container := range others {
			plan.Steps = append(plan.Steps, s.testStep(container))
		}
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: undoTarget(w)}}
		plan.Summary = name + " works."
		if plan.Whole = wholeWorkload(c.GetStart()); plan.Whole {
			giveUp(plan, w.owed)
		}
		return plan, nil
	})
}

// planAtOnce plans what Docker does with containers when the node starts or ends: it does the same
// with all of them, and takes nothing back if one of them fails. No test follows.
func planAtOnce(verb, name string, w workload, control func(docker.Container) func(context.Context, *change.Run) error) *change.Plan {
	plan := workloadPlan(verb+" "+name, w)
	plan.Summary = name + " runs again."
	if verb == "Stop" {
		plan.Summary = name + " is stopped until its disk is back."
	}
	plan.Steps = []change.Step{{Title: verb + " " + text.List(namesOf(w.containers)), Do: func(ctx context.Context, run *change.Run) error {
		var problems []error
		for _, container := range w.containers {
			problems = append(problems, control(container)(ctx, run))
		}
		return errors.Join(problems...)
	}}}
	return plan
}

// planGiven plans to start an app with the variables that it has missed when the same change was
// tried before. The containers of today would never get them. There is no plan if there are none.
func (s *service) planGiven(ctx context.Context, user store.User, verb string, w workload) (*change.Plan, error) {
	if !slices.ContainsFunc(change.Retried(ctx), func(missed change.Missed) bool { return missed.Workload == w.name }) {
		return nil, nil
	}
	plan, err := s.planAppVersion(ctx, user, verb, w.name, 0, func(*apps.App) error { return nil })
	if errors.Is(err, change.ErrNothing) {
		return nil, nil
	}
	return plan, err
}

// wholeWorkload reports whether a target is an app or a service with all that it has.
func wholeWorkload(target *nodekeepv1.WorkloadTarget) bool {
	return target.GetContainer() == "" && len(target.GetContainers()) == 0
}

// restartGuard is for the steps that restart the containers of w. create tells that Docker
// Compose does so.
func (s *service) restartGuard(w workload, create bool) func(context.Context) (*nodekeepv1.Change, error) {
	switch {
	case w.service != nil:
		return startsService(w.name)
	case create:
		return s.repairer(w.name).guard(nil)
	}
	return func(context.Context) (*nodekeepv1.Change, error) {
		return repairChange(&nodekeepv1.RepairWorkload{Workload: w.name, Running: namesOf(w.containers)}), nil
	}
}

// renewStep plans to start the stopped containers of w with Compose if one of them is outdated,
// because Docker would start it as it was. It returns their names.
func (s *service) renewStep(ctx context.Context, w workload, plan *change.Plan) ([]string, error) {
	outdated, err := s.outdated(ctx, w)
	if err != nil || len(outdated) == 0 {
		return nil, err
	}
	app, version, err := s.loadApp(ctx, w.name)
	if err != nil {
		return nil, err
	}
	definition, err := s.Apps.Definition(ctx, w.name, app)
	if err != nil {
		return nil, err
	}
	// Somebody can have made one of a profile without Nodekeep, and Compose does not start it here.
	w.containers = slices.DeleteFunc(slices.Clone(w.containers), func(c docker.Container) bool { return definition.Service(c.Service) == nil })
	if !slices.ContainsFunc(w.containers, func(c docker.Container) bool { return slices.Contains(outdated, c.Name) }) {
		return nil, nil
	}
	var names, services []string
	for _, container := range w.containers {
		// Compose cannot let a paused one go on, but it can replace it.
		if container.State != "paused" || slices.Contains(outdated, container.Name) {
			names, services = append(names, container.Name), append(services, container.Service)
		}
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Start " + strings.Join(names, " and ") + " with the current settings", Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Deploy(ctx, w.name, app, run.Log, services...)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		var problems []error
		for _, name := range names {
			problems = append(problems, s.controlNamed(s.Docker.Stop, name)(ctx, run))
		}
		return errors.Join(problems...)
	}})
	plan.Expect(func(ctx context.Context) error { return s.sameApp(ctx, w.name, version) })
	return names, nil
}

// outdated returns the names of the containers that have an older value of a secret, or ask
// another address for names than they should.
func (s *service) outdated(ctx context.Context, w workload) ([]string, error) {
	if w.name == "" || w.service != nil {
		return nil, nil
	}
	server, err := s.Apps.NamesServer(ctx, w.name)
	if err != nil {
		return nil, err
	}
	var values map[string]string
	if slices.ContainsFunc(w.containers, func(c docker.Container) bool { return len(c.Secrets) > 0 }) {
		if values, err = s.Apps.Values(ctx, w.name); err != nil {
			return nil, err
		}
	}
	var names []string
	for _, container := range w.containers {
		old := container.Names != server
		for name, hash := range container.Secrets {
			value, ok := values[name]
			old = old || ok && hash != apps.Hash(value)
		}
		if old {
			names = append(names, container.Name)
		}
	}
	return names, nil
}

// undoTarget names the containers of w, which a change affects, for the change that takes
// it back. The others were in the wanted state before, and have to stay in it.
func undoTarget(w workload) *nodekeepv1.WorkloadTarget {
	if len(w.containers) == 1 {
		return &nodekeepv1.WorkloadTarget{Workload: w.name, Container: w.containers[0].Name}
	}
	target := &nodekeepv1.WorkloadTarget{Workload: w.name}
	for _, container := range w.containers {
		target.Containers = append(target.Containers, container.Name)
	}
	return target
}

// workloadLock keeps two runs from changing the same workload at once.
func workloadLock(name string) string { return "workload/" + name }

func workloadPlan(title string, w workload) *change.Plan {
	plan := &change.Plan{Title: title, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS}}
	if w.name != "" {
		plan.Locks = append(plan.Locks, workloadLock(w.name))
	}
	plan.Locks = append(plan.Locks, containerLocks(w.containers)...)
	return plan
}

func containerLocks(containers []docker.Container) []string { return nameLocks(namesOf(containers)) }

func nameLocks(containers []string) []string {
	var locks []string
	for _, name := range containers {
		locks = append(locks, "container/"+name)
	}
	return locks
}

func runs(c docker.Container) bool { return c.State == "running" || c.State == "restarting" }

// inState returns the containers that run, or those that do not.
func inState(containers []docker.Container, running bool) []docker.Container {
	return slices.DeleteFunc(slices.Clone(containers), func(c docker.Container) bool { return runs(c) != running })
}

func (s *service) control(action func(context.Context, string) error, container docker.Container) func(context.Context, *change.Run) error {
	return func(ctx context.Context, _ *change.Run) error { return action(ctx, container.ID) }
}

// stop stops a container, and notes when. Its exit code does not tell that: many programs end
// with an error if somebody stops them.
func (s *service) stop(container docker.Container) func(context.Context, *change.Run) error {
	return func(ctx context.Context, _ *change.Run) error {
		if err := s.Docker.Stop(ctx, container.ID); err != nil {
			return err
		}
		return s.Store.SaveFact(ctx, factStopped, container.Name, time.Now())
	}
}

// controlNamed is control for a container that has another ID by then, because a step before
// has created it again.
func (s *service) controlNamed(action func(context.Context, string) error, name string) func(context.Context, *change.Run) error {
	return func(ctx context.Context, _ *change.Run) error {
		now, err := s.Docker.Named(ctx, name)
		if err != nil {
			return err
		}
		return action(ctx, now.ID)
	}
}

// testStep waits until a container works.
func (s *service) testStep(container docker.Container) change.Step {
	return change.Step{Title: "Test " + container.Name, Do: func(ctx context.Context, _ *change.Run) error {
		return s.Docker.WaitHealthy(ctx, container.ID)
	}}
}
