package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/github"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/postgres"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/templates"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// maxLines bounds the differences that a version of an app or a plan for the node shows.
const maxLines = 200

// maxVersions bounds the versions of an app that a page shows.
const maxVersions = 50

func (s *service) loadApp(ctx context.Context, name string) (apps.App, int, error) {
	app, version, err := s.Apps.Load(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return app, 0, fault.Missing("There is no app named %s.", name)
	}
	return app, version, err
}

// compose describes a Compose file. What is wrong with it is part of the answer.
func (s *service) composition(ctx context.Context, name, content string, values map[string]string) (*nodekeepv1.Composition, error) {
	if !compose.ValidName.MatchString(name) {
		name = "app"
	}
	file, definition, err := s.Apps.Define(ctx, name, content, values)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return &nodekeepv1.Composition{Error: text.Sentence(err.Error())}, nil
	}
	result := &nodekeepv1.Composition{Warnings: definition.Warnings}
	for _, service := range definition.Services {
		item := &nodekeepv1.AppService{
			Name: service.Name, Container: service.Container, Image: service.Image, MemoryLimitBytes: service.MemoryLimit,
			PublishedPorts: service.Published,
		}
		for _, port := range service.Ports {
			item.Ports = append(item.Ports, int32(port)) //nolint:gosec // Compose has checked it.
		}
		for _, setting := range file.Settings(service.Name) {
			item.Settings = append(item.Settings, &nodekeepv1.Setting{Name: setting.Name, Value: setting.Value})
		}
		for _, use := range file.VariableUses(service.Name) {
			item.VariableUses = append(item.VariableUses, &nodekeepv1.VariableUse{Name: use.Name, Text: use.Text, Variables: use.Variables})
		}
		result.Services = append(result.Services, item)
	}
	for _, item := range file.References() {
		_, known := values[item.Name]
		result.Variables = append(result.Variables, &nodekeepv1.Variable{Name: item.Name, HasValue: known || item.Default || item.Name == apps.HostVariable, SignOn: platform.ForSignOn(item.Name)})
	}
	return result, nil
}

func (s *service) GetApp(ctx context.Context, req *connect.Request[nodekeepv1.GetAppRequest]) (*connect.Response[nodekeepv1.GetAppResponse], error) {
	name := req.Msg.GetName()
	a, err := s.loadSigningApp(ctx, name)
	if err != nil {
		return nil, err
	}
	composition, err := s.composition(ctx, name, a.app.Compose, a.values)
	if err != nil {
		return nil, err
	}
	result := &nodekeepv1.App{
		Name: name, Title: a.app.Title, Compose: a.app.Compose, Version: int32(a.version), Composition: composition, //nolint:gosec // It counts up from one.
		Source: sourceToProto(a.app.Source), SignOn: a.toProto(),
	}
	if err := s.addVersions(ctx, result); err != nil {
		return nil, err
	}
	upstream, err := s.upstreamOf(ctx, name)
	if err != nil {
		return nil, err
	}
	if result.GetSource() != nil && upstream.From.Repository == a.app.Source.Repository {
		result.Source.File, result.Source.Releases = upstream.File, upstream.Releases
	}
	if item := upstream.Change(a.app); item != nil {
		result.SourceChange = &nodekeepv1.SourceChange{
			Id: item.ID, Ref: item.Source.Ref, Changes: item.Changes[:min(len(item.Changes), maxLines)], Compose: item.Compose, Conflicts: item.Conflicts[:min(len(item.Conflicts), maxLines)],
		}
	}
	for _, route := range a.routes {
		result.Routes = append(result.Routes, routeToProto(route))
	}
	// The composition says what is wrong with a file. One that Nodekeep only refuses still has data.
	if definition, err := s.Apps.Definition(ctx, name, a.app); err == nil {
		if result.Databases, err = s.databases(ctx, name, a.app, definition); err != nil {
			return nil, err
		}
		if result.Volumes, err = s.dataOf(ctx, name, definition); err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&nodekeepv1.GetAppResponse{App: result}), nil
}

// addVersions says since when an app is as it is, and since when it has each of its images.
func (s *service) addVersions(ctx context.Context, app *nodekeepv1.App) error {
	documents, err := s.Store.Versions(ctx, platform.KindApp, app.GetName(), maxVersions+1)
	if err != nil || len(documents) == 0 {
		return err
	}
	app.VersionTime, app.VersionActor = timestamppb.New(documents[0].CreatedAt), documents[0].Actor
	versionOf := func(image string) string {
		r, err := registry.Parse(image)
		if err != nil {
			return image
		}
		return r.With(r.Version())
	}
	same := slices.Clone(app.GetComposition().GetServices())
	for _, document := range documents {
		if len(same) == 0 {
			break
		}
		saved, err := store.Decode[apps.App](document)
		if err != nil {
			return err
		}
		images := map[string]bool{}
		if file, err := apps.Parse(saved.Compose); err == nil {
			for _, image := range file.Images() {
				images[versionOf(image)] = true
			}
		}
		same = slices.DeleteFunc(same, func(service *nodekeepv1.AppService) bool {
			if !images[versionOf(service.GetImage())] {
				return true
			}
			service.SinceTime = timestamppb.New(document.CreatedAt)
			return false
		})
	}
	return nil
}

