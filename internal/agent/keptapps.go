package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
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

// keptVolume is what makes a volume again.
type keptVolume struct {
	Name string `json:"name"`
	// App is the project of Docker Compose that has made it, or empty.
	App    string            `json:"app,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	// Placed is the folder to which Nodekeep has brought its files, or empty.
	Placed string `json:"placed,omitempty"`
	// Files are missing for a volume that only shows files of somebody else, such as those of a server.
	Files *keptMove `json:"files,omitempty"`
	// Remote tells that the files are on another computer, and that NFS offers them.
	Remote bool `json:"remote,omitempty"`
}

// keptApp is what makes an app again.
type keptApp struct {
	// Record is what a backup has too, without the secrets.
	Record backup.Record `json:"record"`
	// Data tells that its volumes, its folder and its secrets are gone too.
	Data bool `json:"data,omitempty"`
	// Skipped are the parts that its backups leave out.
	Skipped []string `json:"skipped,omitempty"`
	// Databases are what Nodekeep knows about its databases: the facts by their kind and their name.
	Databases map[string]map[string]json.RawMessage `json:"databases,omitempty"`
	// Made tells that it had containers, and Ran that one of them did run.
	Made bool `json:"made,omitempty"`
	Ran  bool `json:"ran,omitempty"`
}

// folderName is what the folder of an app is called among the kept volumes, which cannot have this name.
const folderName = ".app"

// databaseFacts are the kinds of facts that Nodekeep has about the databases of an app.
var databaseFacts = []string{factOldDatabase, factDatabaseTest}

// unnamedVolume is what Docker calls a volume for which neither the compose.yaml nor the image has a name.
var unnamedVolume = regexp.MustCompile(`^[0-9a-f]{64}$`)

// canKeep reports whether a volume can come back after it is gone. Only the driver itself knows where the
// files of one with another driver are.
func canKeep(volume docker.Volume) bool { return volume.Driver == "" || volume.Driver == "local" }

// stays returns why the files of a volume stay where they are although the volume itself goes, or why all
// of it stays, which kept tells. It is empty for all others.
func (s *service) stays(ctx context.Context, used map[string]usedDisk, volume docker.Volume) (why string, kept bool) {
	if !canKeep(volume) {
		return "The volume " + volume.Name + " stays, because Docker does not keep its files itself.", false
	}
	if !volume.Moved() {
		return "", true
	}
	if err := s.works(ctx, used, diskAt(used, volume.Device)); err != nil {
		return "The files of the volume " + volume.Name + " stay at " + volume.Device + ". " + text.Sentence(err.Error()), true
	}
	return "", true
}

// keepVolumes notes in a thing how volumes go aside. It returns what only OpenBao may know about them,
// by their names. warn hears about what stays.
func (s *service) keepVolumes(ctx context.Context, id string, thing *keptThing, volumes []docker.Volume, warn func(string)) (map[string]map[string]string, error) {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, err
	}
	hidden := map[string]map[string]string{}
	for _, volume := range volumes {
		why, ok := s.stays(ctx, used, volume)
		if why != "" {
			warn(why)
		}
		if !ok {
			continue
		}
		if why != "" { // An undo makes the volume again, and finds the files if their disk is back.
			thing.Volumes = append(thing.Volumes, keptVolume{Name: volume.Name, App: volume.Project, Labels: volume.Labels, Placed: volume.Device})
			continue
		}
		kept, options, err := s.keepVolume(ctx, id, volume)
		if err != nil {
			return nil, err
		}
		thing.Volumes = append(thing.Volumes, kept)
		if len(options) > 0 {
			hidden[volume.Name] = options
		}
	}
	return hidden, nil
}

// keepVolume returns how a volume goes aside. options are what only OpenBao may know about it.
func (s *service) keepVolume(ctx context.Context, id string, volume docker.Volume) (kept keptVolume, options map[string]string, err error) {
	kept = keptVolume{Name: volume.Name, App: volume.Project, Labels: volume.Labels, Remote: volume.Remote()}
	placement, err := s.Apps.Placement(ctx, volume.Project)
	if err != nil {
		return kept, nil, err
	}
	kept.Placed = placement.Volumes[volume.Name]
	switch {
	case volume.Moved():
		kept.Placed = volume.Device
		kept.Files, err = s.newMove(ctx, id, volume.Name, volume.Device, "")
	case volume.Folder != "":
		kept.Files, err = s.newMove(ctx, id, volume.Name, volume.Folder, dockerFolder(volume.Folder))
	default:
		options = volume.Options
	}
	return kept, options, err
}

// volumesAside sets the volumes of a thing aside, and its folder. If a container still uses one, it stays: used hears
// that, and can return an error.
func (s *service) volumesAside(ctx context.Context, actor, id string, thing *keptThing, used func(volume, container string) error) error {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	var kept []keptVolume
	for _, volume := range thing.Volumes {
		if users := usersOf(volume.Name, containers); len(users) == 0 {
			kept = append(kept, volume)
		} else if err := used(volume.Name, users[0].Name); err != nil {
			return err
		}
	}
	thing.Volumes = kept
	if err := s.disownCopies(ctx, id, thing); err != nil {
		return err
	}
	for _, volume := range thing.Volumes {
		if volume.Files != nil {
			if err := s.moveAway(ctx, id, *volume.Files); err != nil {
				return err
			}
		}
		if err := s.Docker.RemoveVolume(ctx, volume.Name); err != nil && !errors.Is(err, docker.ErrNotFound) {
			return err
		}
		if err := s.placeVolume(ctx, actor, volume, ""); err != nil {
			return err
		}
	}
	if thing.Folder == nil {
		return nil
	}
	return s.moveAway(ctx, id, *thing.Folder)
}

// dataAside sets volumes aside, and a folder if it has a path, although the run does something else. An
// undo of the run leaves them there, and RestoreKept brings them back.
func (s *service) dataAside(ctx context.Context, title, place string, volumes []string, folder string, run *change.Run) error {
	id := change.NewID()
	thing := &keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_VOLUME, Title: title, Place: place}
	var found []docker.Volume
	for _, name := range volumes {
		volume, err := s.Docker.Volume(ctx, name)
		if err == nil {
			found = append(found, volume)
		} else if !errors.Is(err, docker.ErrNotFound) {
			return err
		}
	}
	options, err := s.keepVolumes(ctx, id, thing, found, run.Warn)
	if err != nil {
		return err
	}
	if folder != "" {
		if thing.Folder, err = s.newMove(ctx, id, folderName, folder, ""); err != nil {
			return err
		}
	}
	if len(thing.Volumes) == 0 && thing.Folder == nil {
		return nil
	}
	var hidden *keptSecrets
	if len(options) > 0 {
		hidden = &keptSecrets{Options: options}
	}
	if err := s.beginKeep(ctx, id, thing, hidden, run); err != nil {
		return err
	}
	if err := s.volumesAside(ctx, thing.Actor, id, thing, func(volume, container string) error {
		return fault.Newf("%s uses the volume %s.", container, volume)
	}); err != nil {
		// If not all of it is back, RestoreKept can try that again.
		ctx := context.WithoutCancel(ctx)
		back := s.returnVolumes(ctx, thing.Actor, id, *thing)
		if back == nil {
			back = s.dropKept(ctx, id, *thing, run.ID())
		}
		return errors.Join(err, back)
	}
	return s.isKept(ctx, id, thing)
}

// placeVolume notes where Nodekeep has brought the files of a volume, or that they are at no such place.
func (s *service) placeVolume(ctx context.Context, actor string, volume keptVolume, folder string) error {
	placement, err := s.Apps.Placement(ctx, volume.App)
	if err != nil || volume.App == "" || placement.Volumes[volume.Name] == folder {
		return err
	}
	return s.Apps.SavePlacement(ctx, actor, volume.App, placement.With(volume.Name, "", folder))
}

// disownCopies stores a thing with the old copies of its volumes, and lets these belong to nobody then.
// Another app with the same name must not get them, and they go away after a while.
func (s *service) disownCopies(ctx context.Context, id string, thing *keptThing) error {
	copies, err := s.oldData(ctx)
	if err != nil {
		return err
	}
	for key, old := range copies {
		if !slices.ContainsFunc(thing.Volumes, func(v keptVolume) bool { return v.App != "" && v.App == old.App && v.Name == old.Volume }) {
			continue
		}
		if thing.Copies == nil {
			thing.Copies = oldCopies{}
		}
		thing.Copies[key] = old
	}
	if err := s.saveKept(ctx, id, *thing); err != nil {
		return err
	}
	for key, old := range thing.Copies {
		old.App, old.Only, old.At = "", false, time.Now()
		if err := s.Store.SaveFact(ctx, factOldData, key, old); err != nil {
			return err
		}
	}
	return nil
}

// freeVolumes returns an error if a volume exists again that should come back.
func freeVolumes(h holdings, thing keptThing) error {
	for _, volume := range thing.Volumes {
		if slices.ContainsFunc(h.volumes, func(other docker.Volume) bool { return other.Name == volume.Name }) {
			return taken("There is a volume named %s already. Remove it first.", volume.Name)
		}
	}
	return nil
}

// returnVolumes makes the volumes of a thing again, and brings its folder back.
func (s *service) returnVolumes(ctx context.Context, actor, id string, thing keptThing) error {
	hidden, err := s.hiddenOf(ctx, id, thing)
	if err != nil {
		return err
	}
	for _, volume := range thing.Volumes {
		options := hidden.Options[volume.Name]
		if volume.Placed != "" {
			options = docker.FolderOptions(volume.Placed)
		}
		if err := s.placeVolume(ctx, actor, volume, volume.Placed); err != nil {
			return err
		}
		if _, err := s.Docker.Volume(ctx, volume.Name); errors.Is(err, docker.ErrNotFound) {
			err = s.Docker.EnsureVolumeWith(ctx, volume.Name, options, volume.Labels)
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if volume.Files != nil {
			if err := s.moveBack(ctx, *volume.Files); err != nil {
				return err
			}
		}
	}
	if thing.Folder != nil {
		if err := s.moveBack(ctx, *thing.Folder); err != nil {
			return err
		}
	}
	copies, err := s.oldData(ctx)
	if err != nil {
		return err
	}
	for key, old := range thing.Copies {
		if _, ok := copies[key]; !ok {
			continue // Somebody has cleaned up meanwhile.
		}
		if err := s.Store.SaveFact(ctx, factOldData, key, old); err != nil {
			return err
		}
	}
	return nil
}

// lookAtApp completes what brings an app back. warn hears about what stays.
func (s *service) lookAtApp(ctx context.Context, id string, thing *keptThing, warn func(string)) (*keptSecrets, error) {
	name, data := thing.Key, thing.App.Data
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	record := backup.Record{Name: name, App: app, Dir: s.Platform.Compose.Path(name)}
	var problems []error
	note := func(err error) { problems = append(problems, err) }
	record.Routes, err = s.Platform.RoutesOf(ctx, name)
	note(err)
	record.Access, err = s.Platform.Access(ctx, name)
	note(err)
	record.SignOn, _, err = s.Platform.SignOn(ctx, name)
	note(err)
	record.Outgoing, _, err = s.Platform.Outgoing(ctx, name)
	note(err)
	record.Email, _, err = s.Platform.Email(ctx, name)
	note(err)
	record.Placement, err = s.Apps.Placement(ctx, name)
	note(err)
	hidden := &keptSecrets{}
	hidden.Values, err = s.Apps.Values(ctx, name)
	note(err)
	thing.App.Skipped, err = s.Backups.Skipped(ctx, name)
	note(err)
	containers, err := s.Docker.List(ctx)
	note(err)
	thing.App.Databases = map[string]map[string]json.RawMessage{}
	for _, kind := range databaseFacts {
		facts, err := store.Facts[json.RawMessage](ctx, s.Store, kind)
		note(err)
		maps.DeleteFunc(facts, func(fact string, _ json.RawMessage) bool { return !strings.HasPrefix(fact, databaseFact(name, "")) })
		thing.App.Databases[kind] = facts
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}
	thing.App.Record = record
	containers = slices.DeleteFunc(containers, func(c docker.Container) bool { return c.Stack != name })
	thing.App.Made, thing.App.Ran = len(containers) > 0, slices.ContainsFunc(containers, runs)
	if !data {
		return hidden, nil
	}
	if thing.Folder, err = s.newMove(ctx, id, folderName, record.Dir, ""); err != nil {
		return nil, err
	}
	volumes, err := s.volumesOf(ctx, name, app, containers)
	if err != nil {
		return nil, err
	}
	hidden.Options, err = s.keepVolumes(ctx, id, thing, volumes, warn)
	return hidden, err
}

// volumesOf returns the volumes that an app has made, with those without a name of its containers.
func (s *service) volumesOf(ctx context.Context, name string, app apps.App, containers []docker.Container) ([]docker.Volume, error) {
	var external []string // that are older than the app
	if file, err := apps.Parse(app.Compose); err == nil {
		external = file.ExternalVolumes()
	}
	volumes, err := s.Docker.Volumes(ctx)
	return slices.DeleteFunc(volumes, func(volume docker.Volume) bool {
		unnamed := unnamedVolume.MatchString(volume.Name) && len(usersOf(volume.Name, containers)) > 0
		return slices.Contains(external, volume.Name) || volume.Project != name && !unnamed
	}), err
}

func (s *service) planRemoveApp(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name, data := c.GetRemoveApp().GetName(), c.GetRemoveApp().GetDeleteData()
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	unused := func(ctx context.Context) error {
		files, err := store.LoadAll[playbookFile](ctx, s.Store, kindPlaybook)
		if err != nil {
			return err
		}
		return s.noJob(ctx, func(j job) bool {
			return j.NewVersionOf == name || slices.Contains(files[j.Playbook].appsIn(j.Variables), name)
		})
	}
	if err := unused(ctx); err != nil {
		return nil, err
	}
	id := change.NewID()
	thing := &keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_APP, Title: app.Title, Key: name, App: &keptApp{Data: data}}
	plan := &change.Plan{
		Title: "Remove " + app.Title, Undo: restoreKept(id), Replaces: true, Locks: []string{workloadLock(name), networkLock, keptLock(id)},
		Topics: thing.topics(), Downtime: app.Title + " is gone.", Summary: app.Title + " is removed.",
	}
	if data {
		containers, err := s.Docker.List(ctx)
		if err != nil {
			return nil, err
		}
		volumes, err := s.volumesOf(ctx, name, app, slices.DeleteFunc(containers, func(c docker.Container) bool { return c.Stack != name }))
		if err != nil {
			return nil, err
		}
		used, err := s.usedDisks(ctx)
		if err != nil {
			return nil, err
		}
		for _, volume := range volumes {
			plan.Locks = append(plan.Locks, volumeLock(volume.Name))
			if why, _ := s.stays(ctx, used, volume); why != "" {
				plan.Warnings = append(plan.Warnings, why)
			}
		}
		if file, err := apps.Parse(app.Compose); err == nil {
			if external := file.ExternalVolumes(); len(external) > 0 {
				plan.Warnings = append(plan.Warnings, "These volumes are older than the app, and stay: "+strings.Join(external, ", ")+". Remove them under Storage, Volumes.")
			}
		}
	} else {
		plan.Warnings = append(plan.Warnings, "Its volumes and secrets stay, and an app with the same name uses them again.")
	}
	unnamed, err := s.Backups.Unnamed(ctx, name)
	if err != nil {
		return nil, err
	}
	for _, container := range unnamed {
		plan.Warnings = append(plan.Warnings, container+" keeps data in a volume without a name. After an undo, it starts with an empty one.")
	}
	plan.Steps = []change.Step{
		s.keptStep(user, "Keep what brings it back", id, thing, func(ctx context.Context, run *change.Run) (*keptSecrets, error) {
			return s.lookAtApp(ctx, id, thing, func(line string) {
				if !slices.Contains(plan.Warnings, line) { // The log begins with those.
					run.Warn(line)
				}
			})
		}, nil),
		{Title: "Remove its addresses, and end its single sign-on", Do: func(ctx context.Context, _ *change.Run) error { return s.closeApp(ctx, user, thing) }},
		{Title: "Remove the containers", Do: func(ctx context.Context, run *change.Run) error {
			return s.Apps.Remove(ctx, name, false, run.Log)
		}},
	}
	if data {
		plan.Steps = append(plan.Steps, change.Step{Title: "Set its data aside", Do: func(ctx context.Context, run *change.Run) error {
			if err := s.volumesAside(ctx, user.Actor(), id, thing, func(volume, container string) error {
				run.Warn("The volume " + volume + " stays, because " + container + " uses it.")
				return nil
			}); err != nil {
				return err
			}
			return s.Platform.Vault.Delete(ctx, vault.App(name))
		}})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "End its access to OpenBao", Do: func(ctx context.Context, _ *change.Run) error {
		return s.Platform.EndAccess(ctx, user.Actor(), name)
	}}, change.Step{Title: "Forget what it has sent and connects to", Do: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.forgetOutgoing(ctx, user, name), s.Store.ForgetEmails(ctx, name))
	}}, change.Step{Title: "Remove the app from the list", Do: func(ctx context.Context, _ *change.Run) error {
		if data {
			problems := []error{s.Backups.Forget(ctx, user.Actor(), name)}
			for kind, facts := range thing.App.Databases {
				for fact := range facts {
					problems = append(problems, s.Store.RemoveFact(ctx, kind, fact))
				}
			}
			if err := errors.Join(problems...); err != nil {
				return err
			}
		}
		if err := store.Remove(ctx, s.Store, user.Actor(), platform.KindApp, name); err != nil {
			return err
		}
		return s.isKept(ctx, id, thing)
	}})
	plan.Expect(unused)
	return plan, nil
}

// closeApp removes the addresses of an app, and what it signs people in and sends emails with.
func (s *service) closeApp(ctx context.Context, user store.User, thing *keptThing) error {
	record := thing.App.Record
	for _, route := range record.Routes {
		if err := store.Remove(ctx, s.Store, user.Actor(), platform.KindRoute, route.Host); err != nil {
			return err
		}
	}
	if record.SignOn != nil || record.Email != nil {
		values, err := s.Apps.Values(ctx, record.Name)
		if err != nil {
			return err
		}
		if record.SignOn != nil {
			values = platform.WithoutSignOn(values)
		}
		if record.Email != nil {
			delete(values, platform.EmailPassword)
		}
		if err := errors.Join(s.Platform.SaveSignOn(ctx, user.Actor(), record.Name, nil), s.saveEmail(ctx, user, record.Name, nil), s.replaceAppSecrets(ctx, record.Name, values)); err != nil {
			return err
		}
	}
	return s.refreshNetwork(ctx)
}

// freeForApp returns an error if something else has the name of a removed app.
func (s *service) freeForApp(ctx context.Context, h surroundings, thing keptThing) error {
	if err := s.freeName(ctx, thing.Key); err != nil {
		if public := (*fault.Error)(nil); errors.As(err, &public) {
			return takenError{err}
		}
		return err
	}
	if err := freeVolumes(h.holdings, thing); err != nil || !thing.App.Data {
		return err
	}
	values, err := h.values(vault.App(thing.Key))
	if err == nil && len(values) > 0 {
		return taken("There are secrets of another %s already. Remove them first.", thing.Key)
	}
	return err
}

// returnApp returns the steps that bring an app back.
func (s *service) returnApp(user store.User, id string, thing *keptThing) []change.Step {
	record := thing.App.Record
	name, title := record.Name, cmp.Or(record.App.Title, thing.Title)
	return []change.Step{{Title: "Bring back its data and secrets", Do: func(ctx context.Context, _ *change.Run) error {
		if err := s.returnVolumes(ctx, user.Actor(), id, *thing); err != nil {
			return err
		}
		return s.returnSecrets(ctx, id, *thing)
	}}, {Title: "Bring back its settings and addresses", Do: func(ctx context.Context, run *change.Run) error {
		if err := errors.Join(
			s.Platform.SaveAccess(ctx, user.Actor(), name, record.Access), s.Backups.Skip(ctx, user.Actor(), name, thing.App.Skipped),
			s.Platform.SaveSignOn(ctx, user.Actor(), name, record.SignOn), s.Platform.SaveOutgoing(ctx, user.Actor(), name, record.Outgoing),
			s.saveEmail(ctx, user, name, record.Email),
		); err != nil {
			return err
		}
		for kind, facts := range thing.App.Databases {
			for fact, content := range facts {
				if err := s.Store.SaveFact(ctx, kind, fact, content); err != nil {
					return err
				}
			}
		}
		if _, _, err := s.Apps.Load(ctx, name); errors.Is(err, store.ErrNotFound) {
			err = s.Apps.Save(ctx, user.Actor(), name, record.App)
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if err := s.returnRoutes(ctx, user, record, run); err != nil {
			return err
		}
		return s.refreshNetwork(ctx)
	}}, {Title: "Start " + title, Do: func(ctx context.Context, run *change.Run) error {
		var err error
		switch {
		case thing.App.Ran:
			err = s.Apps.Deploy(ctx, name, record.App, run.Log)
		case thing.App.Made:
			err = s.Apps.Recreate(ctx, name, record.App, nil, run.Log)
		}
		if err == nil || ctx.Err() != nil {
			return err
		}
		// All of it is back. To take it away again would help nobody.
		run.Warn(title + " is back, but does not start. " + text.Sentence(err.Error()))
		return nil
	}}}
}

// returnSecrets gives an app its secrets again. Those that somebody has changed since then stay.
func (s *service) returnSecrets(ctx context.Context, id string, thing keptThing) error {
	hidden, err := s.hiddenOf(ctx, id, thing)
	if err != nil {
		return err
	}
	current, err := s.Apps.Values(ctx, thing.Key)
	if err != nil || len(hidden.Values) == 0 {
		return err
	}
	values := maps.Clone(hidden.Values)
	for name, value := range current {
		// What fits the sign-on and the emails is from before.
		if _, ok := values[name]; !ok || !platform.ForSignOn(name) && name != platform.EmailPassword {
			values[name] = value
		}
	}
	return s.replaceAppSecrets(ctx, thing.Key, values)
}

// returnRoutes brings back the addresses of an app that nobody else has by now.
func (s *service) returnRoutes(ctx context.Context, user store.User, record backup.Record, run *change.Run) error {
	now, err := s.Platform.RoutesOf(ctx, record.Name)
	if err != nil {
		return err
	}
	for _, wanted := range record.Routes {
		if slices.ContainsFunc(now, func(route platform.Route) bool { return route.Host == wanted.Host }) {
			continue // It is back since the last attempt.
		}
		route, err := s.routeAgain(ctx, wanted, record.SignOn)
		if known := (*fault.Error)(nil); errors.As(err, &known) {
			run.Warn(wanted.Host + " does not come back. " + text.Sentence(err.Error()))
			continue
		} else if err != nil {
			return err
		}
		if err := s.replaceRoute(ctx, user, nil, &route); err != nil {
			return err
		}
	}
	return nil
}

// planReturnApp completes the plan for the return of an app.
func (s *service) planReturnApp(ctx context.Context, plan *change.Plan, thing keptThing) error {
	plan.Locks, plan.Downtime = append(plan.Locks, networkLock), ""
	if thing.App.Record.Outgoing == nil {
		return nil
	}
	return s.planGateway(ctx, plan)
}
