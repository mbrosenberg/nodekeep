package stack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func removeSecret(path, name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSecret{RemoveSecret: &nodekeepv1.RemoveSecret{Path: path, Name: name}}}
}

func removePerson(id string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePerson{RemovePerson: &nodekeepv1.RemovePerson{Id: id}}}
}

func restoreKept(id string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreKept{RestoreKept: &nodekeepv1.RestoreKept{Id: id}}}
}

func removeKept(id string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveKept{RemoveKept: &nodekeepv1.RemoveKept{Id: id}}}
}

func (b *browser) kept() []*nodekeepv1.Kept {
	b.Helper()
	response, err := b.api.ListKept(b.Context(), connect.NewRequest(&nodekeepv1.ListKeptRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg.GetKept()
}

// onlyKept returns the one removed thing.
func (b *browser) onlyKept() *nodekeepv1.Kept {
	b.Helper()
	kept := b.kept()
	if len(kept) != 1 {
		b.Fatalf("kept = %v", kept)
	}
	return kept[0]
}

// ageKept lets the time of all removed things be over.
func (b *browser) ageKept() {
	b.Helper()
	facts, err := store.Facts[map[string]any](b.Context(), b.stack.Store, "kept")
	if err != nil {
		b.Fatal(err)
	}
	for id, fact := range facts {
		fact["until"] = time.Now().Add(-time.Hour)
		if err := b.stack.Store.SaveFact(b.Context(), "kept", id, fact); err != nil {
			b.Fatal(err)
		}
	}
}

// nothingAside fails if a removed file waits anywhere, or a secret of a removed thing.
func (b *browser) nothingAside() {
	b.Helper()
	if kept := b.kept(); len(kept) > 0 {
		b.Errorf("kept = %v", kept)
	}
	for _, top := range []string{b.stack.place("/srv"), b.stack.place("/srv/films"), b.stack.dir} {
		if left, _ := filepath.Glob(filepath.Join(top, "nodekeep-volumes", ".removed", "*")); len(left) > 0 {
			b.Errorf("left = %q", left)
		}
	}
	if left := b.stack.Vault.Paths("removed-"); len(left) > 0 {
		b.Errorf("left in OpenBao = %q", left)
	}
}

func (b *browser) runNow(id string) *nodekeepv1.Run {
	b.Helper()
	run, _ := b.follow(id)
	return run
}

func TestKeptVolume(t *testing.T) {
	s, b := admin(t)
	letter := filepath.Join(s.Engine.Folder("nobody_data"), "letter.txt")
	put(t, letter, "Dear Sam")
	if plan := b.plan(removeVolume("nobody_data")); plan.GetFinal() || len(plan.GetWarnings()) > 0 {
		t.Errorf("plan = %v", plan)
	}
	run := b.must(removeVolume("nobody_data"))
	if isThere(letter) || slices.Contains(b.volumes(), "nobody_data") {
		t.Error("the volume is still there")
	}
	item := b.onlyKept()
	days := run.GetKeptUntil().AsTime().Sub(time.Now()).Hours() / 24
	if days < 6.9 || days > 7 || !run.GetCanUndo() || !item.GetEndTime().AsTime().Equal(run.GetKeptUntil().AsTime()) {
		t.Errorf("run = %v", run)
	}
	if item.GetKind() != nodekeepv1.KeptKind_KEPT_KIND_VOLUME || item.GetTitle() != "nobody_data" || item.GetRunId() != run.GetId() || item.GetSizeBytes() == 0 || item.GetActor() != "Alex Example (user-alex)" || item.GetBlocked() != "" {
		t.Errorf("kept = %v", item)
	}

	// The name is free, and what has it now stays.
	if err := s.Engine.CreateVolume("nobody_data"); err != nil {
		t.Fatal(err)
	}
	put(t, letter, "Dear Robin")
	if got := b.refused(undo(run)); !strings.Contains(got, "There is a volume named nobody_data already") {
		t.Errorf("refused = %q", got)
	}
	if got := b.onlyKept().GetBlocked(); !strings.Contains(got, "nobody_data") {
		t.Errorf("blocked = %q", got)
	}
	if got := content(t, letter); got != "Dear Robin" {
		t.Errorf("letter = %q", got)
	}
	second := b.must(removeVolume("nobody_data"))
	b.undo(run)
	if got := content(t, letter); got != "Dear Sam" {
		t.Errorf("letter = %q", got)
	}
	if b.runNow(run.GetId()).GetCanUndo() {
		t.Error("the run can be undone twice")
	}

	// Somebody needs the space now.
	b.must(removeKept(b.onlyKept().GetId()))
	if now := b.runNow(second.GetId()); now.GetCanUndo() || now.GetKeptUntil() != nil {
		t.Errorf("run = %v", now)
	}
	b.nothingAside()
	b.refused(removeKept("nothing"))
	b.refused(restoreKept("../../etc"))

	// The agent goes on with what it has begun to delete, and nobody gets half of it back.
	b.must(removeVolume("nobody_data"))
	facts, err := store.Facts[map[string]any](t.Context(), s.Store, "kept")
	if err != nil {
		t.Fatal(err)
	}
	for id, fact := range facts {
		fact["state"] = "ending"
		if err := s.Store.SaveFact(t.Context(), "kept", id, fact); err != nil {
			t.Fatal(err)
		}
		b.refused(restoreKept(id))
	}
	b.tidyMoves()
	b.nothingAside()
	if err := s.Engine.CreateVolume("nobody_data"); err != nil {
		t.Fatal(err)
	}

	third := b.must(removeVolume("nobody_data"))
	b.tidyMoves()
	b.onlyKept()
	b.ageKept()
	b.tidyMoves()
	b.nothingAside()
	b.refused(undo(third))
}

// TestKeptBelongsToAdministrators checks who sees removed things, and who gets at them.
func TestKeptBelongsToAdministrators(t *testing.T) {
	s, b := admin(t)
	b.must(removeVolume("nobody_data"))
	id := b.onlyKept().GetId()
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	if _, err := sam.api.ListKept(t.Context(), connect.NewRequest(&nodekeepv1.ListKeptRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("ListKept() = %v", err)
	}
	for _, change := range []*nodekeepv1.Change{restoreKept(id), removeKept(id)} {
		if _, err := sam.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("PlanChange() = %v", err)
		}
	}
	folders, _ := filepath.Glob(filepath.Join(s.dir, "*", "nodekeep-volumes", ".removed", id))
	more, _ := filepath.Glob(filepath.Join(s.dir, "nodekeep-volumes", ".removed", id))
	if folders = append(folders, more...); len(folders) != 1 {
		t.Fatalf("folders = %q", folders)
	}
	for _, folder := range []string{folders[0], filepath.Dir(folders[0]), filepath.Dir(filepath.Dir(folders[0]))} {
		if info, err := os.Stat(folder); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v", folder, info, err)
		}
	}
}

// photosAre fails unless Photos is as before its removal.
func (b *browser) photosAre(app *nodekeepv1.App, photo string) {
	b.Helper()
	now := b.app("photos")
	if now.GetCompose() != app.GetCompose() || len(now.GetRoutes()) != len(app.GetRoutes()) || now.GetTitle() != app.GetTitle() {
		b.Errorf("app = %v", now)
	}
	if got := b.stack.Vault.Get("apps/photos")["DB_PASSWORD"]; got != "fake-password" {
		b.Errorf("password = %q", got)
	}
	if got := read(photo); got != "12 pictures\n" {
		b.Errorf("photo = %q", got)
	}
	b.photosRun()
}

func TestKeptApp(t *testing.T) {
	s, b := admin(t)
	app, photo := b.app("photos"), filepath.Join(s.Engine.Folder("photos_data"), picture)
	put(t, photo, "12 pictures\n")
	run := b.must(removeApp("photos", true))
	if len(s.Vault.Get("apps/photos")) > 0 || isThere(photo) || slices.Contains(b.volumes(), "photos_data") || b.workload("photos") != nil {
		t.Error("something of the app is still there")
	}
	facts, err := store.Facts[json.RawMessage](t.Context(), s.Store, "kept")
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		if strings.Contains(string(fact), "fake-password") {
			t.Error("the database has a secret")
		}
	}
	item := b.onlyKept()
	if item.GetKind() != nodekeepv1.KeptKind_KEPT_KIND_APP || item.GetTitle() != "Photos" || item.GetKey() != "photos" || run.GetKeptUntil() == nil {
		t.Errorf("kept = %v", item)
	}

	// Another app has the name. It gets nothing of the old one, and nothing of the old one gets lost.
	b.must(addApp(&nodekeepv1.AddApp{Name: "photos", Title: "Other", Compose: "services:\n  web:\n    image: ghcr.io/example/links:1.0.0\n    volumes: ['data:/data']\nvolumes: {data: {}}\n"}))
	if isThere(photo) {
		t.Error("the other app has the old data")
	}
	b.refused(undo(run))
	if b.onlyKept().GetBlocked() == "" {
		t.Error("it is not blocked")
	}
	b.must(removeApp("photos", true))
	b.undo(run)
	b.photosAre(app, photo)
	b.must(removeKept(b.onlyKept().GetId()))
	b.nothingAside()

	// Without its data, the rest comes back as well.
	run = b.must(removeApp("photos", false))
	if !isThere(photo) || s.Vault.Get("apps/photos")["DB_PASSWORD"] == "" {
		t.Error("the data is gone")
	}
	b.undo(run)
	b.photosAre(app, photo)

	// The time is over for a removed app like for all others.
	b.must(removeApp("photos", true))
	b.ageKept()
	b.tidyMoves()
	b.nothingAside()
}

