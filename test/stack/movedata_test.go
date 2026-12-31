package stack

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func moveData(disk string, apps ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_MoveData{MoveData: &nodekeepv1.MoveData{Apps: apps, Disk: disk}}}
}

func moveBack(items ...*nodekeepv1.MovedData) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_MoveData{MoveData: &nodekeepv1.MoveData{Back: items}}}
}

// albums is a folder of the node with pictures, which Photos has besides its volume.
const albums = "/srv/albums"

// place returns where a path of the node is in the test.
func (s *Stack) place(path string) string { return filepath.Join(s.Host.Root, path) }

func isThere(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// withData is a node with the disk films in use, and Photos with a volume and a folder.
func withData(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	// The computer with the tests may have no space left.
	s.Host.SetSpace("/", 200<<30, 100<<30)
	s.Host.SetSpace("/srv/films", 100<<30, 50<<30)
	put(t, s.place(albums+"/2026/summer.txt"), "summer")
	app := b.app("photos")
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: strings.ReplaceAll(app.GetCompose(), "    expose:", "    volumes: ['"+albums+":/albums', '/etc/localtime:/etc/localtime:ro']\n    expose:")}}})
	return s, b
}

const (
	volumeOnFilms = "/srv/films/nodekeep-volumes/photos_data"
	albumsOnFilms = "/srv/films/albums"
)

// picture is a file in the volume of Photos.
const picture = "albums/holiday.txt"

// isMoved fails unless Photos works with its data on the disk films.
func (b *browser) isMoved() {
	b.Helper()
	s := b.stack
	if got := read(s.place(volumeOnFilms + "/" + picture)); got != "12 pictures\n" {
		b.Errorf("the picture on the disk = %q", got)
	}
	if got := read(s.place(albumsOnFilms + "/2026/summer.txt")); got != "summer" {
		b.Errorf("the album on the disk = %q", got)
	}
	if isThere(s.place(albums)) || isThere(filepath.Join(s.Engine.Folder("photos_data"), picture)) {
		b.Error("the old place still has the data")
	}
	b.photosWork()
	b.isTidy()
}

// isAsBefore fails unless Photos works with its data in the old place.
func (b *browser) isAsBefore() {
	b.Helper()
	s := b.stack
	if got := read(filepath.Join(s.Engine.Folder("photos_data"), picture)); got != "12 pictures\n" {
		b.Errorf("the picture = %q", got)
	}
	if got := read(s.place(albums + "/2026/summer.txt")); got != "summer" {
		b.Errorf("the album = %q", got)
	}
	if isThere(s.place(volumeOnFilms)) || isThere(s.place(albumsOnFilms)) {
		b.Error("there is a copy that nobody needs")
	}
	b.photosWork()
	b.isTidy()
}

func (b *browser) photosWork() {
	b.Helper()
	for _, name := range []string{"photos-web", "photos-db"} {
		if !b.stack.Engine.Runs(name) {
			b.Errorf("%s does not run", name)
		}
	}
}

// isTidy fails if a copy is left that is not complete.
func (b *browser) isTidy() {
	b.Helper()
	for _, top := range []string{b.stack.place("/srv"), b.stack.place("/srv/films"), b.stack.dir} {
		for _, folder := range []string{".new", ".gone"} {
			if left, _ := filepath.Glob(filepath.Join(top, "nodekeep-volumes", folder, "*")); len(left) > 0 {
				b.Errorf("left = %q", left)
			}
		}
	}
}

func (b *browser) storage() *nodekeepv1.GetStorageResponse {
	b.Helper()
	response, err := b.api.GetStorage(b.Context(), connect.NewRequest(&nodekeepv1.GetStorageRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func removeOld(old *nodekeepv1.OldData) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_CleanUp{CleanUp: &nodekeepv1.CleanUp{OldData: old.GetKey()}}}
}

func (b *browser) cleanUp() {
	b.Helper()
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_CleanUp{CleanUp: &nodekeepv1.CleanUp{}}})
}

func (b *browser) removable() map[string]uint64 {
	b.Helper()
	sizes := map[string]uint64{}
	for _, item := range b.storage().GetRemovable() {
		sizes[item.GetTitle()] = item.GetSizeBytes()
	}
	return sizes
}

const oldCopies = "Old copies of moved data"

