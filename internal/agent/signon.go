package agent

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/templates"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

func (s *service) registerSignOn() {
	s.Changes.Handle("set_sign_on", s.planSetSignOn)
	s.Changes.Handle("remove_sign_on", s.planRemoveSignOn)
	s.Changes.Handle("renew_sign_on", s.planRenewSignOn)
}

// signingApp is an app with all that its single sign-on depends on.
type signingApp struct {
	name     string
	app      apps.App
	version  int
	signOn   *platform.SignOn // nil if it is off
	saved    int              // its version
	values   map[string]string
	access   platform.Access
	routes   []platform.Route
	settings platform.Settings
}

func (s *service) loadSigningApp(ctx context.Context, name string) (*signingApp, error) {
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	a := &signingApp{name: name, app: app, version: version}
	if a.signOn, a.saved, err = s.Platform.SignOn(ctx, name); err != nil {
		return nil, err
	}
	if a.values, err = s.Apps.Values(ctx, name); err != nil {
		return nil, err
	}
	if a.access, err = s.Platform.Access(ctx, name); err != nil {
		return nil, err
	}
	if a.routes, err = s.Platform.RoutesOf(ctx, name); err != nil {
		return nil, err
	}
	a.settings, err = s.Platform.Settings(ctx)
	return a, err
}

// gets reports whether the app gets the variables of its single sign-on when it starts, or
// asks OpenBao for them.
func (a *signingApp) gets() bool {
	if len(a.access.Services) > 0 {
		return true
	}
	file, err := apps.Parse(a.app.Compose)
	return err == nil && file.UsesAny(platform.SignOnNames, file.Services()...)
}

func (a *signingApp) toProto() *nodekeepv1.SignOn {
	if a.signOn == nil {
		return nil
	}
	where := ""
	if template, err := templates.Find(a.app.Template); err == nil && template != nil {
		where = template.Where
	}
	return &nodekeepv1.SignOn{Callbacks: a.signOn.Callbacks, Used: a.gets(), Where: where, Variables: []*nodekeepv1.Setting{
		{Name: platform.SignOnIssuer, Value: a.values[platform.SignOnIssuer]},
		{Name: platform.SignOnClient, Value: a.values[platform.SignOnClient]},
		{Name: platform.SignOnSecret},
	}}
}

// saveSignOn stores the single sign-on of an app, or that it has none, and its secrets.
// refreshStep tells Pocket ID.
func (s *service) saveSignOn(ctx context.Context, user store.User, name string, signOn *platform.SignOn, values map[string]string) error {
	return errors.Join(s.Platform.SaveSignOn(ctx, user.Actor(), name, signOn), s.replaceAppSecrets(ctx, name, values))
}

// signOnStep turns on the single sign-on of an app that has its secrets already.
// refreshStep tells Pocket ID.
func (s *service) signOnStep(user store.User, name string, signOn *platform.SignOn) change.Step {
	return change.Step{Title: "Turn on its single sign-on", Do: func(ctx context.Context, _ *change.Run) error {
		return s.Platform.SaveSignOn(ctx, user.Actor(), name, signOn)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.Platform.SaveSignOn(ctx, user.Actor(), name, nil), s.refreshNetwork(ctx))
	}}
}

// startAgain hands new secrets over to an app. One that asks OpenBao itself does that when
// it starts, so it gets new credentials, with which it has to start.
func (s *service) startAgain(user store.User, a *signingApp) func(context.Context, *change.Run) error {
	if len(a.access.Services) > 0 {
		return s.useAccess(user, a.name, a.app, a.access)
	}
	return func(ctx context.Context, run *change.Run) error { return s.Apps.Deploy(ctx, a.name, a.app, run.Log) }
}

