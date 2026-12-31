package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/postgres"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// databaseLock is that of the only container that reads data in.
	databaseLock = "database"
	// The names of these facts are those of an app and its service, with a slash between them.
	factDatabaseTest = "database-test" // a databaseTest
	factOldDatabase  = "database-old"  // an oldDatabase
)

// databaseTest is what the last test of an upgrade has shown.
type databaseTest struct {
	At time.Time `json:"at"`
	// From and To are the images.
	From    string           `json:"from"`
	To      string           `json:"to"`
	Problem string           `json:"problem,omitempty"`
	Checks  []postgres.Check `json:"checks,omitempty"`
	// These are how long the parts took, in seconds.
	Write   uint32 `json:"write"`
	Read    uint32 `json:"read"`
	Compare uint32 `json:"compare"`
}

// oldDatabase is the volume that an upgrade has left alone, and Newer the one that it has made.
type oldDatabase struct {
	Volume string `json:"volume,omitempty"`
	Title  string `json:"title"`
	Newer  string `json:"newer"`
}

func databaseFact(app, service string) string { return app + "/" + service }

func majorOf(image, tag string) int {
	return postgres.Major(readImage(image).With(tag))
}

// supports returns the newest one among versions of PostgreSQL that an app from a template supports, or
// nothing. Only the apps that Nodekeep knows say something about that.
func supports(template, image string, tags []string) string {
	limit := 0
	if template != "" {
		// An app stays, also if this version of Nodekeep does not know its template any more.
		if known, err := findTemplate(template); err == nil {
			limit = known.Postgres
		}
	}
	for _, tag := range slices.Backward(tags) {
		if limit == 0 || majorOf(image, tag) <= limit {
			return tag
		}
	}
	return ""
}

// databaseOffers returns what each app with this image supports.
func (t *target) databaseOffers() (offers []*nodekeepv1.DatabaseOffer) {
	for _, workload := range t.workloads {
		if tag := supports(workload.template, t.image, t.versions.Majors); tag != "" {
			offers = append(offers, &nodekeepv1.DatabaseOffer{App: workload.name, Text: otherData(t.image, majorOf(t.image, tag))})
		}
	}
	return offers
}

// databases returns each PostgreSQL of an app.
func (s *service) databases(ctx context.Context, name string, app apps.App, definition apps.Definition) ([]*nodekeepv1.AppDatabase, error) {
	var databases []*nodekeepv1.AppDatabase
	for _, service := range definition.Services {
		if service.Database() != apps.Postgres {
			continue
		}
		major := postgres.Major(service.Image)
		database := &nodekeepv1.AppDatabase{Service: service.Name, Container: service.Container}
		if major > 0 {
			database.Title = fmt.Sprintf("PostgreSQL %d", major)
		}
		if last := postgres.LastFix(major, time.Now()); !last.IsZero() {
			database.LastFixTime = timestamppb.New(last)
		}
		check, err := store.OptionalFact[versionCheck](ctx, s.Store, factVersions, service.Image)
		if err != nil {
			return nil, err
		}
		// Without a version in its name, there is nothing to look for.
		database.Looked = check.Majors != nil || check.Local || major == 0
		if tag := supports(app.Template, service.Image, check.Majors); tag != "" {
			database.Newer = fmt.Sprintf("PostgreSQL %d", majorOf(service.Image, tag))
		}
		if database.Old, err = s.oldDatabase(ctx, name, service.Name, definition); err != nil {
			return nil, err
		}
		databases = append(databases, database)
	}
	return databases, nil
}

