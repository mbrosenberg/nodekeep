package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// backupLock is for everything that uses the backups. They take their files one after the
// other.
const backupLock = "backups"

// copyLock is for the second place, and for where both places are. Copies can take hours, in
// which backups still go to the first place.
const copyLock = "backup copies"

// freeForCopies are the locks that a run gives back before it copies to the second place.
// Otherwise, no other job could start for hours, and those of the user would be left out.
var freeForCopies = []string{backupLock, jobLock}

func (s *service) registerBackups() {
	s.Changes.Handle("set_backup_target", s.planBackupTarget)
	s.Changes.Handle("swap_backup_targets", s.planSwapTargets)
	s.Changes.Handle("skip_backup_parts", s.planSkipParts)
	s.Changes.Handle("back_up", s.planBackUp)
	s.Changes.Handle("test_backup", s.planTestBackup)
	s.Changes.Handle("restore_app", s.planRestoreApp)
	s.Changes.Handle("restore_files", s.planRestoreFiles)
	s.Changes.Handle("restore_node", s.planRestoreNode)
}

func (s *service) GetBackups(ctx context.Context, _ *connect.Request[nodekeepv1.GetBackupsRequest]) (*connect.Response[nodekeepv1.GetBackupsResponse], error) {
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return nil, err
	}
	response, err := s.describeBackups(ctx, status)
	if err != nil {
		return nil, err
	}
	known, err := s.Backups.Attempts(ctx, status)
	if err != nil {
		return nil, err
	}
	attempts := map[string][]*nodekeepv1.BackupAttempt{}
	for _, attempt := range known {
		result := &nodekeepv1.BackupAttempt{Time: timestamppb.New(attempt.At), BeforeChange: attempt.BeforeChange, Problem: text.Sentence(attempt.Problem)}
		if attempt.Test != nil {
			result.TestTime, result.TestProblem = timestamppb.New(attempt.Test.At), text.Sentence(attempt.Test.Problem)
		}
		attempts[attempt.Item] = append(attempts[attempt.Item], result)
	}
	for _, item := range response.GetItems() {
		item.Attempts = attempts[item.GetName()]
	}
	return connect.NewResponse(response), nil
}

// describeBackups says all about the backups but what happened in each of the last nights.
func (s *service) describeBackups(ctx context.Context, status backup.Status) (*nodekeepv1.GetBackupsResponse, error) {
	target, err := s.Backups.Target(ctx)
	if err != nil && !errors.Is(err, backup.ErrNoTarget) {
		return nil, err
	}
	response := &nodekeepv1.GetBackupsResponse{StoredBytes: status.Stored, FreeBytes: status.Free, TotalBytes: status.Total, Problem: text.Sentence(status.Problem)}
	if err == nil {
		withApps, err := s.withApps(ctx, target)
		if err != nil {
			return nil, err
		}
		response.Target = targetToProto(target, withApps)
	}
	if response.Second, err = s.secondPlace(ctx); err != nil {
		return nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	items := backupItems(all)
	saved := map[string][]backup.Backup{}
	for _, item := range status.Backups {
		saved[item.Item] = append(saved[item.Item], item)
	}
	deadline, err := s.backupDeadline(ctx)
	if err != nil {
		return nil, err
	}
	planned, err := s.plannedBackups(ctx)
	if err != nil {
		return nil, err
	}
	gone := slices.DeleteFunc(slices.Sorted(maps.Keys(saved)), func(name string) bool { return slices.Contains(items, name) })
	for _, name := range slices.Concat(items, gone) {
		item := &nodekeepv1.BackupItem{Name: name, Title: backupTitle(name, all[name]), Present: slices.Contains(items, name)}
		if contents, ok := status.Contents[name]; ok {
			item.Contents = &nodekeepv1.BackupContents{Volumes: int32(contents.Volumes), Folders: int32(contents.Folders), Secrets: int32(contents.Secrets)} //nolint:gosec // A few.
		}
		for _, saved := range saved[name] {
			result := &nodekeepv1.Backup{Id: saved.ID, CreateTime: timestamppb.New(saved.At), SizeBytes: saved.Size, BeforeChange: saved.BeforeChange}
			if test, ok := status.Tests[saved.ID]; ok {
				result.TestTime, result.TestProblem = timestamppb.New(test.At), text.Sentence(test.Problem)
			}
			item.Backups = append(item.Backups, result)
		}
		item.Overdue = item.Present && overdue(saved[name], deadline)
		if item.GetPresent() && planned != nil {
			item.Missed = new(missed(saved[name], planned, s.localTime()))
		}
		if failure, ok := status.Failures[name]; ok && item.Present {
			item.Problem, item.ProblemTime = text.Sentence(failure.Problem), timestamppb.New(failure.At)
		}
		response.Items = append(response.Items, item)
	}
	return response, nil
}

const (
	// missedBackups is how often the job for the backups may miss its time.
	missedBackups = 3
	// A backup is never overdue before the first time, for example because the node was off. It
	// always is after the second one, if the job is off.
	youngBackup = 48 * time.Hour
	oldBackup   = 7 * 24 * time.Hour
)

// backupJob returns the job for the backups, and since when it and the place of the backups are as
// they are now.
func (s *service) backupJob(ctx context.Context) (job, time.Time, error) {
	job, err := s.job(ctx, jobBackup)
	if err != nil {
		return job, time.Time{}, err
	}
	changed, err := s.Backups.TargetSince(ctx)
	if err != nil {
		return job, time.Time{}, err
	}
	saved, err := s.Store.Document(ctx, kindJob, jobBackup, 0)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	} else if err == nil && saved.CreatedAt.After(changed) {
		changed = saved.CreatedAt
	}
	return job, changed, err
}

