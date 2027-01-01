package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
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

// has reports whether the backup contains a volume of the app.
func (r restoration) has(volume apps.Volume) bool {
	return slices.ContainsFunc(r.record.Volumes, func(v backup.Volume) bool { return v.Key == volume.Key })
}

// folders returns where the folders of the node in the backup are today.
func (r restoration) folders() []string {
	var folders []string
	for _, folder := range r.record.Folders {
		folders = append(folders, r.definition.Placement.Now(r.record.Placement.Named(folder)))
	}
	return folders
}

// usedByOthers returns the volumes in a backup that do not belong to the app itself, and that
// other containers use right now. Their data must not change under them.
func (s *service) usedByOthers(ctx context.Context, r restoration) ([]string, error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	var used []string
	for _, volume := range r.definition.Volumes {
		own := !volume.External && strings.HasPrefix(volume.Name, r.name+"_")
		if !own && r.has(volume) && slices.ContainsFunc(usersOf(volume.Name, containers), func(c docker.Container) bool { return c.Stack != r.name && active(c) }) {
			used = append(used, volume.Name)
		}
	}
	return used, nil
}

// active reports whether the programs of a container can use its files.
func active(c docker.Container) bool {
	return slices.Contains([]string{"running", "paused", "restarting"}, c.State)
}

