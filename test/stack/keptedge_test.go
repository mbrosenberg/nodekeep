package stack

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func restoreSecret(path, name string, version int32) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreSecret{RestoreSecret: &nodekeepv1.RestoreSecret{Path: path, Name: name, Version: version}}}
}

func showSecret(path, name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_ShowSecret{ShowSecret: &nodekeepv1.ShowSecret{Path: path, Name: name}}}
}

// TestRemovedSecretIsGone looks for the value in all versions once its time is over.
func TestRemovedSecretIsGone(t *testing.T) {
	for name, end := range map[string]func(b *browser){
		"Remove now": func(b *browser) { b.must(removeKept(b.onlyKept().GetId())) },
		"7 days":     func(b *browser) { b.ageKept(); b.tidyMoves() },
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			b.must(setSecret("apps/photos", "TOKEN", "very secret"))
			other := b.must(setSecret("apps/photos", "OTHER", "harmless"))
			removal := b.must(removeSecret("apps/photos", "TOKEN"))
			// Somebody has it again for a moment, which makes one more version with it.
			b.undo(removal)
			b.must(removeSecret("apps/photos", "TOKEN"))

			id := b.onlyKept().GetId()
			hidden := "platform/removed-" + id
			for _, change := range []*nodekeepv1.Change{
				showSecret(hidden, "content"), setSecret(hidden, "content", "x"), removeSecret(hidden, "content"), restoreSecret(hidden, "content", 1), showSecret("platform/access-photos", "OPENBAO_SECRET_ID"),
			} {
				b.refused(change)
			}
			if _, err := b.api.GetSecret(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretRequest{Path: hidden, Name: "content"})); connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("GetSecret() = %v", err)
			}

			end(b)
			if s.Vault.Has("very secret") {
				t.Error("OpenBao still has the value")
			}
			if got := s.Vault.Get("apps/photos"); got["OTHER"] != "harmless" || got["DB_PASSWORD"] != "fake-password" {
				t.Errorf("the other secrets are %v", got)
			}
			if got := b.refused(undo(other)); !strings.Contains(got, "does not have this version any more") {
				t.Errorf("refused = %q", got)
			}
			for version := range int32(8) {
				b.refused(restoreSecret("apps/photos", "TOKEN", version))
			}
			b.nothingAside()
		})
	}
}

// TestSecretRemovalIsInterrupted leaves a kept value behind, with the secret itself still there, or gone.
func TestSecretRemovalIsInterrupted(t *testing.T) {
	s, b := admin(t)
	leaving := func() {
		facts, err := store.Facts[map[string]any](t.Context(), s.Store, "kept")
		if err != nil {
			t.Fatal(err)
		}
		for id, fact := range facts {
			fact["state"] = "leaving"
			if err := s.Store.SaveFact(t.Context(), "kept", id, fact); err != nil {
				t.Fatal(err)
			}
		}
	}
	b.must(setSecret("apps/photos", "TOKEN", "very secret"))
	run := b.must(removeSecret("apps/photos", "TOKEN"))
	leaving()
	b.tidyMoves()
	if b.onlyKept(); b.runNow(run.GetId()).GetKeptUntil() == nil {
		t.Error("the removal does not count")
	}
	b.undo(run)
	b.must(removeSecret("apps/photos", "TOKEN"))
	leaving()
	s.Vault.Set("apps/photos", map[string]string{"DB_PASSWORD": "fake-password", "TOKEN": "very secret"})
	b.tidyMoves()
	b.nothingAside()
	if got := s.Vault.Get("apps/photos")["TOKEN"]; got != "very secret" {
		t.Errorf("TOKEN = %q", got)
	}
}

// TestUsedSecretRemovalIsInterrupted kills the agent while the app starts without its secret.
func TestUsedSecretRemovalIsInterrupted(t *testing.T) {
	s, b := admin(t)
	app := b.app("photos")
	b.must(setSecret("apps/photos", "TOKEN", "very secret"))
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: strings.Replace(app.GetCompose(), "    environment:\n", "    environment:\n      TOKEN: ${TOKEN:-none}\n", 1)}}})
	b.interrupted(removeSecret("apps/photos", "TOKEN"), before(composeUp, "--project-name photos "))
	b.photosRun()
	b.tidyMoves()
	b.nothingAside()
	if got := s.Vault.Get("apps/photos")["TOKEN"]; got != "very secret" {
		t.Errorf("TOKEN = %q", got)
	}
	run := b.must(removeSecret("apps/photos", "TOKEN"))
	if run.GetKeptUntil() == nil {
		t.Errorf("run = %v", run)
	}
}