// TestKeptAppOnDisk removes an app with data on another disk, which stays there.
func TestKeptAppOnDisk(t *testing.T) {
	s, b := withData(t)
	b.must(moveData("films", "photos"))
	run := b.must(removeApp("photos", true))
	if isThere(s.place(volumeOnFilms)) {
		t.Error("the data is still there")
	}
	if left, _ := filepath.Glob(s.place("/srv/films/nodekeep-volumes/.removed/*/photos_data/" + picture)); len(left) != 1 {
		t.Errorf("the data on the disk is %q", left)
	}
	if got := b.onlyKept().GetDisks(); !slices.Contains(got, "Films") {
		t.Errorf("disks = %q", got)
	}
	b.undo(run)
	b.isMoved()
	b.photosWork()
	b.nothingAside()
}

// TestRemovalIsInterrupted kills the agent at each moment of a removal. Then the app is as before.
func TestRemovalIsInterrupted(t *testing.T) {
	for name, at := range map[string]moment{
		"Before the containers go": before(composeDown),
		"While the containers go":  after(before(composeDown)),
		"Before the volumes go":    before("docker DELETE", "/volumes/photos_data"),
		"While the volumes go":     after(before("docker DELETE", "/volumes/photos_data")),
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			app, photo := b.app("photos"), filepath.Join(s.Engine.Folder("photos_data"), picture)
			put(t, photo, "12 pictures\n")
			run := b.interrupted(removeApp("photos", true), at)
			if run.Status != store.RunFailed || run.UndoneBy == "" {
				t.Errorf("run = %+v", run)
			}
			b.photosAre(app, photo)
			b.nothingAside()
		})
	}
}

