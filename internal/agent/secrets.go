package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// platformSecret describes a secret that Nodekeep itself needs.
type platformSecret struct {
	path, name, title string
	editable          bool
	// container gets the secret, if that is not Nodekeep itself.
	container string
	// check says whether a new value works. It may be nil.
	check func(ctx context.Context, s *service, value string) error
	// restart is the service that reads the secret when it starts, or empty.
	restart string
	// without says what is not possible any more after its removal.
	without string
}

var platformSecrets = []platformSecret{
	{path: vault.Service(platform.Traefik), name: platform.DNSToken, title: "Token of the DNS provider, for the certificate", editable: true,
		without: "Without it, Traefik cannot renew the certificate.", restart: platform.Traefik, container: platform.Traefik},
	{path: vault.Service(apps.GitHub), name: apps.RepositoriesToken, title: "Access to private repositories on GitHub", editable: true,
		without: "Without it, Nodekeep can only read what is public.", check: checkGitHub},
	{path: vault.Service(apps.GitHub), name: apps.PackagesToken, title: "Access to private images on GitHub", editable: true,
		without: "Without it, Nodekeep cannot download private images any more.", check: checkGitHub},
	{path: vault.Service(messages.Name), name: messages.PushToken, title: "Access to the service for push messages"},
	{path: vault.Service(messages.Name), name: messages.EmailPassword, title: "Password for the mail server"},
	{path: vault.Service(platform.PocketID), name: platform.PocketIDEncryption, title: "Encrypts the data of Pocket ID", container: platform.PocketID},
	{path: vault.Service(platform.PocketID), name: platform.PocketIDAccess, title: "Access of Nodekeep to Pocket ID"},
}

func checkGitHub(ctx context.Context, s *service, token string) error {
	if err := s.Apps.GitHub.Check(ctx, token); err != nil {
		return fault.Newf("%w", err) // It is about the new token, and not about the access that Nodekeep has.
	}
	return nil
}

// findPlatformSecret returns nil for a secret that Nodekeep does not know.
func findPlatformSecret(path, name string) *platformSecret {
	i := slices.IndexFunc(platformSecrets, func(known platformSecret) bool { return known.path == path && known.name == name })
	if i < 0 {
		return nil
	}
	return &platformSecrets[i]
}

// addValues puts the values of a request into values.
func addValues(values map[string]string, wanted []*nodekeepv1.SecretValue) error {
	for _, item := range wanted {
		name := item.GetName()
		switch {
		case !compose.ValidVariable(name):
			return fault.Newf("%q is not a name for a secret. Use letters, digits, and _, and do not start with COMPOSE_.", name)
		case item.GetValue() == "" && platform.ForSignOn(name):
			return fault.Newf("Enter a value for %s, or use the single sign-on of Nodekeep. A random value does not work.", name)
		}
		values[name] = cmp.Or(item.GetValue(), platform.RandomSecret())
	}
	return nil
}

// owner is what a secret belongs to.
type owner struct {
	title string
	app   *apps.App // nil for the platform
	// managed are the secrets that only Nodekeep changes, and what they are.
	managed map[string]string
}

// signOnTitles say what the secrets of a single sign-on are.
var signOnTitles = map[string]string{
	platform.SignOnIssuer: "Where the app sends people to sign in",
	platform.SignOnClient: "The name under which Pocket ID knows the app",
	platform.SignOnSecret: "The secret of its single sign-on",
}

// managedSecrets returns the secrets of an app that only Nodekeep changes, and what they are.
func managedSecrets(signOn, email bool) map[string]string {
	managed := map[string]string{}
	if signOn {
		maps.Copy(managed, signOnTitles)
	}
	if email {
		managed[platform.EmailPassword] = "With it, the app hands its emails to Nodekeep"
	}
	return managed
}