func TestMoveData(t *testing.T) {
	s, b := withData(t)
	plan := b.plan(moveData("films", "photos"))
	warnings := strings.Join(plan.GetWarnings(), "\n")
	for _, part := range []string{"There are no backups.", "find /srv/albums at /srv/films/albums then"} {
		if !strings.Contains(warnings, part) {
			t.Errorf("warnings = %q, want %q", warnings, part)
		}
	}
	if plan.GetFinal() {
		t.Error("nobody can take it back")
	}
	run := b.must(moveData("films", "photos"))
	b.isMoved()
	if !run.GetCanUndo() {
		t.Errorf("run = %v", run)
	}
	if got := b.refused(moveData("films", "photos")); !strings.Contains(got, "already") {
		t.Errorf("refused = %q", got)
	}
	b.must(stop("photos", "photos-db"))
	if got := b.refused(removeFiles(inFolder("/srv/films", ""), "albums")); !strings.HasSuffix(got, "Photos uses the folder /srv/films/albums. Use Move data under Nodes, Storage, to bring it to another disk.") {
		t.Errorf("refused = %q", got)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	if got := b.refused(removeDisk("films")); !strings.Contains(got, "Move the data to another disk first") {
		t.Errorf("refused = %q", got)
	}
	if b.removable()[oldCopies] == 0 {
		t.Errorf("removable = %v", b.removable())
	}
	// It stays there, whatever happens to the app.
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	b.isMoved()

	// What was stored since comes back too.
	put(t, s.place(volumeOnFilms+"/albums/new.txt"), "new")
	put(t, s.place(albumsOnFilms+"/2026/summer.txt"), "winter")
	if err := os.Remove(s.place(volumeOnFilms + "/settings.json")); err != nil {
		t.Fatal(err)
	}
	b.must(undo(run))
	data := s.Engine.Folder("photos_data")
	if got := read(filepath.Join(data, "albums/new.txt")); got != "new" {
		t.Errorf("the new picture = %q", got)
	}
	if got := read(s.place(albums + "/2026/summer.txt")); got != "winter" {
		t.Errorf("the album = %q", got)
	}
	if isThere(filepath.Join(data, "settings.json")) || isThere(s.place(volumeOnFilms)) || isThere(s.place(albumsOnFilms)) {
		t.Error("something is where it should not be")
	}
	b.photosWork()
	b.isTidy()
	b.must(removeDisk("films"))
}

// TestMoveDataWithBackup checks that a backup comes first, and that later ones have the files too.
func TestMoveDataWithBackup(t *testing.T) {
	s, b, _ := withBackups(t)
	if err := s.Host.Plug(filmsDisk); err != nil {
		t.Fatal(err)
	}
	b.must(keepDisk("films", films))
	b.must(moveData("films", "photos", "recipes"))
	if got := b.saved("photos"); len(got) != 1 {
		t.Fatalf("backups = %v", got)
	}
	file := s.place(volumeOnFilms + "/" + picture)
	write(t, file, "13 pictures")
	b.must(backUp("photos"))
	saved := b.saved("photos")
	write(t, file, "gone")
	b.must(restoreApp(saved[0].GetId(), false))
	if got := read(file); got != "13 pictures" {
		t.Errorf("the picture = %q", got)
	}
	// An older backup knows it in the old place.
	b.must(restoreApp(saved[len(saved)-1].GetId(), false))
	if got := read(file); got != "12 pictures\n" {
		t.Errorf("the picture = %q", got)
	}
	volumes, err := b.api.ListVolumes(t.Context(), connect.NewRequest(&nodekeepv1.ListVolumesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(volumes.Msg.GetVolumes(), func(v *nodekeepv1.Volume) bool { return v.GetName() == "photos_data" })
	if !volumes.Msg.GetVolumes()[i].GetHasFiles() {
		t.Error("nobody can open the files of the volume")
	}

	// With its data, the app takes all of it along, also the old copies.
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: "photos", DeleteData: true}}})
	if isThere(s.place(volumeOnFilms)) || b.removable()[oldCopies] > 0 {
		t.Error("the data of a removed app is still there")
	}
	b.must(restoreApp(saved[0].GetId(), false))
	if got := read(filepath.Join(s.Engine.Folder("photos_data"), picture)); got != "13 pictures" {
		t.Errorf("the picture = %q", got)
	}
}

func TestMoveDataIsRefused(t *testing.T) {
	s, b := withData(t)
	for name, test := range map[string]struct {
		change *nodekeepv1.Change
		want   string
	}{
		"no app":           {moveData("films"), "Choose at least one app."},
		"unknown app":      {moveData("films", "nobody"), "There is no app named nobody."},
		"a service":        {moveData("films", "traefik"), "There is no app named traefik."},
		"unknown disk":     {moveData("../etc", "photos"), "There is no disk named ../etc."},
		"there already":    {moveData("", "photos"), "already"},
		"no data":          {moveData("films", "recipes"), "There is no data to move."},
		"back to anywhere": {moveBack(&nodekeepv1.MovedData{App: "photos", Folder: albums, Place: "/etc"}), "no place for the data"},
		"back out of /srv": {moveBack(&nodekeepv1.MovedData{App: "photos", Folder: albums, Place: "/srv/../etc"}), "no place for the data"},
		"back to all":      {moveBack(&nodekeepv1.MovedData{App: "photos", Folder: albums, Place: "/srv"}), "no place for the data"},
		"back from other":  {moveBack(&nodekeepv1.MovedData{App: "photos", Volume: "recipes_data", Place: "/srv/x"}), "cannot bring recipes_data"},
	} {
		if got := b.refused(test.change); !strings.Contains(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
	other := open(t, s, fake.Sam)
	other.visit("/auth/login")
	if _, err := other.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: moveData("films", "photos")})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("without rights: %v", err)
	}
	if _, err := other.api.GetMoveOptions(t.Context(), connect.NewRequest(&nodekeepv1.GetMoveOptionsRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("without rights: %v", err)
	}

	// Somebody else needs the folder.
	s.Engine.Mount("recipes-web", albums)
	if got := strings.Join(b.plan(moveData("films", "photos")).GetWarnings(), "\n"); !strings.Contains(got, "The folder /srv/albums stays, because Recipes uses it too.") {
		t.Errorf("warnings = %q", got)
	}
	s.unplug(b)
	s.holdDisks(b)
	if got := b.refused(moveData("films", "photos")); !strings.Contains(got, "It is not connected.") {
		t.Errorf("refused = %q", got)
	}
}

