package stack

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const linksFile = "services:\n  web:\n    image: ghcr.io/example/links:1.0.0\n    volumes: ['data:/data']\nvolumes: {data: {}}\n"

// addLinks adds an app with a volume, or with a folder of the node instead, such as "/srv/links:/data".
func addLinks(folder string) *nodekeepv1.Change {
	file := linksFile
	if folder != "" {
		file = strings.NewReplacer("data:/data", folder, "volumes: {data: {}}\n", "").Replace(file)
	}
	return addApp(&nodekeepv1.AddApp{Name: "links", Title: "Links", Compose: file})
}

// oldFacts returns what Nodekeep knows about old copies.
func (b *browser) oldFacts() map[string]map[string]any {
	b.Helper()
	kept, err := store.Facts[map[string]any](b.Context(), b.stack.Store, "old-data")
	if err != nil {
		b.Fatal(err)
	}
	return kept
}

// ageOldCopies lets the time of all old copies be over.
func (b *browser) ageOldCopies() {
	b.Helper()
	for key, old := range b.oldFacts() {
		old["at"] = time.Now().Add(-8 * 24 * time.Hour)
		if err := b.stack.Store.SaveFact(b.Context(), "old-data", key, old); err != nil {
			b.Fatal(err)
		}
	}
}

func (b *browser) tidyMoves() {
	b.Helper()
	if err := b.stack.Agent.TidyMoves(b.Context()); err != nil {
		b.Fatal(err)
	}
}

// standsStill waits until Photos has stopped, because its disk is missing.
func (b *browser) standsStill() {
	b.Helper()
	b.eventually("the app stands still", func() bool { b.stack.holdDisks(b); return !b.stack.Engine.Runs("photos-db") })
	b.quiet()
}

// TestMoveToSharedDisk has others with folders around the place where the data goes.
func TestMoveToSharedDisk(t *testing.T) {
	s, b := withData(t)
	b.must(addLinks("/srv/films:/data:ro"))
	if warnings := strings.Join(b.plan(moveData("films", "photos")).GetWarnings(), "\n"); !strings.Contains(warnings, "Links has all of /srv/films, so it can read this data too.") {
		t.Errorf("warnings = %q", warnings)
	}
	// Nothing stays of a move that goes back, although others have folders around it.
	s.failInNewPlace()
	b.fails(moveData("films", "photos"), "did not start")
	s.life.onEvent(nil)
	b.isAsBefore()
	if left := b.oldFacts(); len(left) > 0 {
		t.Errorf("left = %v", left)
	}
	run := b.must(moveData("films", "photos"))
	b.isMoved()
	b.must(undo(run))
	b.isAsBefore()

	// Who can change the folder with the volumes could lead them to anywhere.
	for _, folder := range []string{"/srv/films", "/srv"} {
		b.must(removeApp("links", true))
		b.must(addLinks(folder + ":/data"))
		if got := b.refused(moveData("films", "photos")); !strings.Contains(got, "Links has all of "+folder+" and can change everything there") {
			t.Errorf("%s: refused = %q", folder, got)
		}
	}
	b.must(removeApp("links", true))
	b.must(moveData("films", "photos"))
	for _, folder := range []string{"/srv/films", "/srv", volumeOnFilms} {
		if got := b.refused(addLinks(folder + ":/data")); !strings.Contains(got, "/srv/films/nodekeep-volumes") {
			t.Errorf("%s: refused = %q", folder, got)
		}
	}
	b.isMoved()
}