// countedDays is for how many days each of them has a backup of its own. Of older backups, only one of
// each week stays.
const countedDays = 13

// plannedBackups returns when the job for the backups had to run on each of the last days, and on the
// next one. It is nil if the job is off, or has no times.
func (s *service) plannedBackups(ctx context.Context) ([]time.Time, error) {
	job, changed, err := s.backupJob(ctx)
	if err != nil || !job.On {
		return nil, err
	}
	now := s.localTime()
	next := job.Schedule.Next(now)
	if next.IsZero() { // It waits for something else than a time.
		return nil, nil
	}
	first := now.AddDate(0, 0, -countedDays)
	if first.Before(changed) {
		first = changed.In(now.Location())
	}
	return append(job.Schedule.Between(first, now), next), nil
}

// missed counts the days of planned on which, and until the next one, there was no backup. Those before
// the first backup do not count, and neither does today, because its backup can still come.
func missed(saved []backup.Backup, planned []time.Time, now time.Time) int32 {
	dayOf := func(at time.Time) time.Time {
		year, month, day := at.Date()
		return time.Date(year, month, day, 0, 0, 0, 0, at.Location())
	}
	var days []time.Time
	for _, at := range planned {
		if day := dayOf(at); len(days) == 0 || day.After(days[len(days)-1]) {
			days = append(days, day)
		}
	}
	var count int32
	for i := 0; i+1 < len(days) && days[i].Before(dayOf(now)); i++ {
		isThere := slices.ContainsFunc(saved, func(b backup.Backup) bool { return !b.At.Before(days[i]) && b.At.Before(days[i+1]) })
		isNew := !slices.ContainsFunc(saved, func(b backup.Backup) bool { return b.At.Before(days[i]) })
		if !isThere && !isNew {
			count++
		}
	}
	return count
}

// backupDeadline returns the time since when everything should have a new backup. It is zero
// if there was no time for that since the job or the place of the backups has changed.
func (s *service) backupDeadline(ctx context.Context) (time.Time, error) {
	job, changed, err := s.backupJob(ctx)
	if err != nil {
		return time.Time{}, err
	}
	now := s.localTime()
	last := now.Add(-oldBackup)
	if job.On {
		// A time comes at least once a week.
		times := job.Schedule.Between(now.Add(-missedBackups*oldBackup-24*time.Hour), now)
		if len(times) < missedBackups {
			return time.Time{}, nil
		}
		last = times[len(times)-missedBackups]
	}
	if last.Before(changed) {
		return time.Time{}, nil
	}
	if young := now.Add(-youngBackup); young.Before(last) {
		return young, nil
	}
	return last, nil
}

// backupItems returns the names of what has backups: Nodekeep itself, and the apps.
func backupItems(all map[string]apps.App) []string {
	return append([]string{backup.Node}, slices.Sorted(maps.Keys(all))...)
}

// overdue reports whether the newest of some backups is from before a time. An item without
// any has nothing that could be too old.
func overdue(saved []backup.Backup, deadline time.Time) bool {
	return len(saved) > 0 && saved[0].At.Before(deadline)
}