func (b *browser) fails(change *nodekeepv1.Change, want string) {
	b.Helper()
	run, lines := b.apply(change)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), want) {
		b.Errorf("run = %v, want %q, log:\n%s", run, want, strings.Join(lines, "\n"))
	}
}

// failInNewPlace lets an app not start any more once its containers are for the new place.
func (s *Stack) failInNewPlace() {
	created := 0
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "run ") && strings.Contains(event, " create ") {
			created++
		}
		if created == 2 && strings.HasSuffix(event, "/start") {
			return errors.New("it does not start")
		}
		return nil
	})
}

func TestMoveDataFails(t *testing.T) {
	s, b := withData(t)
	s.Host.SetSpace("/srv/films", 100<<30, 1<<30)
	b.fails(moveData("films", "photos"), "There is not enough space on the disk films")
	b.isAsBefore()
	s.Host.SetSpace("/srv/films", 100<<30, 50<<30)

	// The disk cannot read a file.
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "read ") && strings.HasSuffix(event, "summer.txt") {
			return errors.New("input/output error")
		}
		return nil
	})
	b.fails(moveData("films", "photos"), "/srv/albums/2026/summer.txt. The data stays where it is.")
	s.life.onEvent(nil)
	b.isAsBefore()

	// The app does not work with the data in the new place.
	s.failInNewPlace()
	b.fails(moveData("films", "photos"), "photos-db did not start")
	s.life.onEvent(nil)
	b.isAsBefore()
	if left := b.removable()[oldCopies]; left > 0 {
		t.Errorf("left = %d", left)
	}
}

// TestMoveDataIsInterrupted lets the power fail at many moments. Afterwards, the data is in the old
// place or in the new one, and the app works.
func TestMoveDataIsInterrupted(t *testing.T) {
	for name, test := range map[string]struct {
		at    func() moment
		moved bool
	}{
		"while it copies":            {func() moment { return before("read ", "holiday.txt") }, false},
		"while the app stops":        {func() moment { return before("docker POST", "/stop") }, false},
		"after one has stopped":      {func() moment { return after(before("docker POST", "/stop")) }, false},
		"before the switch":          {func() moment { return before("run", " create ") }, true},
		"after it has new ones":      {func() moment { return after(before("run", " create ")) }, true},
		"before the volume goes":     {func() moment { return before("docker DELETE", "/volumes/photos_data") }, true},
		"without the volume":         {func() moment { return after(before("docker DELETE", "/volumes/photos_data")) }, true},
		"before the app is complete": {func() moment { return after(before("docker POST", "/volumes/create")) }, true},
		"before the app starts":      {func() moment { return before("docker POST", "/start") }, true},
		"while the app starts":       {func() moment { return after(before("docker POST", "/start")) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := withData(t)
			id := b.killDuring(moveData("films", "photos"), test.at())
			b.restart(nil)
			b.repaired(id)
			if !test.moved {
				b.isAsBefore()
				b.must(moveData("films", "photos"))
			}
			b.isMoved()

			// It works in the other direction too.
			put(t, s.place(volumeOnFilms+"/new.txt"), "new")
			id = b.killDuring(moveData("", "photos"), test.at())
			b.restart(nil)
			b.repaired(id)
			if !test.moved {
				b.isMoved()
				b.must(moveData("", "photos"))
			}
			b.isAsBefore()
			if got := read(filepath.Join(s.Engine.Folder("photos_data"), "new.txt")); got != "new" {
				t.Errorf("the new file = %q", got)
			}
		})
	}
}

// TestMoveBackIsInterrupted lets the power fail while an undo goes on with an old copy.
func TestMoveBackIsInterrupted(t *testing.T) {
	for name, at := range map[string]moment{
		"while it copies":        before("read ", "new.txt"),
		"before the volume goes": before("docker DELETE", "/volumes/photos_data"),
	} {
		t.Run(name, func(t *testing.T) {
			s, b := withData(t)
			run := b.must(moveData("films", "photos"))
			put(t, s.place(volumeOnFilms+"/new.txt"), "new")
			id := b.killDuring(undo(run), at)
			b.restart(nil)
			b.repaired(id)
			if isThere(s.place(volumeOnFilms)) {
				b.isMoved()
				b.must(undo(run))
			}
			b.isAsBefore()
			if got := read(filepath.Join(s.Engine.Folder("photos_data"), "new.txt")); got != "new" {
				t.Errorf("the new file = %q", got)
			}
		})
	}
}

// TestOldContainersStart checks what Docker does after a power failure: it starts the containers with
// the old data before Nodekeep has switched them.
func TestOldContainersStart(t *testing.T) {
	s, b := withData(t)
	id := b.killDuring(moveData("films", "photos"), before("run", " create "))
	for _, name := range []string{"photos-web", "photos-db"} {
		s.Engine.TryStart(name)
	}
	put(t, filepath.Join(s.Engine.Folder("photos_data"), "late.txt"), "late")
	b.restart(nil)
	b.repaired(id)
	b.isMoved()
	if got := read(s.place(volumeOnFilms + "/late.txt")); got != "late" {
		t.Errorf("the late file = %q", got)
	}
}

