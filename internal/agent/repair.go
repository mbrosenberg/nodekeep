package agent

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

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

// longUse is how long an app has to run after an interruption until its data counts as newer
// than that in the backup.
const longUse = 15 * time.Minute

// repairer makes the change that repairs an app if the agent ends during one of the steps that
// share it.
type repairer struct {
	s    *service
	name string
	// looked tells that before has the containers of the app from before the first step.
	looked bool
	before []docker.Container
}

func (s *service) repairer(name string) *repairer { return &repairer{s: s, name: name} }

// containers returns those of the app from before the first step.
func (r *repairer) containers(ctx context.Context) ([]docker.Container, error) {
	if r.looked {
		return r.before, nil
	}
	containers, err := r.s.containersOf(ctx, r.name)
	if err == nil {
		r.looked, r.before = true, containers
	}
	return r.before, err
}

// guard is for a step. fill adds what the repair has to do besides starting the app again with
// Docker Compose. It may be nil.
func (r *repairer) guard(fill func(*nodekeepv1.RepairWorkload)) func(context.Context) (*nodekeepv1.Change, error) {
	return func(ctx context.Context) (*nodekeepv1.Change, error) {
		containers, err := r.containers(ctx)
		if err != nil {
			return nil, err
		}
		repair := &nodekeepv1.RepairWorkload{Workload: r.name, Create: true}
		for _, container := range containers {
			if active(container) { // A backup may have paused it.
				repair.Running = append(repair.Running, container.Name)
			} else {
				repair.Stopped = append(repair.Stopped, container.Name)
			}
		}
		if fill != nil {
			fill(repair)
		}
		return repairChange(repair), nil
	}
}

// guardWithSecrets is guard for steps that change the secrets of the app too. The repair brings back
// those that it had before the first step.
func (r *repairer) guardWithSecrets(fill func(*nodekeepv1.RepairWorkload)) func(context.Context) (*nodekeepv1.Change, error) {
	var secrets *int32
	guard := r.guard(func(repair *nodekeepv1.RepairWorkload) {
		repair.Secrets = secrets
		fill(repair)
	})
	return func(ctx context.Context) (*nodekeepv1.Change, error) {
		if secrets == nil {
			version, err := r.s.secretsVersion(ctx, r.name)
			if err != nil {
				return nil, err
			}
			secrets = version
		}
		return guard(ctx)
	}
}

// guardAll gives all steps of a plan the same guard. The change is complete after the last one.
func guardAll(steps []change.Step, guard func(context.Context) (*nodekeepv1.Change, error)) {
	for i := range steps {
		steps[i].Guard, steps[i].Settles = guard, i == len(steps)-1
	}
}

// saveTitle is the title of the step that adds an app to the list, or changes it there.
const saveTitle = "Save the app"

// guardNew guards the steps that add an app, which may take the place of containers. Up to the
// step that saves it, a repair removes what is there of it, as half says. After that, it
// finishes the rest.
func guardNew(steps []change.Step, name string, half func() *nodekeepv1.RepairWorkload, replaced []docker.Container) {
	saved := false
	for i := range steps {
		if steps[i].Guard != nil { // It comes before the app, and is about something else.
			continue
		}
		finish := saved
		steps[i].Guard = func(context.Context) (*nodekeepv1.Change, error) {
			repair := &nodekeepv1.RepairWorkload{Finish: true}
			if !finish {
				repair = half()
				repair.Added, repair.Running = true, namesOf(inState(replaced, true))
			}
			repair.Workload, repair.Replaced = name, namesOf(replaced)
			return repairChange(repair), nil
		}
		saved = saved || steps[i].Title == saveTitle
		steps[i].Settles = i == len(steps)-1
	}
}

// factStart is the name of the app that a step with several apps is starting. The steps are:
const (
	factStart   = "start"
	startIssuer = "issuer" // for another address of the sign-in
	startNames  = "names"  // for another address that they ask for names
)