// TestReturnIsInterrupted kills the agent while an app comes back. The rest of it follows.
func TestReturnIsInterrupted(t *testing.T) {
	for name, at := range map[string]moment{
		"Before the volumes are there": before("docker POST", "/volumes/create"),
		"While the volumes come back":  after(before("docker POST", "/volumes/create")),
		"Before the app starts":        before(composeUp, "--project-name photos "),
		"While the app starts":         after(before(composeUp, "--project-name photos ")),
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			app, photo := b.app("photos"), filepath.Join(s.Engine.Folder("photos_data"), picture)
			put(t, photo, "12 pictures\n")
			run := b.must(removeApp("photos", true))
			b.interrupted(undo(run), at)
			b.photosAre(app, photo)
			b.nothingAside()
			if b.runNow(run.GetId()).GetCanUndo() {
				t.Error("the run can be undone twice")
			}
		})
	}
}

// TestVolumeRemovalFails has an engine that does not remove the volume. Its files come back.
func TestVolumeRemovalFails(t *testing.T) {
	s, b := admin(t)
	letter := filepath.Join(s.Engine.Folder("nobody_data"), "letter.txt")
	put(t, letter, "Dear Sam")
	s.life.onEvent(func(event string) error {
		if before("docker DELETE", "/volumes/nobody_data")(event) {
			return os.ErrDeadlineExceeded
		}
		return nil
	})
	if run, _ := b.apply(removeVolume("nobody_data")); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || run.GetKeptUntil() != nil {
		t.Errorf("run = %v", run)
	}
	s.life.onEvent(nil)
	if got := content(t, letter); got != "Dear Sam" {
		t.Errorf("letter = %q", got)
	}
	b.nothingAside()
}