// oldDatabase returns what the upgrade of a database has left, or nil if there is nothing any more, or
// if the app uses it again. Without an answer of Docker, nobody knows, and the page of the app works also
// then.
func (s *service) oldDatabase(ctx context.Context, name, service string, definition apps.Definition) (*nodekeepv1.OldDatabase, error) {
	old, err := store.OptionalFact[oldDatabase](ctx, s.Store, factOldDatabase, databaseFact(name, service))
	if err != nil || old.Volume == "" || slices.ContainsFunc(definition.Volumes, func(v apps.Volume) bool { return v.Name == old.Volume }) {
		return nil, err
	}
	if _, err := s.Docker.Volume(ctx, old.Volume); errors.Is(err, docker.ErrNotFound) {
		return nil, nil //nolint:nilnil // Somebody has removed it.
	} else if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "cannot look for the old data of a database", "volume", old.Volume, "error", err)
		}
		return nil, ctx.Err()
	}
	return &nodekeepv1.OldDatabase{Volume: old.Volume, Title: old.Title}, nil
}

// forgetDatabases removes what the upgrades of the databases of an app have left, with all of its
// data. A volume that the app has not made stays, like when the app itself uses it.
func (s *service) forgetDatabases(ctx context.Context, name string) error {
	olds, err := store.Facts[oldDatabase](ctx, s.Store, factOldDatabase)
	if err != nil {
		return err
	}
	tests, err := store.Facts[databaseTest](ctx, s.Store, factDatabaseTest)
	if err != nil {
		return err
	}
	for fact, old := range olds {
		if !strings.HasPrefix(fact, databaseFact(name, "")) {
			continue
		}
		volume, err := s.Docker.Volume(ctx, old.Volume)
		if err == nil && volume.Project == name {
			err = s.Docker.RemoveVolume(ctx, old.Volume)
		}
		if err != nil && !errors.Is(err, docker.ErrNotFound) {
			return err
		}
		if err := s.Store.RemoveFact(ctx, factOldDatabase, fact); err != nil {
			return err
		}
	}
	for fact := range tests {
		if strings.HasPrefix(fact, databaseFact(name, "")) {
			err = errors.Join(err, s.Store.RemoveFact(ctx, factDatabaseTest, fact))
		}
	}
	return err
}

// upgrade is what Nodekeep knows about the way of a database to a newer version.
type upgrade struct {
	name, service string
	app           apps.App
	version       int // of the app
	definition    apps.Definition
	// image is the new one, and empty if there is none.
	before, image string
	// source and volume are where the data is now, and where it will be. A source with a slash is a
	// folder.
	source, volume string
	// place is where Nodekeep puts the new volume if it has moved that of now to another disk.
	place string
	// after is the app with the new version.
	after apps.App
	// labels are those of the new volume.
	labels    map[string]string
	container docker.Container
	server    postgres.Server
	move      postgres.Move
}

// findUpgrade looks at a database of an app. The error of problem says why its data cannot move. All
// that is known without it is there anyway.
func (s *service) findUpgrade(ctx context.Context, name, service string) (u upgrade, problem, err error) {
	u = upgrade{name: name, service: service}
	if u.app, u.version, err = s.loadApp(ctx, name); err != nil {
		return u, nil, err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return u, nil, err
	}
	if _, u.definition, err = s.Apps.Define(ctx, name, u.app.Compose, values); err != nil {
		return u, nil, err
	}
	database := u.definition.Service(service)
	if database == nil {
		return u, nil, fault.Missing("%s has no service %s.", u.app.Title, service)
	}
	if database.Database() != apps.Postgres {
		return u, nil, fault.Newf("The service %s is no PostgreSQL. Nodekeep moves only the data of that.", service)
	}
	u.before = database.Image
	check, err := store.OptionalFact[versionCheck](ctx, s.Store, factVersions, u.before)
	if err != nil {
		return u, nil, err
	}
	if tag := supports(u.app.Template, u.before, check.Majors); tag != "" {
		u.image = readImage(u.before).With(tag)
	}
	problem = s.fillUpgrade(ctx, &u, *database, values)
	if ctx.Err() != nil {
		return u, nil, ctx.Err()
	}
	// Everything else is the fault of the node, and not of the database.
	var public *fault.Error
	if problem != nil && !errors.As(problem, &public) {
		return u, nil, problem
	}
	return u, problem, nil
}