// TestKeptReplacedFileAfterPowerFailure finishes an upload again that had only noted the old file.
func TestKeptReplacedFileAfterPowerFailure(t *testing.T) {
	_, b, folder := withArchive(t)
	top, notes := inFolder("/srv/films", ""), filepath.Join(folder, "notes.txt")
	was := content(t, notes)
	if _, err := b.upload(top, "notes.txt", "another", true); err != nil {
		t.Fatal(err)
	}
	// It is as if the power had failed before the old file was aside.
	item := b.onlyKept()
	sum := sha256.Sum256([]byte("notes.txt"))
	aside := b.stack.place(filepath.Join("/srv/films/nodekeep-volumes/.removed", item.GetId(), hex.EncodeToString(sum[:16])))
	if got := content(t, aside); got != was {
		t.Fatalf("aside = %q", got)
	}
	if err := os.Remove(aside); err != nil {
		t.Fatal(err)
	}
	put(t, notes, was)
	if _, err := b.upload(top, "notes.txt", "another one", true); err != nil || content(t, notes) != "another one" {
		t.Fatalf("upload() = %v", err)
	}
	// The same upload does not replace the old file that waits by its own new one.
	if _, err := b.upload(top, "notes.txt", "a third", true); err != nil {
		t.Fatal(err)
	}
	b.must(removeFiles(top, "notes.txt"))
	b.must(restoreKept(item.GetId()))
	if got := content(t, notes); got != was {
		t.Errorf("notes = %q", got)
	}
}

// uploadAs is upload for one file of several that belong together.
func (b *browser) uploadAs(at *nodekeepv1.FilePath, name, data, group string) {
	b.Helper()
	begun, err := b.startUpload(at, name, len(data), true, group)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := b.writeUpload(begun.GetId(), 0, data); err != nil {
		b.Fatal(err)
	}
	if _, err := b.finishUpload(begun.GetId(), hashOf(data, int(begun.GetPieceBytes())), false); err != nil {
		b.Fatal(err)
	}
}

// TestUploadAddsToWhatComesBack replaces one more file between the plan of an undo and its run.
func TestUploadAddsToWhatComesBack(t *testing.T) {
	_, b, folder := withArchive(t)
	top := inFolder("/srv/films", "")
	put(t, filepath.Join(folder, "other.txt"), "the other")
	b.uploadAs(top, "notes.txt", "new", "both")
	id := b.onlyKept().GetId()
	b.must(removeFiles(top, "notes.txt"))
	plan := b.plan(restoreKept(id))
	b.uploadAs(top, "other.txt", "new", "both")
	for _, item := range b.kept() {
		if item.GetId() == id && (item.GetTitle() != "2 files and folders" || !slices.Equal(item.GetNames(), []string{"notes.txt", "other.txt"})) {
			t.Errorf("kept = %v", item)
		}
	}
	// The newer file has the name, so nothing comes back, and nothing is lost.
	if _, err := b.api.ApplyPlan(t.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.GetId()})); err == nil {
		b.quiet()
	}
	b.must(removeFiles(top, "other.txt"))
	b.must(restoreKept(id))
	if got := content(t, filepath.Join(folder, "other.txt")); got != "the other" {
		t.Errorf("other.txt = %q", got)
	}
	if got := content(t, filepath.Join(folder, "notes.txt")); got == "new" {
		t.Error("notes.txt is the new one")
	}
	names, err := store.Facts[string](t.Context(), b.stack.Store, "kept-name")
	if err != nil || len(names) > 0 {
		t.Errorf("names = %v, %v", names, err)
	}
}

// TestRemoveAppWithoutItsDisk removes an app whose disk is gone. The files on it stay, and an undo finds them.
func TestRemoveAppWithoutItsDisk(t *testing.T) {
	s, b := withData(t)
	b.must(moveData("films", "photos"))
	if err := s.Host.Unplug("sdb"); err != nil {
		t.Fatal(err)
	}
	b.standsStill()
	if got := strings.Join(b.plan(removeApp("photos", true)).GetWarnings(), "\n"); !strings.Contains(got, "The files of the volume photos_data stay at "+volumeOnFilms) {
		t.Errorf("warnings = %q", got)
	}
	run := b.must(removeApp("photos", true))
	if slices.Contains(b.volumes(), "photos_data") || len(s.Vault.Get("apps/photos")) > 0 || b.workload("photos") != nil {
		t.Error("something of the app is still there")
	}
	b.undo(run)
	if !slices.Contains(b.volumes(), "photos_data") || s.Vault.Get("apps/photos")["DB_PASSWORD"] == "" || b.app("photos") == nil {
		t.Error("the app is not back")
	}
	b.nothingAside()

	// It goes for good in the same way.
	b.must(removeApp("photos", true))
	b.must(removeKept(b.onlyKept().GetId()))
	b.nothingAside()
}