func TestKeptFiles(t *testing.T) {
	_, b, folder := withArchive(t)
	top := inFolder("/srv/films", "")
	put(t, filepath.Join(folder, "series", "first.mkv"), "first")
	run := b.must(removeFiles(top, "series", "notes.txt"))
	if got := b.filesIn(top); got != "holidays" {
		t.Errorf("files = %q", got)
	}
	item := b.onlyKept()
	if item.GetKind() != nodekeepv1.KeptKind_KEPT_KIND_FILES || item.GetFolder().GetFolder() != "/srv/films" || !slices.Equal(item.GetNames(), []string{"series", "notes.txt"}) || !slices.Equal(item.GetDisks(), []string{"Films"}) {
		t.Errorf("kept = %v", item)
	}
	put(t, filepath.Join(folder, "notes.txt"), "new")
	if got := b.refused(undo(run)); !strings.Contains(got, "notes.txt") {
		t.Errorf("refused = %q", got)
	}
	if isThere(filepath.Join(folder, "series")) {
		t.Error("a part of it is back")
	}
	second := b.must(removeFiles(top, "notes.txt"))
	b.undo(run)
	if got := b.filesIn(top); got != "holidays series notes.txt" {
		t.Errorf("files = %q", got)
	}
	if content(t, filepath.Join(folder, "notes.txt")) == "new" {
		t.Error("it is the other file")
	}
	b.refused(undo(second))

	// Nothing shows what is aside, and nobody gets there with Files.
	if _, err := b.listFiles(inFolder("/srv/films", "nodekeep-volumes")); err == nil {
		t.Error("Files shows what is aside")
	}

	// The folder is gone meanwhile.
	third := b.must(removeFiles(inFolder("/srv/films", "series"), "first.mkv"))
	b.must(removeFiles(top, "series"))
	b.refused(undo(third))
	if len(b.kept()) != 3 {
		t.Errorf("kept = %v", b.kept())
	}
	b.isTidy()
}

// TestFileRemovalIsInterrupted kills the agent after one of two files is aside.
func TestFileRemovalIsInterrupted(t *testing.T) {
	_, b, folder := withArchive(t)
	top := inFolder("/srv/films", "")
	put(t, filepath.Join(folder, "series", "first.mkv"), "first")
	id := b.killDuring(removeFiles(top, "series", "notes.txt"), func(string) bool { return !isThere(filepath.Join(folder, "series")) })
	b.restart(nil)
	b.repaired(id)
	if got := b.filesIn(top); got != "holidays series notes.txt" {
		t.Errorf("files = %q", got)
	}
	b.nothingAside()
}

// TestKeptReplacedFile keeps what an upload replaces.
func TestKeptReplacedFile(t *testing.T) {
	_, b, folder := withArchive(t)
	top, notes := inFolder("/srv/films", ""), filepath.Join(folder, "notes.txt")
	was := content(t, notes)
	if _, err := b.upload(top, "notes.txt", "another", true); err != nil || content(t, notes) != "another" {
		t.Fatalf("upload() = %v", err)
	}
	item := b.onlyKept()
	if item.GetTitle() != "notes.txt" || item.GetRunId() != "" || item.GetBlocked() == "" {
		t.Errorf("kept = %v", item)
	}
	b.refused(restoreKept(item.GetId()))
	b.must(removeFiles(top, "notes.txt"))
	b.must(restoreKept(item.GetId()))
	if got := content(t, notes); got != was {
		t.Errorf("notes = %q", got)
	}
}

func TestKeptPerson(t *testing.T) {
	_, b := admin(t)
	sam := b.somebody("sam")
	run := b.must(removePerson(sam.GetId()))
	if got := b.somebody("sam"); got.GetKeptUntil() == nil || got.GetKeptId() == "" || got.GetName() != sam.GetName() {
		t.Errorf("person = %v", got)
	}
	b.refused(removePerson(sam.GetId()))
	b.refused(savePerson(sam))

	// Somebody else can have the user name.
	b.must(savePerson(&nodekeepv1.Person{Name: "Sam Example", Username: "sam", Email: "other@example.com"}))
	if got := b.refused(undo(run)); !strings.Contains(got, "sam") {
		t.Errorf("refused = %q", got)
	}
	for _, person := range b.people().GetPeople() {
		if person.GetEmail() == "other@example.com" {
			b.must(removePerson(person.GetId()))
		}
	}
	b.undo(run)
	back := 0
	for _, person := range b.people().GetPeople() {
		if person.GetId() == sam.GetId() && person.GetKeptUntil() == nil && person.GetUsername() == "sam" && person.GetEmail() == sam.GetEmail() && slices.Equal(person.GetGroups(), sam.GetGroups()) {
			back++
		}
	}
	if back != 1 {
		t.Errorf("people = %v", b.people().GetPeople())
	}

	b.must(removePerson(sam.GetId()))
	b.ageKept()
	b.tidyMoves()
	if b.somebody("sam") != nil {
		t.Error("the person is still there")
	}
	b.nothingAside()
}