// planSignOn plans another single sign-on of an app, and other secrets.
func (s *service) planSignOn(user store.User, a *signingApp, title string, signOn *platform.SignOn, values map[string]string) *change.Plan {
	restarts := a.gets() && !maps.Equal(values, a.values)
	path := vault.App(a.name)
	plan := &change.Plan{
		Title: title, Locks: []string{networkLock, workloadLock(a.name), "secret/" + path},
		Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_NETWORK},
	}
	plan.Steps = []change.Step{{Title: "Save it, and its secret in OpenBao", Do: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.Platform.SaveSignOn(ctx, user.Actor(), a.name, signOn), s.saveAppSecrets(ctx, a.name, a.values, values))
	}, Undo: func(ctx context.Context, run *change.Run) error {
		err := errors.Join(s.saveSignOn(ctx, user, a.name, a.signOn, a.values), s.refreshNetwork(ctx))
		if restarts {
			err = errors.Join(err, s.startAgain(user, a)(ctx, run))
		}
		return err
	}}, s.refreshStep()}
	if restarts {
		plan.Downtime = a.app.Title + " is not reachable for a few seconds."
		plan.Steps = append(plan.Steps, change.Step{Title: "Start " + a.app.Title + " again, and test it", Do: s.startAgain(user, a)})
		plan.Whole = true
		guardAll(plan.Steps, s.signOnGuard(a))
	}
	plan.Expect(func(ctx context.Context) error {
		return errors.Join(
			s.sameApp(ctx, a.name, a.version), s.sameSecrets(ctx, path, a.values), s.sameSettings(ctx, a.settings),
			s.unchanged(platform.KindSignOn, a.name, a.saved, "The single sign-on of "+a.app.Title)(ctx),
		)
	})
	return plan
}

// signOnGuard is for the steps that change the single sign-on of an app. Its secrets, what Pocket
// ID knows, and what the app has started with must fit each other.
func (s *service) signOnGuard(a *signingApp) func(context.Context) (*nodekeepv1.Change, error) {
	signOn := int32(a.saved) //nolint:gosec // It counts up from one.
	var secrets, access *int32
	guard := s.repairer(a.name).guard(func(repair *nodekeepv1.RepairWorkload) {
		repair.SignOn, repair.Secrets, repair.Access = &signOn, secrets, access
	})
	return func(ctx context.Context) (*nodekeepv1.Change, error) {
		if secrets == nil { // Before the first step, they are those of before.
			version, err := s.secretsVersion(ctx, a.name)
			if err != nil {
				return nil, err
			}
			if len(a.access.Services) > 0 {
				_, saved, err := store.Load[platform.Access](ctx, s.Store, platform.KindAccess, a.name)
				if err != nil {
					return nil, err
				}
				number := int32(saved) //nolint:gosec // It counts up from one.
				access = &number
			}
			secrets = version
		}
		return guard(ctx)
	}
}

func signOnChange(app string, callbacks []string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSignOn{SetSignOn: &nodekeepv1.SetSignOn{App: app, Callbacks: callbacks}}}
}

// describeSignOn says who can sign in to an app with these addresses.
func describeSignOn(routes []platform.Route) string {
	if groups, restricted := platform.SignOnGroups(routes); restricted {
		return strings.Join(groups, ", ")
	}
	return "Everyone who has an account"
}