// backupProblem returns what has had no new backup for long, and when each thing had its last
// one.
func (s *service) backupProblem(ctx context.Context, known lasting) (*problem, map[string]time.Time, error) {
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return nil, nil, err
	}
	deadline, err := s.backupDeadline(ctx)
	if err != nil {
		return nil, nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, nil, err
	}
	var lines []string
	last, old := map[string]time.Time{}, map[string]time.Time{}
	for _, name := range backupItems(all) {
		saved := status.Of(name)
		if len(saved) == 0 {
			continue
		}
		last[name] = saved[0].At
		if overdue(saved, deadline) {
			old[name] = saved[0].At
			lines = append(lines, backupTitle(name, all[name])+" has no backup since "+text.When(saved[0].At)+".")
		}
	}
	if len(old) == 0 {
		return nil, last, nil
	}
	return &problem{lasting{Kind: aboutProblems, Over: "The backups are up to date again", Of: old}, messages.Message{
		Title: "The backups are too old", Text: strings.Join(lines, "\n"), Link: "/backups",
	}}, last, nil
}

func (s *service) secondPlace(ctx context.Context) (*nodekeepv1.SecondBackupPlace, error) {
	target, err := s.Backups.Second(ctx)
	if target == nil || err != nil {
		return nil, err
	}
	status, err := s.Backups.SecondStatus(ctx)
	if err != nil {
		return nil, err
	}
	withApps, err := s.withApps(ctx, *target)
	if err != nil {
		return nil, err
	}
	place := &nodekeepv1.SecondBackupPlace{Target: targetToProto(*target, withApps), Problem: text.Sentence(status.Problem), FreeBytes: status.Free, TotalBytes: status.Total, StoredBytes: status.Stored}
	if !status.At.IsZero() {
		place.CopyTime = timestamppb.New(status.At)
	}
	return place, nil
}

// backupTitle names an item. An app that is gone has only its name.
func backupTitle(name string, app apps.App) string {
	if name == backup.Node {
		return "Nodekeep"
	}
	return cmp.Or(app.Title, titleOf(name))
}

func targetToProto(target backup.Target, withApps bool) *nodekeepv1.BackupTarget {
	result := &nodekeepv1.BackupTarget{Title: target.Title(), WithApps: withApps}
	switch {
	case target.Folder != nil:
		result.Place = &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Disk: target.Folder.Disk, DiskName: target.Folder.Name, Path: target.Folder.Path}}
	case target.Server != nil:
		result.Place = &nodekeepv1.BackupTarget_Server{Server: &nodekeepv1.BackupServer{Host: target.Server.Host, Port: int32(target.Server.Port), User: target.Server.User, Path: target.Server.Path}} //nolint:gosec // A port.
	case target.Bucket != nil:
		result.Place = &nodekeepv1.BackupTarget_Bucket{Bucket: &nodekeepv1.BackupBucket{Endpoint: target.Bucket.Endpoint, Name: target.Bucket.Name, Region: target.Bucket.Region, Path: target.Bucket.Path}}
	default:
		result.Place = &nodekeepv1.BackupTarget_RestUrl{RestUrl: target.REST}
	}
	return result
}

func targetFromProto(wanted *nodekeepv1.BackupTarget) backup.Target {
	switch place := wanted.GetPlace().(type) {
	case *nodekeepv1.BackupTarget_Folder:
		return backup.Target{Folder: &backup.Folder{Disk: place.Folder.GetDisk(), Path: strings.TrimSpace(place.Folder.GetPath())}}
	case *nodekeepv1.BackupTarget_Server:
		return backup.Target{Server: &backup.Server{Host: strings.TrimSpace(place.Server.GetHost()), Port: int(place.Server.GetPort()), User: strings.TrimSpace(place.Server.GetUser()), Path: strings.TrimSpace(place.Server.GetPath())}}
	case *nodekeepv1.BackupTarget_Bucket:
		return backup.Target{Bucket: &backup.Bucket{
			Endpoint: strings.TrimSpace(place.Bucket.GetEndpoint()), Name: strings.TrimSpace(place.Bucket.GetName()), Region: strings.TrimSpace(place.Bucket.GetRegion()), Path: strings.TrimSpace(place.Bucket.GetPath()),
		}}
	case *nodekeepv1.BackupTarget_RestUrl:
		return backup.Target{REST: strings.TrimSpace(place.RestUrl)}
	}
	return backup.Target{}
}