func sourceToProto(source apps.Source) *nodekeepv1.AppSource {
	if source.Repository == "" {
		return nil
	}
	return &nodekeepv1.AppSource{Repository: source.Repository, Ref: source.Ref}
}

// dataOf returns where an app keeps its data: what its backups can have, and then the folders in
// the one of the app itself, which all of them have. The page of the app works also while Docker does
// not answer, and says then that nobody can look at the volumes.
func (s *service) dataOf(ctx context.Context, name string, definition apps.Definition) ([]*nodekeepv1.AppVolume, error) {
	parts, err := s.Backups.Parts(ctx, name, definition)
	if errors.Is(err, docker.ErrUnavailable) && ctx.Err() == nil {
		slog.WarnContext(ctx, "cannot look at the volumes of an app", "app", name, "error", err)
	} else if err != nil {
		return nil, err
	}
	uses := func(key, folder string) []*nodekeepv1.AppVolumeUse {
		var list []*nodekeepv1.AppVolumeUse
		for _, service := range definition.Services {
			for _, mount := range service.Mounts {
				if key != "" && mount.Volume == key || folder != "" && mount.Folder == folder {
					list = append(list, &nodekeepv1.AppVolumeUse{Container: service.Container, Target: mount.Target, ReadOnly: mount.ReadOnly})
				}
			}
		}
		return list
	}
	var result []*nodekeepv1.AppVolume
	for _, part := range parts {
		volume := &nodekeepv1.AppVolume{Name: part.Name, Folder: part.Key == "" && filepath.IsAbs(part.Name), Skipped: part.Skipped, Problem: part.Problem}
		switch {
		case part.Container != "":
			volume.Unnamed, volume.Uses = true, []*nodekeepv1.AppVolumeUse{{Container: part.Container}}
		case volume.GetFolder():
			volume.Uses = uses("", part.Name)
		default:
			volume.Uses = uses(part.Key, "")
		}
		result = append(result, volume)
	}
	own := map[string]bool{}
	for _, service := range definition.Services {
		for _, mount := range service.Mounts {
			if !own[mount.Folder] && host.Within(mount.Folder, s.Platform.Compose.Path(name)) {
				own[mount.Folder] = true
				result = append(result, &nodekeepv1.AppVolume{Name: mount.Folder, Folder: true, Uses: uses("", mount.Folder), AlwaysSaved: true})
			}
		}
	}
	return result, nil
}

func (s *service) CheckCompose(ctx context.Context, req *connect.Request[nodekeepv1.CheckComposeRequest]) (*connect.Response[nodekeepv1.CheckComposeResponse], error) {
	values, err := s.Apps.Values(ctx, cmp.Or(req.Msg.GetName(), "app"))
	if err != nil {
		return nil, err
	}
	composition, err := s.composition(ctx, req.Msg.GetName(), req.Msg.GetCompose(), values)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.CheckComposeResponse{Composition: composition}), nil
}

func (s *service) ListAppVersions(ctx context.Context, req *connect.Request[nodekeepv1.ListAppVersionsRequest]) (*connect.Response[nodekeepv1.ListAppVersionsResponse], error) {
	documents, err := s.Store.Versions(ctx, platform.KindApp, req.Msg.GetName(), maxVersions+1)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListAppVersionsResponse{}
	var newer *nodekeepv1.AppVersion
	newerText, newerSource := "", apps.Source{}
	for _, document := range documents {
		app, err := store.Decode[apps.App](document)
		if err != nil {
			return nil, err
		}
		if newer != nil {
			lines := text.Diff(app.Compose, newerText)
			if app.Source != newerSource {
				about := "+# Compared with " + newerSource.Repository + " " + newerSource.Ref
				if newerSource.Repository == "" {
					about = "+# Compared with no repository"
				}
				lines = append([]string{about}, lines...)
			}
			newer.Changes = lines[:min(len(lines), maxLines)]
		}
		newer = &nodekeepv1.AppVersion{Version: int32(document.Version), CreateTime: timestamppb.New(document.CreatedAt), Actor: document.Actor} //nolint:gosec // It counts up from one.
		newerText, newerSource = app.Compose, app.Source
		if file, err := apps.Parse(app.Compose); err == nil {
			newer.Images = file.Images()
		}
		response.Versions = append(response.Versions, newer)
	}
	// Nobody knows what has changed in the oldest one if there is one before it.
	response.Versions = response.Versions[:min(len(response.Versions), maxVersions)]
	return connect.NewResponse(response), nil
}

