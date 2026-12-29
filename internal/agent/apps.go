package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/github"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// maxLines bounds the differences of a file that a plan or a version shows.
const maxLines = 200

// say makes a refusal of an error whose text is fit for users.
func say(err error) error {
	var refusal change.Refusal
	if err == nil || errors.As(err, &refusal) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return change.Refusal(text.Sentence(err.Error()))
}

func (s *service) loadApp(ctx context.Context, name string) (apps.App, int, error) {
	app, version, err := s.Apps.Load(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return app, 0, change.Refusef("There is no app named %s.", name)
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
		names, all := file.Uses(service.Name)
		if all {
			names = slices.Sorted(maps.Keys(values))
		}
		item := &nodekeepv1.AppService{
			Name: service.Name, Container: service.Container, Image: service.Image, MemoryLimitBytes: service.MemoryLimit,
			PublishedPorts: service.Published, Variables: names,
		}
		for _, port := range service.Ports {
			item.Ports = append(item.Ports, int32(port)) //nolint:gosec // Compose has checked it.
		}
		for _, setting := range file.Settings(service.Name) {
			item.Settings = append(item.Settings, &nodekeepv1.Setting{Name: setting.Name, Value: setting.Value})
		}
		result.Services = append(result.Services, item)
	}
	for _, item := range file.References() {
		_, known := values[item.Name]
		result.Variables = append(result.Variables, &nodekeepv1.Variable{Name: item.Name, HasValue: known || item.Default})
	}
	return result, nil
}

func (s *service) GetApp(ctx context.Context, req *connect.Request[nodekeepv1.GetAppRequest]) (*connect.Response[nodekeepv1.GetAppResponse], error) {
	name := req.Msg.GetName()
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, say(err)
	}
	composition, err := s.composition(ctx, name, app.Compose, values)
	if err != nil {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	result := &nodekeepv1.App{Name: name, Title: app.Title, Compose: app.Compose, Version: int32(version), Composition: composition, Source: sourceToProto(app.Source)} //nolint:gosec // It counts up from one.
	for _, route := range routes {
		if route.App == name {
			result.Routes = append(result.Routes, routeToProto(route))
		}
	}
	return connect.NewResponse(&nodekeepv1.GetAppResponse{App: result}), nil
}

func sourceToProto(source apps.Source) *nodekeepv1.AppSource {
	if source.Repository == "" {
		return nil
	}
	return &nodekeepv1.AppSource{Repository: source.Repository, Ref: source.Ref}
}

func (s *service) CheckCompose(ctx context.Context, req *connect.Request[nodekeepv1.CheckComposeRequest]) (*connect.Response[nodekeepv1.CheckComposeResponse], error) {
	values, err := s.Apps.Values(ctx, cmp.Or(req.Msg.GetName(), "app"))
	if err != nil {
		return nil, say(err)
	}
	composition, err := s.composition(ctx, req.Msg.GetName(), req.Msg.GetCompose(), values)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.CheckComposeResponse{Composition: composition}), nil
}