// eachStart is for a step that starts several apps one after the other, and that comes again after
// an interruption. do gets the app whose start was interrupted, or nothing. That one has to start
// also if none of its containers runs. do calls begin before it starts an app.
func (s *service) eachStart(ctx context.Context, step string, do func(interrupted string, begin func(app string) error) error) error {
	interrupted, err := store.OptionalFact[string](ctx, s.Store, factStart, step)
	if err != nil {
		return err
	}
	if err := do(interrupted, func(app string) error {
		return errors.Join(s.Store.SaveFact(ctx, factStart, step, app), s.Store.Sync(ctx))
	}); err != nil {
		return err
	}
	return s.Store.RemoveFact(ctx, factStart, step)
}

func repairChange(repair *nodekeepv1.RepairWorkload) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RepairWorkload{RepairWorkload: repair}}
}

// startsService is the guard of a step that starts a service of the platform again.
func startsService(name string) func(context.Context) (*nodekeepv1.Change, error) {
	return func(context.Context) (*nodekeepv1.Change, error) {
		return repairChange(&nodekeepv1.RepairWorkload{Workload: name}), nil
	}
}

// secretsVersion returns the version of the secrets of an app, or zero if it has none.
func (s *service) secretsVersion(ctx context.Context, name string) (*int32, error) {
	current, err := s.Platform.Vault.Read(ctx, vault.App(name), 0)
	if errors.Is(err, vault.ErrNotFound) {
		err = nil
	}
	version := int32(current.Version.Number) //nolint:gosec // It counts up from one.
	return &version, err
}

// containersOf returns the containers of an app or a service.
func (s *service) containersOf(ctx context.Context, name string) ([]docker.Container, error) {
	containers, err := s.Docker.List(ctx)
	return slices.DeleteFunc(containers, func(c docker.Container) bool { return c.Stack != name }), err
}

// owed returns the repair that a workload waits for, or nil. That one comes first without which
// nothing else can change it.
func (s *service) owed(name string) *change.Owed {
	about := func(c *nodekeepv1.Change) bool {
		return c.GetRepairWorkload().GetWorkload() == name || slices.Contains(c.GetMoveData().GetApps(), name)
	}
	return cmp.Or(s.owedAs(func(item change.Owed) bool { return about(item.Change) && item.Holds }), s.owedAs(func(item change.Owed) bool { return about(item.Change) }))
}

func (s *service) owedAs(is func(change.Owed) bool) *change.Owed {
	for _, item := range s.Changes.Owed() {
		if is(item) {
			return &item
		}
	}
	return nil
}

// waits returns an error if a workload must stay as it is until its repair has worked.
func (s *service) waits(name string) error {
	if owed := s.owed(name); owed != nil && owed.Holds {
		return fault.Newf("it has to be repaired first, because “%s” did not finish", owed.Title)
	}
	return nil
}

// incomplete returns an error if some of the data of an app may be missing.
func (s *service) incomplete(name string) error {
	if owed := s.owed(name); owed != nil && owed.Unsafe {
		return fault.Newf("its data may be incomplete, because “%s” did not finish", owed.Title)
	}
	return nil
}

// interruptionToProto returns nothing while the first attempt is still to come.
func interruptionToProto(owed *change.Owed) *nodekeepv1.Interruption {
	if owed == nil || owed.Problem == "" {
		return nil
	}
	return &nodekeepv1.Interruption{RunTitle: owed.Title, Problem: owed.Problem, NextTime: timestamppb.New(owed.Next), Incomplete: owed.Unsafe}
}

func (s *service) registerRepairs() {
	s.Changes.HandleRepair("repair_workload", s.planRepair, func(c *nodekeepv1.Change) change.Scope {
		repair := c.GetRepairWorkload()
		scope := change.Scope{Locks: []string{workloadLock(repair.GetWorkload())}, Unsafe: repair.GetData() != nil || repair.GetAdded()}
		if part := repair.GetData().GetPart(); part != "" {
			scope.Locks = append(scope.Locks, volumeLock(part))
		}
		// Without anything to go back to, the repair only starts it, and others can do that too.
		scope.Holds = scope.Unsafe || repair.Secrets != nil || repair.SignOn != nil || repair.Release != nil || repair.Access != nil || repair.Outgoing != nil || repair.Email != nil || repair.GetNewVolume() != "" || len(repair.GetDatabases()) > 0
		return scope
	})
}

