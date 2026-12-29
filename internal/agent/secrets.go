package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// validVariable matches the name of a variable, which is the name of a secret too.
var validVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

// platformSecret describes a secret that Nodekeep itself needs.
type platformSecret struct {
	path, name, title string
	editable          bool
}

var platformSecrets = []platformSecret{
	{vault.Service(platform.Traefik), "DNS_TOKEN", "Token of the DNS provider, for the certificate", true},
	{vault.Service(apps.GitHub), "TOKEN", "Access to GitHub, for private repositories and images", true},
	{vault.Service(platform.PocketID), "ENCRYPTION_KEY", "Encrypts the data of Pocket ID", false},
	{vault.Service(platform.PocketID), "API_KEY", "Access of Nodekeep to Pocket ID", false},
}

// addValues puts the values of a request into values.
func addValues(values map[string]string, wanted []*nodekeepv1.SecretValue) error {
	for _, item := range wanted {
		if !validVariable.MatchString(item.GetName()) {
			return change.Refusef("%q is not a name for a secret. Use letters, digits, and _.", item.GetName())
		}
		values[item.GetName()] = cmp.Or(item.GetValue(), platform.RandomSecret())
	}
	return nil
}

// writeSecrets stores the values of an app or a service, unless nothing has changed.
func (s *service) writeSecrets(ctx context.Context, path string, values map[string]string) error {
	before, version, err := s.Platform.Vault.Read(ctx, path, 0)
	if err != nil && !errors.Is(err, vault.ErrNotFound) {
		return err
	}
	if err == nil && maps.Equal(before, values) {
		return nil
	}
	if err != nil { // Its newest version may be deleted.
		info, infoErr := s.Platform.Vault.Info(ctx, path)
		if infoErr != nil && !errors.Is(infoErr, vault.ErrNotFound) {
			return infoErr
		}
		version = info.Current()
	}
	_, err = s.Platform.Vault.Write(ctx, path, values, version)
	return err
}

// owner is what a secret belongs to.
type owner struct {
	title string
	app   *apps.App // nil for the platform
}

func (s *service) secretOwners(ctx context.Context) (map[string]owner, error) {
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	owners := map[string]owner{vault.Service(apps.GitHub): {title: "Nodekeep"}}
	for _, service := range platform.Services {
		owners[vault.Service(service.Name)] = owner{title: service.Title}
	}
	for name, app := range all {
		owners[vault.App(name)] = owner{title: app.Title, app: &app}
	}
	return owners, nil
}

func (s *service) ListSecrets(ctx context.Context, _ *connect.Request[nodekeepv1.ListSecretsRequest]) (*connect.Response[nodekeepv1.ListSecretsResponse], error) {
	paths, err := s.Platform.Vault.List(ctx)
	if err != nil {
		return nil, say(err)
	}
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListSecretsResponse{}
	for _, path := range paths {
		values, _, err := s.Platform.Vault.Read(ctx, path, 0)
		if errors.Is(err, vault.ErrNotFound) {
			continue // deleted
		}
		if err != nil {
			return nil, say(err)
		}
		info, err := s.Platform.Vault.Info(ctx, path)
		if err != nil {
			return nil, say(err)
		}
		response.Secrets = append(response.Secrets, describeSecrets(path, values, info, owners[path], containers)...)
	}
	return connect.NewResponse(response), nil
}

func describeSecrets(path string, values map[string]string, info vault.Info, of owner, containers []docker.Container) []*nodekeepv1.Secret {
	var list []*nodekeepv1.Secret
	for _, name := range slices.Sorted(maps.Keys(values)) {
		secret := &nodekeepv1.Secret{Path: path, Name: name, Owner: cmp.Or(of.title, titleOf(vault.Name(path))), Editable: true}
		if len(info.Versions) > 0 {
			secret.ChangeTime = timestamppb.New(info.Versions[0].Created)
		}
		if strings.HasPrefix(path, vault.ScopePlatform) {
			secret.Editable = false
			for _, known := range platformSecrets {
				if known.path == path && known.name == name {
					secret.Description, secret.Editable = known.title, known.editable
				}
			}
			list = append(list, secret)
			continue
		}
		for _, container := range containers {
			if of.app == nil || container.Stack != vault.Name(path) {
				continue
			}
			if hash, ok := container.Secrets[name]; ok {
				secret.Containers = append(secret.Containers, container.Name)
				if hash != apps.Hash(values[name]) {
					secret.OutdatedContainers = append(secret.OutdatedContainers, container.Name)
				}
			}
		}
		list = append(list, secret)
	}
	return list
}

