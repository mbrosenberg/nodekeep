package stack

import (
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	oldData = "photos_data"
	newData = "photos_data_19"
	// moved is the Compose file of Photos after the update. Its comments and its form stay.
	moved = "image: postgres:19.0"
)

var photosDatabase = &nodekeepv1.DatabaseUpgrade{App: "photos", Service: "db", Image: "postgres:19.0"}

func upgradeDatabase(request *nodekeepv1.DatabaseUpgrade) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_UpgradeDatabase{UpgradeDatabase: request}}
}

func testDatabase(request *nodekeepv1.DatabaseUpgrade) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_TestDatabaseUpgrade{TestDatabaseUpgrade: request}}
}

func removeVolume(name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveVolume{RemoveVolume: &nodekeepv1.RemoveVolume{Name: name}}}
}

// withDatabase returns a node that knows about a newer PostgreSQL for Photos.
func withDatabase(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s, b := admin(t)
	b.scan(lookForVersions)
	return s, b
}

func (b *browser) database() *nodekeepv1.GetDatabaseUpgradeResponse {
	b.Helper()
	response, err := b.api.GetDatabaseUpgrade(b.Context(), connect.NewRequest(&nodekeepv1.GetDatabaseUpgradeRequest{App: "photos", Service: "db"}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func (b *browser) volumes() (names []string) {
	b.Helper()
	response, err := b.api.ListVolumes(b.Context(), connect.NewRequest(&nodekeepv1.ListVolumesRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, volume := range response.Msg.GetVolumes() {
		names = append(names, volume.GetName())
	}
	return names
}

// databaseAsBefore checks that Photos runs with the data of before, and that nothing else is left.
func (b *browser) databaseAsBefore() {
	b.Helper()
	b.photosRun()
	db := b.stack.Engine.Find("photos-db")
	if db == nil || db.Image != "postgres:18.1" || !slices.Equal(db.Volumes, []string{oldData}) {
		b.Errorf("photos-db = %+v", db)
	}
	if got := b.app("photos").GetCompose(); strings.Contains(got, moved) {
		b.Errorf("compose = %s", got)
	}
	if got := b.volumes(); slices.Contains(got, newData) || !slices.Contains(got, oldData) {
		b.Errorf("volumes = %v", got)
	}
	b.noCopy()
}

// noCopy checks that the container which reads the data in is gone, with what it has read.
func (b *browser) noCopy() {
	b.Helper()
	if b.stack.Engine.Find("nodekeep-upgrade") != nil {
		b.Error("the container of the new version is still there")
	}
	if got := b.volumes(); slices.ContainsFunc(got, func(name string) bool { return strings.HasPrefix(name, "nodekeep-upgrade") }) {
		b.Errorf("volumes = %v", got)
	}
}

func TestUpgradeDatabase(t *testing.T) {
	s, b := withDatabase(t)
	found := b.database()
	if found.GetProblem() != "" || found.GetNow().GetTitle() != "PostgreSQL 18.1" || found.GetNow().GetVolume() != oldData || found.GetNewer().GetImage() != "postgres:19.0" || found.GetNewer().GetVolume() != newData ||
		found.GetSizeBytes() != 640<<20 || found.GetBackup() || found.GetTest() != nil {
		t.Fatalf("found = %v", found)
	}
	if got := b.app("photos").GetDatabases(); len(got) != 1 || got[0].GetNewer() != "PostgreSQL 19" || got[0].GetLastFixTime() != nil || got[0].GetOld() != nil {
		t.Errorf("databases = %v", got)
	}

	web := s.Engine.Find("photos-web").ID()
	run := b.must(testDatabase(photosDatabase))
	if run.GetCanUndo() || s.Engine.Find("photos-web").ID() != web {
		t.Errorf("run = %v", run)
	}
	b.databaseAsBefore()
	test := b.database().GetTest()
	if test.GetProblem() != "" || test.GetWriteSeconds() == 0 || test.GetReadSeconds() == 0 || test.GetCompareSeconds() == 0 {
		t.Errorf("test = %v", test)
	}
	var titles []string
	for _, check := range test.GetChecks() {
		titles = append(titles, check.GetTitle())
		if check.GetState() != nodekeepv1.DatabaseCheckState_DATABASE_CHECK_STATE_SAME {
			t.Errorf("check = %v", check)
		}
	}
	for _, want := range []string{"Tables", "Rows", "Extensions", "PostgreSQL 19.0 starts and answers"} {
		if !slices.Contains(titles, want) {
			t.Errorf("checks = %q, without %q", titles, want)
		}
	}

	s.Engine.Insert(oldData)
	plan := b.plan(upgradeDatabase(photosDatabase))
	if plan.GetFinal() || !strings.Contains(strings.Join(plan.GetWarnings(), " "), "There are no backups.") {
		t.Errorf("plan = %v", plan)
	}
	run, lines := b.follow(b.begin(plan))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v, log:\n%s", run, strings.Join(lines, "\n"))
	}
	b.photosRun()
	b.noCopy()
	db := s.Engine.Find("photos-db")
	if !strings.HasPrefix(db.Image, "postgres:19.0") || !slices.Equal(db.Volumes, []string{newData}) || s.Engine.Rows(newData) != 212_407 {
		t.Errorf("photos-db = %+v with %d rows", db, s.Engine.Rows(newData))
	}
	if got := b.app("photos").GetCompose(); !strings.Contains(got, moved) || !strings.Contains(got, "[data_19:/var/lib/postgresql]") {
		t.Errorf("compose = %s", got)
	}
	databases := b.app("photos").GetDatabases()
	if len(databases) != 1 || databases[0].GetTitle() != "PostgreSQL 19" || databases[0].GetNewer() != "" || databases[0].GetOld().GetVolume() != oldData || databases[0].GetOld().GetTitle() != "PostgreSQL 18.1" {
		t.Errorf("databases = %v", databases)
	}
	if found := b.database(); found.GetNewer() != nil || found.GetProblem() != "" {
		t.Errorf("after the update: %v", found)
	}
	if log := strings.Join(lines, "\n"); strings.Contains(log, "fake-password") || !strings.Contains(log, "Photos stands still for less than a minute.") {
		t.Errorf("log = %s", log)
	}

	// The way back is without what the app has saved since then. That stays for a while.
	s.Engine.Insert(newData)
	back := b.plan(undo(run))
	if back.GetFinal() || !strings.Contains(strings.Join(back.GetWarnings(), " "), "What Photos has saved since then is not in it.") {
		t.Errorf("undo = %v", back)
	}
	b.undo(run)
	b.databaseAsBefore()
	if kept := b.onlyKept(); kept.GetTitle() != newData || kept.GetBlocked() != "" {
		t.Errorf("kept = %v", kept)
	}
	if s.Engine.Rows(oldData) != 212_407 {
		t.Errorf("the old data has %d rows", s.Engine.Rows(oldData))
	}
	if got := b.app("photos").GetDatabases(); got[0].GetNewer() != "PostgreSQL 19" || got[0].GetOld() != nil {
		t.Errorf("databases = %v", got)
	}

	// Without the old data, nothing leads back to it.
	run = b.must(upgradeDatabase(photosDatabase))
	b.must(removeVolume(oldData))
	if got := b.app("photos").GetDatabases(); got[0].GetOld() != nil {
		t.Errorf("databases = %v", got)
	}
	if got := b.refused(undo(run)); !strings.Contains(got, "is not there any more") {
		t.Errorf("undo = %q", got)
	}
	if db := s.Engine.Find("photos-db"); !slices.Equal(db.Volumes, []string{newData}) {
		t.Errorf("photos-db = %+v", db)
	}
}

// TestDatabaseDoesNotFit checks that a test says what does not work, and that an update stops then.
func TestDatabaseDoesNotFit(t *testing.T) {
	for name, test := range map[string]struct {
		how  func(e *fake.Engine)
		want string
	}{
		"An extension is missing": {func(e *fake.Engine) { e.Extend("vector") }, "vector"},
		"The data is refused": {func(e *fake.Engine) {
			e.Refuse("--file=/nodekeep/dump.sql", `column "oid" is reserved`)
		}, `Column "oid" is reserved.`},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := withDatabase(t)
			test.how(s.Engine)
			run := b.must(testDatabase(photosDatabase))
			if !strings.HasPrefix(run.GetSummary(), "The update would not work. ") {
				t.Errorf("run = %v", run)
			}
			b.databaseAsBefore()
			if got := b.database().GetTest(); !strings.Contains(got.GetProblem(), test.want) {
				t.Errorf("test = %v", got)
			}
			plan := b.plan(upgradeDatabase(photosDatabase))
			if !strings.Contains(strings.Join(plan.GetWarnings(), " "), "The last test has failed: ") {
				t.Errorf("plan = %v", plan)
			}
			run, _ = b.follow(b.begin(plan))
			if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.String(), strings.ReplaceAll(test.want, `"`, `\"`)) {
				t.Errorf("run = %v", run)
			}
			b.databaseAsBefore()
		})
	}
}

// TestDatabaseTestFails checks that trouble of the node is no result of a test.
func TestDatabaseTestFails(t *testing.T) {
	s, b := withDatabase(t)
	s.Engine.BreakDumps()
	run, _ := b.apply(testDatabase(photosDatabase))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if got := b.database().GetTest(); got != nil {
		t.Errorf("test = %v", got)
	}
	b.databaseAsBefore()
}

// TestDatabaseStartFails checks that the old state comes back also after the switch.
func TestDatabaseStartFails(t *testing.T) {
	s, b := withDatabase(t)
	s.Engine.Fail("postgres:19.0", fake.Failure{Says: []string{"FATAL: no"}, ExitCode: 1})
	run, _ := b.apply(upgradeDatabase(photosDatabase))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	b.databaseAsBefore()

	// A container of the app that did not run before does not run afterwards either.
	b.must(stop("photos", "photos-web"))
	b.apply(upgradeDatabase(photosDatabase))
	if s.Engine.Find("photos-web").Running {
		t.Error("photos-web runs")
	}
}

// TestDatabaseUpgradeIsInterrupted kills the agent at each moment of an update.
func TestDatabaseUpgradeIsInterrupted(t *testing.T) {
	starts := func(service string) moment { return before(composeUp, "--project-name "+service+" ") }
	for name, test := range map[string]struct {
		at   func() moment
		done bool
	}{
		"While the app stops":            {at: func() moment { return after(before("/stop")) }},
		"Before the new version starts":  {at: func() moment { return starts("nodekeep-upgrade") }},
		"While the new version starts":   {at: func() moment { return after(starts("nodekeep-upgrade")) }},
		"Before the app starts":          {at: func() moment { return starts("photos") }},
		"While the app starts":           {at: func() moment { return after(starts("photos")) }},
		"After the new version is saved": {at: func() moment { return after(after(after(starts("photos")))) }, done: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := withDatabase(t)
			at := test.at()
			if test.done {
				at = func(string) bool {
					app, _, err := store.Load[apps.App](t.Context(), s.Store, platform.KindApp, "photos")
					return err == nil && strings.Contains(app.Compose, moved)
				}
			}
			id := b.killDuring(upgradeDatabase(photosDatabase), at)
			b.restart(nil)
			run := b.repaired(id)
			if !test.done {
				if run.Status != store.RunFailed {
					t.Errorf("run = %+v", run)
				}
				b.databaseAsBefore()
				return
			}
			b.photosRun()
			b.noCopy()
			if db := s.Engine.Find("photos-db"); run.Status != store.RunSucceeded || !slices.Equal(db.Volumes, []string{newData}) {
				t.Errorf("run = %+v, photos-db = %+v", run, db)
			}
		})
	}
}