func (s *service) ListAppVersions(ctx context.Context, req *connect.Request[nodekeepv1.ListAppVersionsRequest]) (*connect.Response[nodekeepv1.ListAppVersionsResponse], error) {
	documents, err := s.Store.Versions(ctx, platform.KindApp, req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListAppVersionsResponse{}
	var newer *nodekeepv1.AppVersion
	newerText := ""
	for _, document := range documents {
		if document.Removed {
			break // What was before belongs to another life of the name.
		}
		app, err := s.Apps.Version(ctx, document.Name, document.Version)
		if err != nil {
			return nil, err
		}
		if newer != nil {
			newer.Changes = limited(apps.Diff(app.Compose, newerText))
		}
		newer = &nodekeepv1.AppVersion{Version: int32(document.Version), CreateTime: timestamppb.New(document.CreatedAt), Actor: document.Actor} //nolint:gosec // It counts up from one.
		newerText = app.Compose
		if file, err := apps.Parse(app.Compose); err == nil {
			newer.Images = file.Images()
		}
		response.Versions = append(response.Versions, newer)
	}
	return connect.NewResponse(response), nil
}

func limited(lines []string) []string { return lines[:min(len(lines), maxLines)] }

func (s *service) ListRepositories(ctx context.Context, _ *connect.Request[nodekeepv1.ListRepositoriesRequest]) (*connect.Response[nodekeepv1.ListRepositoriesResponse], error) {
	token, err := s.Apps.GitHub.Token(ctx)
	if err != nil {
		return nil, say(err)
	}
	if token == "" {
		return connect.NewResponse(&nodekeepv1.ListRepositoriesResponse{}), nil
	}
	repositories, err := s.Apps.GitHub.Repositories(ctx)
	if err != nil {
		return nil, say(err)
	}
	response := &nodekeepv1.ListRepositoriesResponse{Connected: true}
	for _, repository := range repositories {
		response.Repositories = append(response.Repositories, &nodekeepv1.Repository{
			Name: repository.Name, Description: repository.Description, Private: repository.Private, PushTime: timestamppb.New(repository.Pushed),
		})
	}
	return connect.NewResponse(response), nil
}

func (s *service) DraftApp(ctx context.Context, req *connect.Request[nodekeepv1.DraftAppRequest]) (*connect.Response[nodekeepv1.DraftAppResponse], error) {
	var draft apps.Draft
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
	default:
		err = errors.New("choose what to run")
	}
	if err != nil {
		return nil, say(err)
	}
	values, err := s.Apps.Values(ctx, draft.Name)
	if err != nil {
		return nil, say(err)
	}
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
	return connect.NewResponse(&nodekeepv1.DraftAppResponse{App: app, Workflow: draft.Workflow}), nil
}