func (s *service) planRepair(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRepairWorkload().GetWorkload()
	owed := s.owed(name)
	if user.Subject == change.Recoverer {
		owed = s.owedAs(func(item change.Owed) bool { return item.Change == c })
	}
	if owed == nil {
		return nil, change.Nothing("Nothing has to be repaired.")
	}
	if owed.Change.GetMoveData() != nil {
		return s.planRepairMove(ctx, user, owed.Change)
	}
	repair := owed.Change.GetRepairWorkload()
	plan := &change.Plan{
		Locks: []string{workloadLock(name)}, Subject: name, Repairs: owed,
		Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_NETWORK},
	}
	if service, ok := platform.Find(name); ok {
		return plan, s.planRepairService(ctx, user, plan, service, repair)
	}
	app, _, err := s.Apps.Load(ctx, name)
	present := !errors.Is(err, store.ErrNotFound)
	if present && err != nil {
		return nil, err
	}
	containers, err := s.containersOf(ctx, name)
	if err != nil {
		return nil, err
	}
	switch {
	case !present && repair.GetAdded():
		s.planRemoveHalf(user, plan, repair)
	case !present: // Somebody has removed it since then.
		return nil, change.ErrNothing
	case repair.GetAdded() || repair.GetFinish():
		s.planComplete(plan, app.Title, repair)
	default:
		return plan, s.planBringBack(ctx, user, plan, app, containers, repair)
	}
	return plan, nil
}

func (s *service) planRepairService(ctx context.Context, user store.User, plan *change.Plan, service platform.Service, repair *nodekeepv1.RepairWorkload) error {
	plan.Title, plan.Summary = "Repair "+service.Title, service.Title+" works."
	release, _, err := s.Platform.Release(ctx, service)
	if err != nil {
		return err
	}
	before := release
	if repair.Release != nil {
		before = platform.Release{Image: service.Image}
		if version := int(repair.GetRelease()); version > 0 {
			if before, _, err = store.LoadVersion[platform.Release](ctx, s.Store, platform.KindService, service.Name, version); err != nil {
				return err
			}
		}
	}
	if _, err := s.containersOf(ctx, service.Name); err != nil {
		return err
	}
	plan.Steps = []change.Step{{Title: "Start " + service.Title + ", and test it", Disconnects: service.Front, Do: func(ctx context.Context, run *change.Run) error {
		if !reflect.DeepEqual(before, release) {
			if err := s.Platform.SaveRelease(ctx, user.Actor(), service.Name, before); err != nil {
				return err
			}
		}
		return s.Platform.Deploy(ctx, service.Name, run.Log)
	}}}
	return nil
}

