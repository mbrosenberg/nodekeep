package stack

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// portable is the disk that the fake node has not mounted.
const portable = "5a1e0f6c-0000-4000-8000-0000000000aa"

func onDisk(path string) *nodekeepv1.BackupTarget {
	return &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Disk: portable, Path: path}}}
}

func setTarget(target *nodekeepv1.SetBackupTarget) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetBackupTarget{SetBackupTarget: target}}
}

func backUp(items ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_BackUp{BackUp: &nodekeepv1.BackUp{Items: items}}}
}

func restoreApp(id string, beside bool) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreApp{RestoreApp: &nodekeepv1.RestoreApp{Id: id, Beside: beside}}}
}

func (b *browser) backups() *nodekeepv1.GetBackupsResponse {
	b.Helper()
	response, err := b.api.GetBackups(b.Context(), connect.NewRequest(&nodekeepv1.GetBackupsRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

// saved returns the backups of an item, newest first.
func (b *browser) saved(name string) []*nodekeepv1.Backup {
	b.Helper()
	for _, item := range b.backups().GetItems() {
		if item.GetName() == name {
			return item.GetBackups()
		}
	}
	return nil
}

// withBackups is admin with a place for backups, and a file of an app to write and read.
func withBackups(t *testing.T) (_ *Stack, _ *browser, photo string) {
	t.Helper()
	s, b := admin(t)
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: onDisk("/nodekeep")}))
	return s, b, filepath.Join(s.Engine.Folder("photos_data"), "albums", "holiday.txt")
}

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(file string) string {
	content, _ := os.ReadFile(file)
	return string(content)
}

func TestSetUpBackups(t *testing.T) {
	s, b := admin(t)
	if got := b.backups(); got.GetTarget() != nil || len(got.GetItems()) != 3 {
		t.Errorf("backups = %v", got)
	}
	b.refused(backUp())
	for name, target := range map[string]*nodekeepv1.BackupTarget{
		"No place":     {},
		"Unknown disk": {Place: &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Disk: "other", Path: "/x"}}},
		"Own folder":   {Place: &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Path: s.Host.Root + "/../state/backups"}}},
		"Option":       {Place: &nodekeepv1.BackupTarget_Server{Server: &nodekeepv1.BackupServer{Host: "-oProxyCommand=x", User: "backup", Path: "x"}}},
		"No key":       {Place: &nodekeepv1.BackupTarget_Bucket{Bucket: &nodekeepv1.BackupBucket{Endpoint: "s3.example.net", Name: "backups"}}},
		"Password":     {Place: &nodekeepv1.BackupTarget_RestUrl{RestUrl: "https://alex:secret@backup.example.net"}},
	} {
		t.Run(name, func(*testing.T) { b.refused(setTarget(&nodekeepv1.SetBackupTarget{Target: target})) })
	}
	options, err := b.api.GetBackupOptions(t.Context(), connect.NewRequest(&nodekeepv1.GetBackupOptionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if disks := options.Msg.GetDisks(); len(disks) != 1 || disks[0].GetId() != portable || disks[0].GetTitle() != "USB disk backup" || !strings.HasPrefix(options.Msg.GetPublicKey(), "ssh-ed25519 ") {
		t.Errorf("options = %v", options.Msg)
	}
	plan := b.plan(setTarget(&nodekeepv1.SetBackupTarget{Target: &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Server{Server: &nodekeepv1.BackupServer{Host: "backup.example.net", User: "backup", Path: "nodekeep"}}}}))
	if !slices.ContainsFunc(plan.GetDifferences(), func(d *nodekeepv1.Difference) bool { return strings.HasPrefix(d.GetAfter(), "SHA256:") }) {
		t.Errorf("the plan does not show the key of the server: %v", plan)
	}

	run := b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: onDisk("nodekeep")}))
	result, err := b.api.GetRunResult(t.Context(), connect.NewRequest(&nodekeepv1.GetRunResultRequest{RunId: run.GetId()}))
	if err != nil || result.Msg.GetValue() != "fake-recovery-key" {
		t.Errorf("result = %v, %v", result, err)
	}
	if got := b.backups().GetTarget().GetTitle(); got != "/nodekeep on USB disk backup" {
		t.Errorf("target = %q", got)
	}
	b.must(setTarget(&nodekeepv1.SetBackupTarget{}))
	if got := b.backups().GetTarget(); got != nil {
		t.Errorf("target = %v", got)
	}
}