func (s *service) registerApps() {
	s.Changes.Handle("add_app", s.planAddApp)
	s.Changes.Handle("remove_app", s.planRemoveApp)
	s.Changes.Handle("connect_github", s.planConnectGitHub)
	s.Changes.Handle("edit_app", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetEditApp()
		return s.planAppVersion(ctx, user, "Edit", request.GetName(), request.GetVersion(), func(app *apps.App) error {
			app.Compose = strings.TrimSpace(request.GetCompose()) + "\n"
			return nil
		})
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
	s.Changes.Handle("restore_app_version", func(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetRestoreAppVersion()
		return s.planAppVersion(ctx, user, "Go back to version "+fmt.Sprint(request.GetVersion())+" of", request.GetName(), 0, func(app *apps.App) error {
			old, err := s.Apps.Version(ctx, request.GetName(), int(request.GetVersion()))
			if errors.Is(err, store.ErrNotFound) {
				return errors.New("there is no such version")
			}
			if err == nil {
				app.Compose, app.Source = old.Compose, old.Source
			}
			return err
		})
	})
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

// planAppVersion plans a new version of an app, which edit makes of the current one. seen
// is the version that the user has seen, or zero.
func (s *service) planAppVersion(ctx context.Context, user store.User, verb, name string, seen int32, edit func(*apps.App) error) (*change.Plan, error) {
	before, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	if seen != 0 && int(seen) != version {
		return nil, change.Refusal("The app has changed in the meantime. Open it again.")
	}
	after := before
	if err := edit(&after); err != nil {
		return nil, say(err)
	}
	lines := apps.Diff(before.Compose, after.Compose)
	if len(lines) == 0 {
		return nil, change.Refusal("Nothing would change.")
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, say(err)
	}
	file, definition, err := s.Apps.Define(ctx, name, after.Compose, values)
	if err != nil {
		return nil, say(err)
	}
	if missing := apps.Missing(file, values); len(missing) > 0 {
		return nil, change.Refusef("Add a value for %s in Secrets first.", strings.Join(missing, ", "))
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: verb + " " + before.Title, Lines: limited(lines), Warnings: definition.Warnings,
		Downtime: before.Title + " is not reachable for a few seconds.",
		Locks:    []string{workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreAppVersion{RestoreAppVersion: &nodekeepv1.RestoreAppVersion{Name: name, Version: int32(version)}}}, //nolint:gosec // It counts up from one.
		Summary: before.Title + " works.",
	}
	for _, route := range routes {
		if route.App == name && !slices.ContainsFunc(definition.Services, func(service apps.Service) bool { return service.Container == route.Container }) {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s leads to %s, which would not exist any more.", route.Host, route.Container))
		}
	}
	if old, err := apps.Parse(before.Compose); err != nil || !slices.Equal(old.Images(), file.Images()) {
		plan.Steps = append(plan.Steps, change.Step{Title: "Download the images", Do: func(ctx context.Context, run *change.Run) error {
			return s.Apps.Pull(ctx, name, after, run.Log)
		}})
	}
	plan.Steps = append(plan.Steps,
		s.appStep("Start "+before.Title+", and test it", name, after, &before),
		change.Step{Title: "Save the new version", Do: func(ctx context.Context, _ *change.Run) error {
			return s.Apps.Save(ctx, user.Actor(), name, after)
		}},
	)
	return plan, nil
}

func (s *service) planAddApp(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetAddApp()
	name := request.GetName()
	app := apps.App{
		Title: cmp.Or(strings.TrimSpace(request.GetTitle()), titleOf(name)), Compose: strings.TrimSpace(request.GetCompose()) + "\n",
		Source: apps.Source{Repository: request.GetSource().GetRepository(), Ref: request.GetSource().GetRef()},
	}
	if !compose.ValidName.MatchString(name) {
		return nil, change.Refusal("The name may have lowercase letters, digits, and dashes only.")
	}
	if err := s.freeName(ctx, name); err != nil {
		return nil, err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, say(err)
	}
	hadSecrets := len(values) > 0
	if err := addValues(values, request.GetValues()); err != nil {
		return nil, err
	}
	file, definition, err := s.Apps.Define(ctx, name, app.Compose, values)
	if err != nil {
		return nil, say(err)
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
				return nil, say(err)
			}
		}
	}
	if missing := apps.Missing(file, values); len(missing) > 0 {
		return nil, change.Refusef("Enter a value for %s.", strings.Join(missing, ", "))
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, service := range definition.Services {
		if slices.ContainsFunc(containers, func(c docker.Container) bool { return c.Name == service.Container && c.Stack != name }) {
			return nil, change.Refusef("There is a container named %s already. Remove it first, or choose another name.", service.Container)
		}
	}

	plan := &change.Plan{
		Title: "Add " + app.Title, Warnings: definition.Warnings, Locks: []string{workloadLock(name)},
		Topics:    []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECRETS},
		OnFailure: "Nodekeep removes the app again. Its volumes stay.",
		Undo:      &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: name}}},
		Summary:   app.Title + " works.",
	}
	differ := func(label, value string) {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: label, After: value})
	}
	for _, service := range definition.Services {
		differ(service.Container, service.Image)
	}
	if len(request.GetValues()) > 0 {
		plan.Steps = append(plan.Steps, change.Step{Title: "Save the secrets in OpenBao", Do: func(ctx context.Context, _ *change.Run) error {
			return s.writeSecrets(ctx, vault.App(name), values)
		}, Undo: func(ctx context.Context, _ *change.Run) error {
			if hadSecrets {
				return nil
			}
			return s.Platform.Vault.Delete(ctx, vault.App(name))
		}})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Download the images", Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Pull(ctx, name, app, run.Log)
	}})
	start := change.Step{Title: "Start " + app.Title + ", and test it", Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Deploy(ctx, name, app, run.Log)
	}, Undo: func(ctx context.Context, run *change.Run) error { return s.Apps.Remove(ctx, name, false, run.Log) }}
	save := change.Step{Title: "Save the app", Do: func(ctx context.Context, _ *change.Run) error {
		return s.Apps.Save(ctx, user.Actor(), name, app)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return store.Remove(ctx, s.Store, user.Actor(), platform.KindApp, name)
	}}
	if request.GetRoute() == nil {
		plan.Steps = append(plan.Steps, start, save)
		return plan, nil
	}
	route, err := s.checkRoute(ctx, name, request.GetRoute(), "")
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(definition.Services, func(service apps.Service) bool { return service.Container == route.Container }) {
		return nil, change.Refusef("The app has no container named %s.", route.Container)
	}
	differ("Address", "https://"+route.Host)
	differ("Who can open it", describeAccess(route))
	// The app joins the network of its address when it starts, so the address comes first.
	plan.Steps = append(plan.Steps, s.saveRouteStep(user, route), start, save, s.refreshStep())
	plan.Summary = app.Title + " works at https://" + route.Host + "."
	return plan, nil
}