// copiesOf returns where the files of a backup belong.
func (s *service) copiesOf(ctx context.Context, r restoration, run *change.Run) ([]backup.Copy, error) {
	used, err := s.usedByOthers(ctx, r)
	if err != nil {
		return nil, err
	}
	var copies []backup.Copy
	if r.record.Dir != "" {
		copies = append(copies, backup.Copy{From: r.record.Dir, To: s.Platform.Compose.Path(r.name)})
	}
	for _, volume := range r.definition.Volumes {
		i := slices.IndexFunc(r.record.Volumes, func(v backup.Volume) bool { return v.Key == volume.Key })
		if i < 0 {
			continue
		}
		if slices.Contains(used, volume.Name) {
			run.Log(staysInUse(volume.Name))
			continue
		}
		var labels map[string]string
		if !volume.External { // Compose has to know it as its own.
			labels = map[string]string{"com.docker.compose.project": r.name, "com.docker.compose.volume": volume.Key}
		}
		if volume.Folder != "" {
			if err := s.System.MakeFolder(volume.Folder); err != nil {
				return nil, err
			}
		}
		if err := s.Docker.EnsureVolume(ctx, volume.Name, volume.Folder, labels); err != nil {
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
	for i, folder := range r.folders() {
		// Other apps can have files there too.
		copies = append(copies, backup.Copy{From: r.record.Folders[i], To: folder, More: true})
	}
	return copies, nil
}

func staysInUse(volume string) string {
	return "The volume " + volume + " stays as it is, because containers outside of the app use it."
}

// keepsBackups checks that none of the folders that a restoration replaces has backups in it.
func (s *service) keepsBackups(ctx context.Context, r restoration) error {
	used, err := s.usedByOthers(ctx, r)
	if err != nil {
		return err
	}
	folders := []string{s.Platform.Compose.Path(r.name)}
	for _, volume := range r.definition.Volumes {
		if !r.has(volume) || slices.Contains(used, volume.Name) {
			continue
		}
		found, err := s.Docker.Volume(ctx, volume.Name)
		if errors.Is(err, docker.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if found.Folder != "" {
			folders = append(folders, found.Folder)
		}
	}
	for _, folder := range folders {
		if err := backup.CheckRemoval(ctx, folder); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) restoreFiles(ctx context.Context, r restoration, run *change.Run) error {
	copies, err := s.copiesOf(ctx, r, run)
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
		if !r.has(volume) {
			warnings = append(warnings, "The backup does not have the volume "+volume.Name+". "+otherwise)
		}
	}
	return warnings
}

// leftBehind returns what a removed app has left on the node, and the backup replaces.
func (s *service) leftBehind(ctx context.Context, r restoration, used []string) (volumes []string, folder string, err error) {
	for _, volume := range r.definition.Volumes {
		if !r.has(volume) || slices.Contains(used, volume.Name) {
			continue
		}
		if _, err := s.Docker.Volume(ctx, volume.Name); err == nil {
			volumes = append(volumes, volume.Name)
		} else if !errors.Is(err, docker.ErrNotFound) {
			return nil, "", err
		}
	}
	dir := s.Platform.Compose.Path(r.name)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if r.record.Dir != "" && slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
		return !slices.Contains([]string{compose.FileName, compose.OverrideName}, entry.Name())
	}) {
		folder = dir
	}
	return volumes, folder, err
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
	restored, signOn, err := s.restoredSecrets(ctx, r.name, secrets, r.record)
	if err != nil {
		return nil, err
	}
	sends, err := s.restoredEmail(ctx, r.name, secrets, restored, r.record)
	if err != nil {
		return nil, err
	}
	title := r.app.Title
	plan.Title = "Restore " + title + " from " + text.When(at)
	plan.Locks = append(plan.Locks, workloadLock(r.name))
	plan.Warnings = append(missingParts(r, "It stays as it is."), r.definition.Warnings...)
	used, err := s.usedByOthers(ctx, r)
	if err != nil {
		return nil, err
	}
	for _, volume := range used {
		plan.Warnings = append(plan.Warnings, staysInUse(volume))
	}
	plan.Summary = title + " is as it was on " + text.When(at) + "."
	safety := ""
	var setAside *change.Step
	if !present {
		volumes, folder, err := s.leftBehind(ctx, r, used)
		if err != nil {
			return nil, err
		}
		if len(volumes) > 0 || folder != "" {
			var left []string
			for _, volume := range volumes {
				plan.Locks, left = append(plan.Locks, volumeLock(volume)), append(left, "the volume "+volume)
			}
			if folder != "" {
				left = append(left, "the files in "+folder)
			}
			plan.Warnings = append([]string{title + " has left something behind: " + strings.Join(left, ", ") + ". The backup takes its place, and Nodekeep keeps it for 7 days."}, plan.Warnings...)
			setAside = &change.Step{Title: "Set aside what " + title + " has left behind", Do: func(ctx context.Context, run *change.Run) error {
				return s.dataAside(ctx, "What "+title+" has left behind", title, volumes, folder, run)
			}}
		}
	} else {
		// What the backup replaces has to be in the new one, also if the user usually leaves it out.
		replaced := r.folders()
		for _, volume := range r.definition.Volumes {
			if r.has(volume) {
				replaced = append(replaced, volume.Name)
			}
		}
		unnamed, err := s.Backups.Unnamed(ctx, r.name)
		if err != nil {
			return nil, err
		}
		plan.Final = len(unnamed) > 0
		for _, container := range unnamed {
			plan.Warnings = append([]string{container + " keeps data in a volume without a name, which is in no backup. It starts with an empty one, also after an undo."}, plan.Warnings...)
		}
		routes, err := s.Platform.RoutesOf(ctx, r.name)
		if err != nil {
			return nil, err
		}
		plan.Warnings = append(plan.Warnings, lostAddresses(routes, before.Compose, r.app.Compose)...)
		plan.Downtime = title + " is not reachable until its data is back."
		plan.Warnings = append([]string{"What " + title + " has stored since then is gone afterwards. Nodekeep backs it up first."}, plan.Warnings...)
		plan.Steps = append(plan.Steps, change.Step{Title: "Back up " + title + " as it is now", Do: func(ctx context.Context, run *change.Run) error {
			if safety, err = s.Backups.Save(ctx, r.name, true, run, replaced...); err != nil {
				return err
			}
			run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreApp{RestoreApp: &nodekeepv1.RestoreApp{Id: safety}}})
			// If the rest does not work, the user has to find it.
			return s.readBackupsStep().Do(ctx, run)
		}})
	}
	// Until its data changes, it only has to start again.
	repairer := s.repairer(r.name)
	var secretsBefore *int32
	withSecrets := repairer.guard(func(repair *nodekeepv1.RepairWorkload) { repair.Secrets = secretsBefore })
	withData := func(startedWith string) func(context.Context) (*nodekeepv1.Change, error) {
		return repairer.guard(func(repair *nodekeepv1.RepairWorkload) {
			if repair.Secrets = secretsBefore; signOn != nil {
				repair.SignOn = new(int32) // It had none.
			}
			if sends != nil {
				repair.Email = new(int32) // It could send none.
			}
			repair.Data, repair.StartedWith = &nodekeepv1.BackupPath{Id: safety}, startedWith
		})
	}
	bringBack := s.appSecretsStep("Bring back its secrets", r.name, secrets, restored)
	if !maps.Equal(secrets, restored) {
		if secretsBefore, err = s.secretsVersion(ctx, r.name); err != nil {
			return nil, err
		}
		if present { // Otherwise, guardNew has the guard for it.
			bringBack.Guard = withSecrets
		}
		plan.Steps = append(plan.Steps, bringBack)
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Download the images", Check: func(ctx context.Context) error {
		return s.keepsBackups(ctx, r)
	}, Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Pull(ctx, r.name, r.app, run.Log)
	}})
	if present {
		plan.Steps = append(plan.Steps, change.Step{Title: "Stop " + title, Guard: withSecrets, Do: func(ctx context.Context, run *change.Run) error {
			return s.Platform.Compose.Down(ctx, r.name, false, run.Log)
		}, Undo: func(ctx context.Context, run *change.Run) error {
			// It starts with the secrets of today.
			if err := bringBack.Undo(ctx, run); err != nil {
				return err
			}
			return s.Apps.Deploy(ctx, r.name, before, run.Log)
		}})
	}
	var begun time.Time
	var folders []string // that the restoration replaces
	bringData := change.Step{Title: "Bring back its data", Do: func(ctx context.Context, run *change.Run) error {
		copies, err := s.copiesOf(ctx, r, run)
		if err != nil {
			return err
		}
		begun = time.Now()
		for _, item := range copies {
			folders = append(folders, item.To)
		}
		return s.Backups.Restore(ctx, r.id, copies, run)
	}, UndoTimeout: backup.CopyTimeout, Undo: func(ctx context.Context, run *change.Run) (err error) {
		if safety == "" {
			return nil
		}
		defer func() {
			if err != nil && backup.Untouched(begun, folders...) {
				run.Log("Nothing of the data has changed.")
				err = nil
			}
		}()
		old, err := s.Backups.Record(ctx, safety)
		if err != nil {
			return err
		}
		_, definition, err := s.Apps.Define(ctx, r.name, before.Compose, old.Secrets)
		if err != nil {
			return err
		}
		return s.restoreFiles(ctx, restoration{record: old, id: safety, name: r.name, app: before, definition: definition}, run)
	}}
	if present {
		bringData.Guard = withData("")
	}
	if setAside != nil {
		plan.Steps = append(plan.Steps, *setAside)
	}
	plan.Steps = append(plan.Steps, bringData)
	start := change.Step{Title: "Start " + title + ", and test it", Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Deploy(ctx, r.name, r.app, run.Log)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		return s.Platform.Compose.Down(ctx, r.name, false, run.Log)
	}}
	save := s.saveRestoredStep(user, r)
	if present {
		save.Undo = func(ctx context.Context, _ *change.Run) error { return s.Apps.Save(ctx, user.Actor(), r.name, before) }
		if signOn != nil {
			routes, err := s.Platform.RoutesOf(ctx, r.name)
			if err != nil {
				return nil, err
			}
			plan.Warnings = append(plan.Warnings, leftToApp(routes)...)
			plan.Locks = append(plan.Locks, networkLock)
			plan.Steps = append(plan.Steps, s.signOnStep(user, r.name, signOn), s.refreshStep())
		}
		if err := s.planEmail(ctx, user, plan, r.name, title, sends); err != nil {
			return nil, err
		}
		start.Guard, save.Guard, save.Settles = withData(r.id), withData(r.id), true
		plan.Steps = append(plan.Steps, start, save)
	} else {
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: r.name}}}
		s.addAddresses(ctx, user, plan, r.name, r.record.Routes, signOn)
		if len(r.record.Access.Services) > 0 {
			plan.Warnings = append(plan.Warnings, title+" can ask OpenBao for its secrets again.")
			plan.Steps = append(plan.Steps, change.Step{Title: "Let it ask OpenBao for its secrets", Do: func(ctx context.Context, _ *change.Run) error {
				return s.Platform.SaveAccess(ctx, user.Actor(), r.name, r.record.Access)
			}, Undo: func(ctx context.Context, _ *change.Run) error {
				return s.Platform.EndAccess(ctx, user.Actor(), r.name)
			}})
		}
		if err := s.planLimit(ctx, user, plan, r.name, title, r.record.Outgoing); err != nil {
			return nil, err
		}
		if err := s.planEmail(ctx, user, plan, r.name, title, sends); err != nil {
			return nil, err
		}
		plan.Steps = append(plan.Steps, start, save, s.refreshStep())
		if secretsBefore == nil {
			if secretsBefore, err = s.secretsVersion(ctx, r.name); err != nil {
				return nil, err
			}
		}
		guardNew(plan.Steps, r.name, func() *nodekeepv1.RepairWorkload { return &nodekeepv1.RepairWorkload{Secrets: secretsBefore} }, nil)
	}
	last := s.readBackupsStep()
	read := last.Do
	last.Do = func(ctx context.Context, run *change.Run) error {
		// This is the last step, because a run that stops before can still go back.
		if err := s.Backups.AppRestored(ctx, r.name, at); err != nil {
			run.Warn("The restoration of the node does not know that " + title + " is back. " + text.Sentence(err.Error()))
		}
		return read(ctx, run)
	}
	plan.Steps = append(plan.Steps, last)
	plan.Expect(func(ctx context.Context) error {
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

// saveRestoredStep adds an app to the list that has come back.
func (s *service) saveRestoredStep(user store.User, r restoration) change.Step {
	return change.Step{Title: saveTitle, Do: func(ctx context.Context, _ *change.Run) error {
		return s.Apps.Save(ctx, user.Actor(), r.name, r.app)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return store.Remove(ctx, s.Store, user.Actor(), platform.KindApp, r.name)
	}}
}

// readBackupsStep comes after a restoration, which has worked even if the place with the
// backups does not answer any more.
func (s *service) readBackupsStep() change.Step {
	return change.Step{Title: "Look which backups are there", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
		s.readBackups(ctx, run)
		return nil
	}}
}

// readBackups reads the list again after a backup. The backup itself is there, even if that
// fails.
func (s *service) readBackups(ctx context.Context, run *change.Run) {
	if err := s.Backups.Refresh(ctx); err != nil {
		run.Warn("The list of backups is not up to date. " + text.Sentence(err.Error()))
	}
}

// addAddresses plans the addresses of an app that comes back, and its single sign-on, if it
// had one. Something else can have one of the addresses by now.
func (s *service) addAddresses(ctx context.Context, user store.User, plan *change.Plan, app string, routes []platform.Route, signOn *platform.SignOn) {
	plan.Locks, plan.Topics = append(plan.Locks, networkLock), append(plan.Topics, nodekeepv1.Topic_TOPIC_NETWORK)
	for _, wanted := range routes {
		route, err := s.routeAgain(ctx, wanted, signOn)
		if err != nil {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s does not come back. %s", wanted.Host, text.Sentence(err.Error())))
			continue
		}
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Address", After: "https://" + route.Host + ", " + describeAccess(route)})
		plan.Steps = append(plan.Steps, s.routeStep("Save the address "+route.Host, user, nil, &route))
	}
	if signOn != nil {
		plan.Steps = append(plan.Steps, s.signOnStep(user, app, signOn))
	}
}

// routeAgain checks an address of an app that comes back. signOn is what the app has then.
func (s *service) routeAgain(ctx context.Context, wanted platform.Route, signOn *platform.SignOn) (platform.Route, error) {
	wanted.SignOn = signOn != nil
	route, err := s.checkRoute(ctx, wanted.App, "", routeToProto(wanted))
	route.SignOn, route.AppSignsIn = wanted.SignOn, wanted.LeavesSignIn()
	return route, err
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
	for _, volume := range r.definition.Volumes {
		if volume.Placed {
			return nil, fault.Newf("%s cannot run twice, because both would use the same files in the volume %s. Replace the running app.", r.app.Title, volume.Name)
		}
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
	old, title := r.definition, r.app.Title
	r.name, r.app = draft.Name, draft.App
	host := ""
	if len(r.record.Routes) > 0 {
		settings, err := s.Platform.Settings(ctx)
		if err != nil {
			return nil, err
		}
		host = r.name + "." + settings.Domain
		// An app that knows its address would send people from the copy to the running one.
		r.app.Compose = apps.MoveHost(r.app.Compose, r.record.Routes[0].Host, host)
	}
	if _, r.definition, err = s.Apps.Define(ctx, r.name, r.app.Compose, r.record.Secrets); err != nil {
		return nil, err
	}
	// A name that comes from an anchor is still there. Both would then use the same data,
	// and removing the copy would delete it.
	for _, volume := range r.definition.Volumes {
		if volume.External || !strings.HasPrefix(volume.Name, r.name+"_") {
			return nil, fault.Newf("%s cannot run twice, because both would use the volume %s. Replace the running app.", title, volume.Name)
		}
	}
	for _, service := range r.definition.Services {
		if slices.ContainsFunc(old.Services, func(other apps.Service) bool { return other.Container == service.Container }) {
			return nil, fault.Newf("%s cannot run twice, because both would have a container named %s. Replace the running app.", title, service.Container)
		}
	}
	secrets, err := s.Apps.Values(ctx, r.name)
	if err != nil {
		return nil, err
	}
	restored, signOn, err := s.restoredSecrets(ctx, r.name, secrets, r.record)
	if err != nil {
		return nil, err
	}

	delete(restored, platform.EmailPassword) // Emails of a copy would look like those of the app.

	plan.Title = "Restore " + backupTitle(r.record.Name, r.record.App) + " from " + text.When(at) + " next to the running app"
	plan.Locks = append(plan.Locks, workloadLock(r.name))
	plan.Warnings = append(missingParts(r, "It is empty."), r.definition.Warnings...)
	plan.Warnings = append(plan.Warnings, "It has the same secrets as the running one. If it sends messages or fetches mail, both do that now.")
	plan.Summary = r.app.Title + " works. Remove it when you do not need it any more."
	remove := &nodekeepv1.RemoveApp{Name: r.name, DeleteData: true}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: remove}}
	plan.Steps = []change.Step{s.appSecretsStep("Bring back its secrets", r.name, secrets, restored), {Title: "Download the images", Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Pull(ctx, r.name, r.app, run.Log)
	}}, {Title: "Bring back its data", Do: func(ctx context.Context, run *change.Run) error {
		return s.restoreFiles(ctx, r, run)
	}, Undo: func(ctx context.Context, run *change.Run) error { return s.removeRestored(ctx, r, run) }}}
	var routes []platform.Route
	if len(r.record.Routes) > 0 {
		route := r.record.Routes[0]
		for i, service := range old.Services {
			if service.Container == route.Container {
				route.Container = r.definition.Services[i].Container
			}
		}
		// Nobody but administrators should take it for the real one.
		route.App, route.Host, route.Internet = r.name, host, false
		route.Access, route.Groups, route.AppSignsIn = platform.AccessGroups, []string{platform.AdminGroup}, false
		routes = append(routes, route)
	}
	s.addAddresses(ctx, user, plan, r.name, routes, signOn)
	if err := s.planLimit(ctx, user, plan, r.name, r.app.Title, r.record.Outgoing); err != nil {
		return nil, err
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Start it, and test it", Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Deploy(ctx, r.name, r.app, run.Log)
	}}, s.saveRestoredStep(user, r), s.refreshStep())
	secretsBefore, err := s.secretsVersion(ctx, r.name)
	if err != nil {
		return nil, err
	}
	guardNew(plan.Steps, r.name, func() *nodekeepv1.RepairWorkload {
		return &nodekeepv1.RepairWorkload{Secrets: secretsBefore, DeleteData: true}
	}, nil)
	plan.Expect(func(ctx context.Context) error {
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

// planRestoreNode makes a new node from the backups of another one. If an attempt does not get
// to its end, the next one has the same steps, and each of them can run again.
func (s *service) planRestoreNode(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	if user.Subject != rootSubject {
		return nil, fault.New("Only root on the node can restore it. Run this there: sudo nodekeepctl restore")
	}
	source := c.GetRestoreNode().GetSource()
	if strings.TrimSpace(source.GetRecoveryKey()) == "" {
		return nil, fault.New("Enter the recovery key of the node that has made the backups.")
	}
	if _, err := s.Backups.CanRestoreNode(ctx, source.GetRecoveryKey()); err != nil {
		return nil, err
	}
	target, login, err := s.readTarget(ctx, source)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Restore this node from " + target.Title(), Exclusive: true, Locks: []string{disksLock},
		Topics:  []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_NETWORK, nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_BACKUPS},
		Summary: "This node has taken the place of the other one. Everybody signs in as before. If its address is another one now, tell your router.",
	}
	goesOn := false
	plan.Steps = []change.Step{
		{Title: "Install Docker, and the tools of Nodekeep", Do: func(ctx context.Context, run *change.Run) error {
			return s.Platform.InstallTools(ctx, run.Log)
		}},
		{Title: "Bring back the settings, the people, and the secrets", Do: func(ctx context.Context, run *change.Run) error {
			if target.Server != nil {
				run.Log("The key of the server is " + target.Server.Fingerprint())
			}
			var err error
			goesOn, err = s.Backups.RestoreNode(ctx, target, login, source.GetRecoveryKey(), run)
			return err
		}},
		{Title: "Use the address of this node", Do: func(ctx context.Context, run *change.Run) error { return s.adoptAddress(ctx, user, run) }},
		{Title: "Mount the disks", Do: s.adoptDisks},
	}
	plan.Steps = append(plan.Steps, s.platformSteps(func(ctx context.Context) error {
		// The backups of today could be somewhere else than those of then.
		return s.Backups.SetTarget(ctx, user.Actor(), &target, login)
	})...)
	plan.Steps = append(plan.Steps, s.refreshStep(), change.Step{Title: "Bring back the apps", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.restoreAllApps(ctx, user, goesOn, run); err != nil {
			return err
		}
		return s.Backups.EndRestoration(ctx)
	}})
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