func TestKeptGroup(t *testing.T) {
	_, b := admin(t)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_AddGroup{AddGroup: &nodekeepv1.AddGroup{Title: "Good friends"}}})
	sam := b.somebody("sam")
	sam.Groups = append(sam.Groups, "good-friends")
	b.must(savePerson(sam))
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveGroup{RemoveGroup: &nodekeepv1.RemoveGroup{Name: "good-friends"}}})
	if got := b.somebody("sam").GetGroups(); slices.Contains(got, "good-friends") {
		t.Errorf("groups = %q", got)
	}
	b.undo(run)
	if got := b.somebody("sam").GetGroups(); !slices.Equal(got, sam.GetGroups()) {
		t.Errorf("groups = %q, want %q", got, sam.GetGroups())
	}
	b.nothingAside()
}

func TestKeptSecret(t *testing.T) {
	s, b := admin(t)
	b.must(setSecret("apps/photos", "OTHER", "very secret"))
	run := b.must(removeSecret("apps/photos", "OTHER"))
	if _, ok := s.Vault.Get("apps/photos")["OTHER"]; ok || run.GetKeptUntil() == nil {
		t.Errorf("run = %v", run)
	}
	facts, err := store.Facts[json.RawMessage](t.Context(), s.Store, "kept")
	if err != nil || len(facts) != 1 {
		t.Fatalf("facts = %v, %v", facts, err)
	}
	for _, fact := range facts {
		if strings.Contains(string(fact), "very secret") {
			t.Error("the database has the value")
		}
	}
	secrets, err := b.api.ListSecrets(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
	if err != nil || strings.Contains(secrets.Msg.String(), "removed-") {
		t.Errorf("secrets = %v, %v", secrets, err)
	}
	b.must(setSecret("apps/photos", "OTHER", "newer"))
	if got := b.refused(undo(run)); !strings.Contains(got, "OTHER") {
		t.Errorf("refused = %q", got)
	}
	b.must(removeSecret("apps/photos", "OTHER"))
	b.undo(run)
	if got := s.Vault.Get("apps/photos")["OTHER"]; got != "very secret" {
		t.Errorf("value = %q", got)
	}
	b.must(removeKept(b.onlyKept().GetId()))
	b.nothingAside()
}

func TestKeptBackupPlace(t *testing.T) {
	_, b := admin(t)
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: onDisk("nodekeep")}))
	run := b.must(setTarget(&nodekeepv1.SetBackupTarget{}))
	if b.backups().GetTarget() != nil || b.onlyKept().GetKind() != nodekeepv1.KeptKind_KEPT_KIND_BACKUP_PLACE {
		t.Errorf("kept = %v", b.kept())
	}
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: onDisk("other")}))
	b.refused(undo(run))
	b.must(setTarget(&nodekeepv1.SetBackupTarget{}))
	b.undo(run)
	if got := b.backups().GetTarget().GetTitle(); !strings.Contains(got, "nodekeep") {
		t.Errorf("target = %q", got)
	}
}

// TestKeptByTwoAtOnce brings a volume back and removes it for good at the same time.
func TestKeptByTwoAtOnce(t *testing.T) {
	s, b := admin(t)
	letter := filepath.Join(s.Engine.Folder("nobody_data"), "letter.txt")
	put(t, letter, "Dear Sam")
	run := b.must(removeVolume("nobody_data"))
	plans := []*nodekeepv1.Plan{b.plan(undo(run)), b.plan(removeKept(b.onlyKept().GetId())), b.plan(restoreKept(b.onlyKept().GetId()))}
	var both sync.WaitGroup
	done := make([]bool, len(plans))
	for i, plan := range plans {
		both.Go(func() {
			applied, err := b.api.ApplyPlan(t.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.GetId()}))
			if err == nil {
				result, _ := b.follow(applied.Msg.GetRun().GetId())
				done[i] = result.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED
			}
		})
	}
	both.Wait()
	if count := len(slices.DeleteFunc(slices.Clone(done), func(ok bool) bool { return !ok })); count != 1 {
		t.Errorf("done = %v", done)
	}
	if isThere(letter) == done[1] {
		t.Errorf("done = %v, but the letter is there: %v", done, isThere(letter))
	}
	b.nothingAside()
}