func (s *service) GetBackupOptions(ctx context.Context, _ *connect.Request[nodekeepv1.GetBackupOptionsRequest]) (*connect.Response[nodekeepv1.GetBackupOptionsResponse], error) {
	key, err := s.Backups.PublicKey()
	if err != nil {
		return nil, err
	}
	systems, err := s.disksForBackups(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetBackupOptionsResponse{PublicKey: key}
	for _, item := range systems {
		response.Disks = append(response.Disks, &nodekeepv1.BackupDisk{Id: item.UUID, Title: item.Title, SizeBytes: item.Size})
	}
	return connect.NewResponse(response), nil
}

// disksForBackups returns the file systems that can hold backups. Those that Nodekeep has put
// into use have the name that the user gave them.
func (s *service) disksForBackups(ctx context.Context) ([]system.FileSystem, error) {
	systems, err := s.System.FileSystems(ctx, s.Platform.Protected()...)
	if err != nil {
		return nil, err
	}
	used, err := s.usedDisks(ctx)
	for name, disk := range used {
		for i := range systems {
			if systems[i].UUID == disk.UUID {
				systems[i].Title = titleOf(name)
			}
		}
	}
	return systems, err
}

func (s *service) backupParts(ctx context.Context, name string) (apps.App, []backup.Part, error) {
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return app, nil, err
	}
	definition, err := s.Apps.Definition(ctx, name, app)
	if err != nil {
		return app, nil, err
	}
	parts, err := s.Backups.Parts(ctx, name, definition)
	return app, parts, err
}

func backupPlan(title string) *change.Plan {
	return &change.Plan{Title: title, Locks: []string{backupLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_BACKUPS}}
}

// placePlan is for a change of the places.
func placePlan(title string) *change.Plan {
	plan := backupPlan(title)
	plan.Locks = append(plan.Locks, copyLock)
	return plan
}

// readTarget checks what the user has entered, and finds out the rest.
func (s *service) readTarget(ctx context.Context, request *nodekeepv1.SetBackupTarget) (backup.Target, backup.Login, error) {
	target := targetFromProto(request.GetTarget())
	login := backup.Login{User: strings.TrimSpace(request.GetUser()), Password: request.GetPassword()}
	if err := target.Check(s.Platform.Protected()); err != nil {
		return target, login, err
	}
	if target.Folder != nil && target.Folder.Disk != "" {
		systems, err := s.disksForBackups(ctx)
		if err != nil {
			return target, login, err
		}
		found := slices.IndexFunc(systems, func(f system.FileSystem) bool { return f.UUID == target.Folder.Disk })
		if found < 0 {
			return target, login, fault.New("This disk is not connected.")
		}
		target.Folder.Name = systems[found].Title
	}
	err := s.Backups.Examine(ctx, &target)
	if errors.Is(err, command.ErrNotInstalled) {
		err = fault.New("The node needs the package openssh-client for that.")
	}
	return target, login, err
}

var errBackupsChanged = fault.New("The settings of the backups have changed in the meantime. Make the change again.")

// backupPlaces are the places of today, and what opens them. They are nil if there are none.
type backupPlaces struct {
	first, second           *backup.Target
	firstLogin, secondLogin backup.Login
}

// all returns those that there are.
func (p backupPlaces) all() []*backup.Target {
	return slices.DeleteFunc([]*backup.Target{p.first, p.second}, func(target *backup.Target) bool { return target == nil })
}

// backupTargets returns the places without what opens them, which only OpenBao knows.
func (s *service) backupTargets(ctx context.Context) (places backupPlaces, err error) {
	target, err := s.Backups.Target(ctx)
	if errors.Is(err, backup.ErrNoTarget) {
		return places, nil
	}
	if err != nil {
		return places, err
	}
	places.first = &target
	places.second, err = s.Backups.Second(ctx)
	return places, err
}

func (s *service) backupPlaces(ctx context.Context) (places backupPlaces, err error) {
	if places, err = s.backupTargets(ctx); err != nil || places.first == nil {
		return places, err
	}
	if places.firstLogin, err = s.Backups.Login(ctx); err != nil || places.second == nil {
		return places, err
	}
	places.secondLogin, err = s.Backups.SecondLogin(ctx)
	return places, err
}

// samePlaces checks that nobody has changed the places since the plan.
func (s *service) samePlaces(before backupPlaces) func(context.Context) error {
	return func(ctx context.Context) error {
		now, err := s.backupPlaces(ctx)
		if err == nil && !reflect.DeepEqual(now, before) {
			err = errBackupsChanged
		}
		return err
	}
}

func titleOfTarget(target *backup.Target) string {
	if target == nil {
		return ""
	}
	return target.Title()
}