// TestDatabaseTestIsInterrupted checks that no copy of the data stays on the node.
func TestDatabaseTestIsInterrupted(t *testing.T) {
	_, b := withDatabase(t)
	id := b.killDuring(testDatabase(photosDatabase), after(before(composeUp, "nodekeep-upgrade")))
	b.restart(nil)
	b.repaired(id)
	b.databaseAsBefore()
}

func TestDatabaseUpgradeIsRefused(t *testing.T) {
	s, b := withDatabase(t)
	problem := func(want string, place nodekeepv1.DatabaseProblemPlace) {
		t.Helper()
		if got := b.refused(upgradeDatabase(photosDatabase)); !strings.Contains(got, want) {
			t.Errorf("refused = %q, want %q", got, want)
		}
		if got := b.database(); !strings.Contains(got.GetProblem(), want) || got.GetProblemPlace() != place {
			t.Errorf("problem = %q at %v, want %q at %v", got.GetProblem(), got.GetProblemPlace(), want, place)
		}
	}
	for want, request := range map[string]*nodekeepv1.DatabaseUpgrade{
		"has no service":                      {App: "photos", Service: "cache"},
		"is no PostgreSQL":                    {App: "photos", Service: "web"},
		"The newest version is postgres:19.0": {App: "photos", Service: "db", Image: "postgres:20.0"},
		"There is no app":                     {App: "nothing", Service: "db"},
		"postgres:19.0 now. Open the page":    {App: "photos", Service: "db", Image: "postgres:18.2"},
	} {
		for _, change := range []*nodekeepv1.Change{upgradeDatabase(request), testDatabase(request)} {
			if got := b.refused(change); !strings.Contains(got, want) {
				t.Errorf("%v: %q, want %q", request, got, want)
			}
		}
	}

	s.Engine.Grow(1 << 50)
	problem("of space, but the disk has only", nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_STORAGE)
	s.Engine.Grow(1 << 20)

	s.Engine.Attach("recipes-web", oldData)
	problem("The volume photos_data belongs to recipes-web too", nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_COMPOSE)
	s.Engine.Alter("recipes-web", func(c *fake.Container) { c.Volumes = nil })

	s.Engine.Refuse("'administrator'", "the database system is starting up")
	problem("The database system is starting up.", nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_APP)
	s.Engine.Refuse("'administrator'", "")

	b.must(stop("photos", "photos-db"))
	problem("does not run", nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_APP)
}