// TestBackUpWhatMayNotStart has an app that runs although its file breaks a rule. Its data must be
// safe all the same.
func TestBackUpWhatMayNotStart(t *testing.T) {
	s, b, _ := withBackups(t)
	app := apps.App{Title: "Recipes", Compose: recipesFile + "    volumes: ['disk:/disk']\nvolumes: {disk: {driver_opts: {type: ext4, device: /dev/sdb1}}}\n"}
	if err := store.Save(t.Context(), s.Store, "test", platform.KindApp, "recipes", app); err != nil {
		t.Fatal(err)
	}
	b.must(backUp("recipes"))
	if saved := b.saved("recipes"); len(saved) != 1 {
		t.Errorf("backups = %v", saved)
	}
	if reason := b.refused(editApp(b.app("recipes"), app.Compose+"# mine\n")); !strings.Contains(reason, "a file system of the type") {
		t.Errorf("the change is refused with %q", reason)
	}
}

func TestBackUpAndRestore(t *testing.T) {
	s, b, photo := withBackups(t)
	before := read(photo)
	b.must(backUp())
	for _, item := range b.backups().GetItems() {
		if len(item.GetBackups()) != 1 || item.GetProblem() != "" {
			t.Errorf("item = %v", item)
		}
		if attempts := item.GetAttempts(); len(attempts) != 1 || !attempts[0].GetTime().AsTime().Equal(item.GetBackups()[0].GetCreateTime().AsTime()) {
			t.Errorf("attempts = %v", attempts)
		}
		if contents := item.GetContents(); (contents == nil) != (item.GetName() == "@node") || item.GetName() == "photos" && (contents.GetVolumes() != 1 || contents.GetSecrets() == 0) {
			t.Errorf("contents of %s = %v", item.GetName(), contents)
		}
	}
	if db := s.Engine.Find("photos-db"); db.Pauses() != 1 || db.Paused {
		t.Errorf("the database stood still %d times, and stands still: %v", db.Pauses(), db.Paused)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(s.Host.Root), "run", "backup*")); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_TestBackup{TestBackup: &nodekeepv1.TestBackup{}}})
	if test := b.saved("@node")[0]; test.GetTestTime() == nil || test.GetTestProblem() != "" {
		t.Errorf("the test of the node = %v", test)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_TestBackup{TestBackup: &nodekeepv1.TestBackup{Id: b.saved("photos")[0].GetId()}}})

	late := filepath.Join(filepath.Dir(photo), "late.txt")
	write(t, photo, "damaged")
	write(t, late, "late")
	s.Vault.Set("apps/photos", map[string]string{"DB_PASSWORD": "another"})
	run := b.must(restoreApp(b.saved("photos")[0].GetId(), false))
	if read(photo) != before || read(late) != "" {
		t.Errorf("after the restoration, the files have %q and %q", read(photo), read(late))
	}
	if got := s.Vault.Get("apps/photos")["DB_PASSWORD"]; got != "fake-password" {
		t.Errorf("the password is %q", got)
	}
	if !s.Engine.Find("photos-web").Running {
		t.Error("the app does not run")
	}
	if saved := b.saved("photos"); len(saved) != 2 || !saved[0].GetBeforeChange() {
		t.Errorf("backups = %v", saved)
	}
	b.undo(run)
	if read(photo) != "damaged" || read(late) != "late" {
		t.Errorf("after the undo, the files have %q and %q", read(photo), read(late))
	}
}

func TestRestoreThatFails(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(backUp("photos"))
	write(t, photo, "today")
	s.Engine.Break("ghcr.io/example/photos:2.4.0")
	id := b.begin(b.plan(restoreApp(b.saved("photos")[0].GetId(), false)))
	run, _ := b.follow(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || read(photo) != "today" {
		t.Errorf("run = %v, and the file has %q", run, read(photo))
	}
	// If the undo did not work either, this one would have the data of today.
	if saved := b.saved("photos"); len(saved) != 2 || !saved[0].GetBeforeChange() {
		t.Errorf("backups = %v", saved)
	}
}

// TestRestoreLeavesDataOfOthers restores an app that also sees the volume of another one.
func TestRestoreLeavesDataOfOthers(t *testing.T) {
	s, b, _ := withBackups(t)
	app := b.app("photos")
	compose := strings.Replace(app.GetCompose(), "data:/var/lib/postgresql", "data:/var/lib/postgresql, other:/other", 1)
	compose = strings.Replace(compose, "volumes:\n  data:", "volumes:\n  other: {external: true, name: recipes_data}\n  data:", 1)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose}}})
	b.must(backUp("photos"))
	recipes := filepath.Join(s.Engine.Folder("recipes_data"), "recipes.db")
	write(t, recipes, "newer")
	plan := b.plan(restoreApp(b.saved("photos")[0].GetId(), false))
	if !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool { return strings.Contains(warning, "recipes_data stays as it is") }) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	if run := b.finish(plan); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || read(recipes) != "newer" {
		t.Errorf("run = %v, and the other app has %q", run, read(recipes))
	}
}