func (s *service) GetSecret(ctx context.Context, req *connect.Request[nodekeepv1.GetSecretRequest]) (*connect.Response[nodekeepv1.GetSecretResponse], error) {
	path, name := req.Msg.GetPath(), req.Msg.GetName()
	info, err := s.Platform.Vault.Info(ctx, path)
	if err != nil {
		return nil, say(err)
	}
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetSecretResponse{}
	newer := ""
	for _, version := range info.Versions {
		if version.Deleted {
			continue
		}
		values, _, err := s.Platform.Vault.Read(ctx, path, version.Number)
		if err != nil {
			return nil, say(err)
		}
		value, ok := values[name]
		if response.Secret == nil {
			if !ok {
				return nil, change.Refusal("There is no such secret.")
			}
			for _, secret := range describeSecrets(path, values, info, owners[path], containers) {
				if secret.GetName() == name {
					response.Secret = secret
				}
			}
		}
		if !ok {
			break
		}
		// Of versions with the same value, the oldest one tells when it was saved.
		if entry := (&nodekeepv1.SecretVersion{Version: int32(version.Number), CreateTime: timestamppb.New(version.Created)}); value == newer && len(response.Versions) > 0 { //nolint:gosec // At most a few.
			response.Versions[len(response.Versions)-1] = entry
		} else {
			response.Versions, newer = append(response.Versions, entry), value
		}
	}
	if response.Secret == nil {
		return nil, change.Refusal("There is no such secret.")
	}
	response.Secret.ChangeTime = response.Versions[0].GetCreateTime()
	return connect.NewResponse(response), nil
}

func (s *service) registerSecrets() {
	s.Changes.Handle("set_secrets", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetSetSecrets()
		if len(request.GetValues()) == 0 {
			return nil, change.Refusal("Enter a value.")
		}
		var names []string
		for _, value := range request.GetValues() {
			names = append(names, value.GetName())
		}
		return s.planSecrets(ctx, request.GetPath(), "Save "+strings.Join(names, ", "), func(values map[string]string) error {
			return addValues(values, request.GetValues())
		})
	})
	s.Changes.Handle("remove_secret", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetRemoveSecret()
		return s.planSecrets(ctx, request.GetPath(), "Remove "+request.GetName(), func(values map[string]string) error {
			delete(values, request.GetName())
			return nil
		})
	})
	s.Changes.Handle("restore_secret", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetRestoreSecret()
		title := cmp.Or(request.GetName(), "the secrets")
		return s.planSecrets(ctx, request.GetPath(), "Go back to an older value of "+title, func(values map[string]string) error {
			old, _, err := s.Platform.Vault.Read(ctx, request.GetPath(), int(request.GetVersion()))
			if errors.Is(err, vault.ErrNotFound) && request.GetVersion() == 0 {
				old, err = nil, nil
			}
			if err != nil {
				return say(err)
			}
			if name := request.GetName(); name != "" {
				if _, ok := old[name]; !ok {
					return change.Refusal("That version has no such value.")
				}
				values[name] = old[name]
				return nil
			}
			clear(values)
			maps.Copy(values, old)
			return nil
		})
	})
	s.Changes.Handle("show_secret", s.planShowSecret)
	s.Changes.Handle("set_secret_access", s.planSecretAccess)
	s.Changes.Handle("show_recovery_key", func(context.Context, store.User, *nodekeepv1.Change) (*change.Plan, error) {
		return &change.Plan{Title: "Show the recovery key", Summary: "The recovery key was shown once.", Steps: []change.Step{{Title: "Read the key", Do: func(_ context.Context, run *change.Run) error {
			key, err := s.Platform.RecoveryKey()
			if err == nil {
				run.SetResult(change.Result{Label: "Recovery key", Value: key, Hint: "Keep it away from this node, for example in a password manager or on paper. It opens your backups on a new one."})
			}
			return err
		}}}}, nil
	})
}