// TestDiskIsGone goes on with the old copy when the disk with the data does not come back.
func TestDiskIsGone(t *testing.T) {
	s, b := withData(t)
	run := b.must(moveData("films", "photos"))
	put(t, s.place(volumeOnFilms+"/new.txt"), "new")
	s.unplug(b)
	b.standsStill()
	plan := b.plan(undo(run))
	if !plan.GetFinal() || !strings.Contains(strings.Join(plan.GetWarnings(), "\n"), "The disk films is missing. What Photos has stored since") {
		t.Errorf("plan = %v", plan)
	}
	if again, lines := b.apply(undo(run)); again.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v\n%s", again, strings.Join(lines, "\n"))
	}
	if got := read(filepath.Join(s.Engine.Folder("photos_data"), picture)); got != "12 pictures\n" {
		t.Errorf("the picture = %q", got)
	}
	b.eventually("the app works", func() bool { return s.Engine.Runs("photos-db") })

	// What only the disk has does not go by itself.
	s.replug(b)
	s.holdDisks(b)
	b.tidyMoves()
	if got := read(s.place(volumeOnFilms + "/new.txt")); got != "new" {
		t.Errorf("the file on the disk = %q", got)
	}
	b.cleanUp()
	alone := b.storage().GetOldData()
	if len(alone) != 2 || !isThere(s.place(volumeOnFilms+"/new.txt")) {
		t.Fatalf("the only copies = %v", alone)
	}
	for _, old := range alone {
		change := removeOld(old)
		if plan := b.plan(change); !plan.GetFinal() || !strings.Contains(strings.Join(plan.GetWarnings(), "\n"), "Nothing else has what Photos has stored last there.") {
			t.Errorf("plan = %v", plan)
		}
		b.must(change)
	}
	if left := b.storage().GetOldData(); len(left) > 0 || isThere(s.place(volumeOnFilms)) || isThere(s.place(albumsOnFilms)) {
		t.Errorf("the disk still has the old data, left = %v", left)
	}
	b.isAsBefore()
}

func saveText(at *nodekeepv1.FilePath, text string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeFile{ChangeFile: &nodekeepv1.ChangeFile{
		Volume: at.GetVolume(), Folder: at.GetFolder(), Path: at.GetPath(), To: &nodekeepv1.ChangeFile_Content{Content: []byte(text)},
	}}}
}

// drafts returns the hidden files in a folder of the node.
func (b *browser) drafts(folder string) []string {
	b.Helper()
	names, err := filepath.Glob(b.stack.place(folder + "/.nodekeep-*"))
	if err != nil {
		b.Fatal(err)
	}
	return names
}

// TestFilesWaitForRepair checks that nobody changes the old data while the rest of a move waits for its
// disk. The app goes on with the new data, and would not have the change.
func TestFilesWaitForRepair(t *testing.T) {
	s, b := withData(t)
	id := b.killDuring(moveData("films", "photos"), before("run", " create "))
	s.unplug(b)
	b.restart(nil)
	b.eventually("the repair waits", func() bool {
		owed := s.changes.Owed()
		return len(owed) == 1 && strings.Contains(owed[0].Problem, "The data is on the disk films, which is missing.")
	})
	for _, at := range []*nodekeepv1.FilePath{inVolume("photos_data", ""), inFolder("/srv", "albums")} {
		if _, err := b.startUpload(at, "late.txt", 4, false, "group"); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Errorf("an upload to %v: %v", at, err)
		}
	}
	for _, change := range []*nodekeepv1.Change{
		saveText(inVolume("photos_data", "settings.json"), "{}"), saveText(inFolder("/srv", "albums/2026/summer.txt"), "winter"),
		addFolder(inVolume("photos_data", "new")), addFolder(inFolder("/srv", "albums/new")), removeFiles(inVolume("photos_data", ""), "albums"),
	} {
		plan, err := b.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change}))
		if err == nil {
			_, err = b.api.ApplyPlan(t.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.Msg.GetPlan().GetId(), Agreed: true}))
		}
		if err == nil {
			t.Errorf("%v is possible", change)
		}
	}
	s.replug(b)
	s.holdDisks(b)
	b.repaired(id)
	b.isMoved()
	b.must(saveText(inFolder("/srv/films", "albums/2026/summer.txt"), "winter"))
}

// TestNewPlaceIsTaken lets a program of the node put a file where data is about to go.
func TestNewPlaceIsTaken(t *testing.T) {
	s, b := withData(t)
	reached, goOn := s.holdCopy()
	id := b.begin(b.plan(moveData("films", "photos")))
	<-reached
	put(t, s.place(albumsOnFilms), "my file")
	goOn()
	if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "Something else is at /srv/films/albums") {
		t.Errorf("run = %v", run)
	}
	if got := read(s.place(albumsOnFilms)); got != "my file" {
		t.Errorf("the file = %q", got)
	}
	if err := os.Remove(s.place(albumsOnFilms)); err != nil {
		t.Fatal(err)
	}
	b.isAsBefore()
}