// planBringBack plans to bring an app back to how it was before.
func (s *service) planBringBack(ctx context.Context, user store.User, plan *change.Plan, app apps.App, containers []docker.Container, repair *nodekeepv1.RepairWorkload) error {
	name := repair.GetWorkload()
	plan.Title, plan.Summary = "Repair "+app.Title, app.Title+" is as it was before."
	if repair.GetStartedWith() != "" {
		if used, err := s.usedMeanwhile(ctx, containers); err != nil {
			return err
		} else if used {
			return s.planKeep(ctx, user, plan, app, repair)
		}
	}
	// The run waits for OpenBao now, and not after it has begun.
	_, vaultErr := s.Apps.Values(ctx, name)
	if vaultErr != nil && repair.GetData() == nil {
		return vaultErr
	}
	// Each step stores what is left before it begins, so that nothing comes back twice.
	left := proto.CloneOf(repair)
	leave := func(narrow func()) func(context.Context) (*nodekeepv1.Change, error) {
		narrow()
		rest := repairChange(proto.CloneOf(left))
		return func(context.Context) (*nodekeepv1.Change, error) { return rest, nil }
	}
	if repair.GetData() != nil {
		plan.Locks, plan.Topics = append(plan.Locks, backupLock), append(plan.Topics, nodekeepv1.Topic_TOPIC_BACKUPS)
		// Docker starts some containers by itself after a restart of the node.
		plan.Steps = append(plan.Steps, change.Step{Title: "Stop " + app.Title, Do: func(ctx context.Context, run *change.Run) error {
			return s.stopAll(ctx, run, name)
		}})
		restore, err := s.planOldData(ctx, user, app, repair)
		err = cmp.Or(vaultErr, err)
		if err != nil && !slices.ContainsFunc(containers, active) {
			return err
		}
		if err != nil { // Until the data is there, the app must not run.
			restore = func(context.Context, *change.Run) error { return err }
		}
		plan.Steps = append(plan.Steps, change.Step{Title: "Bring back its data", Do: restore, Guard: leave(func() {
			left.StartedWith = "" // Some of what the app has started with is gone from now on.
		})})
	}
	if repair.Secrets != nil {
		plan.Steps = append(plan.Steps, change.Step{Title: "Bring back its secrets", Do: func(ctx context.Context, _ *change.Run) error {
			return s.replaceOldSecrets(ctx, name, repair)
		}, Guard: leave(func() { left.Data, left.StartedWith = nil, "" })})
	}
	if repair.SignOn != nil {
		signOn, err := oldVersion[platform.SignOn](ctx, s, platform.KindSignOn, name, int(repair.GetSignOn()))
		if err != nil {
			return err
		}
		plan.Locks = append(plan.Locks, networkLock)
		plan.Steps = append(plan.Steps, change.Step{Title: "Bring back its single sign-on", Do: func(ctx context.Context, _ *change.Run) error {
			return errors.Join(s.Platform.SaveSignOn(ctx, user.Actor(), name, signOn), s.refreshNetwork(ctx))
		}, Guard: leave(func() { left.Data, left.StartedWith, left.Secrets = nil, "", nil })})
	}
	if repair.Outgoing != nil {
		limit, err := oldVersion[platform.Outgoing](ctx, s, platform.KindOutgoing, name, int(repair.GetOutgoing()))
		if err != nil {
			return err
		}
		plan.Locks, plan.Topics = append(plan.Locks, networkLock), append(plan.Topics, nodekeepv1.Topic_TOPIC_FIREWALL)
		plan.Steps = append(plan.Steps, change.Step{Title: "Bring back what it may connect to", Do: func(ctx context.Context, _ *change.Run) error {
			return errors.Join(s.Platform.SaveOutgoing(ctx, user.Actor(), name, limit), s.HoldFirewall(ctx))
		}, Guard: leave(func() { left.Data, left.StartedWith, left.Secrets, left.SignOn = nil, "", nil, nil })})
	}
	if repair.Email != nil {
		sends, err := oldVersion[platform.Email](ctx, s, platform.KindEmail, name, int(repair.GetEmail()))
		if err != nil {
			return err
		}
		plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_SETTINGS)
		plan.Steps = append(plan.Steps, change.Step{Title: "Bring back how it sends emails", Do: func(ctx context.Context, _ *change.Run) error {
			return s.saveEmail(ctx, user, name, sends)
		}, Guard: leave(func() { left.Data, left.StartedWith, left.Secrets, left.SignOn, left.Outgoing = nil, "", nil, nil, nil })})
	}
	if repair.GetCreate() || len(repair.GetRunning()) > 0 {
		plan.Steps = append(plan.Steps, change.Step{Title: "Start " + app.Title + ", and test it", Guard: leave(func() {
			// Its data gets newer as soon as it runs.
			left.Data, left.StartedWith, left.Secrets, left.SignOn, left.Outgoing, left.Email = nil, "", nil, nil, nil, nil
		}), Do: func(ctx context.Context, run *change.Run) error {
			return s.startOld(ctx, user, run, repair)
		}})
	}
	if volume := repair.GetNewVolume(); volume != "" {
		used, err := s.usedMeanwhile(ctx, usersOf(volume, containers))
		if err != nil {
			return err
		}
		if used { // Then it has data that is nowhere else.
			plan.Warnings = append(plan.Warnings, "The volume "+volume+" has what "+app.Title+" has saved since the interruption. It stays, but the app does not use it any more.")
		} else {
			plan.Locks, plan.Topics = append(plan.Locks, databaseLock), append(plan.Topics, nodekeepv1.Topic_TOPIC_DOCKER)
			rest := repairChange(proto.CloneOf(repair))
			plan.Steps = append(plan.Steps, change.Step{Title: "Remove what the update of its database has left", Do: func(ctx context.Context, run *change.Run) error {
				return s.removeHalfDatabase(ctx, user.Actor(), repair.GetWorkload(), volume, run)
			}, Guard: func(context.Context) (*nodekeepv1.Change, error) { return rest, nil }})
		}
	}
	if len(plan.Steps) == 0 {
		return change.ErrNothing
	}
	return nil
}

