package agent

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/daemons"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vpn"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// installTime bounds what takes packages back, on a slow computer whose apt is busy.
const installTime = 30 * time.Minute

func serviceLock(name string) string { return "service/" + name }

func (s *service) registerServices() {
	s.Changes.Handle("control_service", s.planControlService)
	s.Changes.Handle("remove_service", s.planRemoveService)
	s.Changes.HandleRepair("restore_service", s.planRestoreService, func(c *nodekeepv1.Change) change.Scope {
		// Nobody waits for it, because the rest of the node works. But it must not be forgotten: the
		// packages may be half there.
		return change.Scope{Locks: []string{keptLock(c.GetRestoreService().GetKeptId())}, Unsafe: true}
	})
}

var serviceVerdicts = map[daemons.Verdict]nodekeepv1.ServiceVerdict{
	daemons.NotNeeded: nodekeepv1.ServiceVerdict_SERVICE_VERDICT_NOT_NEEDED, daemons.Unknown: nodekeepv1.ServiceVerdict_SERVICE_VERDICT_UNKNOWN,
	daemons.Unchecked: nodekeepv1.ServiceVerdict_SERVICE_VERDICT_UNCHECKED, daemons.InUse: nodekeepv1.ServiceVerdict_SERVICE_VERDICT_IN_USE, daemons.Needed: nodekeepv1.ServiceVerdict_SERVICE_VERDICT_NEEDED,
}

// listDaemons returns the services of the node, and who needs them.
func (s *service) listDaemons(ctx context.Context) ([]daemons.Daemon, error) {
	around, err := s.aroundServices(ctx)
	if err != nil {
		return nil, err
	}
	return s.daemons.List(ctx, around)
}

// aroundServices returns what can need the services of the node. If Docker does not answer, nobody
// can say that something is not needed.
func (s *service) aroundServices(ctx context.Context) (daemons.Around, error) {
	around := daemons.Around{Tools: platform.NodePackages()}
	containers, err := s.Docker.List(ctx)
	volumes, volumesErr := s.Docker.Volumes(ctx)
	around.Problem = errors.Join(err, volumesErr)
	known, err := s.Apps.All(ctx)
	if err != nil {
		return around, err
	}
	for _, container := range containers {
		title := "The container " + container.Name
		if app, ok := known[container.Stack]; ok {
			title = "The app " + app.Title
		}
		around.Containers = append(around.Containers, daemons.Container{Title: title, Folders: slices.Concat(container.Folders, container.ReadFolders)})
	}
	for _, volume := range volumes {
		if volume.Remote() {
			around.RemoteVolumes = append(around.RemoteVolumes, volume.Name)
		}
	}
	aside, err := s.kept(ctx)
	if err != nil {
		return around, err
	}
	for _, thing := range aside { // An undo makes its volumes again.
		for _, volume := range thing.Volumes {
			if volume.Remote {
				around.RemoteVolumes = append(around.RemoteVolumes, volume.Name+", which can still come back")
			}
		}
	}
	slices.Sort(around.RemoteVolumes)
	playbooks, err := s.Store.Documents(ctx, kindPlaybook)
	if err != nil {
		return around, err
	}
	for _, document := range playbooks {
		file, err := store.Decode[playbookFile](document)
		if err != nil {
			return around, err
		}
		around.Scripts = append(around.Scripts, daemons.Script{Title: "The playbook " + document.Name, Text: file.Content})
	}
	status, err := s.VPN.Status(ctx)
	// If Tailscale does not answer, the node may still be in the VPN after the next start.
	around.VPN = err == nil && (status.Known || status.State != vpn.SignedOut) || err != nil && !errors.Is(err, vpn.ErrMissing)
	return around, nil
}