// TestDatabaseVolumeExists checks that nothing gets into a volume with the data of somebody else.
func TestDatabaseVolumeExists(t *testing.T) {
	s, b := withDatabase(t)
	plan := b.plan(upgradeDatabase(photosDatabase))
	if err := os.MkdirAll(s.Engine.Folder(newData), 0o700); err != nil {
		t.Fatal(err)
	}
	run, _ := b.follow(b.begin(plan))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !slices.Contains(b.volumes(), newData) {
		t.Errorf("run = %v", run)
	}
	b.photosRun()
	if got := b.refused(upgradeDatabase(photosDatabase)); !strings.Contains(got, "There is a volume photos_data_19 already.") {
		t.Errorf("refused = %q", got)
	}
	if got := b.database(); got.GetProblemPlace() != nodekeepv1.DatabaseProblemPlace_DATABASE_PROBLEM_PLACE_VOLUME || got.GetNewer().GetVolume() != newData {
		t.Errorf("database = %v", got)
	}
}

// TestOneDatabaseAtATime checks that two changes of a database do not meet.
func TestOneDatabaseAtATime(t *testing.T) {
	s, b := withDatabase(t)
	first, second := b.plan(testDatabase(photosDatabase)), b.plan(upgradeDatabase(photosDatabase))
	held, met := make(chan struct{}), make(chan struct{})
	s.life.onEvent(func(event string) error {
		if strings.Contains(event, "nodekeep-upgrade") && strings.Contains(event, composeUp) {
			close(met)
			<-held
		}
		return nil
	})
	id := b.begin(first)
	<-met
	if _, err := b.api.ApplyPlan(b.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: second.GetId()})); connect.CodeOf(err) != connect.CodeAborted {
		t.Errorf("ApplyPlan() = %v", err)
	}
	s.life.onEvent(nil)
	close(held)
	if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("run = %v", run)
	}
}