func (s *service) ListRepositories(ctx context.Context, req *connect.Request[nodekeepv1.ListRepositoriesRequest]) (*connect.Response[nodekeepv1.ListRepositoriesResponse], error) {
	token, err := s.Apps.GitHub.Token(ctx)
	if err != nil {
		return nil, err
	}
	logins, err := s.Apps.Logins(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListRepositoriesResponse{Connected: token != "", ImagesConnected: len(logins) > 0}
	if !response.GetConnected() {
		return connect.NewResponse(response), nil
	}
	var repositories []github.Repository
	if req.Msg.GetAccount() {
		response.Login, err = s.Apps.GitHub.Login(ctx, token)
	} else {
		repositories, err = s.Apps.GitHub.Repositories(ctx, token)
	}
	var public *fault.Error
	if errors.As(err, &public) { // The user can still change the tokens.
		response.Problem, response.Refused = text.Sentence(public.Error()), public.Code == connect.CodePermissionDenied
		return connect.NewResponse(response), nil
	}
	if err != nil {
		return nil, err
	}
	for _, repository := range repositories {
		response.Repositories = append(response.Repositories, &nodekeepv1.Repository{
			Name: repository.Name, Description: repository.Description, Private: repository.Private, PushTime: timestamppb.New(repository.Pushed),
		})
	}
	return connect.NewResponse(response), nil
}

func (s *service) DraftApp(ctx context.Context, req *connect.Request[nodekeepv1.DraftAppRequest]) (*connect.Response[nodekeepv1.DraftAppResponse], error) {
	var draft apps.Draft
	var taken map[string]string // the secrets of the containers that the app replaces
	var replaced []docker.Container
	var template *templates.Template
	var err error
	switch source := req.Msg.GetSource().(type) {
	case *nodekeepv1.DraftAppRequest_Repository:
		var name string
		if name, err = github.Name(source.Repository); err == nil {
			draft, err = s.Apps.FromRepository(ctx, name)
		}
	case *nodekeepv1.DraftAppRequest_Image:
		draft, err = s.Apps.FromImage(ctx, strings.TrimSpace(source.Image))
	case *nodekeepv1.DraftAppRequest_Compose:
		draft, err = s.Apps.FromCompose(ctx, source.Compose)
	case *nodekeepv1.DraftAppRequest_Container:
		if draft, taken, replaced, err = s.draftTakeOver(ctx, source.Container); err == nil {
			s.Apps.FindPort(ctx, &draft)
		}
	case *nodekeepv1.DraftAppRequest_Template:
		if template, err = findTemplate(source.Template); err == nil {
			draft, err = s.Apps.FromTemplate(ctx, *template)
		}
	default:
		err = fault.New("choose what to run")
	}
	if err != nil {
		return nil, err
	}
	if err := s.findName(ctx, &draft); err != nil {
		return nil, err
	}
	values, err := s.Apps.Values(ctx, draft.Name)
	if err != nil {
		return nil, err
	}
	maps.Copy(values, taken)
	composition, err := s.composition(ctx, draft.Name, draft.App.Compose, values)
	if err != nil {
		return nil, err
	}
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	app := &nodekeepv1.App{Name: draft.Name, Title: draft.App.Title, Compose: draft.App.Compose, Composition: composition, Source: sourceToProto(draft.App.Source)}
	for _, service := range composition.GetServices() {
		if service.GetName() == draft.Service {
			app.Routes = []*nodekeepv1.Route{{
				Host: draft.Name + "." + settings.Domain, App: draft.Name, Container: service.GetContainer(), Port: int32(draft.Port), //nolint:gosec // A port.
				Access: nodekeepv1.Access_ACCESS_GROUPS, Groups: []string{platform.AdminGroup},
			}}
		}
	}
	response := &nodekeepv1.DraftAppResponse{App: app, Workflow: draft.Workflow, Replaces: namesOf(replaced)}
	if template != nil {
		response.Limits = template.Limits
		for _, variable := range composition.GetVariables() {
			// It gets a random value.
			variable.HasValue = !variable.GetSignOn()
		}
		if len(template.Callbacks) > 0 {
			app.SignOn = &nodekeepv1.SignOn{Callbacks: template.Callbacks, Where: template.Where}
		}
		for _, route := range app.GetRoutes() {
			route.AppSignsIn = template.AppSignsIn
			if template.Everyone {
				route.Access, route.Groups = nodekeepv1.Access_ACCESS_EVERYONE, nil
			}
		}
	}
	return connect.NewResponse(response), nil
}

func (s *service) ListAppTemplates(context.Context, *connect.Request[nodekeepv1.ListAppTemplatesRequest]) (*connect.Response[nodekeepv1.ListAppTemplatesResponse], error) {
	all, err := templates.All()
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListAppTemplatesResponse{}
	for _, template := range all {
		response.Templates = append(response.Templates, &nodekeepv1.AppTemplate{Name: template.Name, Title: template.Title, Text: template.Text})
	}
	return connect.NewResponse(response), nil
}

func findTemplate(name string) (*templates.Template, error) {
	template, err := templates.Find(name)
	if err == nil && template == nil {
		err = fault.Missing("Nodekeep does not know an app named %s.", name)
	}
	return template, err
}

func (s *service) registerApps() {
	s.Changes.Handle("add_app", s.planAddApp)
	s.Changes.Handle("remove_app", s.planRemoveApp)
	s.Changes.Handle("set_app_version", s.planSetAppVersion)
	s.Changes.Handle("update_workloads", s.planUpdateWorkloads)
	s.Changes.Handle("edit_app", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetEditApp()
		return s.planAppVersion(ctx, user, "Edit", request.GetName(), request.GetVersion(), func(app *apps.App) error {
			app.Compose = strings.TrimSpace(request.GetCompose()) + "\n"
			if request.GetSourceChange() == "" {
				return nil
			}
			item, err := s.sourceChange(ctx, request.GetName(), *app)
			if err != nil {
				return err
			}
			if item == nil || item.ID != request.GetSourceChange() {
				return fault.New("The Compose file in the repository has changed once more. Open it again.")
			}
			app.Source = item.Source
			return nil
		})
	})
	s.Changes.Handle("set_app_source", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetSetAppSource()
		plan, err := s.planAppVersion(ctx, user, "Change the source of", request.GetName(), 0, func(app *apps.App) error {
			if strings.TrimSpace(request.GetRepository()) == "" {
				app.Source = apps.Source{}
				return nil
			}
			source, err := s.Apps.SourceIn(ctx, request.GetRepository())
			if err != nil {
				return err
			}
			if source.Repository == app.Source.Repository {
				return change.ErrNothing
			}
			// The file of the app is the one that the user knows, so all that differs there is new.
			source.Compose = app.Compose
			app.Source = source
			return nil
		})
		if err != nil {
			return nil, err
		}
		plan.Steps = append(plan.Steps, s.rememberUpstream(request.GetName(), false))
		return plan, nil
	})
	s.Changes.Handle("configure_app", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetConfigureApp()
		return s.planAppVersion(ctx, user, "Configure", request.GetName(), request.GetVersion(), func(app *apps.App) error {
			file, err := apps.Parse(app.Compose)
			if err != nil {
				return err
			}
			for _, service := range request.GetServices() {
				if service.MemoryLimitBytes != nil {
					if err := file.SetMemory(service.GetService(), service.GetMemoryLimitBytes()); err != nil {
						return err
					}
				}
				for _, setting := range service.GetSettings() {
					if err := file.Set(service.GetService(), setting.GetName(), setting.GetValue()); err != nil {
						return err
					}
				}
			}
			app.Compose = file.String()
			return nil
		})
	})
	s.Changes.Handle("upgrade_database", s.planUpgradeDatabase)
	s.Changes.Handle("test_database_upgrade", s.planTestDatabase)
	s.Changes.Handle("restore_app_version", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetRestoreAppVersion()
		var before, after apps.App
		plan, err := s.planAppVersion(ctx, user, "Restore version "+fmt.Sprint(request.GetVersion())+" of", request.GetName(), 0, func(app *apps.App) error {
			before = *app
			old, err := s.Apps.Version(ctx, request.GetName(), int(request.GetVersion()))
			if errors.Is(err, store.ErrNotFound) {
				return fault.New("there is no such version")
			}
			if err == nil {
				app.Compose, app.Source, app.Images = old.Compose, old.Source, old.Images
			}
			after = *app
			return err
		})
		if err != nil {
			return nil, err
		}
		if before.Source.Repository != after.Source.Repository {
			plan.Steps = append(plan.Steps, s.rememberUpstream(request.GetName(), false))
		}
		return plan, s.planOldDatabase(ctx, request.GetName(), before, after, plan)
	})
}

