package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// restoration is what brings an app back.
type restoration struct {
	record     backup.Record
	id         string
	name       string
	app        apps.App
	definition apps.Definition
}

// copiesOf returns where the files of a backup belong.
func (s *service) copiesOf(ctx context.Context, r restoration) ([]backup.Copy, error) {
	var copies []backup.Copy
	if r.record.Dir != "" {
		copies = append(copies, backup.Copy{From: r.record.Dir, To: s.Platform.Compose.Path(r.name)})
	}
	for _, volume := range r.definition.Volumes {
		i := slices.IndexFunc(r.record.Volumes, func(v backup.Volume) bool { return v.Key == volume.Key })
		if i < 0 {
			continue
		}
		var labels map[string]string
		if !volume.External { // Compose has to know it as its own.
			labels = map[string]string{"com.docker.compose.project": r.name, "com.docker.compose.volume": volume.Key}
		}
		if err := s.Docker.EnsureVolume(ctx, volume.Name, labels); err != nil {
			return nil, err
		}
		found, err := s.Docker.Volume(ctx, volume.Name)
		if err != nil {
			return nil, err
		}
		if found.Folder == "" {
			return nil, fault.Newf("The files of the volume %s are not on this node.", volume.Name)
		}
		copies = append(copies, backup.Copy{From: r.record.Volumes[i].Folder, To: found.Folder})
	}
	for _, folder := range r.record.Folders {
		// Other apps can have files there too.
		copies = append(copies, backup.Copy{From: folder, To: folder, More: true})
	}
	return copies, nil
}

func (s *service) restoreFiles(ctx context.Context, r restoration, run *change.Run) error {
	copies, err := s.copiesOf(ctx, r)
	if err != nil {
		return err
	}
	return s.Backups.Restore(ctx, r.id, copies, run)
}

func (s *service) planRestoreApp(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return nil, err
	}
	saved, err := status.Find(c.GetRestoreApp().GetId())
	if err != nil {
		return nil, err
	}
	if saved.Item == backup.Node {
		return nil, fault.New("The backup of Nodekeep itself is for a new node. Install Nodekeep there, and run: sudo nodekeepctl restore")
	}
	record, err := s.Backups.Record(ctx, saved.ID)
	if err != nil {
		return nil, err
	}
	file, definition, err := s.Apps.Define(ctx, record.Name, record.App.Compose, record.Secrets)
	if err != nil {
		return nil, err
	}
	if missing := apps.Missing(file, record.Secrets); len(missing) > 0 {
		return nil, fault.Newf("The backup has no value for %s.", strings.Join(missing, ", "))
	}
	r := restoration{record: record, id: saved.ID, name: record.Name, app: record.App, definition: definition}
	plan := backupPlan("")
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECRETS)
	plan.Subject = record.Name
	if c.GetRestoreApp().GetBeside() {
		return s.planRestoreBeside(ctx, user, plan, r, saved.At)
	}
	return s.planRestoreInPlace(ctx, user, plan, r, saved.At)
}

// missingParts warns of what the app uses, but the backup does not have.
func missingParts(r restoration, otherwise string) []string {
	var warnings []string
	for _, volume := range r.definition.Volumes {
		if !slices.ContainsFunc(r.record.Volumes, func(v backup.Volume) bool { return v.Key == volume.Key }) {
			warnings = append(warnings, "The backup does not have the volume "+volume.Name+". "+otherwise)
		}
	}
	return warnings
}