// stopAll stops the containers of an app that can use its files.
func (s *service) stopAll(ctx context.Context, run *change.Run, name string) error {
	containers, err := s.containersOf(ctx, name)
	if err != nil {
		return err
	}
	for _, container := range containers {
		if active(container) {
			if err := s.stop(container)(ctx, run); err != nil {
				return err
			}
		}
	}
	return nil
}

// usedMeanwhile reports whether one of the containers has run for so long that it probably has
// new data. That is so if the agent did not start again together with them. The clock of a node
// can be wrong until it has asked others, but no container runs for longer than the node.
func (s *service) usedMeanwhile(ctx context.Context, containers []docker.Container) (bool, error) {
	if time.Since(s.System.Started()) <= longUse {
		return false, nil
	}
	for _, container := range inState(containers, true) {
		detail, err := s.Docker.Inspect(ctx, container.ID)
		if err != nil {
			return false, err
		}
		if time.Since(detail.StartedAt) > longUse {
			return true, nil
		}
	}
	return false, nil
}

// planKeep plans to keep an app as it runs, with the data that a run has brought back.
func (s *service) planKeep(ctx context.Context, user store.User, plan *change.Plan, app apps.App, repair *nodekeepv1.RepairWorkload) error {
	restored := app
	if repair.GetData().GetPart() == "" {
		record, err := s.Backups.Record(ctx, repair.GetStartedWith())
		if err != nil {
			return err
		}
		restored = record.App
	}
	plan.Completes, plan.Summary = true, app.Title+" has run with the data from the backup for a while, so it stays as it is."
	plan.Steps = []change.Step{{Title: "Save the app", Do: func(ctx context.Context, _ *change.Run) error {
		return s.saveApp(ctx, user, repair.GetWorkload(), app, restored)
	}}}
	return nil
}

// saveApp saves a new version of an app if it is another one.
func (s *service) saveApp(ctx context.Context, user store.User, name string, before, after apps.App) error {
	if reflect.DeepEqual(before, after) {
		return nil
	}
	return s.Apps.Save(ctx, user.Actor(), name, after)
}