// managedAt is managedSecrets for a path.
func (s *service) managedAt(ctx context.Context, path string) (map[string]string, error) {
	name := vault.Name(path)
	if path != vault.App(name) {
		return nil, nil
	}
	signOn, _, err := s.Platform.SignOn(ctx, name)
	if err != nil {
		return nil, err
	}
	email, _, err := s.Platform.Email(ctx, name)
	return managedSecrets(signOn != nil, email != nil), err
}

func (s *service) secretOwners(ctx context.Context) (map[string]owner, error) {
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	owners := map[string]owner{vault.Service(apps.GitHub): {title: "GitHub"}}
	for _, service := range platform.Services {
		owners[vault.Service(service.Name)] = owner{title: service.Title}
	}
	signOns, err := s.Platform.SignOns(ctx)
	if err != nil {
		return nil, err
	}
	emails, err := s.Platform.Emails(ctx)
	if err != nil {
		return nil, err
	}
	for name, app := range all {
		_, signOn := signOns[name]
		_, email := emails[name]
		owners[vault.App(name)] = owner{title: app.Title, app: &app, managed: managedSecrets(signOn, email)}
	}
	return owners, nil
}

func (s *service) ListSecrets(ctx context.Context, _ *connect.Request[nodekeepv1.ListSecretsRequest]) (*connect.Response[nodekeepv1.ListSecretsResponse], error) {
	paths, err := s.Platform.Vault.List(ctx)
	if err != nil {
		return nil, err
	}
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	reads, err := s.secretReads(ctx, now.Add(-7*24*time.Hour))
	if err != nil {
		return nil, err
	}
	playbooks, err := s.playbooksReading(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListSecretsResponse{}
	if reads.known {
		refused := int32(reads.refused) //nolint:gosec // The log has an end.
		response.RefusedReads = &refused
	}
	for _, path := range paths {
		values, err := s.Platform.Vault.Read(ctx, path, 0)
		if errors.Is(err, vault.ErrNotFound) {
			continue // deleted
		}
		if err != nil {
			return nil, err
		}
		response.Secrets = append(response.Secrets, describeSecrets(path, values, owners[path], containers, reads, playbooks)...)
	}
	for path, owner := range owners {
		if owner.app != nil {
			response.Owners = append(response.Owners, &nodekeepv1.SecretOwner{Path: path, Title: owner.title})
		}
	}
	// A run has removed an app that did not start, and it may need a value for the next try.
	for name := range s.Changes.Missed() {
		if _, ok := owners[vault.App(name)]; !ok {
			response.Owners = append(response.Owners, &nodekeepv1.SecretOwner{Path: vault.App(name), Title: titleOf(name)})
		}
	}
	slices.SortFunc(response.GetOwners(), func(a, b *nodekeepv1.SecretOwner) int { return cmp.Compare(a.GetTitle(), b.GetTitle()) })
	for _, known := range platformSecrets {
		if known.editable && known.path != vault.Service(apps.GitHub) { // The settings connect GitHub.
			response.Owners = append(response.Owners, &nodekeepv1.SecretOwner{Path: known.path, Title: owners[known.path].title, Only: known.name})
		}
	}
	return connect.NewResponse(response), nil
}

// playbooksReading returns the names of the playbooks that name a secret in their file, by its path and name.
func (s *service) playbooksReading(ctx context.Context) (map[string][]string, error) {
	documents, err := s.Store.Documents(ctx, kindPlaybook)
	if err != nil {
		return nil, err
	}
	found := map[string][]string{}
	for _, document := range documents {
		file, err := store.Decode[playbookFile](document)
		if err != nil {
			return nil, err
		}
		for _, secret := range file.reads() {
			found[secret] = append(found[secret], document.Name)
		}
	}
	return found, nil
}

func describeSecrets(path string, values vault.Values, of owner, containers []docker.Container, reads secretReads, playbooks map[string][]string) []*nodekeepv1.Secret {
	var list []*nodekeepv1.Secret
	for _, name := range slices.Sorted(maps.Keys(values.Data)) {
		secret := &nodekeepv1.Secret{Path: path, Name: name, Owner: cmp.Or(of.title, titleOf(vault.Name(path))), Editable: true, ChangeTime: timestamppb.New(values.Version.Created), Playbooks: playbooks[path+"/"+name]}
		last := newer(reads.asked[path], reads.shown[path+"/"+name])
		if strings.HasPrefix(path, vault.ScopePlatform) {
			secret.Editable = false
			if known := findPlatformSecret(path, name); known != nil {
				secret.Description, secret.Editable = known.title, known.editable
				if known.container != "" {
					secret.Containers = []string{known.container}
				}
				for _, container := range containers {
					if container.Name == known.container {
						last = newer(last, secretRead{container.Created, secret.Owner})
					}
				}
			}
			last.addTo(secret)
			list = append(list, secret)
			continue
		}
		if title, managed := of.managed[name]; managed {
			secret.Description, secret.Editable = title, false
		}
		for _, container := range containers {
			if of.app == nil || container.Stack != vault.Name(path) {
				continue
			}
			if hash, ok := container.Secrets[name]; ok {
				secret.Containers = append(secret.Containers, container.Name)
				last = newer(last, secretRead{container.Created, secret.Owner})
				if hash != apps.Hash(values.Data[name]) {
					secret.OutdatedContainers = append(secret.OutdatedContainers, container.Name)
				}
			}
		}
		last.addTo(secret)
		list = append(list, secret)
	}
	return list
}

func (s *service) GetSecret(ctx context.Context, req *connect.Request[nodekeepv1.GetSecretRequest]) (*connect.Response[nodekeepv1.GetSecretResponse], error) {
	path, name := req.Msg.GetPath(), req.Msg.GetName()
	if vault.Hidden(path) {
		return nil, vault.ErrNotFound
	}
	versions, err := s.Platform.Vault.Versions(ctx, path)
	if err != nil {
		return nil, err
	}
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	reads, err := s.secretReads(ctx, now.Add(-30*24*time.Hour))
	if err != nil {
		return nil, err
	}
	saved, err := store.OptionalFact[[]savedVersion](ctx, s.Store, factSaved, path)
	if err != nil {
		return nil, err
	}
	playbooks, err := s.playbooksReading(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetSecretResponse{Reads: int32(reads.count[path]), RefusedReads: int32(reads.refusedAt[path])} //nolint:gosec // The log has an end.
	if !reads.start.IsZero() {
		response.ReadStartTime = timestamppb.New(reads.start)
	}
	if path == vault.App(vault.Name(path)) {
		access, _, err := store.Optional[platform.Access](ctx, s.Store, platform.KindAccess, vault.Name(path))
		if err != nil {
			return nil, err
		}
		response.Asks = len(access.Services) > 0
	}
	newest := ""
	for _, version := range versions {
		if version.Deleted {
			continue
		}
		values, err := s.Platform.Vault.Read(ctx, path, version.Number)
		if err != nil {
			return nil, err
		}
		value, ok := values.Data[name]
		if response.Secret == nil {
			if !ok {
				return nil, fault.Missing("There is no such secret.")
			}
			for _, secret := range describeSecrets(path, values, owners[path], containers, reads, playbooks) {
				if secret.GetName() == name {
					response.Secret = secret
				}
			}
		}
		if !ok {
			break
		}
		// Of versions with the same value, the oldest one tells when it was saved.
		if entry := (&nodekeepv1.SecretVersion{Version: int32(version.Number), CreateTime: timestamppb.New(version.Created), Actor: authorOf(version, saved)}); value == newest && len(response.Versions) > 0 { //nolint:gosec // At most a few.
			response.Versions[len(response.Versions)-1] = entry
		} else {
			response.Versions, newest = append(response.Versions, entry), value
		}
	}
	if response.Secret == nil {
		return nil, fault.Missing("There is no such secret.")
	}
	response.Secret.ChangeTime = response.Versions[0].GetCreateTime()
	if app := owners[path].app; app != nil {
		file, err := apps.Parse(app.Compose)
		if err != nil {
			return nil, err
		}
		for _, container := range containers {
			if container.Stack == vault.Name(path) && slices.Contains(response.Secret.GetContainers(), container.Name) {
				variables := file.VariablesFrom(container.Service, name)
				response.Uses = append(response.Uses, &nodekeepv1.SecretUse{Container: container.Name, Variables: variables, SetsPassword: apps.SetsPassword(container.Image, variables)})
			}
		}
	}
	return connect.NewResponse(response), nil
}

// factSaved has the versions of the secrets at a path that Nodekeep has saved for somebody.
const factSaved = "saved-secrets"

type savedVersion struct {
	Number  int
	Created time.Time
	Actor   string
}

// saveSecrets makes values the newest version at a path, and notes for whom. An app that may write its
// own secrets can do so at any time, also during a run, and nobody else must stand for that.
func (s *service) saveSecrets(ctx context.Context, path string, values map[string]string, run *change.Run) error {
	version, err := s.Platform.Vault.Save(ctx, path, values)
	if err != nil || version.Number == 0 {
		return err
	}
	saved, err := store.OptionalFact[[]savedVersion](ctx, s.Store, factSaved, path)
	if err == nil {
		saved = append(saved, savedVersion{version.Number, version.Created, run.State().Actor})
		err = s.Store.SaveFact(ctx, factSaved, path, saved[max(0, len(saved)-vault.MaxVersions):])
	}
	if err != nil { // The secret is there, and only its page knows less.
		slog.Error("cannot store who has saved a secret", "path", path, "error", err)
	}
	return nil
}

// authorOf returns for whom Nodekeep has saved a version, or nothing if it has not. Somebody can have
// removed all secrets at the path in the meantime, and the numbers then begin again.
func authorOf(version vault.Version, saved []savedVersion) string {
	for _, item := range saved {
		if item.Number == version.Number && item.Created.Equal(version.Created) {
			return item.Actor
		}
	}
	return ""
}

func (s *service) registerSecrets() {
	s.Changes.Handle("set_secrets", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetSetSecrets()
		if len(request.GetValues()) == 0 {
			return nil, fault.New("Enter a value.")
		}
		var names []string
		for _, value := range request.GetValues() {
			names = append(names, value.GetName())
		}
		return s.planSecrets(ctx, request.GetPath(), "Save "+strings.Join(names, ", "), request.GetLater(), func(values map[string]string) error {
			return addValues(values, request.GetValues())
		})
	})
	s.Changes.Handle("remove_secret", s.planRemoveSecret)
	s.Changes.Handle("restore_secret", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		request := c.GetRestoreSecret()
		title := cmp.Or(request.GetName(), "the secrets")
		var differences []*nodekeepv1.Difference
		plan, err := s.planSecrets(ctx, request.GetPath(), "Go back to an older value of "+title, request.GetLater(), func(values map[string]string) error {
			old := map[string]string{} // of version zero, before there were any
			if version := int(request.GetVersion()); version > 0 {
				values, err := s.Platform.Vault.Read(ctx, request.GetPath(), version)
				if errors.Is(err, vault.ErrNotFound) {
					return fault.New("OpenBao does not have this version any more. It keeps the last 20, and deletes those with a secret that was removed for good.")
				}
				if err != nil {
					return err
				}
				old = values.Data
			}
			if name := request.GetName(); name != "" {
				if _, ok := old[name]; !ok {
					return fault.New("That version has no such value.")
				}
				values[name] = old[name]
				return nil
			}
			managed, err := s.managedAt(ctx, request.GetPath())
			if err != nil {
				return err
			}
			delete(old, platform.EmailPassword) // It is of no use after somebody has turned off the emails.
			for name := range managed {         // The older ones would not fit what Nodekeep and Pocket ID know.
				if value, ok := values[name]; ok {
					old[name] = value
				}
			}
			differences = olderSecrets(values, old)
			clear(values)
			maps.Copy(values, old)
			return nil
		})
		if err != nil {
			return nil, err
		}
		plan.Differences = differences
		return plan, nil
	})
	s.Changes.Handle("show_secret", s.planShowSecret)
	s.Changes.Handle("set_secret_access", s.planSecretAccess)
	s.Changes.Handle("renew_access", s.planRenewAccess)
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

// olderSecrets names the values that change if all go back to old ones. The title of such a
// change does not tell which others somebody has saved since then.
func olderSecrets(now, old map[string]string) []*nodekeepv1.Difference {
	all := maps.Clone(old)
	if all == nil {
		all = map[string]string{}
	}
	maps.Copy(all, now)
	var changed []*nodekeepv1.Difference
	for _, name := range slices.Sorted(maps.Keys(all)) {
		value, exists := now[name]
		before, existed := old[name]
		if exists && existed && value == before {
			continue
		}
		item := &nodekeepv1.Difference{Label: name, Before: "The value of today", After: "The older value"}
		if !exists {
			item.Before = ""
		}
		if !existed {
			item.After = "Removed"
		}
		changed = append(changed, item)
	}
	return changed
}

// planSecrets plans new values for an app or a service, which edit makes of the current
// ones, and starts the containers again that use them. With later, those of an app keep the
// values that they have until they start the next time.
func (s *service) planSecrets(ctx context.Context, path, title string, later bool, edit func(map[string]string) error) (*change.Plan, error) {
	if vault.Hidden(path) {
		return nil, vault.ErrNotFound
	}
	current, err := s.Platform.Vault.Read(ctx, path, 0)
	if err != nil && !errors.Is(err, vault.ErrNotFound) {
		return nil, err
	}
	before := current.Data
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
		return nil, change.ErrNothing
	}
	managed, err := s.managedAt(ctx, path)
	if err != nil {
		return nil, err
	}
	for _, name := range changed {
		if _, ok := managed[name]; !ok {
			continue
		}
		if name == platform.EmailPassword {
			return nil, fault.Newf("%s belongs to the emails of the app, and only Nodekeep changes it.", name)
		}
		return nil, fault.Newf("%s belongs to the single sign-on, and only Nodekeep changes it.", name)
	}
	undo := &nodekeepv1.RestoreSecret{Path: path, Version: int32(current.Version.Number)} //nolint:gosec // At most a few.
	plan := &change.Plan{
		Locks: []string{"secret/" + path}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_WORKLOADS},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreSecret{RestoreSecret: undo}},
		Summary: "The value is in use.",
	}
	save := change.Step{Title: "Save it in OpenBao", Do: func(ctx context.Context, run *change.Run) error {
		return s.saveSecrets(ctx, path, after, run)
	}, Undo: func(ctx context.Context, run *change.Run) error { return s.saveSecrets(ctx, path, before, run) }}

	plan.Steps = append(plan.Steps, save)
	name := vault.Name(path)
	if strings.HasPrefix(path, vault.ScopePlatform+"/") {
		if err := s.usePlatformSecrets(ctx, plan, path, changed, after); err != nil {
			return nil, err
		}
		owners, err := s.secretOwners(ctx)
		if err != nil {
			return nil, err
		}
		plan.Title = title + " of " + owners[path].title
		plan.Expect(func(ctx context.Context) error { return s.sameSecrets(ctx, path, before) })
		return plan, nil
	}
	missed := !slices.ContainsFunc(changed, func(variable string) bool { return !slices.Contains(s.Changes.Missed()[name], variable) })
	if _, _, err := s.Apps.Load(ctx, name); errors.Is(err, store.ErrNotFound) && (current.Version.Number > 0 || missed) {
		// The app is gone, and its secrets have stayed. Or it did not start, so that a run has removed
		// it, and somebody adds what it has missed before the next try.
		plan.Title, plan.Summary = title+" of "+titleOf(name), "OpenBao has the change."
		plan.Expect(func(ctx context.Context) error { return s.sameSecrets(ctx, path, before) })
		return plan, nil
	}
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	unchanged := func(ctx context.Context) error {
		return errors.Join(s.sameApp(ctx, name, version), s.sameSecrets(ctx, path, before))
	}
	plan.Title = title + " of " + app.Title
	plan.Locks = append(plan.Locks, workloadLock(name))
	file, err := fileWith(app, after)
	if err != nil {
		return nil, err
	}
	if !file.UsesAny(changed, file.Services()...) {
		if _, ok := after[changed[0]]; !ok {
			plan.Summary = "It is gone."
			plan.Expect(unchanged)
			return plan, nil
		}
		plan.Summary = "It is saved in OpenBao."
		access, err := s.Platform.Access(ctx, name)
		if err != nil {
			return nil, err
		}
		if missed {
			plan.Summary = "It is saved in OpenBao. " + app.Title + " gets it when you try the change again."
		} else if len(access.Services) == 0 {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s does not use it yet. Write ${%s} in its Compose file.", app.Title, changed[0]))
		}
		plan.Expect(unchanged)
		return plan, nil
	}
	steps, databases, err := s.databaseSteps(ctx, plan, name, file, before, after)
	if err != nil {
		return nil, err
	}
	// Somebody can have changed the password of a database since then. An undo cannot ask again, so it
	// then does what the password needs.
	if later && (len(databases) == 0 || !change.IsUndo(ctx)) {
		if len(databases) > 0 {
			return nil, fault.Newf("%s gets the new password at once, so %s has to start again now.", text.List(databases), app.Title)
		}
		undo.Later = true
		plan.Summary = app.Title + " gets it when it starts again."
		plan.Expect(unchanged)
		return plan, nil
	}
	plan.Steps = append(plan.Steps, steps...)
	plan.Steps = append(plan.Steps, s.appStep("Start "+app.Title+" again, and test it", name, app, nil))
	// Whatever fails, the containers have to run with the old values again.
	plan.Steps[0].Undo = func(ctx context.Context, run *change.Run) error {
		if err := s.saveSecrets(ctx, path, before, run); err != nil {
			return err
		}
		return s.Apps.Deploy(ctx, name, app, run.Log)
	}
	plan.Whole = true
	guardAll(plan.Steps, s.repairer(name).guard(func(repair *nodekeepv1.RepairWorkload) {
		repair.Secrets, repair.Databases = &undo.Version, databases
	}))
	plan.Expect(unchanged)
	plan.Downtime = app.Title + " is not reachable for a few seconds."
	return plan, nil
}