// differences returns the items that change. Each has a label, and what is before and after.
func differences(items ...[3]string) []*nodekeepv1.Difference {
	var changed []*nodekeepv1.Difference
	for _, item := range items {
		if item[1] != item[2] {
			changed = append(changed, &nodekeepv1.Difference{Label: item[0], Before: item[1], After: item[2]})
		}
	}
	return changed
}

// unchanged checks that a document still has the version that a plan was made for, which is
// zero if there was none. title is what the user calls it.
func (s *service) unchanged(kind, name string, version int, title string) func(context.Context) error {
	return func(ctx context.Context) error {
		if _, now, err := store.Optional[json.RawMessage](ctx, s.Store, kind, name); err != nil {
			return err
		} else if now != version {
			return fault.Newf("%s has changed in the meantime. Make the change again.", title)
		}
		return nil
	}
}

// sameApp checks that an app still has the version that a plan was made for.
func (s *service) sameApp(ctx context.Context, name string, version int) error {
	if _, now, err := s.loadApp(ctx, name); err != nil {
		return err
	} else if now != version {
		return fault.New("The app has changed in the meantime. Make the change again.")
	}
	return nil
}

// sameSecrets checks that the values are still those that a plan was made for.
func (s *service) sameSecrets(ctx context.Context, path string, values map[string]string) error {
	now, err := s.Platform.Vault.Values(ctx, path)
	if err == nil && !maps.Equal(now, values) {
		err = vault.ErrConflict
	}
	return err
}

func (s *service) appStep(title, name string, app apps.App, undo *apps.App) change.Step {
	step := change.Step{Title: title, Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Deploy(ctx, name, app, run.Log)
	}}
	if undo != nil {
		step.Undo = func(ctx context.Context, run *change.Run) error { return s.Apps.Deploy(ctx, name, *undo, run.Log) }
	}
	return step
}

// usedPins returns the pins without those of images that an app does not use any more, because they would
// come back with the name of such an image.
func usedPins(images map[string]platform.Pin, definition apps.Definition) map[string]platform.Pin {
	used := map[string]platform.Pin{}
	for _, service := range definition.Services {
		if pin, ok := images[service.Image]; ok {
			used[service.Image] = pin
		}
	}
	return used
}