// planOldData returns what brings the data of before back. An error tells that this is not
// possible now, for example because the disk with the backups is not there yet.
func (s *service) planOldData(ctx context.Context, user store.User, app apps.App, repair *nodekeepv1.RepairWorkload) (func(context.Context, *change.Run) error, error) {
	name, data := repair.GetWorkload(), repair.GetData()
	if data.GetPart() == "" {
		record, err := s.Backups.Record(ctx, data.GetId())
		if err != nil {
			return nil, err
		}
		_, definition, err := s.Apps.Define(ctx, name, record.App.Compose, record.Secrets)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, run *change.Run) error {
			if err := s.restoreFiles(ctx, restoration{record: record, id: data.GetId(), name: name, app: record.App, definition: definition}, run); err != nil {
				return err
			}
			return s.saveApp(ctx, user, name, app, record.App)
		}, nil
	}
	_, place, had, err := s.Backups.Find(ctx, data.GetId(), data.GetPart(), data.GetPath())
	if err != nil {
		return nil, err
	}
	definition, err := s.Apps.Definition(ctx, name, app)
	if err != nil {
		return nil, err
	}
	if !belongs(place, definition, false) {
		return nil, fault.Newf("%s does not use %s any more.", app.Title, place.Name)
	}
	target, err := s.targetOf(ctx, place, definition)
	if err != nil {
		return nil, err
	}
	if err := s.ready(ctx, name, target, data.GetPath()); err != nil {
		return nil, err
	}
	return func(ctx context.Context, run *change.Run) error {
		return s.Backups.Restore(ctx, data.GetId(), []backup.Copy{{From: place.Path, To: target.folder, Path: data.GetPath(), Gone: !had, More: repair.GetMore()}}, run)
	}, nil
}

// replaceOldSecrets makes an older version of the secrets of an app the newest one again. The
// new secrets that a repair names stay next to them.
func (s *service) replaceOldSecrets(ctx context.Context, name string, repair *nodekeepv1.RepairWorkload) error {
	values := map[string]string{}
	if len(repair.GetNewSecrets()) > 0 {
		current, err := s.Apps.Values(ctx, name)
		if err != nil {
			return err
		}
		for _, secret := range repair.GetNewSecrets() {
			if value, ok := current[secret]; ok {
				values[secret] = value
			}
		}
	}
	if version := int(repair.GetSecrets()); version > 0 {
		old, err := s.Platform.Vault.Read(ctx, vault.App(name), version)
		if err != nil {
			return err
		}
		maps.Copy(values, old.Data)
	}
	return s.replaceAppSecrets(ctx, name, values)
}

// oldVersion returns a version of something that the agent keeps, or nil for version zero.
func oldVersion[T any](ctx context.Context, s *service, kind, name string, version int) (*T, error) {
	if version == 0 {
		return nil, nil //nolint:nilnil // There was none.
	}
	value, _, err := store.LoadVersion[T](ctx, s.Store, kind, name, version)
	return &value, err
}

// startOld starts the containers of an app that ran before. If one of them does not work, that
// may be why somebody wanted to change the app, so it is no reason to do all of it again.
func (s *service) startOld(ctx context.Context, user store.User, run *change.Run, repair *nodekeepv1.RepairWorkload) error {
	name := repair.GetWorkload()
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return err
	}
	if repair.GetCreate() {
		// Also what it has started before it failed must not run until the next attempt.
		err = errors.Join(s.createOld(ctx, user, run, app, repair), s.stopAgain(ctx, run, repair))
	} else {
		err = s.startNamed(ctx, name, repair.GetRunning())
	}
	if ctx.Err() != nil || !docker.IsUnhealthy(err) {
		return errors.Join(err, ctx.Err())
	}
	containers, listErr := s.containersOf(ctx, name)
	if listErr != nil || !asBefore(containers, repair) {
		return err
	}
	run.Warn(text.Sentence(err.Error()))
	run.SetSummary(app.Title + " is as it was before, but does not work. " + text.Sentence(err.Error()))
	return nil
}

// asBefore reports whether each container of an app that ran before a run does so again. Those
// that did not run before do not matter: somebody had stopped them, or they had ended with an
// error. If none of them did, there is nothing that has to run.
func asBefore(containers []docker.Container, repair *nodekeepv1.RepairWorkload) bool {
	return len(repair.GetRunning()) == 0 || !slices.ContainsFunc(containers, func(c docker.Container) bool {
		if slices.Contains(repair.GetRunning(), c.Name) {
			return !runs(c)
		}
		return c.State == "created" && !slices.Contains(repair.GetStopped(), c.Name)
	})
}