// TestNobodyGetsRemovedData lets no other app have a disk with the volumes of a removed one.
func TestNobodyGetsRemovedData(t *testing.T) {
	_, b := withData(t)
	b.must(moveData("films", "photos"))
	run := b.must(removeApp("photos", true))
	if got := b.refused(addLinks("/srv/films:/data")); !strings.Contains(got, "the data of an app that was removed") {
		t.Errorf("refused = %q", got)
	}
	b.undo(run)
	b.isMoved()
	b.must(removeApp("photos", true))
	b.must(removeKept(b.onlyKept().GetId()))
	b.must(addLinks("/srv/films:/data"))
}

// TestLinkInPlaceOfRemovedData has somebody who puts a link where the files of a volume wait.
func TestLinkInPlaceOfRemovedData(t *testing.T) {
	s, b := withData(t)
	b.must(moveData("films", "photos"))
	run := b.must(removeApp("photos", true))
	aside := s.place("/srv/films/nodekeep-volumes/.removed/" + b.onlyKept().GetId() + "/photos_data")
	if err := os.Rename(aside, aside+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../albums", aside); err != nil {
		t.Fatal(err)
	}
	if back, _ := b.apply(undo(run)); back.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", back)
	}
	if isThere(s.place(volumeOnFilms)) {
		t.Error("the link is in the place of the volume")
	}
}

// TestOldCopiesComeBack has a disk that is full once the old copies of an app belong to nobody, unless
// the removed app knows them already.
func TestOldCopiesComeBack(t *testing.T) {
	s, b := withData(t)
	b.must(moveData("films", "photos"))
	copies := func() map[string]map[string]any {
		t.Helper()
		facts, err := store.Facts[map[string]any](t.Context(), s.Store, "old-data")
		if err != nil || len(facts) == 0 {
			t.Fatalf("copies = %v, %v", facts, err)
		}
		return facts
	}
	were := copies()
	database, err := sql.Open("sqlite", filepath.Join(s.dir, "nodekeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.ExecContext(t.Context(), `CREATE TRIGGER full BEFORE UPDATE ON facts
		WHEN NEW.kind = 'kept' AND OLD.content NOT LIKE '%"copies"%' AND EXISTS (SELECT 1 FROM facts WHERE kind = 'old-data' AND json_extract(content, '$.app') = '')
		BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`); err != nil {
		t.Fatal(err)
	}
	if run, _ := b.apply(removeApp("photos", true)); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		for _, old := range copies() {
			if old["app"] == "photos" && old["volume"] != nil {
				t.Errorf("the copy still belongs to the app: %v", old)
			}
		}
		b.undo(run)
	}
	for key, old := range copies() {
		if before := were[key]; old["app"] != before["app"] || old["at"] != before["at"] {
			t.Errorf("%s = %v, want %v", key, old, before)
		}
	}
	b.photosWork()
}

// TestPageHearsOfKeptThings has a page that is open while something goes, and then goes for good.
func TestPageHearsOfKeptThings(t *testing.T) {
	_, b := admin(t)
	page := b.watchRuns()
	group := &nodekeepv1.Change{Change: &nodekeepv1.Change_AddGroup{AddGroup: &nodekeepv1.AddGroup{Title: "Neighbors"}}}
	b.must(group)
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveGroup{RemoveGroup: &nodekeepv1.RemoveGroup{Name: "neighbors"}}})
	if got := page.ends(run.GetId()); got.GetKeptUntil() == nil || !got.GetCanUndo() || !slices.Contains(aboutOf(got), "GROUP neighbors") {
		t.Errorf("run = %v", got)
	}
	last := b.must(removeKept(b.onlyKept().GetId()))
	if got := page.until(run.GetId(), func(run *nodekeepv1.Run) bool { return !run.GetCanUndo() }); got.GetKeptUntil() != nil {
		t.Errorf("run = %v", got)
	}
	if got := page.ends(last.GetId()); !slices.Contains(aboutOf(got), "GROUP neighbors") {
		t.Errorf("run = %v", got)
	}
}