// TestUnnamedVolume finds data that no backup has.
func TestUnnamedVolume(t *testing.T) {
	s, b, _ := withBackups(t)
	s.Engine.Attach("photos-db", strings.Repeat("4f", 32))
	if volumes := b.app("photos").GetVolumes(); len(volumes) != 2 || volumes[1].GetProblem() == "" || volumes[1].GetFolder() || !volumes[1].GetUnnamed() || volumes[1].GetUses()[0].GetContainer() != "photos-db" {
		t.Errorf("volumes = %v", volumes)
	}
	b.must(backUp("photos"))
	plan := b.plan(restoreApp(b.saved("photos")[0].GetId(), false))
	if !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool { return strings.HasPrefix(warning, "photos-db keeps data") }) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
}

// TestForgetRemovedApp gives the name of an app that is gone with its data to another one.
func TestForgetRemovedApp(t *testing.T) {
	_, b, _ := withBackups(t)
	b.must(backUp("photos"))
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SkipBackupParts{SkipBackupParts: &nodekeepv1.SkipBackupParts{App: "photos", Part: "photos_data", Skip: true}}})
	b.must(removeApp("photos", true))
	b.must(restoreApp(b.saved("photos")[0].GetId(), false))
	if volumes := b.app("photos").GetVolumes(); len(volumes) != 1 || volumes[0].GetSkipped() {
		t.Errorf("volumes = %v", volumes)
	}
}

func TestRestoreBeside(t *testing.T) {
	s, b, photo := withBackups(t)
	now := b.app("photos")
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{
		Name: "photos", Version: now.GetVersion(), Compose: now.GetCompose() + "# At https://photos.home.example.dev/\n",
	}}})
	b.must(backUp("photos"))
	write(t, photo, "today")
	run := b.must(restoreApp(b.saved("photos")[0].GetId(), true))
	copied := filepath.Join(s.Engine.Folder("photos-restored_data"), "albums", "holiday.txt")
	if read(photo) != "today" || read(copied) != "12 pictures\n" {
		t.Errorf("the files have %q and %q", read(photo), read(copied))
	}
	app := b.app("photos-restored")
	if len(app.GetRoutes()) != 1 || app.GetRoutes()[0].GetHost() != "photos-restored.home.example.dev" || !slices.Equal(app.GetRoutes()[0].GetGroups(), []string{platform.AdminGroup}) {
		t.Errorf("app = %v", app)
	}
	if !strings.Contains(app.GetCompose(), "https://photos-restored.home.example.dev/") {
		t.Errorf("the copy does not know its own address:\n%s", app.GetCompose())
	}
	b.undo(run)
	if s.Engine.Find("photos-web") == nil || s.Engine.Find("photos-restored-web") != nil {
		t.Error("the undo has not removed the copy alone")
	}
}

// TestRestoreBesideSharedFiles refuses to start a second app with the files of the first one.
func TestRestoreBesideSharedFiles(t *testing.T) {
	_, b, _ := withBackups(t)
	app := b.app("photos")
	compose := strings.TrimRight(app.GetCompose(), "\n")
	if !strings.HasSuffix(compose, "volumes:\n  data:") {
		t.Fatalf("the file is\n%s", compose)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose + " {driver_opts: {type: none, o: bind, device: /srv/photos}}"}}})
	b.must(backUp("photos"))
	b.refused(restoreApp(b.saved("photos")[0].GetId(), true))

	// The name of a volume can come from an anchor too.
	merged := "x-data: &data {external: true, name: photos_data}\n" + compose + " {<<: *data}"
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: b.app("photos").GetVersion(), Compose: merged}}})
	b.must(backUp("photos"))
	if got := b.refused(restoreApp(b.saved("photos")[0].GetId(), true)); !strings.Contains(got, "both would use the volume photos_data") {
		t.Errorf("a volume from an anchor: %q", got)
	}
}