// planSecrets plans new values for an app or a service, which edit makes of the current
// ones, and starts the containers again that use them.
func (s *service) planSecrets(ctx context.Context, path, title string, edit func(map[string]string) error) (*change.Plan, error) {
	before, version, err := s.Platform.Vault.Read(ctx, path, 0)
	if err != nil && !errors.Is(err, vault.ErrNotFound) {
		return nil, say(err)
	}
	after := maps.Clone(before)
	if after == nil {
		after = map[string]string{}
	}
	if err := edit(after); err != nil {
		return nil, err
	}
	var changed []string
	for name := range after {
		if value, ok := before[name]; !ok || value != after[name] {
			changed = append(changed, name)
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			changed = append(changed, name)
		}
	}
	slices.Sort(changed)
	if len(changed) == 0 {
		return nil, change.Refusal("Nothing would change.")
	}
	undo := &nodekeepv1.RestoreSecret{Path: path, Version: int32(version)} //nolint:gosec // At most a few.
	plan := &change.Plan{
		Locks: []string{"secret/" + path}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_WORKLOADS},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreSecret{RestoreSecret: undo}},
		Summary: "The value is in use.",
	}
	save := change.Step{Title: "Save it in OpenBao", Do: func(ctx context.Context, _ *change.Run) error {
		return s.writeSecrets(ctx, path, after)
	}, Undo: func(ctx context.Context, _ *change.Run) error { return s.writeSecrets(ctx, path, before) }}

	name := vault.Name(path)
	if strings.HasPrefix(path, vault.ScopePlatform+"/") {
		if err := s.addPlatformSecret(plan, path, changed); err != nil {
			return nil, err
		}
		plan.Title = title
		plan.Steps = append([]change.Step{save}, plan.Steps...)
		return plan, nil
	}
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	plan.Title = title + " of " + app.Title
	plan.Locks = append(plan.Locks, workloadLock(name))
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return nil, say(err)
	}
	if missing := apps.Missing(file, after); len(missing) > 0 {
		return nil, change.Refusef("%s needs %s. Remove it from the Compose file first.", app.Title, strings.Join(missing, ", "))
	}
	plan.Steps = append(plan.Steps, save)
	used := false
	for _, service := range file.Services() {
		names, all := file.Uses(service)
		used = used || all || slices.ContainsFunc(changed, func(name string) bool { return slices.Contains(names, name) })
	}
	if !used {
		plan.Summary = "It is saved in OpenBao."
		if len(app.Direct) == 0 {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s does not use it yet. Write ${%s} in its Compose file.", app.Title, changed[0]))
		}
		return plan, nil
	}
	steps, err := s.databaseSteps(ctx, plan, name, file, before, after)
	if err != nil {
		return nil, err
	}
	plan.Steps = append(plan.Steps, steps...)
	plan.Steps = append(plan.Steps, s.appStep("Start "+app.Title+" again, and test it", name, app, nil))
	// Whatever fails, the containers have to run with the old values again.
	plan.Steps[0].Undo = func(ctx context.Context, run *change.Run) error {
		if err := s.writeSecrets(ctx, path, before); err != nil {
			return err
		}
		return s.Apps.Deploy(ctx, name, app, run.Log)
	}
	plan.Downtime = app.Title + " is not reachable for a few seconds."
	return plan, nil
}