func (s *service) planSetSignOn(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetSignOn()
	a, err := s.loadSigningApp(ctx, request.GetApp())
	if err != nil {
		return nil, err
	}
	after := platform.SignOn{Callbacks: request.GetCallbacks()}
	if err := after.Check(); err != nil {
		return nil, err
	}
	title := a.app.Title
	if a.signOn != nil {
		if slices.Equal(a.signOn.Callbacks, after.Callbacks) {
			return nil, change.ErrNothing
		}
		plan := s.planSignOn(user, a, "Change the single sign-on of "+title, &after, a.values)
		plan.Differences = differences([3]string{"Callbacks", strings.Join(a.signOn.Callbacks, ", "), strings.Join(after.Callbacks, ", ")})
		plan.Undo, plan.Summary = signOnChange(a.name, a.signOn.Callbacks), "Pocket ID knows where people come back to."
		return plan, nil
	}
	if len(a.routes) == 0 {
		return nil, fault.Newf("%s needs an address first. Add one under Routing.", title)
	}
	values := maps.Clone(a.values)
	maps.Copy(values, platform.SignOnValues(a.settings, a.name, platform.RandomSecret()))
	plan := s.planSignOn(user, a, "Turn on the single sign-on of "+title, &after, values)
	plan.Summary = "People sign in to " + title + " with their account of Nodekeep."
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSignOn{RemoveSignOn: &nodekeepv1.RemoveSignOn{App: a.name}}}
	plan.Differences = differences(
		[3]string{"Callbacks", "", strings.Join(after.Callbacks, ", ")}, [3]string{"Who can sign in", "", describeSignOn(a.routes)},
		[3]string{platform.SignOnIssuer, a.values[platform.SignOnIssuer], values[platform.SignOnIssuer]},
		[3]string{platform.SignOnClient, a.values[platform.SignOnClient], values[platform.SignOnClient]},
		[3]string{platform.SignOnSecret, "", "A random value"},
	)
	if left := platform.WithoutSignOn(a.values); len(left) < len(a.values) {
		// Nobody but the history of OpenBao knows them afterwards.
		plan.Undo = nil
		plan.Warnings = append(plan.Warnings, "New values take the place of those that "+title+" has for another sign-in.")
	}
	plan.Warnings = append(plan.Warnings, leftToApp(a.routes)...)
	if !a.gets() {
		plan.Warnings = append(plan.Warnings, title+" does not use it yet. Write ${"+strings.Join(platform.SignOnNames, "}, ${")+"} in its Compose file, or enter the values in its own settings.")
	}
	plan.Warnings = append(plan.Warnings, signOnWarnings(a.settings, title)...)
	return plan, nil
}

// leftToApp warns of the addresses that Nodekeep does not protect any more as soon as their
// app has a single sign-on.
func leftToApp(routes []platform.Route) []string {
	var warnings []string
	for _, route := range routes {
		if route.AppSignsIn {
			warnings = append(warnings, "Only the app asks for the sign-in at "+route.Host+" then, as it was before.")
		}
	}
	return warnings
}

// signOnWarnings says what an app needs besides the variables.
func signOnWarnings(settings platform.Settings, title string) []string {
	if settings.Certificate.Method != choices.CertificateOwn {
		return nil
	}
	return []string{"Your certificates come from the authority of Nodekeep. " + title + " has to trust it, because it asks " + settings.Issuer() + " who has signed in."}
}

func (s *service) planRemoveSignOn(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	a, err := s.loadSignOn(ctx, c.GetRemoveSignOn().GetApp())
	if err != nil {
		return nil, err
	}
	title := a.app.Title
	values := platform.WithoutSignOn(a.values)
	if _, err := fileWith(a.app, values); err != nil {
		return nil, err
	}
	plan := s.planSignOn(user, a, "Turn off the single sign-on of "+title, nil, values)
	plan.Undo, plan.Summary = signOnChange(a.name, a.signOn.Callbacks), "Pocket ID does not sign people in to "+title+" any more."
	for _, route := range a.routes {
		if route.LeavesSignIn() {
			plan.Warnings = append(plan.Warnings, "Nodekeep asks for the sign-in at "+route.Host+" again.")
		}
	}
	return plan, nil
}

func (s *service) planRenewSignOn(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	a, err := s.loadSignOn(ctx, c.GetRenewSignOn().GetApp())
	if err != nil {
		return nil, err
	}
	values := maps.Clone(a.values)
	values[platform.SignOnSecret] = platform.RandomSecret()
	plan := s.planSignOn(user, a, "Renew the secret of the single sign-on of "+a.app.Title, a.signOn, values)
	plan.Summary = a.app.Title + " has a new secret. Pocket ID does not accept the old one any more."
	if !a.gets() {
		plan.Warnings = append(plan.Warnings, "If you have entered the secret in the settings of "+a.app.Title+", enter the new one there.")
	}
	return plan, nil
}