func TestRestoreRemovedApp(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(backUp("photos"))
	b.must(removeApp("photos", true))
	_ = os.RemoveAll(filepath.Dir(s.Engine.Folder("photos_data")))
	b.must(restoreApp(b.saved("photos")[0].GetId(), false))
	if app := b.app("photos"); len(app.GetRoutes()) != 1 || read(photo) != "12 pictures\n" {
		t.Errorf("app = %v, and the file has %q", app, read(photo))
	}
}

func TestBackupLeavesOutParts(t *testing.T) {
	_, b, photo := withBackups(t)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SkipBackupParts{SkipBackupParts: &nodekeepv1.SkipBackupParts{App: "photos", Part: "photos_data", Skip: true}}})
	if volumes := b.app("photos").GetVolumes(); len(volumes) != 1 || !volumes[0].GetSkipped() || volumes[0].GetUses()[0].GetContainer() != "photos-db" {
		t.Errorf("volumes = %v", volumes)
	}
	b.must(backUp("photos"))
	write(t, photo, "today")
	plan := b.plan(restoreApp(b.saved("photos")[0].GetId(), false))
	if !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool { return strings.Contains(warning, "photos_data") }) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	b.finish(plan)
	if read(photo) != "today" {
		t.Errorf("the file has %q", read(photo))
	}
}

// TestSwitchParts leaves out one part after the other, and takes back only one of the changes.
func TestSwitchParts(t *testing.T) {
	_, b, _ := withBackups(t)
	app := b.app("photos")
	compose := strings.Replace(app.GetCompose(), "data:/var/lib/postgresql", "data:/var/lib/postgresql, /srv/albums:/albums", 1)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose}}})
	skip := func(part string, skip bool) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SkipBackupParts{SkipBackupParts: &nodekeepv1.SkipBackupParts{App: "photos", Part: part, Skip: skip}}}
	}
	want := func(skipped ...string) {
		t.Helper()
		var got []string
		for _, volume := range b.app("photos").GetVolumes() {
			if volume.GetSkipped() {
				got = append(got, volume.GetName())
			}
		}
		if !slices.Equal(got, skipped) {
			t.Errorf("skipped = %q, want %q", got, skipped)
		}
	}
	first := b.must(skip("photos_data", true))
	b.must(skip("/srv/albums", true))
	want("photos_data", "/srv/albums")
	b.undo(first)
	want("/srv/albums")
	b.must(skip("/srv/albums", false))
	want()
	b.refused(skip("photos_cache", true))
	b.refused(skip("photos_data", false))
}

// TestMissedBackups checks that the page of an app says nothing about missed backups if the job is off.
func TestMissedBackups(t *testing.T) {
	_, b, _ := withBackups(t)
	b.must(backUp("photos"))
	photos := func() *nodekeepv1.BackupItem {
		items := b.backups().GetItems()
		return items[slices.IndexFunc(items, func(item *nodekeepv1.BackupItem) bool { return item.GetName() == "photos" })]
	}
	if item := photos(); item.Missed == nil || item.GetMissed() != 0 {
		t.Errorf("item = %v", item)
	}
	b.must(saveJob("backup", &nodekeepv1.JobSettings{On: false, Schedule: daily("03:00")}))
	if item := photos(); item.Missed != nil {
		t.Errorf("while the job is off, item = %v", item)
	}
}

// TestRestoreReplacesLeftOutPart brings back a volume that the user does not back up any more.
func TestRestoreReplacesLeftOutPart(t *testing.T) {
	_, b, photo := withBackups(t)
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SkipBackupParts{SkipBackupParts: &nodekeepv1.SkipBackupParts{App: "photos", Part: "photos_data", Skip: true}}})
	write(t, photo, "today")
	run := b.must(restoreApp(id, false))
	if read(photo) != "12 pictures\n" {
		t.Errorf("after the restoration, the file has %q", read(photo))
	}
	b.undo(run)
	if read(photo) != "today" {
		t.Errorf("after the undo, the file has %q", read(photo))
	}
}

func TestRestoreWarnsOfWhatIsLeft(t *testing.T) {
	_, b, photo := withBackups(t)
	b.must(backUp("photos"))
	write(t, photo, "today")
	b.must(removeApp("photos", false))
	plan := b.plan(restoreApp(b.saved("photos")[0].GetId(), false))
	if !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool { return strings.Contains(warning, "the volume photos_data") }) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
}

func TestBackupBeforePatch(t *testing.T) {
	_, b, _ := withBackups(t)
	app := b.app("photos")
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: strings.Replace(app.GetCompose(), "photos:2.4.0", "photos:2.5.0", 1)}}})
	if saved := b.saved("photos"); len(saved) != 1 || !saved[0].GetBeforeChange() {
		t.Errorf("backups = %v", saved)
	}
}