// addPlatformSecret adds the steps that bring a secret of the platform into effect.
func (s *service) addPlatformSecret(plan *change.Plan, path string, changed []string) error {
	for _, name := range changed {
		if !slices.ContainsFunc(platformSecrets, func(known platformSecret) bool {
			return known.path == path && known.name == name && known.editable
		}) {
			return change.Refusal("Only Nodekeep itself can change this secret.")
		}
	}
	if path == vault.Service(platform.Traefik) {
		plan.Locks = append(plan.Locks, workloadLock(platform.Traefik))
		plan.Downtime = "All apps lose their connection for a few seconds."
		plan.Steps = append(plan.Steps, change.Step{Title: "Start Traefik again", Do: afterPageLoad(func(ctx context.Context, run *change.Run) error {
			return s.Platform.Deploy(ctx, platform.Traefik, run.Log)
		})})
	}
	return nil
}

// databaseSteps change the password inside a PostgreSQL database, which reads its variable
// only once: when it is new.
func (s *service) databaseSteps(ctx context.Context, plan *change.Plan, app string, file *apps.File, before, after map[string]string) ([]change.Step, error) {
	_, definition, err := s.Apps.Define(ctx, app, file.String(), after)
	if err != nil {
		return nil, say(err)
	}
	_, old, err := s.Apps.Define(ctx, app, file.String(), before)
	if err != nil {
		return nil, say(err)
	}
	var steps []change.Step
	for i, service := range definition.Services {
		was := old.Services[i]
		for _, name := range []string{"MYSQL_PASSWORD", "MYSQL_ROOT_PASSWORD", "MARIADB_PASSWORD", "MARIADB_ROOT_PASSWORD", "MONGO_INITDB_ROOT_PASSWORD"} {
			if service.Variable(name) != was.Variable(name) && was.Variable(name) != "" {
				plan.Warnings = append(plan.Warnings, service.Container+" keeps its old password, because this database reads the variable only once. Change the password in the database too.")
			}
		}
		password, previous := service.Variable("POSTGRES_PASSWORD"), was.Variable("POSTGRES_PASSWORD")
		if password == previous || previous == "" {
			continue
		}
		user := cmp.Or(service.Variable("POSTGRES_USER"), "postgres")
		database := cmp.Or(service.Variable("POSTGRES_DB"), user)
		set := func(password string) func(context.Context, *change.Run) error {
			return func(ctx context.Context, _ *change.Run) error {
				return s.setPostgresPassword(ctx, service.Container, user, database, password)
			}
		}
		steps = append(steps, change.Step{Title: "Change the password in " + service.Container, Do: set(password), Undo: set(previous)})
	}
	return steps, nil
}

// setPostgresPassword runs inside the container, where the database asks for no password.
// The password travels through the standard input, so that no list of processes shows it.
func (s *service) setPostgresPassword(ctx context.Context, container, user, database, password string) error {
	quoted := "'" + strings.ReplaceAll(password, "'", "''") + "'"
	statement := `ALTER USER "` + strings.ReplaceAll(user, `"`, `""`) + `" PASSWORD ` + quoted + ";\n"
	_, err := s.Platform.Runner.Output(ctx, command.Command{
		Args:    []string{"docker", "exec", "--interactive", container, "psql", "--quiet", "--no-psqlrc", "--set", "ON_ERROR_STOP=1", "--username", user, "--dbname", database},
		Stdin:   "SET standard_conforming_strings = on;\n" + statement,
		Secrets: []string{password},
	})
	return err
}

func (s *service) planShowSecret(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	path, name := c.GetShowSecret().GetPath(), c.GetShowSecret().GetName()
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	title := cmp.Or(owners[path].title, vault.Name(path))
	return &change.Plan{Title: "Show " + name + " of " + title, Summary: "The value was shown once.", Steps: []change.Step{{Title: "Read the value", Do: func(ctx context.Context, run *change.Run) error {
		values, _, err := s.Platform.Vault.Read(ctx, path, 0)
		if err != nil {
			return err
		}
		value, ok := values[name]
		if !ok {
			return vault.ErrNotFound
		}
		run.SetResult(change.Result{Label: name, Value: value, Hint: "It disappears after 15 minutes."})
		return nil
	}}}}, nil
}