// TestDatabaseLimits checks what Nodekeep offers: nothing that an app does not support, and a warning
// for a version without security fixes.
func TestDatabaseLimits(t *testing.T) {
	s, b := admin(t)
	const compose = "services:\n  server:\n    image: ghcr.io/example/photos:2.4.0\n  database:\n    image: postgres:14.20\n    environment: {POSTGRES_PASSWORD: \"${PASSWORD}\"}\n    volumes: [\"data:/var/lib/postgresql/data\"]\nvolumes: {data: {}}\n"
	s.tags("docker.io/library/postgres", "14.20", "18.1", "18.2", "19.0")
	b.must(addApp(&nodekeepv1.AddApp{Name: "files", Template: "nextcloud", Compose: compose, Values: []*nodekeepv1.SecretValue{{Name: "PASSWORD"}}}))
	if databases := b.app("files").GetDatabases(); len(databases) != 1 || databases[0].GetLooked() || databases[0].GetNewer() != "" {
		t.Errorf("before the first look, databases = %v", databases)
	}
	// Another app with the same image has no limit.
	b.must(addApp(&nodekeepv1.AddApp{Name: "budget", Compose: compose, Values: []*nodekeepv1.SecretValue{{Name: "PASSWORD"}}}))
	b.scan(lookForVersions)
	databases := b.app("files").GetDatabases()
	if len(databases) != 1 || databases[0].GetNewer() != "PostgreSQL 18" || !databases[0].GetLooked() {
		t.Fatalf("databases = %v", databases)
	}
	if last := databases[0].GetLastFixTime(); last == nil || last.AsTime().Format(time.DateOnly) != "2026-11-12" {
		t.Errorf("last fix = %v", last)
	}
	offers := map[string]string{}
	for _, offer := range b.checked("postgres:14.20").GetDatabaseOffers() {
		offers[offer.GetApp()] = offer.GetText()
	}
	if want := map[string]string{"files": "PostgreSQL 18 is there. Its data does not fit.", "budget": "PostgreSQL 19 is there. Its data does not fit."}; !maps.Equal(offers, want) {
		t.Errorf("offers = %v, want %v", offers, want)
	}
	if got := b.checked("postgres:14.20").GetOtherData(); got != "" {
		t.Errorf("other data = %q", got)
	}
	// From PostgreSQL 18 on, the volume is one folder higher.
	run := b.must(upgradeDatabase(&nodekeepv1.DatabaseUpgrade{App: "files", Service: "database"}))
	if got := b.app("files").GetCompose(); !strings.Contains(got, "image: postgres:18.2") || !strings.Contains(got, "data_18:/var/lib/postgresql\"") {
		t.Errorf("compose = %s", got)
	}
	b.must(removeApp("files", true))
	if got := b.volumes(); slices.ContainsFunc(got, func(name string) bool { return strings.HasPrefix(name, "files_") }) {
		t.Errorf("after %v, volumes = %v", run, got)
	}
}