// createOld starts an app with Docker Compose.
func (s *service) createOld(ctx context.Context, user store.User, run *change.Run, app apps.App, repair *nodekeepv1.RepairWorkload) error {
	name := repair.GetWorkload()
	left, err := s.setOldPasswords(ctx, name, app, repair.GetDatabases())
	if err != nil {
		return err
	}
	var access platform.Access
	if repair.Access != nil {
		old, err := oldVersion[platform.Access](ctx, s, platform.KindAccess, name, int(repair.GetAccess()))
		if err != nil {
			return err
		}
		if old != nil {
			access = *old
		}
		if err := s.Platform.SaveAccess(ctx, user.Actor(), name, access); err != nil {
			return err
		}
	}
	if err = s.Apps.Deploy(ctx, name, app, run.Log); err != nil && !docker.IsUnhealthy(err) {
		return err
	}
	if len(left) > 0 {
		still, failed := s.setOldPasswords(ctx, name, app, left)
		if len(still) > 0 {
			run.Warn("These databases do not run, so they can have another password than OpenBao: " + strings.Join(still, ", ") + ".")
		}
		err = errors.Join(err, failed)
	}
	if repair.Access != nil {
		err = errors.Join(err, s.endOldAccess(ctx, name, access))
	}
	return err
}

// stopAgain stops the containers of an app that did not run before.
func (s *service) stopAgain(ctx context.Context, run *change.Run, repair *nodekeepv1.RepairWorkload) error {
	if len(repair.GetStopped()) == 0 {
		return nil
	}
	containers, err := s.containersOf(ctx, repair.GetWorkload())
	for _, container := range inState(containers, true) {
		if slices.Contains(repair.GetStopped(), container.Name) {
			err = errors.Join(err, s.stop(container)(ctx, run))
		}
	}
	return err
}

// setOldPasswords gives databases the password that OpenBao has. It returns the names of those
// that do not run.
func (s *service) setOldPasswords(ctx context.Context, name string, app apps.App, databases []string) (left []string, err error) {
	if len(databases) == 0 {
		return nil, nil
	}
	definition, err := s.Apps.Definition(ctx, name, app)
	if err != nil {
		return nil, err
	}
	containers, err := s.containersOf(ctx, name)
	if err != nil {
		return nil, err
	}
	for _, service := range definition.Services {
		if !slices.Contains(databases, service.Container) {
			continue
		}
		if !slices.Contains(namesOf(inState(containers, true)), service.Container) {
			left = append(left, service.Container)
			continue
		}
		if err := s.setPostgresPassword(ctx, service); err != nil {
			return nil, err
		}
	}
	return left, nil
}

// startNamed starts containers of an app, and waits until they work.
func (s *service) startNamed(ctx context.Context, name string, names []string) error {
	containers, err := s.containersOf(ctx, name)
	if err != nil {
		return err
	}
	containers = slices.DeleteFunc(containers, func(c docker.Container) bool { return !slices.Contains(names, c.Name) })
	if len(containers) < len(names) {
		return fault.New("Some of its containers are gone. Save its configuration to create them again.")
	}
	if err := s.startAll(ctx, inState(containers, false)); err != nil {
		return err
	}
	var problems []error
	for _, container := range containers {
		if err := s.Docker.WaitHealthy(ctx, container.ID); err != nil {
			problems = append(problems, fault.Newf("the container %s does not work: %w", container.Name, err))
		}
	}
	return errors.Join(problems...)
}