func (s *service) planBackupTarget(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetBackupTarget()
	before, err := s.backupPlaces(ctx)
	if err != nil {
		return nil, err
	}
	if request.GetTarget() == nil {
		return s.planNoTarget(user, before, request.GetSecond())
	}
	target, login, err := s.readTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	// Either place may already have what opens the new one.
	if login, err = loginFor(&target, login, before); err != nil {
		return nil, err
	}
	shared, err := s.checkBackupFolder(ctx, target)
	if err != nil {
		return nil, err
	}
	var plan *change.Plan
	if request.GetSecond() {
		plan, err = s.planSecondTarget(user, before, &target, login, request.GetRecoveryKey())
	} else {
		plan, err = s.planFirstTarget(ctx, user, before, &target, login, request.GetRecoveryKey())
	}
	if err != nil {
		return nil, err
	}
	if shared != "" {
		plan.Warnings = append(plan.Warnings, shared)
	}
	switch {
	case target.Server != nil:
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Key of the server", After: target.Server.Fingerprint()})
	case strings.HasPrefix(target.REST, "http://") || target.Bucket != nil && strings.HasPrefix(target.Bucket.Endpoint, "http://"):
		plan.Warnings = append(plan.Warnings, "The connection is not encrypted, so others in the network can read the password. The backups themselves are encrypted.")
	}
	return plan, nil
}

// loginFor completes what the user has entered to open a target.
func loginFor(target *backup.Target, login backup.Login, places backupPlaces) (backup.Login, error) {
	if login.Password == "" {
		if places.first != nil && target.SameDoor(places.first) {
			login = backup.Login{User: cmp.Or(login.User, places.firstLogin.User), Password: places.firstLogin.Password}
		} else if places.second != nil && target.SameDoor(places.second) {
			login = backup.Login{User: cmp.Or(login.User, places.secondLogin.User), Password: places.secondLogin.Password}
		}
	}
	if target.Server != nil || target.Folder != nil {
		return backup.Login{}, nil
	}
	if target.Bucket != nil && (login.User == "" || login.Password == "") {
		return login, fault.New("Enter the ID of the access key, and the key itself.")
	}
	return login, nil
}

func (s *service) planNoTarget(user store.User, before backupPlaces, second bool) (*change.Plan, error) {
	id := change.NewID()
	thing := &keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_BACKUP_PLACE, Counted: true, Backups: &keptPlace{Second: before.second}}
	hidden := keptSecrets{Second: before.secondLogin}
	var plan *change.Plan
	title := "Forget the second place"
	if second {
		if before.second == nil {
			return nil, fault.New("There is no second place to remove.")
		}
		thing.Title = before.second.Title()
		plan = placePlan("Remove the second place for backups")
		plan.Differences = differences([3]string{"Copies go to", thing.Title, "Nowhere"})
		plan.Summary = "The backups are only at " + before.first.Title() + " from now on. The copies that exist stay where they are."
	} else {
		if before.first == nil {
			return nil, fault.New("There are no backups to stop.")
		}
		title, thing.Title = "Forget where the backups go", before.first.Title()
		thing.Backups.First, hidden.First = before.first, before.firstLogin
		plan = placePlan("Turn off backups")
		plan.Differences = differences([3]string{"Backups go to", thing.Title, "Nowhere"})
		if before.second != nil {
			plan.Differences = append(plan.Differences, differences([3]string{"Copies go to", before.second.Title(), "Nowhere"})...)
		}
		plan.Warnings = []string{"Nobody can bring back what gets lost from now on. The backups that exist stay where they are."}
		plan.Summary = "Nodekeep makes no backups any more."
	}
	step := s.keptStep(user, title, id, thing, func(context.Context, *change.Run) (*keptSecrets, error) { return &hidden, nil }, func(ctx context.Context, _ *change.Run) error {
		if err := s.placeAside(ctx, user, *thing.Backups); err != nil {
			return err
		}
		return s.isKept(ctx, id, thing)
	})
	step.Check = s.samePlaces(before)
	plan.Undo, plan.Locks, plan.Steps = restoreKept(id), append(plan.Locks, keptLock(id)), []change.Step{step}
	return plan, nil
}