func restoreVersion(name string, version int) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreAppVersion{RestoreAppVersion: &nodekeepv1.RestoreAppVersion{Name: name, Version: int32(version)}}} //nolint:gosec // It counts up from one.
}

// planAppVersion plans a new version of an app, which edit makes of the current one. seen
// is the version that the user has seen, or zero.
func (s *service) planAppVersion(ctx context.Context, user store.User, verb, name string, seen int32, edit func(*apps.App) error) (*change.Plan, error) {
	before, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	if seen != 0 && int(seen) != version {
		return nil, fault.New("The app has changed in the meantime. Open it again.")
	}
	after := before
	if err := edit(&after); err != nil {
		return nil, err
	}
	given, err := s.giveMissing(ctx, name, &after)
	if err != nil {
		return nil, err
	}
	samePins := maps.EqualFunc(before.Images, after.Images, platform.Pin.Equal)
	save := change.Step{Title: "Save the new version", Do: func(ctx context.Context, _ *change.Run) error {
		return s.Apps.Save(ctx, user.Actor(), name, after)
	}, Undo: func(ctx context.Context, _ *change.Run) error { return s.Apps.Save(ctx, user.Actor(), name, before) }}
	if before.Compose == after.Compose && samePins {
		if before.Source == after.Source {
			return nil, change.ErrNothing
		}
		plan := &change.Plan{
			Title: verb + " " + before.Title, Locks: []string{workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS},
			Undo: restoreVersion(name, version), Summary: before.Title + " goes on as it is.", Steps: []change.Step{save},
		}
		plan.Expect(func(ctx context.Context) error { return s.sameApp(ctx, name, version) })
		return plan, nil
	}
	routes, err := s.Platform.RoutesOf(ctx, name)
	if err != nil {
		return nil, err
	}
	if len(routes) > 0 {
		after.Compose = apps.WithHost(after.Compose, routes[0].Host)
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, err
	}
	file, definition, err := s.Apps.Define(ctx, name, after.Compose, values)
	if err != nil {
		return nil, err
	}
	after.Images = usedPins(after.Images, definition)
	if missing := apps.Missing(file, values); len(missing) > 0 {
		if slices.Contains(missing, apps.HostVariable) {
			return nil, fault.Newf("%s needs an address first, because ${%s} stands for it. Add one under Network, Addresses.", before.Title, apps.HostVariable)
		}
		var problems []string
		if i := slices.IndexFunc(missing, platform.ForSignOn); i >= 0 {
			problems = append(problems, fmt.Sprintf("Turn on the single sign-on of %s first. It has the value of %s.", before.Title, missing[i]))
		}
		if others := slices.DeleteFunc(missing, platform.ForSignOn); len(others) > 0 {
			problems = append(problems, fmt.Sprintf("Add a value for %s in Secrets first.", strings.Join(others, ", ")))
		}
		return nil, fault.New(strings.Join(problems, " "))
	}
	together, err := s.checkDisksOf(ctx, definition)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: verb + " " + before.Title, Warnings: slices.Concat(lostAddresses(routes, before.Compose, after.Compose), definition.Warnings, together),
		Downtime: before.Title + " is not reachable for a few seconds.",
		Locks:    []string{workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS},
		Undo:    restoreVersion(name, version),
		Summary: before.Title + " works.", Differences: given,
	}
	lost, err := s.lostEmail(ctx, name, file.Services())
	if err != nil {
		return nil, err
	}
	plan.Warnings = append(plan.Warnings, lost...)
	for _, route := range routes {
		if !slices.ContainsFunc(definition.Services, func(service apps.Service) bool { return service.Container == route.Container }) {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s leads to %s, which would not exist any more.", route.Host, route.Container))
		}
	}
	old, err := apps.Parse(before.Compose)
	if err == nil {
		setBack(plan, before.Title, old.Images(), file.Images())
	}
	if err != nil || !samePins || !slices.Equal(old.Images(), file.Images()) {
		// Another version can change the data so that the one of today does not read it any more.
		if err := s.backupFirst(ctx, name, before.Title, plan); err != nil {
			return nil, err
		}
		warnOfData(plan, len(plan.Steps) > 0)
		plan.Steps = append(plan.Steps, change.Step{Title: "Download the images", Do: func(ctx context.Context, run *change.Run) error {
			return s.Apps.Pull(ctx, name, after, run.Log)
		}})
	}
	start := s.appStep("Start "+before.Title+", and test it", name, after, &before)
	// Until the new version is saved, the app starts with the one of before again.
	start.Guard = s.repairer(name).guard(nil)
	save.Guard, save.Settles = start.Guard, true
	plan.Steps, plan.Whole = append(plan.Steps, start, save), true
	plan.Expect(func(ctx context.Context) error { return s.sameApp(ctx, name, version) })
	return plan, nil
}

// setBack says how a run goes back to the images of before if it fails, and what works then.
func setBack(plan *change.Plan, title string, before, after []string) {
	plan.Restored = title + " runs as before."
	// With several other images, no version is the one of the app.
	gone := without(before, after)
	if len(gone) == 1 {
		version := readImage(gone[0]).Version()
		plan.Back, plan.Restored = "Go back to "+version, title+" runs with "+version+" again."
	}
}