func TestBackupThatFails(t *testing.T) {
	s, b, _ := withBackups(t)
	if err := os.RemoveAll(s.Host.Disk(portable)); err != nil {
		t.Fatal(err)
	}
	run, _ := b.apply(backUp("photos"))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	for _, item := range b.backups().GetItems() {
		if (item.GetProblem() != "") != (item.GetName() == "photos") {
			t.Errorf("item = %v", item)
		}
		if attempts := item.GetAttempts(); item.GetName() == "photos" && (len(attempts) != 1 || attempts[0].GetProblem() == "") {
			t.Errorf("attempts = %v", attempts)
		}
	}
	if b.backups().GetProblem() == "" {
		t.Error("nothing says that the place does not answer")
	}
	if s.Engine.Find("photos-db").Paused {
		t.Error("the app stands still")
	}
}

// TestBackupTestThatFails checks that the job does the rest nevertheless.
func TestBackupTestThatFails(t *testing.T) {
	s, b, _ := withBackups(t)
	s.Host.BrokenBackups = true
	run, _ := b.apply(&nodekeepv1.Change{Change: &nodekeepv1.Change_BackUp{BackUp: &nodekeepv1.BackUp{Test: true}}})
	last := run.GetSteps()[len(run.GetSteps())-1]
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || last.GetStatus() != nodekeepv1.StepStatus_STEP_STATUS_FAILED || !strings.Contains(run.GetSummary(), "damaged") {
		t.Errorf("run = %v", run)
	}
}

// newNode loses a node with everything on it, and returns another one, which has the backups of
// the first one. photo is a file of Photos.
func newNode(t *testing.T, meanwhile ...func(b *browser)) (s *Stack, photo string) {
	t.Helper()
	dir := t.TempDir()
	begin := func() *Stack {
		s, err := Start(t.Context(), dir, "", fstest.MapFS{"index.html": {}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		if err := s.Host.Plug(filmsDisk); err != nil {
			t.Fatal(err)
		}
		return s
	}
	s = begin()
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	b.must(keepDisk("films", films))
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: onDisk("nodekeep")}))
	photo = filepath.Join(s.Engine.Folder("photos_data"), "albums", "holiday.txt")
	write(t, photo, "24 pictures")
	for _, does := range meanwhile {
		does(b)
	}
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Second: true, Target: onDisk("copies")}))
	certificate, _ := fake.DeviceCertificate("nas.lan")
	s.Home.Put(nasPlace, fake.HomeDevice{Certificate: certificate})
	b.must(setRoute("", nasRoute(nil)))
	b.must(backUp())
	b.refused(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreNode{RestoreNode: &nodekeepv1.RestoreNode{}}})
	s.Close()
	for _, gone := range []string{"state", "volumes", "nodekeep-volumes", "docker.sock", "agent.sock", "node/srv", "node/etc/systemd", "node/proc/self/mounts"} {
		if err := os.RemoveAll(filepath.Join(dir, gone)); err != nil {
			t.Fatal(err)
		}
	}

	s = begin()
	for _, name := range []string{"photos-web", "photos-db", "recipes-web"} {
		s.Engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/containers/"+s.Engine.Find(name).ID(), nil))
	}
	if err := os.RemoveAll(filepath.Dir(s.Engine.Folder("photos_data"))); err != nil {
		t.Fatal(err)
	}
	for kind, name := range map[string]string{platform.KindSettings: "settings", platform.KindApp: "photos"} {
		if err := store.Remove(t.Context(), s.Store, actor, kind, name); err != nil {
			t.Fatal(err)
		}
	}
	// The secrets of the node can be from another moment than the backup of the app.
	s.Vault.Set("apps/photos", map[string]string{"DB_PASSWORD": "another"})
	return s, photo
}

func restoreNode(key string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreNode{RestoreNode: &nodekeepv1.RestoreNode{Source: &nodekeepv1.SetBackupTarget{Target: onDisk("copies"), RecoveryKey: key}}}}
}

const recoveryKey = "fake-recovery-key"