func (s *service) planFirstTarget(ctx context.Context, user store.User, before backupPlaces, target *backup.Target, login backup.Login, recoveryKey string) (*change.Plan, error) {
	if before.second != nil {
		if err := backup.CheckCopy(*target, *before.second, login, before.secondLogin); err != nil {
			return nil, err
		}
	}
	withApps, err := s.withApps(ctx, *target)
	if err == nil && withApps && before.second != nil {
		withApps, err = s.withApps(ctx, *before.second)
	}
	if err != nil {
		return nil, err
	}
	title := titleOfTarget(before.first)
	plan := placePlan("Set up backups")
	plan.Differences = differences([3]string{"Backups go to", title, target.Title()})
	plan.Summary = "Backups go to " + target.Title() + "."
	if withApps {
		plan.Warnings = append(plan.Warnings, "This folder is on the same disk as the apps. If the disk breaks, the backups are gone too.")
	} else if before.second != nil {
		if err := warnOfSameDisk(plan, target, before.second); err != nil {
			return nil, err
		}
	}
	if before.first != nil && target.Title() != title {
		plan.Warnings = append(plan.Warnings, "The backups at "+title+" stay there, but this page does not show them any more.")
	}
	plan.Steps = []change.Step{
		{Title: "Open the place, and prepare it", Check: s.samePlaces(before), Do: func(ctx context.Context, _ *change.Run) error {
			return s.Backups.Prepare(ctx, *target, login, recoveryKey)
		}},
		{Title: "Save it", Do: func(ctx context.Context, _ *change.Run) error {
			return s.Backups.SetTarget(ctx, user.Actor(), target, login)
		}, Undo: func(ctx context.Context, _ *change.Run) error {
			if before.first == nil {
				return s.Backups.SetTarget(ctx, user.Actor(), nil, backup.Login{})
			}
			return errors.Join(s.Backups.SetTarget(ctx, user.Actor(), before.first, before.firstLogin), s.Backups.Refresh(ctx))
		}},
		{Title: "Look which backups are there", Do: func(ctx context.Context, run *change.Run) error {
			if err := s.Backups.Refresh(ctx); err != nil {
				return err
			}
			key, err := s.Platform.RecoveryKey()
			if err == nil {
				run.SetResult(change.Result{Label: "Recovery key", Value: key, Hint: "Keep it outside of this node, for example in your password manager. Without it, nobody can open the backups once this node is broken."})
			}
			return err
		}},
	}
	return plan, nil
}

func (s *service) planSecondTarget(user store.User, before backupPlaces, target *backup.Target, login backup.Login, recoveryKey string) (*change.Plan, error) {
	if before.first == nil {
		return nil, backup.ErrNoTarget
	}
	if err := backup.CheckCopy(*before.first, *target, before.firstLogin, login); err != nil {
		return nil, err
	}
	plan := placePlan("Set up a second place for backups")
	plan.Differences = differences([3]string{"Copies go to", titleOfTarget(before.second), target.Title()})
	plan.Summary = "Every backup also goes to " + target.Title() + " from now on."
	if err := warnOfSameDisk(plan, before.first, target); err != nil {
		return nil, err
	}
	plan.Steps = []change.Step{
		{Title: "Open the place, and prepare it", Check: s.samePlaces(before), Do: func(ctx context.Context, _ *change.Run) error {
			return s.Backups.PrepareSecond(ctx, *target, login, recoveryKey)
		}},
		{Title: "Save it", Do: func(ctx context.Context, _ *change.Run) error {
			return s.Backups.SetSecond(ctx, user.Actor(), target, login)
		}, Undo: func(ctx context.Context, _ *change.Run) error {
			return s.Backups.SetSecond(ctx, user.Actor(), before.second, before.secondLogin)
		}},
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Copy the backups to " + target.Title(), Frees: freeForCopies, Do: func(ctx context.Context, run *change.Run) error {
		err := s.copyBackups(ctx, target, run)
		if ctx.Err() != nil { // Nobody wants to set up the place again because the first copies took too long.
			run.SetSummary("The second place is set up. The next backup of everything copies the rest.")
		} else if err != nil {
			run.Warn(text.Sentence(err.Error()))
			run.SetSummary(text.Sentence("The second place is set up, but " + err.Error()))
		}
		return nil
	}})
	return plan, nil
}

func warnOfSameDisk(plan *change.Plan, first, second *backup.Target) error {
	same, err := backup.SameDisk(first, second)
	if same {
		plan.Warnings = append(plan.Warnings, "Both places are on the same disk. If it breaks, all backups are gone.")
	}
	return err
}

func (s *service) planSwapTargets(ctx context.Context, user store.User, _ *nodekeepv1.Change) (*change.Plan, error) {
	before, err := s.backupPlaces(ctx)
	if err != nil {
		return nil, err
	}
	if before.second == nil {
		return nil, fault.New("There is no second place for backups.")
	}
	first, second := before.first.Title(), before.second.Title()
	plan := placePlan("Use the backups at " + second)
	plan.Differences = differences([3]string{"Backups go to", first, second}, [3]string{"Copies go to", second, first})
	plan.Summary = "Backups go to " + second + ", and you can restore the ones that are there. Copies go to " + first + "."
	plan.Steps = []change.Step{
		{Title: "Swap the places", Check: s.samePlaces(before), Do: func(ctx context.Context, _ *change.Run) error {
			return s.Backups.Swap(ctx, user.Actor(), *before.second)
		}, Undo: func(ctx context.Context, run *change.Run) error {
			if err := s.Backups.Swap(ctx, user.Actor(), *before.first); err != nil {
				return err
			}
			// The first place can be broken, which is why somebody wants to use the other one.
			s.readBackups(ctx, run)
			return nil
		}},
		{Title: "Look which backups are there", Do: func(ctx context.Context, _ *change.Run) error { return s.Backups.Refresh(ctx) }},
	}
	return plan, nil
}