// LearnServices finds out what ListServices will want to know from apt, once the packages have changed
// and nobody changes them any more.
func (s *service) LearnServices(ctx context.Context) error {
	stamp := s.daemons.Stamp()
	before := s.packagesSeen
	s.packagesSeen = stamp
	if stamp == "" || stamp == s.packagesLearned || stamp != before && before != "" {
		return nil
	}
	around, err := s.aroundServices(ctx)
	if err != nil || around.Problem != nil { // Docker may answer the next time.
		return err
	}
	s.packagesLearned = stamp
	if _, err = s.daemons.List(ctx, around); err != nil {
		return err
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_NODE) // The overview did not wait for it.
	return nil
}

func (s *service) ListServices(ctx context.Context, _ *connect.Request[nodekeepv1.ListServicesRequest]) (*connect.Response[nodekeepv1.ListServicesResponse], error) {
	list, err := s.listDaemons(ctx)
	if err != nil {
		return nil, err
	}
	state, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	report, err := store.OptionalFact[scan.Report](ctx, s.Store, factReport, nodeTarget)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListServicesResponse{}
	for _, daemon := range list {
		response.Services = append(response.Services, serviceToProto(daemon, state, report))
	}
	removed, err := s.daemons.Removed(ctx, s.copies())
	if err != nil { // The services themselves matter more.
		slog.Warn("cannot find the removed services", "error", err)
	}
	for _, item := range removed {
		entry := &nodekeepv1.RemovedService{KeptId: item.ID, Name: item.Name, Purpose: item.Purpose, RemovedTime: timestamppb.New(item.At), UntilTime: timestamppb.New(item.At.Add(copyLifetime))}
		for _, kept := range item.Packages {
			entry.Packages = append(entry.Packages, kept.Name)
		}
		response.Removed = append(response.Removed, entry)
	}
	return connect.NewResponse(response), nil
}

// serviceKeptUntil returns until when a removed service can come back, or nil.
func (s *service) serviceKeptUntil(id string) *timestamppb.Timestamp {
	kept, err := daemons.Load(filepath.Join(s.copies(), id))
	if err != nil || kept.Back || !kept.Begun {
		return nil
	}
	return timestamppb.New(kept.At.Add(copyLifetime))
}

func serviceToProto(daemon daemons.Daemon, state firewallState, report scan.Report) *nodekeepv1.NodeService {
	item := &nodekeepv1.NodeService{
		Name: daemon.Name, Description: daemon.Description, State: serviceStates[daemon.State], MemoryBytes: daemon.Memory,
		CanRestart: daemon.CanRestart(), CanStop: daemon.CanStop(), StartsWithNode: daemon.StartsWithNode,
		Purpose: daemon.Purpose, About: daemon.About, Package: daemon.Package.Name, PackageVersion: daemon.Package.Version,
		Verdict: serviceVerdicts[daemon.Verdict], Reason: daemon.Reason, NeededBy: daemon.Users,
		PortsUnknown: daemon.PortsUnknown, PackageUnknown: daemon.PackageUnknown,
	}
	if !daemon.Since.IsZero() {
		item.Since = timestamppb.New(daemon.Since)
	}
	if !daemon.Installed.IsZero() {
		item.InstalledTime = timestamppb.New(daemon.Installed)
	}
	for _, port := range daemon.Ports {
		item.Ports = append(item.Ports, &nodekeepv1.ServicePort{Port: uint32(port.Port), Protocol: protocolNames[port.Protocol], Reach: state.reach(port.Port, port.Protocol)})
	}
	if daemon.Package.Name != "" && !report.At.IsZero() {
		found := map[string]bool{}
		for _, finding := range report.Findings {
			if finding.Package == daemon.Package.Source || slices.Contains(finding.Parts, daemon.Package.Name) {
				found[finding.ID] = true
			}
		}
		count := int32(len(found)) //nolint:gosec // A report has far fewer.
		item.Vulnerabilities = &count
	}
	if removal := daemon.Removal; removal != nil {
		item.Removal = &nodekeepv1.ServiceRemoval{Packages: removal.Names(), SizeBytes: removal.Size(), Blocked: removal.Blocked}
		for _, name := range removal.Services {
			if name != daemon.Name {
				item.Removal.Services = append(item.Removal.Services, name)
			}
		}
	}
	return item
}