// restoreAllApps brings back every app that the node had, and that no earlier attempt has
// brought back. One that does not work must not keep the others from coming back.
func (s *service) restoreAllApps(ctx context.Context, user store.User, goesOn bool, run *change.Run) error {
	progress, err := s.Backups.Restoration()
	if err != nil {
		return err
	}
	if progress == nil {
		return errors.New("nothing is known about the restoration")
	}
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
		if err := s.restoreNewest(ctx, user, progress, status, name, goesOn, run); err != nil {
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

// restoreNewest brings back an app from its newest backup. goesOn tells that there was an
// earlier attempt, whose data stays, because the app may have changed it since then.
func (s *service) restoreNewest(ctx context.Context, user store.User, progress *backup.Restoration, status backup.Status, name string, goesOn bool, run *change.Run) error {
	data, complete := progress.Has(name)
	if complete {
		run.Log("It is back already.")
		return nil
	}
	if err := s.checkPlaces(ctx, name); err != nil {
		return err
	}
	if !data {
		// Later ones are from this node, which did not have everything yet.
		backups := slices.DeleteFunc(status.Of(name), func(b backup.Backup) bool { return b.At.After(progress.Until) })
		if goesOn {
			containers, err := s.containersOf(ctx, name)
			if err != nil {
				return err
			}
			switch {
			case len(containers) > 0 && len(backups) == 0: // Somebody can also have added it since then.
				run.Log("It is there already, and has no backup from before.")
				return nil
			case len(containers) > 0:
				return fault.New("Somebody has started it before all of its data was back, so it stays as it is.")
			}
		}
		if len(backups) == 0 {
			return fault.New("It has no backup.")
		}
		if err := s.restoreData(ctx, user, backups[0].ID, name, run); err != nil {
			return err
		}
		progress.Data = append(progress.Data, name)
		if err := s.Backups.SaveRestoration(ctx, progress); err != nil {
			return err
		}
	}
	app, _, err := s.Apps.Load(ctx, name)
	if err != nil {
		return err
	}
	if err := s.Apps.Pull(ctx, name, app, run.Log); err != nil {
		return err
	}
	if err := s.Apps.Deploy(ctx, name, app, run.Log); err != nil {
		return err
	}
	progress.Apps = append(progress.Apps, name)
	return s.Backups.SaveRestoration(ctx, progress)
}

// restoreData brings back the files, the secrets, and the settings of an app from a backup, but
// does not start it.
func (s *service) restoreData(ctx context.Context, user store.User, id, name string, run *change.Run) error {
	record, err := s.Backups.Record(ctx, id)
	if err != nil {
		return err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return err
	}
	// Those of OpenBao are from another moment than the data of the app, which may need its own.
	secrets, signOn, err := s.restoredSecrets(ctx, name, values, record)
	if err != nil {
		return err
	}
	sends, err := s.restoredEmail(ctx, name, values, secrets, record)
	if err != nil {
		return err
	}
	if !maps.Equal(values, secrets) {
		if err := s.replaceAppSecrets(ctx, name, secrets); err != nil {
			return err
		}
	}
	if signOn != nil {
		if err := errors.Join(s.Platform.SaveSignOn(ctx, user.Actor(), name, signOn), s.refreshNetwork(ctx)); err != nil {
			return err
		}
	}
	if sends != nil {
		if err := s.saveEmail(ctx, user, name, sends); err != nil {
			return err
		}
	}
	_, definition, err := s.Apps.Define(ctx, name, record.App.Compose, record.Secrets)
	if err != nil {
		return err
	}
	if err := s.restoreFiles(ctx, restoration{record: record, id: id, name: name, app: record.App, definition: definition}, run); err != nil {
		return err
	}
	return s.Apps.Save(ctx, user.Actor(), name, record.App)
}