// problemAt is why the data of a database cannot move, with the place where somebody can solve that.
type problemAt struct {
	error
	place nodekeepv1.DatabaseProblemPlace
}

func (p problemAt) Unwrap() error { return p.error }

func inApp(format string, args ...any) error {
	return problemAt{fault.Newf(format, args...), nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_APP}
}

func inCompose(format string, args ...any) error {
	return problemAt{fault.Newf(format, args...), nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_COMPOSE}
}

// fillUpgrade finds out where the data is, and where it goes. It returns why that is not possible.
func (s *service) fillUpgrade(ctx context.Context, u *upgrade, database apps.Service, values map[string]string) error {
	major, pgdata := postgres.Major(u.before), database.Variable("PGDATA")
	folder := postgres.DataFolder(major, pgdata)
	mount := database.Mount(folder)
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(containers, func(c docker.Container) bool { return c.Stack == u.name && c.Service == u.service })
	if i >= 0 {
		u.container = containers[i]
	}
	var volume apps.Volume
	if mount != nil && mount.Volume != "" {
		volume = u.definition.Volumes[slices.IndexFunc(u.definition.Volumes, func(v apps.Volume) bool { return v.Key == mount.Volume })]
		u.source = volume.Name
	}
	if major == 0 {
		return inCompose("The name of the image does not say which version it is. Write one into the compose.yaml first, such as postgres:17.")
	}
	if i < 0 || !runs(u.container) {
		return inApp("The container %s does not run. Start %s first.", database.Container, u.app.Title)
	}
	detail, err := s.Docker.Inspect(ctx, u.container.ID)
	if err != nil {
		return err
	}
	// An image can have a volume of its own, which nobody has named, inside of the one of the app.
	real := apps.Service{}
	for _, item := range detail.Mounts {
		real.Mounts = append(real.Mounts, apps.Mount{Target: item.Target, Volume: cmp.Or(item.Volume, item.Path)})
	}
	place := real.Mount(folder)
	switch {
	case mount == nil || place == nil || place.Target != mount.Target:
		return inCompose("The compose.yaml has no volume at %s, where this PostgreSQL keeps its data.", folder)
	case mount.Volume == "":
		u.source = place.Volume
	case place.Volume != volume.Name:
		return inApp("The container uses another volume than the compose.yaml says. Restart the app first.")
	case mount.Part || volume.Placed:
		return inCompose("The volume %s has options of its own, which a new one cannot have. Give the database a plain volume first.", volume.Name)
	}
	if mount.Volume != "" {
		for _, other := range usersOf(volume.Name, containers) {
			if other.ID != u.container.ID {
				return inCompose("The volume %s belongs to %s too, so its data cannot move.", volume.Name, other.Name)
			}
		}
	}
	if database.Variable("POSTGRES_INITDB_WALDIR") != "" {
		return inCompose("This PostgreSQL has its log in a folder of its own, because of POSTGRES_INITDB_WALDIR. Nodekeep cannot move that.")
	}
	if u.server, err = s.Databases.Look(ctx, u.container.ID); err != nil {
		return inApp("The container %s does not answer. %s", database.Container, text.Sentence(err.Error()))
	}
	if refused := u.server.Refused(); refused != "" {
		return inApp("%s", refused)
	}
	if u.image == "" {
		return nil
	}
	return s.fillAfter(ctx, u, mount, pgdata, values)
}