func (s *service) planSkipParts(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSkipBackupParts()
	name, wanted, skip := request.GetApp(), request.GetPart(), request.GetSkip()
	app, parts, err := s.backupParts(ctx, name)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(parts, func(p backup.Part) bool { return p.Name == wanted })
	if i < 0 {
		return nil, fault.Newf("%s does not have %s.", app.Title, wanted)
	}
	if parts[i].Skipped == skip {
		return nil, change.ErrNothing
	}
	plan := backupPlan("Choose what the backups of " + app.Title + " contain")
	plan.Summary = "The next backup of " + app.Title + " contains " + wanted + "."
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SkipBackupParts{SkipBackupParts: &nodekeepv1.SkipBackupParts{App: name, Part: wanted, Skip: !skip}}}
	contained := map[bool]string{true: "Not in the backup", false: "In the backup"}
	plan.Differences = differences([3]string{wanted, contained[!skip], contained[skip]})
	if skip {
		plan.Summary = "The next backup of " + app.Title + " leaves out " + wanted + "."
		plan.Warnings = []string{"Nobody can bring back " + wanted + " if it gets lost."}
	}
	left := func(parts []backup.Part) []string {
		var names []string
		for _, part := range parts {
			if part.Skipped {
				names = append(names, part.Name)
			}
		}
		return names
	}
	after := slices.DeleteFunc(left(parts), func(part string) bool { return part == wanted })
	if skip {
		after = append(after, wanted)
	}
	plan.Steps = []change.Step{{Title: "Save the choice", Check: func(ctx context.Context) error {
		_, now, err := s.backupParts(ctx, name)
		if err == nil && !slices.Equal(left(now), left(parts)) {
			err = errBackupsChanged
		}
		return err
	}, Do: func(ctx context.Context, _ *change.Run) error {
		return s.Backups.Skip(ctx, user.Actor(), name, after)
	}}}
	return plan, nil
}

func (s *service) planBackUp(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	if _, err := s.Backups.Target(ctx); err != nil {
		return nil, err
	}
	second, err := s.Backups.Second(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	items := slices.Compact(slices.Sorted(slices.Values(c.GetBackUp().GetItems())))
	plan, everything := backupPlan("Back up everything"), len(items) == 0
	if everything {
		// The node comes last, so that its history has the backups of the apps.
		items = append(slices.Sorted(maps.Keys(all)), backup.Node)
		// It frees space, and copies. There may be a second place by the time it starts.
		plan.Locks = append(plan.Locks, copyLock)
	} else {
		var titles []string
		for _, name := range items {
			if _, ok := all[name]; !ok && name != backup.Node {
				return nil, fault.Missing("There is no app named %s.", name)
			}
			if err := s.moves(ctx, name); err != nil {
				return nil, fault.Newf("There is no backup of %s right now, because %w.", backupTitle(name, all[name]), err)
			}
			titles = append(titles, backupTitle(name, all[name]))
		}
		plan.Title = "Back up " + strings.Join(titles, ", ")
	}
	// It changes nothing that anybody could miss.
	plan.ReadOnly = true
	plan.Downtime = "An app stands still for the moment in which its last changes are copied."
	plan.Summary = text.Count(len(items), "backup is", "backups are") + " made."
	var failed []string
	for _, name := range items {
		title := backupTitle(name, all[name])
		plan.Steps = append(plan.Steps, change.Step{Title: "Back up " + title, Do: func(ctx context.Context, run *change.Run) error {
			if err := s.moves(ctx, name); err != nil { // It comes back by itself, so nothing has failed.
				run.Warn("There is no backup of " + title + " this time, because " + err.Error() + ".")
				return nil
			}
			err := s.incomplete(name)
			if err == nil {
				_, err = s.Backups.Save(ctx, name, false, run)
			}
			if err == nil || ctx.Err() != nil {
				return err
			}
			failed = append(failed, title)
			run.Warn(text.Sentence(err.Error()))
			return nil
		}})
	}
	var problems []error
	// attempt is a step whose failure keeps no other one from doing its part.
	attempt := func(step change.Step) change.Step {
		do := step.Do
		step.Do = func(ctx context.Context, run *change.Run) error {
			err := do(ctx, run)
			if err == nil || ctx.Err() != nil {
				return err
			}
			problems = append(problems, err)
			run.Warn(text.Sentence(err.Error()))
			return nil
		}
		return step
	}
	if c.GetBackUp().GetTest() {
		plan.Steps = append(plan.Steps, attempt(change.Step{Title: "Restore one backup for a test", Do: s.testLeastTested}))
	}
	plan.Steps = append(plan.Steps, attempt(change.Step{Title: "Remove backups that are too old", Do: func(ctx context.Context, run *change.Run) error {
		return s.Backups.Finish(ctx, run, everything)
	}}))
	// Whoever backs up a single app does not wait for the second place, or need it.
	if second != nil && everything {
		plan.Steps = append(plan.Steps, attempt(change.Step{Title: "Copy the backups to " + second.Title(), Frees: freeForCopies, Do: func(ctx context.Context, run *change.Run) error {
			return s.copyBackups(ctx, second, run)
		}}))
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Look whether all of it has worked", Do: func(context.Context, *change.Run) error {
		if len(failed) > 0 {
			problems = append([]error{fmt.Errorf("there is no complete backup of %s", strings.Join(failed, ", "))}, problems...)
		}
		return sentences(problems...)
	}})
	return plan, nil
}