// removable returns a service with what goes away with it, or an error if it has to stay.
func (s *service) removable(ctx context.Context, name string) (daemons.Daemon, error) {
	list, err := s.listDaemons(ctx)
	if err != nil {
		return daemons.Daemon{}, err
	}
	i := slices.IndexFunc(list, func(d daemons.Daemon) bool { return d.Name == name })
	if i < 0 {
		return daemons.Daemon{}, fault.Missing("The node has no such service.")
	}
	switch daemon := list[i]; {
	case daemon.Verdict != daemons.NotNeeded:
		return daemon, fault.Newf("Nodekeep only removes what nobody needs, and that is not sure about %s: %s.", name, text.Uncapitalize(daemon.Reason))
	case daemon.Removal.Blocked != "":
		return daemon, fault.New(daemon.Removal.Blocked)
	default:
		return daemon, nil
	}
}

func (s *service) servicePlan(title, name string, services []string) *change.Plan {
	plan := nodePlan(title)
	plan.Subject, plan.About = name, []store.Subject{change.Subject(aboutService, name)} // The others that go away with it come later.
	plan.Locks = append(plan.Locks, packagesLock, hardeningLock)
	for _, other := range services {
		plan.Locks = append(plan.Locks, serviceLock(other))
	}
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_SECURITY, nodekeepv1.Topic_TOPIC_HARDENING, nodekeepv1.Topic_TOPIC_FIREWALL)
	return plan
}

func restoreService(id string, completes bool) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreService{RestoreService: &nodekeepv1.RestoreService{KeptId: id, Completes: completes}}}
}

func (s *service) planRemoveService(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRemoveService().GetName()
	daemon, err := s.removable(ctx, name)
	if err != nil {
		return nil, err
	}
	removal := *daemon.Removal
	kept := change.NewID()
	dir := filepath.Join(s.copies(), kept)
	plan := s.servicePlan("Remove "+name, name, removal.Services)
	plan.Undo, plan.Back, plan.Restored = restoreService(kept, false), "Install it again", name+" is there again, as before."
	plan.Summary = name + " is gone. Until " + text.Day(time.Now().Add(copyLifetime)) + ", Undo brings it back."
	plan.Differences = removalDifferences(daemon)
	for _, item := range removal.Packages {
		plan.Lines = append(plan.Lines, "- "+item.Name+" "+item.Version)
	}
	if slices.Contains(removal.Services, "nmbd") {
		plan.Warnings = append(plan.Warnings, "Older Windows computers do not find the node by its short name any more.")
	}
	same := func(ctx context.Context) error {
		now, err := s.removable(ctx, name)
		if err != nil {
			return err
		}
		if !slices.Equal(now.Removal.Packages, removal.Packages) {
			return fault.New("Other packages would go away in the meantime. Make the change again.")
		}
		return nil
	}
	var running []string
	plan.Steps = []change.Step{
		{
			Title: "Keep its packages and settings", Check: same,
			Do:   func(ctx context.Context, run *change.Run) error { return s.daemons.Keep(ctx, dir, daemon, run.Log) },
			Undo: func(context.Context, *change.Run) error { return daemons.Discard(dir) },
		},
		{
			Title: "Remove " + text.Count(len(removal.Packages), "package", "packages"), Check: same,
			Guard: func(context.Context) (*nodekeepv1.Change, error) { return restoreService(kept, false), nil },
			Do: func(ctx context.Context, run *change.Run) (err error) {
				if running, err = s.daemons.Running(ctx, removal.Services); err != nil {
					return err
				}
				return s.daemons.Remove(ctx, dir, run.Log)
			},
			Undo: func(ctx context.Context, run *change.Run) error {
				return s.daemons.Restore(ctx, dir, run.Log, run.Warn)
			},
			UndoTimeout: installTime,
		},
		{Title: "Test that everything else still runs", Settles: true, Do: func(ctx context.Context, _ *change.Run) error {
			return s.daemons.Gone(ctx, dir, running)
		}},
		s.compareStep(), s.scanAgain(true),
	}
	return plan, nil
}