// fillAfter makes the app with the new version, and what the move needs of it.
func (s *service) fillAfter(ctx context.Context, u *upgrade, mount *apps.Mount, pgdata string, values map[string]string) error {
	major := postgres.Major(u.image)
	move := apps.DatabaseMove{
		Service: u.service, Image: u.image, Before: u.before, From: mount.Target, To: postgres.MountFolder(major, pgdata, mount.Target), Volume: mount.Volume,
		Rename: func(name string) string { return postgres.VolumeName(name, major) },
	}
	changed, key, err := move.Move(u.app.Compose, values)
	if err != nil {
		return inCompose("%s", text.Sentence(err.Error()))
	}
	u.after = u.app
	u.after.Compose = changed
	_, definition, err := s.Apps.Define(ctx, u.name, changed, values)
	if err != nil {
		return err
	}
	database := definition.Service(u.service)
	i := slices.IndexFunc(definition.Volumes, func(v apps.Volume) bool { return v.Key == key })
	if database == nil || i < 0 {
		return inCompose("The compose.yaml does not say clearly where the data is.")
	}
	place := database.Mount(postgres.DataFolder(major, pgdata))
	if database.Image != u.image || place == nil || place.Volume != key {
		return inCompose("The compose.yaml does not say clearly where the data is.")
	}
	u.volume = definition.Volumes[i].Name
	if !definition.Volumes[i].External { // Compose has to know it as its own.
		u.labels = map[string]string{"com.docker.compose.project": u.name, "com.docker.compose.volume": key}
	}
	if _, err := s.Docker.Volume(ctx, u.volume); err == nil {
		return problemAt{fault.Newf("There is a volume %s already. Remove it first if nobody needs it.", u.volume), nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_VOLUME}
	} else if !errors.Is(err, docker.ErrNotFound) {
		return err
	}
	if there := u.definition.Placement.Volumes[u.source]; there != "" {
		u.place = filepath.Join(filepath.Dir(there), u.volume)
		if s.hasFiles(u.place) {
			return problemAt{fault.Newf("There is something at %s already. Remove it first if nobody needs it.", u.place), nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_STORAGE}
		}
	}
	resolved, err := s.Apps.Resolve(ctx, u.name, changed, values)
	if err != nil {
		return err
	}
	disks := []string{s.Platform.Dir, volumesDir}
	if folder := s.folderOf(ctx, u.source); folder != "" {
		disks[1] = folder
	}
	u.move = postgres.Move{
		Mover: s.Databases, Old: u.container.ID, Image: u.image, App: resolved, Service: u.service, Folder: s.Apps.Compose.Path(u.name),
		Target: place.Target, Disks: disks,
	}
	return s.enoughSpace(u)
}

// volumesDir has the volumes of Docker.
const volumesDir = "/var/lib/docker/volumes"

// folderOf returns where a volume is on the node, or nothing. A new one is on the same disk.
func (s *service) folderOf(ctx context.Context, volume string) string {
	if filepath.IsAbs(volume) {
		return ""
	}
	found, err := s.Docker.Volume(ctx, volume)
	if err != nil {
		return ""
	}
	return found.Folder
}

// enoughSpace checks that the disks have space for the data as SQL, and for the new files.
func (s *service) enoughSpace(u *upgrade) error {
	dump, files := u.move.Disks[0], u.move.Disks[1]
	other, err := host.OnOtherDisk(dump, files)
	if err != nil { // Without a disk to look at, the move itself still stops before it is full.
		return nil //nolint:nilerr // See above.
	}
	need := u.server.Bytes + postgres.Spare
	if !other {
		need += u.server.Bytes
	}
	for _, folder := range u.move.Disks {
		disk, err := host.Statfs(folder)
		if err == nil && disk.Available < need {
			return problemAt{fault.Newf("It needs %s of space, but the disk has only %s. Clean up the node, or make space in another way.", text.Size(need), text.Size(disk.Available)), nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_STORAGE}
		}
	}
	return nil
}