// TestRestoreNode brings a node back on another one, once.
func TestRestoreNode(t *testing.T) {
	t.Parallel()
	s, photo := newNode(t)
	b := open(t, s, fake.Alex)
	if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err != nil {
		t.Fatal(err)
	}
	b.visit("/auth/login")
	if read(photo) != "24 pictures" || b.app("photos").GetTitle() != "Photos" || len(b.saved("@node")) != 1 {
		t.Errorf("the file has %q, and the backups are %v", read(photo), b.backups())
	}
	if address := b.address("nas.home.example.dev"); address.GetDeviceCertificate() == nil || !strings.Contains(s.routes(t), `"url": "https://192.168.1.30:5001"`) {
		t.Errorf("the address of a device = %v", address)
	}
	if got := b.backups(); got.GetTarget().GetTitle() != "/copies on USB disk backup" || got.GetSecond() != nil {
		t.Errorf("the backups go to %v and %v", got.GetTarget(), got.GetSecond())
	}
	if got := s.Vault.Get("apps/photos")["DB_PASSWORD"]; got != "fake-password" {
		t.Errorf("the password is %q", got)
	}
	if disk := b.disks()["Films"]; len(disk.GetMounts()) != 1 {
		t.Errorf("the disk is %v", disk)
	}
	if _, err := s.Store.VerifyAudit(t.Context()); err != nil {
		t.Error(err)
	}
	if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err == nil || !strings.Contains(err.Error(), "is set up already") {
		t.Errorf("another restoration: %v", err)
	}
}

// TestRestoreNodeWithoutDisk has files at the place of a disk, which is not a reason to bring back
// nothing at all.
func TestRestoreNodeWithoutDisk(t *testing.T) {
	t.Parallel()
	s, photo := newNode(t)
	b := open(t, s, fake.Alex)
	left := filepath.Join(s.Host.Root, "srv/films/left.txt")
	if err := errors.Join(os.MkdirAll(filepath.Dir(left), 0o700), os.WriteFile(left, []byte("left"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err != nil {
		t.Fatal(err)
	}
	b.visit("/auth/login")
	if read(photo) != "24 pictures" || read(left) != "left" {
		t.Errorf("the files have %q and %q", read(photo), read(left))
	}
}

// TestRestoreNodeGoesOn has a first attempt that ends too early, in each part of it.
func TestRestoreNodeGoesOn(t *testing.T) {
	photos, recipes := "--project-name photos ", "--project-name recipes "
	for name, test := range map[string]struct {
		at moment
		// fails tells that something does not work then. Otherwise, the power fails.
		fails bool
		// meanwhile happens before the second attempt.
		meanwhile func(b *browser, photo string)
		// photo is what the file has in the end, if that is not from the backup.
		photo string
		// missing is what the run says in the end of an app that is not back.
		missing string
	}{
		"Before the settings are back": {at: before(resticBack, "nodekeep.db")},
		"OpenBao does not start":       {at: before(composeUp, "--project-name openbao "), fails: true},
		// The nightly job does that. The backup has nothing of the data.
		"A backup of the half": {at: before(composeUp, "--project-name traefik "), fails: true, meanwhile: func(b *browser, _ string) {
			b.visit("/auth/login")
			b.must(backUp())
		}},
		"The user goes on": {at: before(composeUp, "--project-name traefik "), fails: true, photo: "newer", meanwhile: func(b *browser, photo string) {
			b.visit("/auth/login")
			b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_BackUp{BackUp: &nodekeepv1.BackUp{Items: []string{"photos"}}}})
			saved := b.saved("photos")
			b.must(restoreApp(saved[len(saved)-1].GetId(), false))
			write(b.T, photo, "newer")
		}},
		"While files are written": {at: before(resticBack, "photos_data"), meanwhile: func(b *browser, photo string) {
			if err := os.MkdirAll(filepath.Dir(photo), 0o750); err != nil {
				b.Fatal(err)
			}
			write(b.T, photo, "half")
		}},
		"The user starts half of it": {at: before(resticBack, "photos_data"), photo: "half", missing: "these apps are not back: Photos.", meanwhile: func(b *browser, photo string) {
			if err := os.MkdirAll(filepath.Dir(photo), 0o750); err != nil {
				b.Fatal(err)
			}
			write(b.T, photo, "half")
			b.visit("/auth/login")
			app := b.app("photos")
			b.must(editApp(app, app.GetCompose()+"# new\n"))
			b.must(addApp(&nodekeepv1.AddApp{Name: "wiki", Title: "Wiki", Compose: "services: {web: {image: 'ghcr.io/example/wiki:1.0.0', container_name: wiki-web}}\n"}))
		}},
		"While an app starts":   {at: after(before(composeUp, photos)), photo: "newer"},
		"Before the second app": {at: before(composeUp, recipes), photo: "newer"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, photo := newNode(t)
			b := open(t, s, fake.Alex)
			s.life.onEvent(func(event string) error {
				if !test.at(event) {
					return nil
				}
				if test.fails {
					return errors.New("it does not work")
				}
				return errKilled
			})
			if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err == nil {
				t.Fatal("the first attempt has worked")
			}
			if test.fails {
				s.life.onEvent(nil)
			} else {
				b.restart(nil)
			}
			if test.meanwhile != nil {
				test.meanwhile(b, photo)
			} else if test.photo != "" {
				write(t, photo, test.photo)
			}
			if err := s.AsRoot(t.Context(), restoreNode("another key")); err == nil {
				t.Error("another key continues the restoration")
			}
			if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err != nil {
				t.Fatal(err)
			}
			b.visit("/auth/login")
			if got := read(photo); got != cmp.Or(test.photo, "24 pictures") {
				t.Errorf("the file has %q", got)
			}
			if got := s.Vault.Get("apps/photos")["DB_PASSWORD"]; got != "fake-password" {
				t.Errorf("the password is %q", got)
			}
			if runs, err := s.Store.LastRuns(t.Context(), "restore_node"); err != nil || strings.Contains(runs[""].Summary, "not back") != (test.missing != "") || !strings.Contains(runs[""].Summary, test.missing) {
				t.Errorf("runs = %+v, %v", runs, err)
			}
			b.photosRun()
			if c := s.Engine.Find("recipes-web"); c == nil || !c.Running {
				t.Errorf("Recipes does not run: %+v", c)
			}
			if got := b.backups(); got.GetTarget().GetTitle() != "/copies on USB disk backup" {
				t.Errorf("the backups go to %v", got.GetTarget())
			}
			if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err == nil || !strings.Contains(err.Error(), "is set up already") {
				t.Errorf("another restoration: %v", err)
			}
		})
	}
}