func (s *service) planRestoreInPlace(ctx context.Context, user store.User, plan *change.Plan, r restoration, at time.Time) (*change.Plan, error) {
	before, version, err := s.Apps.Load(ctx, r.name)
	present := err == nil
	if errors.Is(err, store.ErrNotFound) {
		err = s.freeName(ctx, r.name)
	}
	if err != nil {
		return nil, err
	}
	secrets, err := s.Apps.Values(ctx, r.name)
	if err != nil {
		return nil, err
	}
	title := r.app.Title
	plan.Title = "Restore " + title + " from " + s.when(at)
	plan.Locks = append(plan.Locks, workloadLock(r.name))
	plan.Warnings = append(missingParts(r, "It stays as it is."), r.definition.Warnings...)
	plan.Summary = title + " is as it was on " + s.when(at) + "."
	plan.OnFailure = "Nodekeep stops the app again."
	safety := ""
	if present {
		plan.Downtime = title + " is not reachable until its data is back."
		plan.OnFailure = "Nodekeep brings back the app as it is now."
		plan.Lines = limited(text.Diff(before.Compose, r.app.Compose))
		plan.Warnings = append([]string{"What " + title + " has stored since then is gone afterwards. Nodekeep backs it up first."}, plan.Warnings...)
		plan.Steps = append(plan.Steps, change.Step{Title: "Back up " + title + " as it is now", Do: func(ctx context.Context, run *change.Run) error {
			if safety, err = s.Backups.Save(ctx, r.name, true, run); err != nil {
				return err
			}
			run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreApp{RestoreApp: &nodekeepv1.RestoreApp{Id: safety}}})
			return nil
		}}, change.Step{Title: "Stop " + title, Do: func(ctx context.Context, run *change.Run) error {
			return s.Platform.Compose.Down(ctx, r.name, false, run.Log)
		}, Undo: func(ctx context.Context, run *change.Run) error { return s.Apps.Deploy(ctx, r.name, before, run.Log) }})
	}
	if !maps.Equal(secrets, r.record.Secrets) {
		plan.Steps = append(plan.Steps, s.secretsStep(r, secrets))
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Bring back its data", Do: func(ctx context.Context, run *change.Run) error {
		return s.restoreFiles(ctx, r, run)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		if safety == "" {
			return nil
		}
		old, err := s.Backups.Record(ctx, safety)
		if err != nil {
			return err
		}
		_, definition, err := s.Apps.Define(ctx, r.name, before.Compose, old.Secrets)
		if err != nil {
			return err
		}
		return s.restoreFiles(ctx, restoration{record: old, id: safety, name: r.name, app: before, definition: definition}, run)
	}})
	start := change.Step{Title: "Start " + title + ", and test it", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.Apps.Pull(ctx, r.name, r.app, run.Log); err != nil {
			return err
		}
		return s.Apps.Deploy(ctx, r.name, r.app, run.Log)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		return s.Platform.Compose.Down(ctx, r.name, false, run.Log)
	}}
	save := change.Step{Title: "Save the app", Do: func(ctx context.Context, _ *change.Run) error {
		return s.Apps.Save(ctx, user.Actor(), r.name, r.app)
	}}
	if present {
		plan.Steps = append(plan.Steps, start, save)
	} else {
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: r.name}}}
		s.addAddresses(ctx, user, plan, r.record.Routes)
		if len(r.record.Access.Services) > 0 {
			plan.Warnings = append(plan.Warnings, title+" can ask OpenBao for its secrets again.")
			plan.Steps = append(plan.Steps, change.Step{Title: "Let it ask OpenBao for its secrets", Do: func(ctx context.Context, _ *change.Run) error {
				return s.Platform.SaveAccess(ctx, user.Actor(), r.name, r.record.Access)
			}, Undo: func(ctx context.Context, _ *change.Run) error {
				return s.Platform.SaveAccess(ctx, user.Actor(), r.name, platform.Access{})
			}})
		}
		plan.Steps = append(plan.Steps, start, save, s.refreshStep())
	}
	plan.Steps = append(plan.Steps, s.readBackupsStep())
	plan.Steps = guarded(plan.Steps, func(ctx context.Context) error {
		if present {
			if err := s.sameApp(ctx, r.name, version); err != nil {
				return err
			}
		} else if err := s.freeName(ctx, r.name); err != nil {
			return err
		}
		return s.sameSecrets(ctx, vault.App(r.name), secrets)
	})
	return plan, nil
}

func (s *service) secretsStep(r restoration, before map[string]string) change.Step {
	path := vault.App(r.name)
	replace := func(ctx context.Context, values map[string]string) error {
		if len(values) == 0 {
			return s.Platform.Vault.Delete(ctx, path)
		}
		return s.Platform.Vault.Replace(ctx, path, values)
	}
	return change.Step{Title: "Bring back its secrets", Do: func(ctx context.Context, _ *change.Run) error {
		return replace(ctx, r.record.Secrets)
	}, Undo: func(ctx context.Context, _ *change.Run) error { return replace(ctx, before) }}
}

func (s *service) readBackupsStep() change.Step {
	return change.Step{Title: "Look which backups are there", Do: func(ctx context.Context, _ *change.Run) error { return s.Backups.Refresh(ctx) }}
}

// addAddresses plans the addresses of an app that comes back. Something else can have one of
// them by now.
func (s *service) addAddresses(ctx context.Context, user store.User, plan *change.Plan, routes []platform.Route) {
	plan.Locks, plan.Topics = append(plan.Locks, networkLock), append(plan.Topics, nodekeepv1.Topic_TOPIC_NETWORK)
	for _, wanted := range routes {
		route, err := s.checkRoute(ctx, wanted.App, "", routeToProto(wanted))
		if err != nil {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s does not come back. %s", wanted.Host, text.Sentence(err.Error())))
			continue
		}
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Address", After: "https://" + route.Host + ", " + describeAccess(route)})
		plan.Steps = append(plan.Steps, s.routeStep("Save the address "+route.Host, user, nil, &route))
	}
}