// usePlatformSecrets adds what brings changed secrets of the platform into effect.
func (s *service) usePlatformSecrets(ctx context.Context, plan *change.Plan, path string, changed []string, values map[string]string) error {
	for _, name := range changed {
		known := findPlatformSecret(path, name)
		if known == nil || !known.editable {
			return fault.New("Only Nodekeep itself can change this secret.")
		}
		value, ok := values[name]
		if !ok {
			plan.Warnings = append(plan.Warnings, known.without)
		} else if known.check != nil {
			if err := known.check(ctx, s, value); err != nil {
				return err
			}
		}
		service, ok := platform.Find(known.restart)
		if !ok {
			continue
		}
		plan.Locks = append(plan.Locks, workloadLock(service.Name))
		start := func(ctx context.Context, run *change.Run) error { return s.Platform.Deploy(ctx, service.Name, run.Log) }
		plan.Steps = append(plan.Steps, change.Step{Title: "Start " + service.Title + " again", Disconnects: service.Front, Do: start, Guard: startsService(service.Name)})
		// Whatever fails, it has to run with the old value again.
		restore := plan.Steps[0].Undo
		plan.Steps[0].Undo = func(ctx context.Context, run *change.Run) error {
			if err := restore(ctx, run); err != nil {
				return err
			}
			return start(ctx, run)
		}
	}
	return nil
}