// warnOfData adds to what works after going back that the data does not go back. saved tells that the
// run makes a backup first.
func warnOfData(plan *change.Plan, saved bool) {
	if saved {
		plan.Restored += " If the new version has changed its data, restore the backup from before."
	} else {
		plan.Restored += " The new version may have changed its data."
	}
}

// giveMissing lets the services of an app get the variables that they have missed when the same
// change was tried before, if the app has a secret with that name now.
func (s *service) giveMissing(ctx context.Context, name string, app *apps.App) ([]*nodekeepv1.Difference, error) {
	var given []*nodekeepv1.Difference
	for _, missed := range change.Retried(ctx) {
		if missed.Workload != name {
			continue
		}
		values, err := s.Apps.Values(ctx, name)
		if err != nil {
			return nil, err
		}
		if _, ok := values[missed.Variable]; !ok {
			continue
		}
		file, err := apps.Parse(app.Compose)
		if err != nil {
			return nil, err
		}
		isNew, err := file.Give(missed.Service, missed.Variable)
		if err != nil {
			return nil, err
		}
		if isNew {
			app.Compose = file.String()
			given = append(given, &nodekeepv1.Difference{Label: missed.Variable, After: "The secret of the app, for " + missed.Container})
		}
	}
	return given, nil
}

// replaceAppSecrets replaces all secrets of an app.
func (s *service) replaceAppSecrets(ctx context.Context, name string, values map[string]string) error {
	if len(values) == 0 {
		return s.Platform.Vault.Delete(ctx, vault.App(name))
	}
	return s.Platform.Vault.Replace(ctx, vault.App(name), values)
}

// saveAppSecrets is replaceAppSecrets, but those of before stay in the history of OpenBao, where a
// repair finds them.
func (s *service) saveAppSecrets(ctx context.Context, name string, before, after map[string]string) error {
	if len(before) > 0 {
		return s.Platform.Vault.Replace(ctx, vault.App(name), after)
	}
	return s.replaceAppSecrets(ctx, name, after)
}

// appSecretsStep replaces all secrets of an app.
func (s *service) appSecretsStep(title, name string, before, after map[string]string) change.Step {
	return change.Step{Title: title, Do: func(ctx context.Context, run *change.Run) error {
		if len(before) == 0 && len(after) == 0 {
			return s.replaceAppSecrets(ctx, name, nil)
		}
		return s.saveSecrets(ctx, vault.App(name), after, run)
	},
		Undo: func(ctx context.Context, _ *change.Run) error { return s.replaceAppSecrets(ctx, name, before) }}
}