func (s *service) GetDatabaseUpgrade(ctx context.Context, req *connect.Request[nodekeepv1.GetDatabaseUpgradeRequest]) (*connect.Response[nodekeepv1.GetDatabaseUpgradeResponse], error) {
	name, service := req.Msg.GetApp(), req.Msg.GetService()
	u, problem, err := s.findUpgrade(ctx, name, service)
	if err != nil {
		return nil, err
	}
	databases, err := s.databases(ctx, name, u.app, u.definition)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetDatabaseUpgradeResponse{
		AppTitle: u.app.Title, SizeBytes: u.server.Bytes, Now: &nodekeepv1.DatabaseVersion{Title: postgres.Title(u.before), Image: u.before, Volume: u.source},
		Database: databases[slices.IndexFunc(databases, func(d *nodekeepv1.AppDatabase) bool { return d.GetService() == service })],
	}
	if problem != nil {
		response.Problem, response.ProblemPlace = text.Sentence(problem.Error()), nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_APP
		var at problemAt
		if errors.As(problem, &at) {
			response.ProblemPlace = at.place
		}
	}
	if u.image == "" {
		return connect.NewResponse(response), nil
	}
	response.Newer = &nodekeepv1.DatabaseVersion{Title: postgres.Title(u.image), Image: u.image, Volume: u.volume}
	if _, err := s.Backups.Target(ctx); err == nil {
		response.Backup = true
	} else if !errors.Is(err, backup.ErrNoTarget) {
		return nil, err
	}
	test, err := s.databaseTest(ctx, u)
	if err != nil || test == nil {
		return connect.NewResponse(response), err
	}
	response.Test = &nodekeepv1.DatabaseTest{CreateTime: timestamppb.New(test.At), Problem: test.Problem, WriteSeconds: test.Write, ReadSeconds: test.Read, CompareSeconds: test.Compare}
	states := map[postgres.State]nodekeepv1.DatabaseCheckState{
		postgres.Same: nodekeepv1.DatabaseCheckState_DATABASE_CHECK_STATE_SAME, postgres.Written: nodekeepv1.DatabaseCheckState_DATABASE_CHECK_STATE_WRITTEN,
		postgres.Different: nodekeepv1.DatabaseCheckState_DATABASE_CHECK_STATE_DIFFERENT,
	}
	for _, check := range test.Checks {
		response.Test.Checks = append(response.Test.Checks, &nodekeepv1.DatabaseCheck{Title: check.Title, Now: check.Now, Newer: check.Newer, State: states[check.State]})
	}
	return connect.NewResponse(response), nil
}

// databaseTest returns the last test with the versions of an upgrade, or nil.
func (s *service) databaseTest(ctx context.Context, u upgrade) (*databaseTest, error) {
	test, err := store.OptionalFact[databaseTest](ctx, s.Store, factDatabaseTest, databaseFact(u.name, u.service))
	if err != nil || test.From != u.before || test.To != u.image {
		return nil, err
	}
	return &test, nil
}

// wantedUpgrade returns the upgrade that somebody asks for, and the pin of its image.
func (s *service) wantedUpgrade(ctx context.Context, request *nodekeepv1.DatabaseUpgrade) (u upgrade, pin platform.Pin, warnings []string, err error) {
	u, problem, err := s.findUpgrade(ctx, request.GetApp(), request.GetService())
	if err := cmp.Or(err, problem); err != nil {
		return u, pin, nil, err
	}
	if u.image == "" {
		return u, pin, nil, change.Nothing("There is no newer version of this database.")
	}
	if wanted := request.GetImage(); wanted != "" && wanted != u.image {
		return u, pin, nil, fault.Newf("The newest version is %s now. Open the page again.", u.image)
	}
	reference, err := registry.Parse(u.image)
	if err != nil {
		return u, pin, nil, err
	}
	if pin, warnings, err = s.trusted(ctx, u.name, u.before, reference); err != nil {
		return u, pin, nil, err
	}
	u.move.Reference = pin.Reference(u.image)
	return u, pin, warnings, nil
}

// timed measures how long something takes, in whole seconds.
func timed(seconds *uint32, do func() error) error {
	begin := time.Now()
	err := do()
	*seconds += uint32(max(1, time.Since(begin).Round(time.Second)/time.Second)) //nolint:gosec // No step takes years.
	return err
}