// planRestoreBeside starts the app of a backup next to the one of today, so that the user can
// look for something in it.
func (s *service) planRestoreBeside(ctx context.Context, user store.User, plan *change.Plan, r restoration, at time.Time) (*change.Plan, error) {
	if len(r.record.Folders) > 0 {
		return nil, fault.Newf("%s cannot run twice, because it uses %s of the node. Replace the running app.", r.app.Title, strings.Join(r.record.Folders, ", "))
	}
	if len(r.definition.Shared) > 0 {
		return nil, fault.Newf("%s cannot run twice, because it is in the network %s with other containers. Replace the running app.", r.app.Title, strings.Join(r.definition.Shared, ", "))
	}
	file, err := apps.Parse(r.app.Compose)
	if err != nil {
		return nil, err
	}
	expose := map[string][]int{}
	for _, service := range r.definition.Services {
		expose[service.Name] = service.Ports
	}
	file.ClosePorts(expose)
	file.Detach()
	draft := apps.Draft{Name: r.name + "-restored", App: r.app}
	draft.App.Title, draft.App.Compose = r.app.Title+" (restored)", file.String()
	if err := s.findName(ctx, &draft); err != nil {
		return nil, err
	}
	old := r.definition
	r.name, r.app = draft.Name, draft.App
	if _, r.definition, err = s.Apps.Define(ctx, r.name, r.app.Compose, r.record.Secrets); err != nil {
		return nil, err
	}
	secrets, err := s.Apps.Values(ctx, r.name)
	if err != nil {
		return nil, err
	}

	plan.Title = "Restore " + backupTitle(r.record.Name, r.record.App) + " from " + s.when(at) + " next to the running app"
	plan.Locks = append(plan.Locks, workloadLock(r.name))
	plan.Warnings = append(missingParts(r, "It is empty."), r.definition.Warnings...)
	plan.Warnings = append(plan.Warnings, "It has the same secrets as the running one. If it sends messages or fetches mail, both do that now.")
	plan.OnFailure = "Nodekeep removes it again."
	plan.Summary = r.app.Title + " works. Remove it when you do not need it any more."
	remove := &nodekeepv1.RemoveApp{Name: r.name, DeleteData: true}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: remove}}
	plan.Steps = []change.Step{s.secretsStep(r, secrets), {Title: "Bring back its data", Do: func(ctx context.Context, run *change.Run) error {
		return s.restoreFiles(ctx, r, run)
	}, Undo: func(ctx context.Context, run *change.Run) error { return s.removeRestored(ctx, r, run) }}}
	if len(r.record.Routes) > 0 {
		settings, err := s.Platform.Settings(ctx)
		if err != nil {
			return nil, err
		}
		route := r.record.Routes[0]
		for i, service := range old.Services {
			if service.Container == route.Container {
				route.Container = r.definition.Services[i].Container
			}
		}
		// Nobody but administrators should take it for the real one.
		route.App, route.Host, route.Internet = r.name, r.name+"."+settings.Domain, false
		route.Access, route.Groups = platform.AccessGroups, []string{platform.AdminGroup}
		s.addAddresses(ctx, user, plan, []platform.Route{route})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Start it, and test it", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.Apps.Pull(ctx, r.name, r.app, run.Log); err != nil {
			return err
		}
		return s.Apps.Deploy(ctx, r.name, r.app, run.Log)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Remove(ctx, r.name, true, run.Log)
	}}, change.Step{Title: "Save the app", Do: func(ctx context.Context, _ *change.Run) error {
		return s.Apps.Save(ctx, user.Actor(), r.name, r.app)
	}}, s.refreshStep())
	plan.Steps = guarded(plan.Steps, func(ctx context.Context) error {
		if err := s.freeName(ctx, r.name); err != nil {
			return err
		}
		return s.sameSecrets(ctx, vault.App(r.name), secrets)
	})
	return plan, nil
}

// removeRestored deletes the volumes and files that a restoration has made for a copy of an
// app.
func (s *service) removeRestored(ctx context.Context, r restoration, run *change.Run) error {
	err := s.Apps.Remove(ctx, r.name, true, run.Log)
	for _, volume := range r.definition.Volumes {
		if failed := s.Docker.RemoveVolume(ctx, volume.Name); failed != nil && !errors.Is(failed, docker.ErrNotFound) {
			err = errors.Join(err, failed)
		}
	}
	return err
}