// TestMoveWaitsForFiles checks that data stays where it is while a run brings files to it.
func TestMoveWaitsForFiles(t *testing.T) {
	s, b := withData(t)
	onOtherDisk(t, s, "nobody_data")
	put(t, s.volumeFile("nobody_data", "one.mkv"), "a film")
	toAlbums := moveFiles(inVolume("nobody_data", ""), inFolder("/srv", "albums"), "", "one.mkv")
	early := b.plan(moveData("films", "photos"))

	reached, hold := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.life.onEvent(func(event string) error {
		if strings.HasSuffix(event, "/volumes") && len(b.drafts(albums)) == 1 {
			once.Do(func() { close(reached); <-hold })
		}
		return nil
	})
	id := b.begin(b.plan(toAlbums))
	<-reached
	s.life.onEvent(nil)
	const want = "Another run changes files in /srv/albums right now."
	if got := b.refused(moveData("films", "photos")); !strings.Contains(got, want) {
		t.Errorf("refused = %q", got)
	}
	if run := b.finish(early); !strings.Contains(run.GetSummary(), want) {
		t.Errorf("run = %v", run)
	}
	close(hold)
	if run, lines := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v\n%s", run, strings.Join(lines, "\n"))
	}

	// The end of the agent has interrupted another one, and nobody has cleaned up yet.
	put(t, s.volumeFile("nobody_data", "one.mkv"), "a film")
	b.must(removeFiles(inFolder("/srv", "albums"), "one.mkv"))
	b.killDuring(toAlbums, func(string) bool { return len(b.drafts(albums)) == 1 })
	b.restart(nil)
	b.must(moveData("films", "photos"))
	b.isMoved()
	if left := b.drafts(albumsOnFilms); len(left) > 0 {
		t.Errorf("the new place has %q", left)
	}
}

// TestMoveBeginsDuringCheck lets the data of an app begin to move while the agent checks a large file
// that has arrived for it. The file must not get its name in the old place only.
func TestMoveBeginsDuringCheck(t *testing.T) {
	s, b := withData(t)
	b.must(stop("photos", "photos-db"))
	const pieces = 1300
	begun, err := b.startUpload(inVolume("photos_data", ""), "film.mkv", 0, false, "group")
	if err != nil {
		t.Fatal(err)
	}
	size := pieces * int(begun.GetPieceBytes())
	if begun, err = b.startUpload(inVolume("photos_data", ""), "film.mkv", size, false, "group"); err != nil {
		t.Fatal(err)
	}
	draft := ".nodekeep-upload-" + begun.GetId()
	if err := os.Truncate(s.volumeFile("photos_data", draft), int64(size)); err != nil { // It takes no space.
		t.Fatal(err)
	}
	piece, all := sha256.Sum256(make([]byte, begun.GetPieceBytes())), sha256.New()
	for range pieces {
		all.Write(piece[:])
	}
	plan, id := b.plan(moveData("films", "photos")), ""
	stream, err := b.api.FinishUpload(t.Context(), connect.NewRequest(&nodekeepv1.FinishUploadRequest{Id: begun.GetId(), Hash: all.Sum(nil), Last: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for stream.Receive() {
		if id == "" {
			id = b.begin(plan)
		}
	}
	if id == "" {
		t.Skip("the check is too fast for this test")
	}
	err = stream.Err() // The move can still be in progress, or be over.
	if run, lines := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v\n%s", run, strings.Join(lines, "\n"))
	}
	if connect.CodeOf(err) == connect.CodeUnavailable {
		if !isThere(s.place(volumeOnFilms + "/" + draft)) {
			t.Error("nobody can go on with the file in the new place")
		}
	} else if err != nil || !isThere(s.place(volumeOnFilms+"/film.mkv")) {
		t.Errorf("the file is not in the new place, although FinishUpload() = %v", err)
	}
}

// TestDiskGoesWhileItMoves loses the new disk after the switch has begun.
func TestDiskGoesWhileItMoves(t *testing.T) {
	s, b := withData(t)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"patches", "hardware", "release"}}, ""))
	b.killDuring(moveData("films", "photos"), before("docker DELETE", "/volumes/photos_data"))
	s.unplug(b)
	b.restart(nil)
	b.eventually("the repair waits", func() bool {
		owed := s.changes.Owed()
		return len(owed) == 1 && strings.Contains(owed[0].Problem, "The data is on the disk films, which is missing.")
	})
	if got := s.told(b); !slices.Contains(got, "Photos is not repaired yet") {
		t.Errorf("somebody got %q", got)
	}
	if got := b.refused(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: "photos"}}}); !strings.Contains(got, "has to be repaired first") {
		t.Errorf("refused = %q", got)
	}
	start := &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}}
	if plan := b.plan(start); !plan.GetFinal() || plan.GetTitle() != "Start Photos with the data in the old place" {
		t.Errorf("plan = %v", plan)
	}
	b.must(start)
	if got := read(filepath.Join(s.Engine.Folder("photos_data"), picture)); got != "12 pictures\n" {
		t.Errorf("the picture = %q", got)
	}
	b.photosWork()
	s.replug(b)
	s.holdDisks(b)
}

// TestOldCopyGoes checks that an old copy goes after a while, and that an undo works without it.
func TestOldCopyGoes(t *testing.T) {
	s, b := withData(t)
	run := b.must(moveData("films", "photos"))
	if kept := b.oldFacts(); len(kept) != 2 {
		t.Fatalf("kept = %v", kept)
	}
	b.ageOldCopies()
	b.tidyMoves()
	if left, _ := filepath.Glob(filepath.Join(s.dir, "nodekeep-volumes/.old/*")); len(left) > 0 || b.removable()[oldCopies] > 0 {
		t.Errorf("left = %q", left)
	}
	b.must(undo(run))
	b.isAsBefore()

	b.must(moveData("films", "photos"))
	if b.removable()[oldCopies] == 0 {
		t.Error("nobody can remove the old copy")
	}
	b.cleanUp()
	if left, _ := filepath.Glob(filepath.Join(s.dir, "nodekeep-volumes/.old/*")); len(left) > 0 || b.removable()[oldCopies] > 0 {
		t.Errorf("left = %q", left)
	}
	b.isMoved()
}