// planTestDatabase tries an upgrade with a copy, while the app goes on. What does not work is a result,
// and no error.
func (s *service) planTestDatabase(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	u, pin, warnings, err := s.wantedUpgrade(ctx, c.GetTestDatabaseUpgrade())
	if err != nil {
		return nil, err
	}
	title := postgres.Title(u.image)
	test := databaseTest{From: u.before, To: u.image}
	plan := &change.Plan{
		Title: "Test the update of " + u.container.Name, ReadOnly: true, Subject: u.name, Warnings: warnings,
		Locks: []string{workloadLock(u.name), databaseLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS},
		Summary: "The data of " + u.container.Name + " works with " + title + ".", Back: "Remove the copy", Restored: u.app.Title + " runs as before.",
	}
	move := &u.move
	// step does a part. After a problem with the data, there is nothing left to try.
	step := func(title string, seconds *uint32, do func(context.Context) error) change.Step {
		return change.Step{Title: title, Do: func(ctx context.Context, run *change.Run) error {
			if test.Problem != "" {
				return nil
			}
			move.Log = run.Log
			err := timed(seconds, func() error { return do(ctx) })
			var problem postgres.Problem
			if errors.As(err, &problem) {
				test.Problem = string(problem)
				run.Warn(test.Problem)
				run.SetSummary("The update would not work. " + test.Problem)
				err = nil
			}
			return err
		}}
	}
	write := step("Write everything out, while "+u.app.Title+" runs", &test.Write, move.Write)
	write.Undo = func(ctx context.Context, _ *change.Run) error { return s.Databases.CleanUp(ctx) }
	plan.Steps = []change.Step{
		{Title: "Download " + title, Do: func(ctx context.Context, run *change.Run) error {
			return s.Platform.EnsureImage(ctx, u.image, pin, run.Log)
		}},
		write,
		step("Start "+title+" with an empty volume, and read it in", &test.Read, move.Read),
		step("Compare tables and rows", &test.Compare, func(ctx context.Context) error {
			if err := move.Compare(ctx); err != nil {
				return err
			}
			return move.Finish(ctx)
		}),
		{Title: "Remove the copy", Do: func(ctx context.Context, _ *change.Run) error {
			test.At, test.Checks = time.Now().UTC(), move.Checks()
			return errors.Join(s.Databases.CleanUp(ctx), s.Store.SaveFact(ctx, factDatabaseTest, databaseFact(u.name, u.service), test))
		}},
	}
	plan.Expect(func(ctx context.Context) error { return s.sameApp(ctx, u.name, u.version) })
	return plan, nil
}