func (s *service) planAddApp(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetAddApp()
	name := request.GetName()
	app := apps.App{
		Title: cmp.Or(strings.TrimSpace(request.GetTitle()), titleOf(name)), Compose: strings.TrimSpace(request.GetCompose()) + "\n",
		Source: apps.Source{Repository: request.GetSource().GetRepository(), Ref: request.GetSource().GetRef()}, Template: request.GetTemplate(),
	}
	if !compose.ValidName.MatchString(name) {
		return nil, fault.New("The name may have lowercase letters, digits, and dashes only.")
	}
	if err := s.freeName(ctx, name); err != nil {
		return nil, err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, err
	}
	// An app that had the name before may have left some, which its volumes need.
	kept := maps.Clone(values)
	var replaced []docker.Container
	if request.GetTakeOver() != "" {
		var taken map[string]string
		if _, taken, replaced, err = s.draftTakeOver(ctx, request.GetTakeOver()); err != nil {
			return nil, err
		}
		// The data in the volumes fits the values of the containers, and not those that
		// another app has left, or random ones.
		maps.Copy(values, taken)
	}
	if app.Source.Repository != "" {
		if app.Source.Repository, err = github.Name(app.Source.Repository); err != nil {
			return nil, err
		}
	}
	wanted := slices.DeleteFunc(slices.Clone(request.GetValues()), func(item *nodekeepv1.SecretValue) bool {
		_, known := values[item.GetName()]
		return known && item.GetValue() == ""
	})
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	var signOn *platform.SignOn
	if len(request.GetCallbacks()) > 0 {
		if request.GetRoute() == nil {
			return nil, fault.New("A single sign-on needs an address, to which people come back.")
		}
		signOn = &platform.SignOn{Callbacks: request.GetCallbacks()}
		if err := signOn.Check(); err != nil {
			return nil, err
		}
		maps.Copy(values, platform.SignOnValues(settings, name, platform.RandomSecret()))
		wanted = slices.DeleteFunc(wanted, func(item *nodekeepv1.SecretValue) bool { return platform.ForSignOn(item.GetName()) })
	}
	var template templates.Template
	if app.Template != "" {
		found, err := findTemplate(app.Template)
		if err != nil {
			return nil, err
		}
		template = *found
		secrets, err := apps.SecretsOf(template)
		if err != nil {
			return nil, err
		}
		for _, name := range secrets {
			_, known := values[name]
			asked := slices.ContainsFunc(wanted, func(item *nodekeepv1.SecretValue) bool { return item.GetName() == name })
			if !known && !asked && strings.Contains(app.Compose, "${"+name) {
				wanted = append(wanted, &nodekeepv1.SecretValue{Name: name})
			}
		}
	}
	if err := addValues(values, wanted); err != nil {
		return nil, err
	}
	var route *platform.Route
	if request.GetRoute() != nil {
		if request.GetRoute().GetDevice() != nil {
			return nil, fault.New("The address of an app leads to one of its containers.")
		}
		found, err := s.checkRoute(ctx, name, "", request.GetRoute())
		if err != nil {
			return nil, err
		}
		// The single sign-on begins with the app, so it was not there yet for the check.
		found.SignOn = signOn != nil
		found.AppSignsIn = request.GetRoute().GetAppSignsIn() && signOn != nil && found.Access != platform.AccessPublic
		route = &found
		app.Compose = apps.WithHost(app.Compose, route.Host)
	}
	given, err := s.giveMissing(ctx, name, &app)
	if err != nil {
		return nil, err
	}
	random := map[string]string{}
	for _, item := range wanted {
		if item.GetValue() == "" {
			random[item.GetName()] = values[item.GetName()]
		}
	}
	file, definition, err := s.Apps.Define(ctx, name, app.Compose, values)
	if err != nil {
		return nil, err
	}
	if !request.GetKeepPorts() {
		expose, closed := map[string][]int{}, false
		for _, service := range definition.Services {
			expose[service.Name], closed = service.Ports, closed || len(service.Published) > 0
		}
		if closed {
			file.ClosePorts(expose)
			app.Compose = file.String()
			if file, definition, err = s.Apps.Define(ctx, name, app.Compose, values); err != nil {
				return nil, err
			}
			// Whoever has not agreed to open ports must not get some.
			for _, service := range definition.Services {
				if len(service.Published) > 0 {
					return nil, fault.Newf("Nodekeep cannot close the ports of %s. Remove them from the Compose file, or let the app open them.", service.Name)
				}
			}
		}
	}
	if missing := apps.Missing(file, values); slices.Contains(missing, apps.HostVariable) {
		return nil, fault.Newf("%s needs an address, because ${%s} in its Compose file stands for it.", app.Title, apps.HostVariable)
	} else if len(missing) > 0 {
		return nil, fault.Newf("Enter a value for %s.", strings.Join(missing, ", "))
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, service := range definition.Services {
		if slices.ContainsFunc(containers, func(c docker.Container) bool {
			return c.Name == service.Container && !slices.Contains(namesOf(replaced), c.Name)
		}) {
			return nil, fault.Newf("There is a container named %s already. Remove it first, or choose another name.", service.Container)
		}
	}
	together, err := s.checkDisksOf(ctx, definition)
	if err != nil {
		return nil, err
	}

	plan := &change.Plan{
		Title: "Add " + app.Title, Warnings: slices.Concat(definition.Warnings, together), Locks: []string{workloadLock(name)},
		Topics:  []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECRETS},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: name}}},
		Summary: app.Title + " works.", Differences: given,
	}
	differ := func(label, value string) {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: label, After: value})
	}
	for _, service := range definition.Services {
		differ(service.Container, service.Image)
	}
	// The undo deletes the data only if there was none before the run. A database that stays
	// needs the random password that it began with, because the next try would make another one.
	fresh, dataStays := false, false
	keptVersion, err := s.secretsVersion(ctx, name)
	if err != nil {
		return nil, err
	}
	// Docker does not delete what is in folders of the node.
	outside := len(definition.Folders) > 0 || slices.ContainsFunc(definition.Volumes, func(volume apps.Volume) bool { return volume.Placed })
	starts := false
	half := func() *nodekeepv1.RepairWorkload {
		repair := &nodekeepv1.RepairWorkload{DeleteData: fresh, Secrets: keptVersion}
		if starts && (!fresh || outside) {
			repair.NewSecrets = slices.Sorted(maps.Keys(random))
		}
		return repair
	}
	if !maps.Equal(values, kept) {
		step := s.appSecretsStep("Save the secrets in OpenBao", name, kept, values)
		step.Undo = func(ctx context.Context, _ *change.Run) error {
			before := map[string]string{}
			if dataStays {
				maps.Copy(before, random)
			}
			maps.Copy(before, kept)
			return s.replaceAppSecrets(ctx, name, before)
		}
		plan.Steps = append(plan.Steps, step)
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Download the images", Check: func(ctx context.Context) error {
		data, err := s.hasData(ctx, name, definition)
		fresh = err == nil && !data
		return err
	}, Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Pull(ctx, name, app, run.Log)
	}, Undo: func(context.Context, *change.Run) error {
		if !fresh {
			return nil
		}
		return s.Platform.Compose.Delete(name)
	}})
	start := change.Step{Title: "Start " + app.Title + ", and test it", Check: func(context.Context) error {
		starts = true
		return nil
	}, Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Deploy(ctx, name, app, run.Log)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		err := s.Apps.Remove(ctx, name, fresh, run.Log)
		dataStays = err != nil || !fresh || outside
		return err
	}}
	save := change.Step{Title: saveTitle, Do: func(ctx context.Context, _ *change.Run) error {
		return s.Apps.Save(ctx, user.Actor(), name, app)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return store.Remove(ctx, s.Store, user.Actor(), platform.KindApp, name)
	}}
	steps := []change.Step{start, save}
	sameNetwork := func(context.Context) error { return nil }
	if route != nil {
		i := slices.IndexFunc(definition.Services, func(service apps.Service) bool { return service.Container == route.Container })
		if i < 0 {
			return nil, fault.Newf("The app has no container named %s.", route.Container)
		}
		if err := s.checkTarget(ctx, definition.Services[i], route.Port); err != nil {
			return nil, err
		}
		differ("Address", "https://"+route.Host)
		differ("Who can open it", describeAccess(*route))
		plan.Warnings = append(plan.Warnings, openWarnings(*route)...)
		sameNetwork = func(ctx context.Context) error {
			if err := s.sameSettings(ctx, settings); err != nil {
				return err
			}
			_, err := s.checkRoute(ctx, name, "", routeToProto(*route))
			return err
		}
		// The app joins the network of its address when it starts, so the address comes first.
		steps = []change.Step{s.routeStep("Save the address", user, nil, route), start, save, s.refreshStep()}
		if signOn != nil {
			differ("Who can sign in to it", describeSignOn([]platform.Route{*route}))
			plan.Warnings = append(plan.Warnings, signOnWarnings(settings, app.Title)...)
			steps = slices.Insert(steps, 1, s.signOnStep(user, name, signOn))
		}
		plan.Locks, plan.Topics = append(plan.Locks, networkLock), append(plan.Topics, nodekeepv1.Topic_TOPIC_NETWORK)
		plan.Summary = app.Title + " works at https://" + route.Host + "."
	}
	if template.First != "" {
		plan.Summary += " " + template.First
	}
	if len(replaced) > 0 {
		plan.Title, plan.Undo = "Take over "+app.Title, nil
		plan.Downtime = app.Title + " is not reachable until the app has started."
		plan.Locks = append(plan.Locks, containerLocks(replaced)...)
		// They stop as late as possible, and go when the app works.
		steps = append(append([]change.Step{s.setAsideStep(replaced)}, steps...), s.removeOldStep(namesOf(replaced)))
	}
	plan.Steps = append(plan.Steps, steps...)
	guardNew(plan.Steps, name, half, replaced)
	if app.Source.Repository != "" {
		plan.Steps = append(plan.Steps, s.rememberUpstream(name, true))
	}
	plan.Expect(func(ctx context.Context) error {
		return errors.Join(s.freeName(ctx, name), sameNetwork(ctx), s.sameSecrets(ctx, vault.App(name), kept))
	})
	return plan, nil
}