// TestSetUpInsteadOfRestoration sets a node up after a restoration that has not brought back the
// settings. It cannot go on then.
func TestSetUpInsteadOfRestoration(t *testing.T) {
	s := start(t)
	if err := store.Remove(t.Context(), s.Store, actor, platform.KindSettings, "settings"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(s.dir, "state", "restoration.json"), "{}")
	if err := s.AsRoot(t.Context(), &nodekeepv1.Change{Change: &nodekeepv1.Change_SetUp{SetUp: &nodekeepv1.SetUp{Settings: &nodekeepv1.Settings{
		Domain: "home.example.dev", Address: "192.168.1.10", Certificate: &nodekeepv1.Certificate{Method: "own"},
	}}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err == nil || !strings.Contains(err.Error(), "is set up already") {
		t.Errorf("the restoration: %v", err)
	}
}

// TestSecondPlace copies backups to another place, and restores from there once the first one
// is broken.
func TestSecondPlace(t *testing.T) {
	s, b, photo := withBackups(t)
	b.refused(setTarget(&nodekeepv1.SetBackupTarget{Second: true}))
	b.refused(setTarget(&nodekeepv1.SetBackupTarget{Second: true, Target: onDisk("/nodekeep")}))
	before := read(photo)
	b.must(backUp("photos"))
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Second: true, Target: onDisk("/copies")}))
	if second := b.backups().GetSecond(); second.GetTarget().GetTitle() != "/copies on USB disk backup" || second.GetCopyTime() == nil || second.GetProblem() != "" || second.GetStoredBytes() == 0 || second.GetTotalBytes() < second.GetFreeBytes() || second.GetFreeBytes() == 0 {
		t.Errorf("second place = %v", second)
	}
	b.must(backUp())

	swap := &nodekeepv1.Change{Change: &nodekeepv1.Change_SwapBackupTargets{SwapBackupTargets: &nodekeepv1.SwapBackupTargets{}}}
	disk := s.Host.Disk(portable)
	move := func(from, to string) {
		t.Helper()
		_ = os.Remove(filepath.Join(disk, to)) // The agent makes the folder, if there is none.
		if err := os.Rename(filepath.Join(disk, from), filepath.Join(disk, to)); err != nil {
			t.Fatal(err)
		}
	}
	// Without the backups in the second place, the first one stays the first one.
	move("copies", "gone")
	if run, _ := b.apply(swap); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if got := b.backups(); got.GetTarget().GetTitle() != "/nodekeep on USB disk backup" || got.GetSecond().GetTarget().GetTitle() != "/copies on USB disk backup" || got.GetProblem() != "" || len(b.saved("photos")) != 2 {
		t.Errorf("after a swap that has failed, the backups are %v", got)
	}
	move("gone", "copies")

	// The first place loses its backups.
	move("nodekeep", "broken")
	if run, _ := b.apply(backUp()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "the first place cannot be read") {
		t.Errorf("run = %v", run)
	}
	if got := b.backups(); got.GetProblem() == "" || got.GetSecond().GetProblem() == "" {
		t.Errorf("backups = %v", got)
	}
	b.must(swap)
	if got := b.backups(); got.GetTarget().GetTitle() != "/copies on USB disk backup" || got.GetSecond().GetTarget().GetTitle() != "/nodekeep on USB disk backup" || len(b.saved("photos")) != 2 {
		t.Errorf("backups = %v", got)
	}
	write(t, photo, "damaged")
	b.must(restoreApp(b.saved("photos")[0].GetId(), false))
	if read(photo) != before {
		t.Errorf("the file has %q", read(photo))
	}
	// The broken place is empty, and gets everything again.
	b.must(backUp())
	if second := b.backups().GetSecond(); second.GetCopyTime() == nil || second.GetProblem() != "" {
		t.Errorf("second place = %v", second)
	}

	// The backup of one app does not need the second place.
	move("nodekeep", "gone")
	write(t, filepath.Join(disk, "nodekeep"), "not a folder")
	b.must(backUp("photos"))
	if run, _ := b.apply(backUp()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || b.backups().GetProblem() != "" || b.backups().GetSecond().GetProblem() == "" {
		t.Errorf("run = %v, and the backups are %v", run, b.backups())
	}
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Second: true}))
	if got := b.backups(); got.GetSecond() != nil || got.GetTarget() == nil {
		t.Errorf("backups = %v", got)
	}
}