// TestRestoreMovedData brings a node back on another one, with the disk that has the data and without it.
func TestRestoreMovedData(t *testing.T) {
	move := func(b *browser) { b.must(moveData("films", "photos")) }
	for name, there := range map[string]bool{"with the disk": true, "without the disk": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, photo := newNode(t, move)
			moved := s.place(volumeOnFilms + "/" + picture)
			b := open(t, s, fake.Alex)
			if !there {
				s.unplug(b)
			}
			if err := s.AsRoot(t.Context(), restoreNode(recoveryKey)); err != nil {
				t.Fatal(err)
			}
			b.visit("/auth/login")
			b.photosWork()
			if there && (read(moved) != "24 pictures" || isThere(photo)) || !there && (read(photo) != "24 pictures" || isThere(moved)) {
				t.Errorf("the disk has %q, and the volume %q", read(moved), read(photo))
			}
			// The data is only in one place, and can go to another.
			if there {
				b.must(moveData("", "photos"))
				if got := read(photo); got != "24 pictures" {
					t.Errorf("the picture = %q", got)
				}
			}
		})
	}
}

// holdCopy lets the first copy wait for a moment. reached is closed once it does.
func (s *Stack) holdCopy() (reached <-chan struct{}, goOn func()) {
	waits, hold := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "read ") {
			once.Do(func() { close(waits); <-hold })
		}
		return nil
	})
	return waits, func() { close(hold) }
}

// TestUndoOfTextAfterMove takes back a saved text whose folder is on another disk by now.
func TestUndoOfTextAfterMove(t *testing.T) {
	s, b := withData(t)
	text := b.must(saveText(inFolder("/srv", "albums/2026/summer.txt"), "wrong"))
	move := b.must(moveData("films", "photos"))
	if got := b.refused(undo(text)); !strings.Contains(got, "The data of Photos has moved to another disk since then. The place of summer.txt is /srv/films/albums/2026 now.") {
		t.Errorf("refused = %q", got)
	}
	if isThere(s.place(albums)) || read(s.place(albumsOnFilms+"/2026/summer.txt")) != "wrong" {
		t.Error("the text is in a folder that no app uses")
	}
	b.must(undo(move))
	b.must(undo(text))
	b.isAsBefore()
}

// TestUndoOfFilesOnWholeDisk takes back changes of files on a disk that was the folder of an app as a
// whole. Such a folder is still there after its data has moved.
func TestUndoOfFilesOnWholeDisk(t *testing.T) {
	s, b := withData(t)
	app, top := b.app("photos"), s.place("/srv/films")
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: strings.ReplaceAll(app.GetCompose(), albums+":/albums", "/srv/films:/albums")}}})
	put(t, filepath.Join(top, "config.txt"), "right")
	put(t, filepath.Join(top, "old.txt"), "old")
	put(t, filepath.Join(top, "list.txt"), "list")
	saved := b.must(saveText(inFolder("/srv/films", "config.txt"), "wrong"))
	removed := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeFile{ChangeFile: &nodekeepv1.ChangeFile{Folder: "/srv/films", Path: "old.txt", To: &nodekeepv1.ChangeFile_Remove{Remove: true}}}})
	away := b.must(moveFiles(inFolder("/srv/films", ""), inFolder("/srv", ""), "", "list.txt"))
	early := b.plan(undo(removed))
	move := b.must(moveData("", "photos"))
	if run, _ := b.follow(b.begin(early)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "The data of Photos has moved") {
		t.Errorf("a plan from before the move = %v", run)
	}
	if got := read(s.place("/srv/films-2/config.txt")); got != "wrong" {
		t.Fatalf("the text in the new place = %q", got)
	}
	for name, run := range map[string]*nodekeepv1.Run{"config.txt": saved, "old.txt": removed, "list.txt": away} {
		if got := b.refused(undo(run)); !strings.Contains(got, "The data of Photos has moved to another disk since then. The place of "+name+" is /srv/films-2 now.") {
			t.Errorf("%s: refused = %q", name, got)
		}
		if isThere(filepath.Join(top, name)) {
			t.Errorf("%s is where no app looks for it", name)
		}
	}
	// What is new on the disk since then has nothing to do with the app.
	put(t, filepath.Join(top, "notes.txt"), "first")
	b.must(undo(b.must(saveText(inFolder("/srv/films", "notes.txt"), "second"))))
	if got := read(filepath.Join(top, "notes.txt")); got != "first" {
		t.Errorf("the new text = %q", got)
	}
	b.must(removeFiles(inFolder("/srv/films", ""), "notes.txt"))

	b.must(undo(move))
	for _, run := range []*nodekeepv1.Run{saved, removed, away} {
		b.must(undo(run))
	}
	for name, want := range map[string]string{"config.txt": "right", "old.txt": "old", "list.txt": "list"} {
		if got := read(filepath.Join(top, name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	b.photosWork()
	b.isTidy()
}

// TestLinkInPlaceOfVolume finds a link where a moved volume was, such as after another computer had the
// disk. The advice leads to what helps.
func TestLinkInPlaceOfVolume(t *testing.T) {
	s, b, _ := withBackups(t)
	if err := s.Host.Plug(filmsDisk); err != nil {
		t.Fatal(err)
	}
	b.must(keepDisk("films", films))
	b.must(moveData("films", "photos"))
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	outside := t.TempDir()
	if err := errors.Join(os.RemoveAll(s.place(volumeOnFilms)), os.Symlink(outside, s.place(volumeOnFilms))); err != nil {
		t.Fatal(err)
	}
	start := &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}}
	if got := b.refused(start); !strings.Contains(got, "leads to "+outside+". That is not on the disk. Somebody has put a link in the place of the volume. Restore the volume from a backup.") {
		t.Errorf("refused = %q", got)
	}
	b.must(restoreFiles(b.saved("photos")[0].GetId(), "photos_data", ""))
	b.must(start)
	if got := read(s.place(volumeOnFilms + "/" + picture)); got != "12 pictures\n" {
		t.Errorf("the picture = %q", got)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) > 0 {
		t.Errorf("outside of the disk = %v, %v", entries, err)
	}
}