// databaseSteps change the password inside of the PostgreSQL databases of an app, and names
// their containers.
func (s *service) databaseSteps(ctx context.Context, plan *change.Plan, app string, file *apps.File, before, after map[string]string) (steps []change.Step, databases []string, err error) {
	_, definition, err := s.Apps.Define(ctx, app, file.String(), after)
	if err != nil {
		return nil, nil, err
	}
	_, old, err := s.Apps.Define(ctx, app, file.String(), before)
	if err != nil {
		return nil, nil, err
	}
	for i, service := range definition.Services {
		was := old.Services[i]
		kind := service.Database()
		if kind == nil || !slices.ContainsFunc(kind.Passwords, func(name string) bool {
			return was.Variable(name) != "" && was.Variable(name) != service.Variable(name)
		}) {
			continue
		}
		if kind != apps.Postgres {
			plan.Warnings = append(plan.Warnings, service.Container+" keeps its old password, because this database reads the variable only once. Change the password in the database too.")
			continue
		}
		set := func(service apps.Service) func(context.Context, *change.Run) error {
			return func(ctx context.Context, _ *change.Run) error { return s.setPostgresPassword(ctx, service) }
		}
		steps = append(steps, change.Step{Title: "Change the password in " + service.Container, Do: set(service), Undo: set(was)})
		databases = append(databases, service.Container)
	}
	return steps, databases, nil
}