// loadSignOn is loadSigningApp for an app whose single sign-on is on.
func (s *service) loadSignOn(ctx context.Context, name string) (*signingApp, error) {
	a, err := s.loadSigningApp(ctx, name)
	if err == nil && a.signOn == nil {
		err = fault.Newf("%s has no single sign-on.", a.app.Title)
	}
	return a, err
}

// hasManagedSecrets reports whether an app has secrets that Nodekeep keeps for its single
// sign-on.
func (s *service) hasManagedSecrets(ctx context.Context, path string) (bool, error) {
	name := vault.Name(path)
	if path != vault.App(name) {
		return false, nil
	}
	signOn, _, err := s.Platform.SignOn(ctx, name)
	return signOn != nil, err
}

// fileWith returns the Compose file of an app if it works with these secrets.
func fileWith(app apps.App, values map[string]string) (*apps.File, error) {
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return nil, err
	}
	if missing := apps.Missing(file, values); len(missing) > 0 {
		return nil, fault.Newf("%s needs %s. Remove it from the Compose file first.", app.Title, strings.Join(missing, ", "))
	}
	return file, nil
}

// newIssuerStep starts the apps with a single sign-on again after Pocket ID has got another
// address. One that does not work must not take the whole move back, or keep the others from
// starting. Each of them may take as long as a step that goes back.
//
// If the agent ends while an app starts, this step comes again. The app then has to start also if
// none of its containers runs, so the store has its name meanwhile.
func (s *service) newIssuerStep(user store.User) change.Step {
	const kind = "sign_on_start"
	use := func(ctx context.Context, run *change.Run, app workload, interrupted string) error {
		ctx, cancel := context.WithTimeout(ctx, change.UndoTimeout)
		defer cancel()
		a, err := s.loadSigningApp(ctx, app.name)
		if err != nil || a.signOn == nil {
			return err
		}
		if !a.gets() {
			run.Warn("If you have entered the address of the sign-in in the settings of " + a.app.Title + ", change it there to " + a.settings.Issuer() + ".")
			return nil
		}
		if err := s.incomplete(app.name); err != nil {
			return err
		}
		if app.name != interrupted && len(inState(app.containers, true)) == 0 {
			return nil // It gets the new address when the user starts it.
		}
		if err := s.Store.SaveFact(ctx, kind, "", app.name); err != nil {
			return err
		}
		return s.startAgain(user, a)(ctx, run)
	}
	return change.Step{Title: "Start the apps with a single sign-on again", Do: func(ctx context.Context, run *change.Run) error {
		containers, err := s.Docker.List(ctx)
		if err != nil {
			return err
		}
		all, _, _, err := s.group(ctx, containers)
		if err != nil {
			return err
		}
		interrupted, err := store.OptionalFact[string](ctx, s.Store, kind, "")
		if err != nil {
			return err
		}
		for _, app := range all {
			if err := use(ctx, run, app, interrupted); err != nil {
				run.Warn(app.title + " does not work with the new address of the sign-in. " + text.Sentence(err.Error()))
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.Store.RemoveFact(ctx, kind, "")
	}}
}

// restoredSecrets returns the secrets with which an app comes back from a backup. They have
// to fit what Pocket ID knows today, and not what it knew then. If the single sign-on has to
// come back too, it is returned, and signOnStep turns it on.
func (s *service) restoredSecrets(ctx context.Context, name string, current map[string]string, record backup.Record) (map[string]string, *platform.SignOn, error) {
	today, _, err := s.Platform.SignOn(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	values := maps.Clone(record.Secrets)
	if values == nil {
		values = map[string]string{}
	}
	if today != nil {
		for _, name := range platform.SignOnNames {
			values[name] = current[name]
		}
		return values, nil, nil
	}
	if record.SignOn == nil {
		return values, nil, nil
	}
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	maps.Copy(values, platform.SignOnValues(settings, name, platform.RandomSecret()))
	return values, record.SignOn, nil
}