// TestDatabaseOffersPerApp checks that an app which supports nothing newer does not hide what another
// one with the same image can get.
func TestDatabaseOffersPerApp(t *testing.T) {
	s, b := admin(t)
	const compose = "services:\n  database:\n    image: postgres:18.7\n    environment: {POSTGRES_PASSWORD: \"${PASSWORD}\"}\n    volumes: [\"data:/var/lib/postgresql\"]\nvolumes: {data: {}}\n"
	s.tags("docker.io/library/postgres", "18.7", "19.0")
	for name, template := range map[string]string{"files": "nextcloud", "budget": ""} {
		b.must(addApp(&nodekeepv1.AddApp{Name: name, Template: template, Compose: compose, Values: []*nodekeepv1.SecretValue{{Name: "PASSWORD"}}}))
	}
	b.scan(lookForVersions)
	if got := b.checked("postgres:18.7").GetDatabaseOffers(); len(got) != 1 || got[0].GetApp() != "budget" || got[0].GetText() != "PostgreSQL 19 is there. Its data does not fit." {
		t.Errorf("offers = %v", got)
	}
	if got := b.app("files").GetDatabases()[0]; got.GetNewer() != "" || !got.GetLooked() {
		t.Errorf("database = %v", got)
	}
}

// TestAppWithOldDatabaseWithoutDocker checks that the page of an app opens also while nobody knows
// whether its old data is still there.
func TestAppWithOldDatabaseWithoutDocker(t *testing.T) {
	s, b := withDatabase(t)
	b.must(upgradeDatabase(photosDatabase))
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "docker") {
			return errors.New("no answer")
		}
		return nil
	})
	if got := b.app("photos").GetDatabases(); len(got) != 1 || got[0].GetTitle() != "PostgreSQL 19" || got[0].GetOld() != nil {
		t.Errorf("without Docker, databases = %v", got)
	}
	if got := b.app("photos").GetVolumes(); len(got) != 1 || got[0].GetProblem() == "" || len(got[0].GetUses()) != 1 {
		t.Errorf("without Docker, volumes = %v", got)
	}
	s.life.onEvent(nil)
	if got := b.app("photos").GetDatabases(); got[0].GetOld().GetVolume() != oldData {
		t.Errorf("databases = %v", got)
	}
}