// TestTwoMoves checks that only one run at once moves the data of an app.
func TestTwoMoves(t *testing.T) {
	s, b := withData(t)
	first, second := b.plan(moveData("films", "photos")), b.plan(moveData("films", "photos"))
	reached, goOn := s.holdCopy()
	id := b.begin(first)
	<-reached
	_, err := b.api.ApplyPlan(t.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: second.GetId()}))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Errorf("the second run: %v", err)
	}
	goOn()
	if run, lines := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v\n%s", run, strings.Join(lines, "\n"))
	}
	third := b.begin(second)
	if run, _ := b.follow(third); !strings.Contains(run.GetSummary(), "The data has moved in the meantime.") {
		t.Errorf("run = %v", run)
	}
	b.isMoved()
}

func TestCancelMove(t *testing.T) {
	s, b := withData(t)
	reached, goOn := s.holdCopy()
	id := b.begin(b.plan(moveData("films", "photos")))
	<-reached
	if _, err := b.api.CancelRun(t.Context(), connect.NewRequest(&nodekeepv1.CancelRunRequest{RunId: id})); err != nil {
		t.Fatal(err)
	}
	goOn()
	if run, _ := b.follow(id); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("run = %v", run)
	}
	b.isAsBefore()
}

// TestFailingDiskAsksToMove checks that the note of a disk leads to its data only while there is some.
func TestFailingDiskAsksToMove(t *testing.T) {
	s, b := withData(t)
	s.Host.SetSmart("/dev/sdb", failing)
	note := func() *nodekeepv1.HealthProblem {
		t.Helper()
		b.disk("/srv/films") // The page asks the disk how it is.
		response, err := b.api.GetHealth(t.Context(), connect.NewRequest(&nodekeepv1.GetHealthRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(response.Msg.GetProblems(), func(problem *nodekeepv1.HealthProblem) bool {
			return problem.GetKind() == nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FAILS
		})
		return response.Msg.GetProblems()[i]
	}
	if got := note(); len(got.GetSubjects()) > 0 || !strings.Contains(got.GetText(), "Back up now") {
		t.Errorf("problem = %v", got)
	}
	if b.disk("/srv/films").GetHasData() || !b.disk("/").GetHasData() {
		t.Error("the data is not on the disk of the system")
	}
	b.must(moveData("films", "photos"))
	if !b.disk("/srv/films").GetHasData() {
		t.Error("the data is not on the disk")
	}
	if got := note(); !slices.Equal(got.GetSubjects(), []string{"films"}) || !strings.HasSuffix(got.GetText(), "Photos keeps data on it. Move the data to another disk, and replace this one.") {
		t.Errorf("problem = %v", got)
	}
}

func TestMoveOptions(t *testing.T) {
	_, b := withData(t)
	response, err := b.api.GetMoveOptions(t.Context(), connect.NewRequest(&nodekeepv1.GetMoveOptionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	sizes, err := b.api.GetMoveSizes(t.Context(), connect.NewRequest(&nodekeepv1.GetMoveSizesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	options := response.Msg
	if len(options.GetApps()) != 1 || options.GetBackups() {
		t.Fatalf("options = %v", options)
	}
	photos := options.GetApps()[0]
	if photos.GetTitle() != "Photos" || len(photos.GetParts()) != 2 || !photos.GetParts()[0].GetDatabase() || photos.GetParts()[1].GetDatabase() || len(photos.GetStays()) != 0 {
		t.Errorf("app = %v", photos)
	}
	for _, part := range photos.GetParts() {
		if sizes.Msg.GetSizes()[part.GetPath()] == 0 {
			t.Errorf("sizes = %v, want one of %s", sizes.Msg.GetSizes(), part.GetPath())
		}
	}
	var names []string
	for _, target := range options.GetTargets() {
		names = append(names, target.GetDisplayName())
		if target.GetFreeBytes() == 0 || target.GetBlocked() != "" || target.GetBytesPerSecond() == 0 {
			t.Errorf("target = %v", target)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"Films", "System"}) {
		t.Errorf("targets = %q", names)
	}
}

// TestFilesOfMovedData opens the files of an app in the browser while its data moves, and afterwards.
func TestFilesOfMovedData(t *testing.T) {
	s, b := withData(t)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: &nodekeepv1.WorkloadTarget{Workload: "photos", Container: "photos-db"}}}) // Nobody can change the files of a database that runs.
	begun, err := b.startUpload(inVolume("photos_data", "albums"), "late.txt", 4, false, "group")
	if err != nil {
		t.Fatal(err)
	}
	for path, name := range map[string]string{"albums": "later.txt", "": "albums/2027/later.txt"} {
		later, err := b.startUpload(inFolder("/srv", path), name, 4, false, "group")
		if err != nil {
			t.Fatal(err)
		}
		b.fails(moveData("films", "photos"), "Somebody adds the file later.txt to System")
		if _, err := b.api.CancelUpload(t.Context(), connect.NewRequest(&nodekeepv1.CancelUploadRequest{Id: later.GetId()})); err != nil {
			t.Fatal(err)
		}
	}

	forgotten, err := b.startUpload(inVolume("photos_data", "albums"), "forgotten.txt", 4, false, "group")
	if err != nil {
		t.Fatal(err)
	}
	ages := time.Now().Add(-48 * time.Hour)
	s.changeFact(t, "upload", forgotten.GetId(), map[string]any{"begun": ages})
	if err := os.Chtimes(s.volumeFile("photos_data", "albums", ".nodekeep-upload-"+forgotten.GetId()), ages, ages); err != nil {
		t.Fatal(err)
	}
	put(t, s.place("/srv/films/notes.txt"), "hello")

	reached, goOn := s.holdCopy()
	id := b.begin(b.plan(moveData("films", "photos")))
	<-reached
	s.life.onEvent(nil) // Everybody else goes on.
	if _, err := b.startUpload(inFolder("/srv/films", ""), "albums", 3, true, "group"); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("an upload to the new place: %v", err)
	}
	if _, err := b.api.CancelUpload(t.Context(), connect.NewRequest(&nodekeepv1.CancelUploadRequest{Id: begun.GetId()})); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("CancelUpload() = %v", err)
	}
	if err := s.Agent.CleanFiles(t.Context()); err != nil {
		t.Error(err)
	}
	for _, at := range []*nodekeepv1.FilePath{inFolder("/srv", "albums/2026"), inFolder("/srv/films", "albums"), inVolume("photos_data", "albums")} {
		if _, err := b.startUpload(at, "new.txt", 3, false, "group"); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Errorf("an upload to %v: %v", at, err)
		}
	}
	for _, change := range []*nodekeepv1.Change{
		addFolder(inFolder("/srv", "albums/new")), removeFiles(inFolder("/srv", "albums"), "2026"), removeFiles(inFolder("/srv", ""), "albums"),
		moveFiles(inFolder("/srv", "albums/2026"), inFolder("/srv", ""), "", "summer.txt"),
		addFolder(inFolder("/srv/films", "albums")), moveFiles(inFolder("/srv/films", ""), inFolder("/srv/films", ""), "albums", "notes.txt"), saveText(inFolder("/srv/films", "albums"), "x"),
	} {
		if _, err := b.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change})); err == nil || !strings.Contains(err.Error(), "The data of an app is on its way to another disk") {
			t.Errorf("%v: %v", change, err)
		}
	}
	goOn()
	if run, lines := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v\n%s", run, strings.Join(lines, "\n"))
	}

	if err := s.Agent.CleanFiles(t.Context()); err != nil {
		t.Error(err)
	}
	if left := b.drafts(volumeOnFilms + "/albums"); len(left) != 1 || !strings.HasSuffix(left[0], begun.GetId()) {
		t.Errorf("the new place has %q", left)
	}

	// The volume has the same address, and what somebody has begun to add goes on.
	if _, err := b.writeUpload(begun.GetId(), 0, "late"); err != nil {
		t.Fatal(err)
	}
	if name, err := b.finishUpload(begun.GetId(), hashOf("late", int(begun.GetPieceBytes())), true); err != nil || name != "late.txt" {
		t.Errorf("finishUpload() = %q, %v", name, err)
	}
	if got := read(s.place(volumeOnFilms + "/albums/late.txt")); got != "late" {
		t.Errorf("the new file has %q", got)
	}
	b.must(removeFiles(inVolume("photos_data", "albums"), "late.txt"))
	if got := b.filesIn(inVolume("photos_data", "albums")); got != "holiday.txt" {
		t.Errorf("the volume has %q", got)
	}
	// The disk does not show it a second time.
	for _, folder := range []string{"/srv/films", "/srv"} {
		if got := b.filesIn(inFolder(folder, "")); strings.Contains(got, "nodekeep-volumes") {
			t.Errorf("%s has %q", folder, got)
		}
		for _, path := range []string{"nodekeep-volumes", "nodekeep-volumes/photos_data"} {
			if _, err := b.listFiles(inFolder(folder, path)); err == nil || !strings.Contains(err.Error(), "Each of them is a place of its own.") {
				t.Errorf("%s/%s: %v", folder, path, err)
			}
		}
	}

	begun, err = b.startUpload(inVolume("photos_data", ""), "waits.txt", 5, false, "group")
	if err != nil {
		t.Fatal(err)
	}
	s.withoutFilms(b, func() {
		if _, err := b.listFiles(inVolume("photos_data", "")); err == nil || !strings.Contains(err.Error(), "The disk Films is missing.") {
			t.Errorf("without its disk, the volume has: %v", err)
		}
		if _, err := b.api.CancelUpload(t.Context(), connect.NewRequest(&nodekeepv1.CancelUploadRequest{Id: begun.GetId()})); err == nil {
			t.Error("the draft of a missing disk is removed")
		}
	})
	if _, err := b.writeUpload(begun.GetId(), 0, "waits"); err != nil {
		t.Error(err)
	}
}