// planUpgradeDatabase moves the data of a database to a newer version. Until the app starts with it, the
// old one stays as it is, and its volume stays also after that.
func (s *service) planUpgradeDatabase(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	u, pin, warnings, err := s.wantedUpgrade(ctx, c.GetUpgradeDatabase())
	if err != nil {
		return nil, err
	}
	test, err := s.databaseTest(ctx, u)
	if err != nil {
		return nil, err
	}
	name, title, move := u.name, u.app.Title, &u.move
	old, newer := postgres.Title(u.before), postgres.Title(u.image)
	definition, err := s.Apps.Definition(ctx, name, u.after)
	if err != nil {
		return nil, err
	}
	u.after.Images = usedPins(u.after.Images, definition)
	u.after.Images[u.image] = pin
	plan := &change.Plan{
		Title: "Update " + u.container.Name + " to " + newer, Subject: name, Warnings: warnings,
		Locks:  []string{workloadLock(name), databaseLock, volumeLock(u.volume)},
		Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_DOCKER, nodekeepv1.Topic_TOPIC_SECURITY},
		Undo:   restoreVersion(name, u.version), Whole: true, Back: "Go back to " + old, Restored: title + " runs with " + old + " again. Its data is as before.",
		Differences: []*nodekeepv1.Difference{{Label: u.container.Name, Before: u.before, After: u.image}, {Label: "Its data", Before: u.source, After: u.volume}},
		Summary:     title + " works with " + newer + ". The old data is still in " + u.source + ".",
	}
	switch {
	case test == nil:
		plan.Downtime = title + " stands still until all data is moved."
		plan.Warnings = append(plan.Warnings, "Nobody has tested it with this data yet. A test shows how long it takes, and "+title+" goes on meanwhile.")
	case test.Problem != "":
		plan.Warnings = append(plan.Warnings, "The last test has failed: "+test.Problem)
		fallthrough
	default:
		plan.Downtime = title + " stands still for less than a minute."
		if took := time.Duration(test.Write+test.Read+test.Compare) * time.Second; took >= time.Minute {
			plan.Downtime = title + " stands still for about " + text.Duration(took) + "."
		}
	}
	if err := s.backupFirst(ctx, name, title, plan); err != nil {
		return nil, err
	}
	move.Volume, move.Quiet = u.volume, true
	guard := s.repairer(name).guard(func(repair *nodekeepv1.RepairWorkload) { repair.NewVolume = u.volume })
	var stopped []string
	parts := []change.Step{
		{Title: "Stop " + title + ", and write everything out", Do: func(ctx context.Context, run *change.Run) error {
			containers, err := s.containersOf(ctx, name)
			if err != nil {
				return err
			}
			for _, container := range containers {
				if container.ID == u.container.ID || !active(container) {
					continue
				}
				stopped = append(stopped, container.Name)
				if err := s.stop(container)(ctx, run); err != nil {
					return err
				}
			}
			move.Log = run.Log
			return move.Write(ctx)
		}, Undo: func(ctx context.Context, _ *change.Run) error {
			return errors.Join(s.Databases.CleanUp(ctx), s.startNamed(ctx, name, stopped))
		}},
		{Title: "Start " + newer + " with an empty volume, and read it in", Do: func(ctx context.Context, run *change.Run) error {
			if u.place != "" {
				placement, err := s.Apps.Placement(ctx, name)
				if err != nil {
					return err
				}
				if err := s.Apps.SavePlacement(ctx, user.Actor(), name, placement.With(u.volume, "", u.place)); err != nil {
					return err
				}
				if err := s.System.MakeFolder(u.place); err != nil {
					return err
				}
			}
			if err := s.Docker.EnsureVolume(ctx, u.volume, u.place, u.labels); err != nil {
				return err
			}
			return move.Read(ctx)
		}, Undo: func(ctx context.Context, run *change.Run) error {
			return s.removeHalfDatabase(ctx, user.Actor(), name, u.volume, run)
		}},
		{Title: "Compare tables and rows", Do: func(ctx context.Context, run *change.Run) error {
			if err := move.Compare(ctx); err != nil {
				return err
			}
			for _, check := range move.Checks() {
				run.Logf("%s: %s, and %s", check.Title, check.Now, check.Newer)
			}
			if err := errors.Join(move.Finish(ctx), s.Databases.CleanUp(ctx)); err != nil {
				return err
			}
			if err := move.Untouched(ctx); err != nil {
				return err
			}
			// Now nobody can write into the old one any more.
			stopped = append(stopped, u.container.Name)
			return s.stop(u.container)(ctx, run)
		}},
		s.appStep("Start "+title+", and test it", name, u.after, &u.app),
		{Title: "Save the new version", Settles: true, Do: func(ctx context.Context, _ *change.Run) error {
			if err := s.Apps.Save(ctx, user.Actor(), name, u.after); err != nil {
				return err
			}
			left := oldDatabase{Volume: u.source, Title: old, Newer: u.volume}
			if filepath.IsAbs(u.source) { // Nobody can remove a folder under Docker.
				left.Volume = ""
			}
			return s.Store.SaveFact(ctx, factOldDatabase, databaseFact(name, u.service), left)
		}, Undo: func(ctx context.Context, _ *change.Run) error { return s.Apps.Save(ctx, user.Actor(), name, u.app) }},
	}
	for i := range parts {
		parts[i].Guard = guard
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Download " + newer, Do: func(ctx context.Context, run *change.Run) error {
		return s.Apps.Pull(ctx, name, u.after, run.Log)
	}})
	plan.Steps = append(append(plan.Steps, parts...), s.scanAgain(false))
	plan.Expect(func(ctx context.Context) error {
		// An undo removes the volume, so it must not be one of somebody else.
		if _, err := s.Docker.Volume(ctx, u.volume); err == nil {
			return fault.Newf("There is a volume %s in the meantime. Make the change again.", u.volume)
		} else if !errors.Is(err, docker.ErrNotFound) {
			return err
		}
		return s.sameApp(ctx, name, u.version)
	})
	return plan, nil
}