// copyBackups copies the backups to the second place. That can take hours.
func (s *service) copyBackups(ctx context.Context, second *backup.Target, run *change.Run) error {
	// The page shows the backups of this run already.
	s.Events.Publish(nodekeepv1.Topic_TOPIC_BACKUPS)
	err := s.Backups.Copy(ctx, run)
	if err == nil || ctx.Err() != nil {
		return err
	}
	return fmt.Errorf("the copies at %s are not up to date: %w", second.Title(), err)
}

// sentences makes one error of several, for the user. It says each thing once.
func sentences(problems ...error) error {
	var lines []string
	for _, problem := range problems {
		if problem == nil {
			continue
		}
		if line := text.Sentence(problem.Error()); !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return errors.New(strings.Join(lines, " "))
}

// testLeastTested restores the backup whose last test was longest ago.
func (s *service) testLeastTested(ctx context.Context, run *change.Run) error {
	if err := s.Backups.Refresh(ctx); err != nil {
		return err
	}
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return err
	}
	if saved, ok := status.Untested(); ok {
		return s.Backups.Test(ctx, saved, run)
	}
	return nil
}

func (s *service) planTestBackup(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return nil, err
	}
	saved, ok := status.Untested()
	if id := c.GetTestBackup().GetId(); id != "" {
		if saved, err = status.Find(id); err != nil {
			return nil, err
		}
	} else if !ok {
		return nil, fault.New("There is no backup yet.")
	}
	title, err := s.titleOfItem(ctx, saved.Item)
	if err != nil {
		return nil, err
	}
	plan := backupPlan("Test the backup of " + title)
	plan.About = []store.Subject{subjectOfBackup(saved.Item)}
	plan.ReadOnly = true
	plan.Summary = "The backup of " + title + " from " + text.When(saved.At) + " can be restored."
	plan.Steps = []change.Step{{Title: "Restore it for a test, and compare all files", Do: func(ctx context.Context, run *change.Run) error {
		return s.Backups.Test(ctx, saved, run)
	}}}
	return plan, nil
}

func (s *service) titleOfItem(ctx context.Context, name string) (string, error) {
	app, _, err := s.Apps.Load(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return backupTitle(name, app), err
}

// backupFirst plans a backup of an item before a change that could damage its data. A place
// that does not answer must not keep anybody from closing a vulnerability.
func (s *service) backupFirst(ctx context.Context, item, title string, plan *change.Plan) error {
	_, err := s.Backups.Target(ctx)
	if errors.Is(err, backup.ErrNoTarget) {
		plan.Warnings = append(plan.Warnings, "There are no backups. Set them up first if the data of "+title+" matters.")
		return nil
	}
	if err != nil {
		return err
	}
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return err
	}
	if failure, ok := status.Failures[item]; ok {
		plan.Warnings = append(plan.Warnings, "Nodekeep makes no backup of "+title+" before, because the last one has failed: "+failure.Problem)
		return nil
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Back up " + title, Do: func(ctx context.Context, run *change.Run) error {
		if !run.Once("backup of " + item) {
			run.Log("This run has made one already.")
			return nil
		}
		if _, err := s.Backups.Save(ctx, item, true, run); err != nil {
			return errors.Join(err, s.Backups.Refresh(ctx))
		}
		s.readBackups(ctx, run)
		return nil
	}})
	plan.Locks = append(plan.Locks, backupLock)
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_BACKUPS)
	return nil
}