// TestDatabaseIsWrittenMeanwhile checks that an update stops if something writes into the old data after
// it was written out, and that a test does not mind.
func TestDatabaseIsWrittenMeanwhile(t *testing.T) {
	s, b := withDatabase(t)
	s.life.onEvent(func(event string) error {
		if strings.Contains(event, "--project-name nodekeep-upgrade ") && strings.Contains(event, composeUp) {
			s.Engine.Insert(oldData)
		}
		return nil
	})
	b.must(testDatabase(photosDatabase))
	if got := b.database().GetTest(); got.GetProblem() != "" {
		t.Errorf("test = %v", got)
	}
	run, _ := b.apply(upgradeDatabase(photosDatabase))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "has written into the database in the meantime.") {
		t.Errorf("run = %v", run)
	}
	s.life.onEvent(nil)
	b.databaseAsBefore()
}

// TestLabelHidesNothing checks that an image cannot hide its containers with the label of the one that
// moves data.
func TestLabelHidesNothing(t *testing.T) {
	s, b := admin(t)
	s.Engine.Alter("wiki", func(c *fake.Container) { c.Project = "nodekeep-upgrade" })
	response, err := b.api.ListWorkloads(b.Context(), connect.NewRequest(&nodekeepv1.ListWorkloadsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(response.Msg.GetUnmanaged(), func(c *nodekeepv1.Container) bool { return c.GetName() == "wiki" }) {
		t.Errorf("unmanaged = %v", response.Msg.GetUnmanaged())
	}
}

func TestDatabaseNeedsAnAdministrator(t *testing.T) {
	s, b := withDatabase(t)
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	if _, err := sam.api.GetDatabaseUpgrade(sam.Context(), connect.NewRequest(&nodekeepv1.GetDatabaseUpgradeRequest{App: "photos", Service: "db"})); err == nil {
		t.Error("Sam sees the database")
	}
	for _, change := range []*nodekeepv1.Change{upgradeDatabase(photosDatabase), testDatabase(photosDatabase)} {
		if _, err := sam.api.PlanChange(sam.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change})); err == nil {
			t.Errorf("Sam can plan %v", change)
		}
	}
	b.photosRun()
}

// TestDatabaseWithBackup checks that the update begins with a backup if there is a place for one.
func TestDatabaseWithBackup(t *testing.T) {
	_, b, _ := withBackups(t)
	b.scan(lookForVersions)
	if !b.database().GetBackup() {
		t.Error("the page does not promise a backup")
	}
	before := len(b.saved("photos"))
	run := b.must(upgradeDatabase(photosDatabase))
	if got := len(b.saved("photos")); got != before+1 {
		t.Errorf("run = %v, and there are %d backups", run, got)
	}
}

// TestDatabasePlaces checks from where the data can move, and that Nodekeep refuses the rest.
func TestDatabasePlaces(t *testing.T) {
	s, b := admin(t)
	folder := t.TempDir()
	database := func(image, environment, mounts, volumes string) string {
		return "services:\n  db:\n    image: " + image + "\n    environment: {POSTGRES_PASSWORD: \"${PASSWORD}\"" + environment + "}\n    volumes: [" + mounts + "]\nvolumes: {" + volumes + "}\n"
	}
	const data = "\"data:/var/lib/postgresql\""
	for name, test := range map[string]struct {
		compose, want string
	}{
		"plain":    {compose: database("postgres:18.1", "", data, "data: {}")},
		"folder":   {compose: database("postgres:18.1", "", "\""+folder+":/var/lib/postgresql\"", "data: {}")},
		"nowhere":  {compose: database("postgres:18.1", "", "\"data:/backups\"", "data: {}"), want: "The compose.yaml has no volume at /var/lib/postgresql/18/docker"},
		"placed":   {compose: database("postgres:18.1", "", data, "data: {driver_opts: {type: tmpfs, device: tmpfs}}"), want: "has options of its own"},
		"secret":   {compose: database("\"postgres:${VERSION}\"", "", data, "data: {}"), want: "The version of its image is in Secrets."},
		"wal":      {compose: database("postgres:18.1", ", POSTGRES_INITDB_WALDIR: /log", data, "data: {}"), want: "POSTGRES_INITDB_WALDIR"},
		"nonumber": {compose: database("postgres", "", data, "data: {}"), want: "The name of the image does not say which version it is."},
	} {
		b.must(addApp(&nodekeepv1.AddApp{Name: name, Compose: test.compose, Values: []*nodekeepv1.SecretValue{{Name: "PASSWORD"}, {Name: "VERSION", Value: "18.1"}}}))
		b.scan(lookForVersions)
		change := upgradeDatabase(&nodekeepv1.DatabaseUpgrade{App: name, Service: "db"})
		if test.want != "" {
			if got := b.refused(change); !strings.Contains(got, test.want) {
				t.Errorf("%s: %q, want %q", name, got, test.want)
			}
			continue
		}
		run := b.must(change)
		if db := s.Engine.Find(name + "-db"); !strings.HasPrefix(db.Image, "postgres:19.0") || len(db.Volumes) != 1 || !strings.HasSuffix(db.Volumes[0], "_19") {
			t.Errorf("%s: %+v", name, db)
		}
		if old := b.app(name).GetDatabases()[0].GetOld(); (old == nil) != (name == "folder") {
			t.Errorf("%s: old = %v", name, old)
		}
		b.undo(run)
		if got := b.volumes(); slices.ContainsFunc(got, func(volume string) bool { return strings.HasSuffix(volume, "_19") }) {
			t.Errorf("%s: volumes = %v", name, got)
		}
	}
}