// TestMoveBesideWholeNode has a container with all folders of the node, such as one that measures them.
func TestMoveBesideWholeNode(t *testing.T) {
	s, b := withData(t)
	s.Engine.Mount("recipes-web", "/")
	warnings := strings.Join(b.plan(moveData("films", "photos")).GetWarnings(), "\n")
	for _, want := range []string{"Recipes has all of /, so it can change this data too.", "The folder /srv/albums stays, because Recipes uses it too."} {
		if !strings.Contains(warnings, want) {
			t.Errorf("warnings = %q, want %q", warnings, want)
		}
	}
	run := b.must(moveData("films", "photos"))
	if got := read(s.place(volumeOnFilms + "/" + picture)); got != "12 pictures\n" {
		t.Errorf("the picture on the disk = %q", got)
	}
	b.must(undo(run))
	b.isAsBefore()
}

// TestDockerMakesOldFolder checks what Docker does after a power failure: a container that it still
// has with an old folder gets an empty one there. It must not replace what the app has now.
func TestDockerMakesOldFolder(t *testing.T) {
	s, b := withData(t)
	id := b.killDuring(moveData("films", "photos"), before("docker POST", "/start"))
	if err := os.MkdirAll(s.place(albums), 0o755); err != nil {
		t.Fatal(err)
	}
	s.Engine.Mount("photos-web", albums)
	s.Engine.TryStart("photos-web")
	b.restart(nil)
	b.repaired(id)
	b.isMoved()
}

// TestOneAppFails checks that nothing is lost of what an app stores in the new place while another
// one does not start there.
func TestOneAppFails(t *testing.T) {
	s, b := withData(t)
	b.must(addLinks(""))
	put(t, filepath.Join(s.Engine.Folder("links_data"), "links.txt"), "one link")
	switched := false
	s.life.onEvent(func(event string) error {
		file := s.place("/srv/films/nodekeep-volumes/links_data/links.txt")
		if !switched && strings.HasSuffix(event, "/start") && isThere(file) {
			switched = true
			write(t, file, "two links")
			return errors.New("it does not start")
		}
		return nil
	})
	b.fails(moveData("films", "links", "photos"), "did not start")
	s.life.onEvent(nil)
	if got := read(filepath.Join(s.Engine.Folder("links_data"), "links.txt")); !switched || got != "two links" {
		t.Errorf("the links = %q", got)
	}
	b.isAsBefore()
	if !s.Engine.Runs("links-web") {
		t.Error("Links does not run")
	}
	if left := b.oldFacts(); len(left) > 0 {
		t.Errorf("left = %v", left)
	}
}

// TestUndoFails checks that an undo that does not work leaves the old copy as it was.
func TestUndoFails(t *testing.T) {
	s, b := withData(t)
	run := b.must(moveData("films", "photos"))
	put(t, s.place(volumeOnFilms+"/new.txt"), "new")
	s.failInNewPlace()
	b.fails(undo(run), "did not start")
	s.life.onEvent(nil)
	b.isMoved()
	if got := read(s.place(volumeOnFilms + "/new.txt")); got != "new" {
		t.Errorf("the new file = %q", got)
	}
	s.unplug(b)
	b.standsStill()
	b.must(undo(run))
	b.isAsBefore()
}

// TestOldCopyIsAllThatIsLeft has a disk with moved data that is gone for good. The old copy stays, and
// the page Storage offers it, also once another disk has the name.
func TestOldCopyIsAllThatIsLeft(t *testing.T) {
	s, b := withData(t)
	run := b.must(moveData("films", "photos"))
	b.ageOldCopies()
	s.unplug(b)
	b.standsStill()
	b.tidyMoves()
	if left := b.removable()[oldCopies]; left > 0 {
		t.Errorf("somebody can delete the last copy, %d bytes", left)
	}
	offered := func(missing bool) *nodekeepv1.Disk {
		t.Helper()
		disk := b.disks()["Films"]
		if len(disk.GetWaysBack()) != 1 || disk.GetWaysBack()[0].GetTitle() != "Photos" || len(disk.GetWaysBack()[0].GetBack()) != 2 || disk.GetMissing() != missing {
			t.Fatalf("disk = %v", disk)
		}
		return disk
	}
	if !offered(true).GetHasData() {
		t.Error("the page offers to remove the disk, which is refused")
	}
	if got := b.refused(removeDisk("films")); !strings.Contains(got, "Photos uses this disk. Connect it again. Or use another disk in its place") {
		t.Errorf("refused = %q", got)
	}

	b.must(eraseDisk("films", b.model("Example Portable").GetId(), "ext4"))
	b.ageOldCopies()
	b.tidyMoves()
	disk := offered(false)
	if len(b.storage().GetOldData()) != 2 {
		t.Errorf("old data = %v", b.storage().GetOldData())
	}
	plan := b.plan(undo(run))
	if warnings := strings.Join(plan.GetWarnings(), "\n"); !plan.GetFinal() || !strings.Contains(warnings, "The data is not on the disk films any more. What Photos has stored since") {
		t.Errorf("plan = %v", plan)
	}
	b.must(moveBack(disk.GetWaysBack()[0].GetBack()...))
	b.isAsBefore()
	if disk := b.disks()["Films"]; len(disk.GetWaysBack()) > 0 {
		t.Errorf("disk = %v", disk)
	}
}