// freeName checks that a new app can have a name.
func (s *service) freeName(ctx context.Context, name string) error {
	if _, ok := platform.Find(name); ok || name == platform.ControlNetwork {
		return change.Refusef("The name %s belongs to Nodekeep.", name)
	}
	if _, _, err := s.Apps.Load(ctx, name); err == nil {
		return change.Refusef("There is an app named %s already.", name)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

func (s *service) planRemoveApp(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name, data := c.GetRemoveApp().GetName(), c.GetRemoveApp().GetDeleteData()
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Remove " + app.Title, Locks: []string{workloadLock(name)},
		Topics:    []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECRETS},
		OnFailure: "What is removed stays removed. Remove the app again, and Nodekeep continues.",
		Downtime:  app.Title + " is gone.",
		Warnings:  []string{"The volumes and the secrets stay. If you add an app with the same name, it uses them again."},
		Summary:   app.Title + " is removed.",
	}
	if data {
		plan.Warnings = []string{"All data and secrets of " + app.Title + " are deleted. Only a backup can bring them back."}
	}
	for _, route := range routes {
		if route.App == name {
			plan.Steps = append(plan.Steps, change.Step{Title: "Remove " + route.Host, Do: func(ctx context.Context, _ *change.Run) error {
				return store.Remove(ctx, s.Store, user.Actor(), platform.KindRoute, route.Host)
			}})
		}
	}
	plan.Steps = append(plan.Steps, s.refreshStep(), change.Step{Title: "Remove the containers", Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Remove(ctx, name, data, run.Log)
	}}, change.Step{Title: "End its access to OpenBao", Do: func(ctx context.Context, _ *change.Run) error {
		if data {
			if err := s.Platform.Vault.Delete(ctx, vault.App(name)); err != nil {
				return err
			}
		}
		return s.Platform.Vault.Revoke(ctx, name)
	}}, change.Step{Title: "Remove the app from the list", Do: func(ctx context.Context, _ *change.Run) error {
		return store.Remove(ctx, s.Store, user.Actor(), platform.KindApp, name)
	}})
	return plan, nil
}

func (s *service) planConnectGitHub(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	token := strings.TrimSpace(c.GetConnectGithub().GetToken())
	path := vault.Service(apps.GitHub)
	plan := &change.Plan{Title: "Connect GitHub", Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS}, Locks: []string{path}, Summary: "Nodekeep can read your repositories and images."}
	if token == "" {
		plan.Title, plan.Summary = "Remove the access to GitHub", "Nodekeep can only read what is public."
		plan.Warnings = []string{"Private apps cannot be updated any more."}
		plan.Steps = []change.Step{{Title: "Delete the token", Do: func(ctx context.Context, _ *change.Run) error { return s.Platform.Vault.Delete(ctx, path) }}}
		return plan, nil
	}
	if err := s.Apps.GitHub.Check(ctx, token); err != nil {
		return nil, say(err)
	}
	plan.Steps = []change.Step{{Title: "Save the token in OpenBao", Do: func(ctx context.Context, _ *change.Run) error {
		return s.Platform.Vault.Set(ctx, path, "TOKEN", token)
	}}}
	return plan, nil
}