// TestDatabaseHasOtherUsers checks that an update does not lose what a program outside of the app
// writes in the meantime. A copy is no reason to stop it.
func TestDatabaseHasOtherUsers(t *testing.T) {
	s, b := withDatabase(t)
	s.Engine.Connect(1)
	b.must(testDatabase(photosDatabase))
	run, _ := b.apply(upgradeDatabase(photosDatabase))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "Something outside of this app is still connected to the database.") {
		t.Errorf("run = %v", run)
	}
	b.databaseAsBefore()
}

// TestNewDatabaseWasUsed keeps what the app has saved if the agent comes back long after it was
// interrupted.
func TestNewDatabaseWasUsed(t *testing.T) {
	s, b := withDatabase(t)
	id := b.killDuring(upgradeDatabase(photosDatabase), after(before(composeUp, "--project-name photos ")))
	s.Engine.Age(time.Hour)
	b.restart(nil)
	b.repaired(id)
	b.photosRun()
	if db := s.Engine.Find("photos-db"); !slices.Equal(db.Volumes, []string{oldData}) || !slices.Contains(b.volumes(), newData) {
		t.Errorf("photos-db = %+v, volumes = %v", db, b.volumes())
	}
}

// TestMovedDatabase updates a database whose data has moved to another disk. The new data goes there too,
// and nothing of it stays after an update that fails, or that somebody takes back.
func TestMovedDatabase(t *testing.T) {
	s, b := withDatabase(t)
	if err := s.Host.Plug(filmsDisk); err != nil {
		t.Fatal(err)
	}
	b.must(keepDisk("films", films))
	s.Host.SetSpace("/srv/films", 100<<30, 50<<30)
	b.must(moveData("films", "photos"))
	newer := s.place("/srv/films/nodekeep-volumes/" + newData)
	gone := func() {
		t.Helper()
		b.databaseAsBefore()
		if isThere(newer) || !isThere(s.place(volumeOnFilms)) {
			t.Error("the disk has the new data, or misses the old one")
		}
	}
	id := b.killDuring(upgradeDatabase(photosDatabase), after(before("docker POST", "/volumes/create")))
	b.restart(nil)
	b.repaired(id)
	gone()

	run := b.must(upgradeDatabase(photosDatabase))
	if !isThere(newer) || !slices.Contains(s.Engine.Find("photos-db").Volumes, newData) {
		t.Error("the new data is not beside the old one")
	}
	options, err := b.api.GetMoveOptions(t.Context(), connect.NewRequest(&nodekeepv1.GetMoveOptionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if photos := options.Msg.GetApps()[0]; len(photos.GetParts()) != 1 || len(photos.GetStays()) != 1 || photos.GetStays()[0].GetText() != "The volume photos_data stays, because the app does not use it any more." || photos.GetStays()[0].GetDisk() != "films" {
		t.Errorf("app = %v", photos)
	}
	b.must(undo(run))
	gone()
}