// TestSlowCopy goes on with other changes while the first copies take their time, and keeps
// the second place if somebody cancels them.
func TestSlowCopy(t *testing.T) {
	s, b, _ := withBackups(t)
	b.must(backUp("photos"))
	copying := make(chan struct{})
	s.Host.Copying = func(ctx context.Context) {
		close(copying)
		<-ctx.Done()
	}
	id := b.begin(b.plan(setTarget(&nodekeepv1.SetBackupTarget{Second: true, Target: onDisk("/copies")})))
	<-copying
	// Nothing frees the space of old backups while the copies read them, even if it is time to.
	const frees = "Free the space of old backups"
	status, err := store.OptionalFact[backup.Status](t.Context(), s.Store, "backup", "status")
	if err != nil {
		t.Fatal(err)
	}
	status.CleanedAt = time.Now().AddDate(0, -1, 0)
	if err := s.Store.SaveFact(t.Context(), "backup", "status", status); err != nil {
		t.Fatal(err)
	}
	if run, lines := b.apply(backUp("photos")); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || slices.Contains(lines, frees) {
		t.Errorf("run = %v, log: %q", run, lines)
	}
	for _, plan := range []*nodekeepv1.Plan{b.plan(backUp()), b.plan(setTarget(&nodekeepv1.SetBackupTarget{}))} {
		if _, err := b.api.ApplyPlan(t.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.GetId()})); connect.CodeOf(err) != connect.CodeAborted {
			t.Errorf("%s while the copies go on: %v", plan.GetTitle(), err)
		}
	}
	if _, err := b.api.CancelRun(t.Context(), connect.NewRequest(&nodekeepv1.CancelRunRequest{RunId: id})); err != nil {
		t.Fatal(err)
	}
	run, _ := b.follow(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(run.GetSummary(), "copies the rest") {
		t.Errorf("run = %v", run)
	}
	if second := b.backups().GetSecond(); second.GetTarget() == nil || second.GetCopyTime() != nil || second.GetProblem() != "" {
		t.Errorf("second place = %v", second)
	}

	// The nightly backup does not keep the other jobs waiting for its copies.
	copying = make(chan struct{})
	s.overdue(t, 0, "scan", "hardening", "versions")
	s.overdue(t, 25*time.Hour, "backup")
	if err := s.Agent.StartJobs(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-copying
	s.overdue(t, 25*time.Hour, "scan")
	if run := s.tick(b, "scan"); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("scan = %v", run)
	}
	b.cancel(b.job("backup").GetLastRun().GetId())
	if _, lines := b.follow(b.job("backup").GetLastRun().GetId()); !slices.Contains(lines, frees) {
		t.Errorf("the backup of everything has not freed the space: %q", lines)
	}

	s.Host.Copying = nil
	b.must(backUp())
	if second := b.backups().GetSecond(); second.GetCopyTime() == nil {
		t.Errorf("second place = %v", second)
	}
}