func removalDifferences(daemon daemons.Daemon) []*nodekeepv1.Difference {
	removal := daemon.Removal
	list := []*nodekeepv1.Difference{packageDifference(daemon.Package.Name, daemon.Package.Version, "")}
	if others := len(removal.Packages) - 1; others > 0 {
		list = append(list, &nodekeepv1.Difference{Label: "Packages that only it needed", Before: strconv.Itoa(others), After: "removed"})
	}
	for _, port := range daemon.Ports {
		list = append(list, &nodekeepv1.Difference{Label: "Port " + strconv.Itoa(int(port.Port)), Before: "open for " + daemon.Name, After: "nobody listens"})
	}
	return append(list, &nodekeepv1.Difference{Label: "Space", After: text.Size(removal.Size()) + " more free after 30 days"})
}

// compareStep compares the node with the rules of the hardening again, if somebody has done so
// before.
func (s *service) compareStep() change.Step {
	return change.Step{Title: "Compare the node with its rules", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
		if err := s.checkRulesAfterRestart(ctx); err != nil {
			run.Warn(text.Sentence(err.Error())) // The next scan does the same.
		}
		return ctx.Err()
	}}
}

func (s *service) planRestoreService(_ context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	id := c.GetRestoreService().GetKeptId()
	if !validCopyID.MatchString(id) {
		return nil, daemons.ErrNothingKept
	}
	dir := filepath.Join(s.copies(), id)
	owed := s.owedAs(func(item change.Owed) bool { return item.Change.GetRestoreService().GetKeptId() == id })
	kept, err := daemons.Load(dir)
	if errors.Is(err, daemons.ErrNothingKept) && owed != nil { // Nothing was removed without it.
		return nil, change.Nothing("Nothing has to be repaired.")
	}
	if err != nil {
		return nil, err
	}
	if kept.Back || !kept.Begun && owed == nil {
		return nil, change.Nothing(kept.Name + " is there again already.")
	}
	plan := s.servicePlan("Restore "+kept.Name, kept.Name, kept.Services)
	plan.Summary = kept.Name + " is there again, as before."
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveService{RemoveService: &nodekeepv1.RemoveService{Name: kept.Name}}}
	plan.Differences = []*nodekeepv1.Difference{packageDifference(kept.Packages[0].Name, "", kept.Packages[0].Version)}
	if others := len(kept.Packages) - 1; others > 0 {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Other packages", After: strconv.Itoa(others)})
	}
	guard := restoreService(id, true)
	if owed != nil {
		plan.Repairs, plan.Completes, guard = owed, owed.Change.GetRestoreService().GetCompletes(), owed.Change
		if !plan.Completes { // The service was not removed after all, and the first run has never ended.
			plan.Title, plan.Undo = "Repair "+kept.Name, nil
		}
	}
	plan.Steps = []change.Step{
		{
			Title: "Install " + text.Count(len(kept.Packages), "package", "packages") + " again",
			Guard: func(context.Context) (*nodekeepv1.Change, error) { return guard, nil },
			Do: func(ctx context.Context, run *change.Run) error {
				return s.daemons.Restore(ctx, dir, run.Log, run.Warn)
			},
			Settles: true,
		},
		{Title: "Delete what was kept", Extra: true, Do: func(_ context.Context, run *change.Run) error {
			if err := daemons.Forget(dir); err != nil {
				run.Warn(text.Sentence(err.Error())) // It goes after 30 days in any case.
			}
			return nil
		}},
		s.compareStep(), s.scanAgain(true),
	}
	return plan, nil
}