// hasData reports whether the node has a folder or a volume that an app would use, for example
// of one that had the same name before.
func (s *service) hasData(ctx context.Context, name string, definition apps.Definition) (bool, error) {
	if _, err := os.Stat(s.Platform.Compose.Path(name)); !errors.Is(err, fs.ErrNotExist) {
		return true, err
	}
	volumes, err := s.Docker.Volumes(ctx)
	return slices.ContainsFunc(volumes, func(volume docker.Volume) bool {
		return volume.Project == name || slices.ContainsFunc(definition.Volumes, func(used apps.Volume) bool { return used.Name == volume.Name })
	}), err
}

// freeOf returns the name, or the first one of "name-2", "name-3" and so on that is free.
func freeOf(name string, used func(string) bool) string {
	free := name
	for number := 2; used(free); number++ {
		free = fmt.Sprintf("%s-%d", name, number)
	}
	return free
}

// findName gives a draft a name and a title that are free, because the user cannot choose
// the name.
func (s *service) findName(ctx context.Context, draft *apps.Draft) error {
	all, err := s.Apps.All(ctx)
	if err != nil {
		return err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	used := []string{platform.ControlNetwork}
	for _, service := range platform.Services {
		used = append(used, service.Name)
	}
	for _, container := range containers {
		used = append(used, container.Stack)
	}
	var titles []string
	for name, app := range all {
		used, titles = append(used, name), append(titles, app.Title)
	}
	draft.Name = freeOf(draft.Name, func(name string) bool { return slices.Contains(used, name) })
	for title, number := draft.App.Title, 2; slices.Contains(titles, draft.App.Title); number++ {
		draft.App.Title = fmt.Sprintf("%s %d", title, number)
	}
	return nil
}

// freeName checks that a new app can have a name.
func (s *service) freeName(ctx context.Context, name string) error {
	if _, ok := platform.Find(name); ok || name == platform.ControlNetwork || name == postgres.Project {
		return fault.Newf("The name %s belongs to Nodekeep.", name)
	}
	if _, _, err := s.Apps.Load(ctx, name); err == nil {
		return fault.Newf("There is an app named %s already.", name)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	// Docker Compose would take them for its own, and replace them.
	if slices.ContainsFunc(containers, func(c docker.Container) bool { return c.Stack == name }) {
		return fault.Newf("There are containers of another %s already. Take them over, remove them, or choose another name.", name)
	}
	return nil
}