// setPostgresPassword gives a database the password that its variable has. It runs inside the
// container, where the database asks for no password. The password travels through the standard
// input, so that no list of processes shows it.
func (s *service) setPostgresPassword(ctx context.Context, service apps.Service) error {
	password := service.Variable("POSTGRES_PASSWORD")
	user := cmp.Or(service.Variable("POSTGRES_USER"), "postgres")
	database := cmp.Or(service.Variable("POSTGRES_DB"), user)
	quoted := "'" + strings.ReplaceAll(password, "'", "''") + "'"
	statement := `ALTER USER "` + strings.ReplaceAll(user, `"`, `""`) + `" PASSWORD ` + quoted + ";\n"
	_, err := s.Platform.Runner.Output(ctx, command.Command{
		Args:    []string{"docker", "exec", "--interactive", service.Container, "psql", "--quiet", "--no-psqlrc", "--set", "ON_ERROR_STOP=1", "--username", user, "--dbname", database},
		Stdin:   "SET standard_conforming_strings = on;\n" + statement,
		Secrets: []string{password},
	})
	return err
}

func (s *service) planShowSecret(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	path, name := c.GetShowSecret().GetPath(), c.GetShowSecret().GetName()
	if vault.Hidden(path) {
		return nil, vault.ErrNotFound
	}
	if err := s.mayRead(ctx, path+"/"+name); err != nil {
		return nil, err
	}
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	title := cmp.Or(owners[path].title, titleOf(vault.Name(path)))
	return &change.Plan{Title: "Show " + name + " of " + title, ReadOnly: true, Sensitive: true, Subject: path + "/" + name, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS}, Summary: "The value was shown once.", Steps: []change.Step{{Title: "Read the value", Do: func(ctx context.Context, run *change.Run) error {
		values, err := s.Platform.Vault.Read(ctx, path, 0)
		if err != nil {
			return err
		}
		value, ok := values.Data[name]
		if !ok {
			return vault.ErrNotFound
		}
		run.SetResult(change.Result{Label: name, Value: value, Hint: "It disappears after 15 minutes."})
		return nil
	}}}}, nil
}