// TestOldCopyThatStayed has an old copy that a failing disk did not let anybody move aside. It is not
// Nodekeep's alone, so it never goes by itself.
func TestOldCopyThatStayed(t *testing.T) {
	s, b := withData(t)
	file := s.place("/srv/films/old/film.txt")
	put(t, file, "a film")
	stayed := func(path string, whole bool) {
		t.Helper()
		old := map[string]any{"app": "photos", "title": "Photos", "folder": albums, "place": path, "path": path, "disk": "films", "whole": whole, "size": 6, "at": time.Now().Add(-30 * 24 * time.Hour)}
		if err := s.Store.SaveFact(t.Context(), "old-data", "stayed", old); err != nil {
			t.Fatal(err)
		}
	}
	stayed("/srv/films", true)
	b.tidyMoves()
	alone := b.storage().GetOldData()
	if b.removable()[oldCopies] > 0 || len(alone) != 1 || !strings.Contains(alone[0].GetReason(), "did not let Nodekeep move it aside") {
		t.Fatalf("removable = %v, the only copies = %v", b.removable(), alone)
	}
	// The backups go to this disk now.
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Disk: films, Path: "/nodekeep"}}}}))
	if got := b.refused(removeOld(alone[0])); !strings.Contains(got, "not there any more") {
		t.Errorf("refused = %q", got)
	}
	b.tidyMoves()
	if left := b.oldFacts(); len(left) > 0 || read(file) != "a film" {
		t.Errorf("left = %v, the film = %q", left, read(file))
	}

	stayed("/srv/films/old", false)
	b.must(removeOld(b.storage().GetOldData()[0]))
	if isThere(file) || !isThere(s.place("/srv/films")) {
		t.Error("the old copy is still there, or more than that is gone")
	}
}

// TestUndoWithoutOneApp takes back a move of two apps, of which one is not there any more.
func TestUndoWithoutOneApp(t *testing.T) {
	_, b := withData(t)
	b.must(addLinks(""))
	run := b.must(moveData("films", "links", "photos"))
	b.must(removeApp("links", true))
	if warnings := strings.Join(b.plan(undo(run)).GetWarnings(), "\n"); !strings.Contains(warnings, "Links is not there any more, so nothing of it goes back.") {
		t.Errorf("warnings = %q", warnings)
	}
	b.must(undo(run))
	b.isAsBefore()
}