// planRestoreNode makes a new node from the backups of another one.
func (s *service) planRestoreNode(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	if user.Subject != rootSubject {
		return nil, fault.New("Only root on the node can restore it. Run this there: sudo nodekeepctl restore")
	}
	source := c.GetRestoreNode().GetSource()
	if _, err := s.Platform.Settings(ctx); err == nil {
		return nil, fault.New("This node is set up already. Restore single apps in its web interface.")
	} else if !errors.Is(err, platform.ErrNoSettings) {
		return nil, err
	}
	if strings.TrimSpace(source.GetRecoveryKey()) == "" {
		return nil, fault.New("Enter the recovery key of the node that has made the backups.")
	}
	target, login, err := s.readTarget(ctx, source)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Restore this node from " + target.Title(), Exclusive: true,
		OnFailure: "What is done stays. If the settings are back already, go on with: sudo nodekeepctl setup. Then restore the apps under Backups.",
		Topics:    []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_NETWORK, nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_BACKUPS},
		Summary:   "This node has taken the place of the other one. Everybody signs in as before. If its address is another one now, tell your router.",
	}
	plan.Steps = []change.Step{
		{Title: "Install Docker, and the tools of Nodekeep", Do: func(ctx context.Context, run *change.Run) error {
			return s.Platform.InstallTools(ctx, run.Log)
		}},
		{Title: "Bring back the settings, the people, and the secrets", Do: func(ctx context.Context, run *change.Run) error {
			if target.Server != nil {
				run.Log("The key of the server is " + target.Server.Fingerprint())
			}
			return s.Backups.RestoreNode(ctx, target, login, source.GetRecoveryKey(), run)
		}},
		{Title: "Use the address of this node", Do: func(ctx context.Context, run *change.Run) error { return s.adoptAddress(ctx, user, run) }},
		{Title: "Start OpenBao", Do: func(ctx context.Context, run *change.Run) error {
			if err := s.Platform.SetUpVault(ctx, run.Log); err != nil {
				return err
			}
			// The backups of today could be somewhere else than those of then.
			return s.Backups.SetTarget(ctx, user.Actor(), &target, login)
		}},
		s.deployStep(platform.CoreDNS), s.deployStep(platform.PocketID), s.signInStep(), s.deployStep(platform.Traefik), s.deployStep(platform.Nodekeep), s.refreshStep(),
		{Title: "Bring back the apps", Do: func(ctx context.Context, run *change.Run) error { return s.restoreAllApps(ctx, user, run) }},
	}
	return plan, nil
}

// adoptAddress makes the settings of another node fit this one.
func (s *service) adoptAddress(ctx context.Context, user store.User, run *change.Run) error {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return err
	}
	address, err := platform.HomeAddress()
	if err != nil {
		return err
	}
	if settings.Address != address {
		run.Warn("The address of the node is " + address + " now, and no longer " + settings.Address + ".")
		settings.Address = address
		if err := s.Platform.SaveSettings(ctx, user.Actor(), settings); err != nil {
			return err
		}
	}
	return s.HoldFirewall(ctx)
}

// restoreAllApps brings back every app that the node had. One that does not work must not
// keep the others from coming back.
func (s *service) restoreAllApps(ctx context.Context, user store.User, run *change.Run) error {
	if err := s.Backups.Refresh(ctx); err != nil {
		return err
	}
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return err
	}
	var failed []string
	for _, name := range slices.Sorted(maps.Keys(all)) {
		run.Log(all[name].Title)
		if err := s.restoreNewest(ctx, user, status, name, run); err != nil {
			if ctx.Err() != nil {
				return err
			}
			run.Warn(all[name].Title + " is not back. " + text.Sentence(err.Error()))
			failed = append(failed, all[name].Title)
		}
	}
	if len(failed) > 0 {
		run.SetSummary("This node has taken the place of the other one, but these apps are not back: " + strings.Join(failed, ", ") + ". The log says why. Restore them under Backups.")
	}
	return nil
}

func (s *service) restoreNewest(ctx context.Context, user store.User, status backup.Status, name string, run *change.Run) error {
	backups := status.Of(name)
	if len(backups) == 0 {
		return fault.New("It has no backup.")
	}
	record, err := s.Backups.Record(ctx, backups[0].ID)
	if err != nil {
		return err
	}
	// The secrets are back already, together with OpenBao.
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return err
	}
	_, definition, err := s.Apps.Define(ctx, name, record.App.Compose, values)
	if err != nil {
		return err
	}
	if err := s.restoreFiles(ctx, restoration{record: record, id: backups[0].ID, name: name, app: record.App, definition: definition}, run); err != nil {
		return err
	}
	if err := s.Apps.Pull(ctx, name, record.App, run.Log); err != nil {
		return err
	}
	if err := s.Apps.Deploy(ctx, name, record.App, run.Log); err != nil {
		return err
	}
	return s.Apps.Save(ctx, user.Actor(), name, record.App)
}