// planRemoveHalf plans to remove what there is of an app that is not complete, and to start the
// containers again whose place it should have taken.
func (s *service) planRemoveHalf(user store.User, plan *change.Plan, repair *nodekeepv1.RepairWorkload) {
	name := repair.GetWorkload()
	title := titleOf(name)
	plan.Title, plan.Summary = "Repair "+title, title+" was not complete, so what was there of it is gone. Try it again."
	plan.Locks = append(plan.Locks, networkLock)
	plan.Steps = []change.Step{{Title: "Remove what is there of " + title, Do: func(ctx context.Context, run *change.Run) error {
		routes, err := s.Platform.RoutesOf(ctx, name)
		if err != nil {
			return err
		}
		for _, route := range routes {
			if err := s.replaceRoute(ctx, user, &route, nil); err != nil {
				return err
			}
		}
		if err := s.Platform.SaveSignOn(ctx, user.Actor(), name, nil); err != nil {
			return err
		}
		if err := s.Apps.Remove(ctx, name, repair.GetDeleteData(), run.Log); err != nil {
			return err
		}
		if repair.GetDeleteData() {
			if err := errors.Join(s.removeVolumesOf(ctx, name), s.deleteMoved(ctx, user.Actor(), name, run)); err != nil {
				return err
			}
		}
		if err := errors.Join(s.forgetOutgoing(ctx, user, name), s.saveEmail(ctx, user, name, nil), s.Store.ForgetEmails(ctx, name)); err != nil {
			return err
		}
		if err := s.Platform.EndAccess(ctx, user.Actor(), name); err != nil || repair.Secrets == nil {
			return err
		}
		return s.replaceOldSecrets(ctx, name, repair)
	}}}
	if replaced := repair.GetReplaced(); len(replaced) > 0 {
		plan.Summary = "The containers from before are back, because " + title + " was not complete. Try it again."
		plan.Locks = append(plan.Locks, nameLocks(replaced)...)
		plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_DOCKER)
		plan.Steps = append(plan.Steps, change.Step{Title: "Start the containers from before", Do: func(ctx context.Context, _ *change.Run) error {
			return s.bringOldBack(ctx, replaced, repair.GetRunning())
		}})
	}
	plan.Steps = append(plan.Steps, s.refreshStep())
}

// removeVolumesOf removes the volumes that Compose or a restoration has made for an app.
func (s *service) removeVolumesOf(ctx context.Context, name string) error {
	volumes, err := s.Docker.Volumes(ctx)
	if err != nil {
		return err
	}
	for _, volume := range volumes {
		if volume.Project != name || !strings.HasPrefix(volume.Name, name+"_") {
			continue
		}
		if err := s.Docker.RemoveVolume(ctx, volume.Name); err != nil && !errors.Is(err, docker.ErrNotFound) {
			return err
		}
	}
	return nil
}

// planComplete plans what is left to do after an app was added.
func (s *service) planComplete(plan *change.Plan, title string, repair *nodekeepv1.RepairWorkload) {
	plan.Title, plan.Summary, plan.Completes = "Repair "+title, title+" works.", true
	plan.Locks = append(plan.Locks, networkLock)
	plan.Steps = []change.Step{s.refreshStep()}
	if replaced := repair.GetReplaced(); len(replaced) > 0 {
		plan.Locks = append(plan.Locks, nameLocks(replaced)...)
		plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_DOCKER)
		plan.Steps = append(plan.Steps, s.removeOldStep(replaced))
	}
}

// giveUp lets a plan that starts a workload as it is take the place of a repair that waits.
func giveUp(plan *change.Plan, owed *change.Owed) {
	if owed == nil || !owed.Holds {
		return
	}
	plan.Replaces, plan.Final = true, true
	plan.Warnings = append(plan.Warnings, "“"+owed.Title+"” did not finish. If you go on, Nodekeep does not bring back how it was before any more.")
}

// planStartIncomplete plans to start an app although some of its data may be missing, for
// example because the disk with the backups is broken.
func (s *service) planStartIncomplete(ctx context.Context, user store.User, name string, owed *change.Owed) (*change.Plan, error) {
	if owed.Change.GetMoveData() != nil {
		return s.planRepairMove(ctx, user, owed.Change)
	}
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Start " + app.Title, Replaces: true, Final: true, Locks: []string{workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS},
		Warnings: []string{"Some of its data may be missing, because “" + owed.Title + "” did not finish. If you start it now, Nodekeep does not bring back the data from before any more."},
		Summary:  app.Title + " works.",
		Steps:    []change.Step{s.appStep("Start "+app.Title+", and test it", name, app, nil)},
	}
	plan.Expect(func(ctx context.Context) error { return s.sameApp(ctx, name, version) })
	return plan, nil
}