// TestBackupsDuringMove checks that the copy keeps nobody but its own app from a backup.
func TestBackupsDuringMove(t *testing.T) {
	s, b, _ := withBackups(t)
	if err := s.Host.Plug(filmsDisk); err != nil {
		t.Fatal(err)
	}
	b.must(keepDisk("films", films))
	copies := make(chan struct{})
	goOn, saved := make(chan struct{}), false
	s.life.onEvent(func(event string) error {
		saved = saved || strings.HasPrefix(event, "run ") && strings.Contains(event, resticSave)
		if saved && strings.HasPrefix(event, "read ") && strings.HasSuffix(event, "holiday.txt") {
			select {
			case <-copies:
			default:
				close(copies)
				<-goOn
			}
		}
		return nil
	})
	id := b.begin(b.plan(moveData("films", "photos")))
	<-copies
	s.life.onEvent(nil) // Only the copy waits.
	if got := b.refused(backUp("photos")); !strings.Contains(got, "There is no backup of Photos right now, because its data is on its way to another disk.") {
		t.Errorf("refused = %q", got)
	}
	before := len(b.saved("photos"))
	b.must(backUp("recipes"))
	b.must(backUp())
	if len(b.saved("photos")) != before || b.problemOf("photos") != "" {
		t.Errorf("backups = %v, problem = %q", b.saved("photos"), b.problemOf("photos"))
	}
	close(goOn)
	if run, lines := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v\n%s", run, strings.Join(lines, "\n"))
	}
	b.must(backUp("photos"))
}

// TestMoveOptionsWithoutBackup has an app whose last backup has failed, and a folder that nobody can
// measure.
func TestMoveOptionsWithoutBackup(t *testing.T) {
	s, b := withData(t)
	b.must(setTarget(&nodekeepv1.SetBackupTarget{Target: onDisk("/nodekeep")}))
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "run ") && strings.Contains(event, resticSave) {
			return errors.New("it does not work")
		}
		return nil
	})
	if run, _ := b.apply(backUp("photos")); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v", run)
	}
	measured := 0
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "run ") && strings.Contains(event, " du ") && strings.Contains(event, albums) {
			measured++
			return errors.New("it does not work")
		}
		return nil
	})
	options, err := b.api.GetMoveOptions(t.Context(), connect.NewRequest(&nodekeepv1.GetMoveOptionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if photos := options.Msg.GetApps()[0]; !options.Msg.GetBackups() || photos.GetNoBackup() == "" {
		t.Errorf("app = %v", photos)
	}
	for range 2 {
		sizes, err := b.api.GetMoveSizes(t.Context(), connect.NewRequest(&nodekeepv1.GetMoveSizesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if _, known := sizes.Msg.GetSizes()[albums]; known || len(sizes.Msg.GetSizes()) != 1 {
			t.Errorf("sizes = %v", sizes.Msg.GetSizes())
		}
	}
	if measured != 1 {
		t.Errorf("measured %d times", measured)
	}
}

// TestRestoreWhileDiskIsChecked brings a node back on another one that still checks the disk with the
// data. The data stays there, and the app waits for it.
func TestRestoreWhileDiskIsChecked(t *testing.T) {
	t.Parallel()
	s, photo := newNode(t, func(b *browser) { b.must(moveData("films", "photos")) })
	b := open(t, s, fake.Alex)
	checking := func(is bool) { s.Host.Change("sdb", func(disk *fake.Disk) { disk.Checking = is }) }
	checking(true)
	if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err != nil {
		t.Fatal(err)
	}
	b.visit("/auth/login")
	if s.Engine.Find("photos-web") != nil && s.Engine.Runs("photos-web") || isThere(photo) {
		t.Error("Photos has its data in another place now")
	}
	checking(false)
	s.holdDisks(b)
	b.must(restoreApp(b.saved("photos")[0].GetId(), false))
	if got := read(s.place(volumeOnFilms + "/" + picture)); got != "24 pictures" {
		t.Errorf("the picture = %q", got)
	}
	b.photosWork()
	if info, err := os.Stat(s.place("/srv/films/nodekeep-volumes")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("everybody on the node gets to the volumes: %v, %v", info.Mode(), err)
	}
	// The old copy was only on the other node.
	if left := b.oldFacts(); len(left) > 0 || b.removable()[oldCopies] > 0 {
		t.Errorf("left = %v", left)
	}
}