// removeHalfDatabase removes what an upgrade has left that did not get to its end. A volume that a
// container uses stays: the app has started with it.
func (s *service) removeHalfDatabase(ctx context.Context, actor, app, volume string, run *change.Run) error {
	if err := s.Databases.CleanUp(ctx); err != nil {
		return err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil || len(usersOf(volume, containers)) > 0 {
		return err
	}
	if err := s.Docker.RemoveVolume(ctx, volume); err != nil && !errors.Is(err, docker.ErrNotFound) {
		return err
	}
	return s.deleteMoved(ctx, actor, app, run, volume)
}

// planOldDatabase adds to the plan for an older version of an app what that means for the data of a
// PostgreSQL with another first number. The app goes back to the volume of that version, and the one of
// now goes away.
func (s *service) planOldDatabase(ctx context.Context, user store.User, name string, now, then apps.App, plan *change.Plan) error {
	before, err := s.Apps.Definition(ctx, name, now)
	if err != nil {
		return err
	}
	after, err := s.Apps.Definition(ctx, name, then)
	if err != nil {
		return err
	}
	for _, service := range after.Services {
		current := before.Service(service.Name)
		if service.Database() != apps.Postgres || current == nil || current.Database() != apps.Postgres || postgres.Major(service.Image) == postgres.Major(current.Image) {
			continue
		}
		// The versions can share a volume if somebody has changed only the image.
		title, left := "PostgreSQL "+strconv.Itoa(postgres.Major(service.Image)), volumesOnlyIn(before, after, *current, service)
		if len(left) == 0 {
			continue
		}
		for _, volume := range volumesOnlyIn(after, before, service, *current) {
			if _, err := s.Docker.Volume(ctx, volume); errors.Is(err, docker.ErrNotFound) {
				return fault.Newf("The volume %s with the data of %s is not there any more. Restore a backup from that time instead.", volume, title)
			} else if err != nil {
				return err
			}
		}
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("The database goes back to %s, and to its data from before the update. All that %s has saved since then is lost.", title, now.Title))
		made, err := store.OptionalFact[oldDatabase](ctx, s.Store, factOldDatabase, databaseFact(name, service.Name))
		if err != nil {
			return err
		}
		plan.Final = true
		if !slices.Contains(left, made.Newer) { // Somebody else has made it, so it stays.
			continue
		}
		plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_DOCKER)
		plan.Locks = append(plan.Locks, databaseLock, volumeLock(made.Newer))
		plan.Steps = append(plan.Steps, change.Step{Title: "Remove the newer data", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
			if err := s.removeHalfDatabase(ctx, user.Actor(), name, made.Newer, run); err != nil {
				run.Warn("The volume " + made.Newer + " is still there: " + err.Error())
			}
			return nil
		}})
	}
	return nil
}

// volumesOnlyIn returns the names of the volumes of a service that the same one of another version does not
// have.
func volumesOnlyIn(definition, other apps.Definition, service, same apps.Service) []string {
	names := func(definition apps.Definition, service apps.Service) (names []string) {
		for _, volume := range definition.Volumes {
			if slices.ContainsFunc(service.Mounts, func(mount apps.Mount) bool { return mount.Volume == volume.Key }) {
				names = append(names, volume.Name)
			}
		}
		return names
	}
	there := names(other, same)
	return slices.DeleteFunc(names(definition, service), func(name string) bool { return slices.Contains(there, name) })
}
