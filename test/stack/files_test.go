package stack

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func inVolume(volume, path string) *nodekeepv1.FilePath {
	return &nodekeepv1.FilePath{Volume: volume, Path: path}
}

func inFolder(folder, path string) *nodekeepv1.FilePath {
	return &nodekeepv1.FilePath{Folder: folder, Path: path}
}

func addFolder(at *nodekeepv1.FilePath) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_AddFolder{AddFolder: &nodekeepv1.AddFolder{Folder: at}}}
}

func moveFiles(from, to *nodekeepv1.FilePath, name string, names ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_MoveFiles{MoveFiles: &nodekeepv1.MoveFiles{From: from, To: to, Name: name, Names: names}}}
}

func removeFiles(from *nodekeepv1.FilePath, names ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveFiles{RemoveFiles: &nodekeepv1.RemoveFiles{From: from, Names: names}}}
}

func (b *browser) listFiles(at *nodekeepv1.FilePath) (*nodekeepv1.ListFilesResponse, error) {
	response, err := b.api.ListFiles(b.Context(), connect.NewRequest(&nodekeepv1.ListFilesRequest{Folder: at, Limit: 100}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

// filesIn returns the names in a folder, one after the other.
func (b *browser) filesIn(at *nodekeepv1.FilePath) string {
	b.Helper()
	response, err := b.listFiles(at)
	if err != nil {
		b.Fatal(err)
	}
	var names []string
	for _, file := range response.GetFiles() {
		names = append(names, file.GetName())
	}
	return strings.Join(names, " ")
}

func (b *browser) historyTitles(number int) []string {
	b.Helper()
	var titles []string
	for _, entry := range b.history("")[:number] {
		titles = append(titles, entry.GetTitle())
	}
	return titles
}

func (s *Stack) volumeFile(volume string, name ...string) string {
	return filepath.Join(append([]string{s.Engine.Folder(volume)}, name...)...)
}

// put writes a file, and makes its folder.
func put(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		t.Fatal(err)
	}
	write(t, name, data)
}

func content(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// withArchive is a node with a disk in use that two apps share.
func withArchive(t *testing.T) (*Stack, *browser, string) {
	t.Helper()
	s, b := withFilms(t)
	b.must(keepDisk("films", films))
	folder := filepath.Join(s.Host.Root, "srv/films")
	put(t, filepath.Join(folder, "holidays", "beach.txt"), "sand")
	put(t, filepath.Join(folder, "notes.txt"), "hello")
	s.Engine.Mount("photos-web", "/srv/films/holidays")
	s.Engine.Mount("wiki", "/srv/films")
	return s, b, folder
}

// withoutFilms does something while the disk of withArchive is away, together with its files.
func (s *Stack) withoutFilms(b *browser, do func()) {
	b.Helper()
	s.unplug(b)
	do()
	s.replug(b)
	b.eventually("the disk is back", func() bool {
		s.holdDisks(b)
		disk := b.disks()["Films"]
		return !disk.GetMissing() && disk.GetBlocked() == ""
	})
}

func TestFilePlaces(t *testing.T) {
	s, b, films := withArchive(t)
	put(t, filepath.Join(s.Host.Root, "home/alex/media/song.txt"), "la")
	for _, folder := range []string{"/home/alex/media", "/home/alex", "/etc", "/", "/var/lib/docker"} {
		s.Engine.Mount("recipes-web", folder)
	}
	// Such a volume has no folder of its own.
	if err := os.MkdirAll(s.Engine.Folder("films_share"), 0o750); err != nil {
		t.Fatal(err)
	}
	s.Engine.Bind("films_share", "/srv/films/shared")
	s.Engine.Attach("recipes-web", "films_share")
	put(t, filepath.Join(films, "shared", "both.txt"), "x")
	response, err := b.api.ListFilePlaces(t.Context(), connect.NewRequest(&nodekeepv1.ListFilePlacesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if disk := response.Msg.GetDisks()[1]; disk.GetSizeBytes() != 237<<30 {
		t.Errorf("the disk of the system is %v", disk)
	}
	var places []string
	for _, disk := range response.Msg.GetDisks() {
		places = append(places, disk.GetTitle()+" "+disk.GetPath().GetFolder())
	}
	for _, app := range response.Msg.GetApps() {
		for _, place := range app.GetPlaces() {
			at := place.GetPath()
			places = append(places, app.GetTitle()+": "+place.GetTitle()+" = "+at.GetVolume()+at.GetFolder()+" "+at.GetPath())
		}
	}
	want := []string{
		"Films /srv/films", "System /srv",
		"Photos: Films/holidays = /srv/films holidays", "Photos: photos_data = photos_data ",
		"Recipes: /home/alex/media = /home/alex/media ", "Recipes: Films/shared = /srv/films shared", "Recipes: recipes_data = recipes_data ",
	}
	if !slices.Equal(places, want) {
		t.Errorf("places = %q\nwant %q", places, want)
	}
	if got := b.filesIn(inFolder("/home/alex/media", "")); got != "song.txt" {
		t.Errorf("files = %q", got)
	}

	if got := b.filesIn(inFolder("/srv/films", "shared")); got != "both.txt" {
		t.Errorf("the folder of a volume has %q", got)
	}
	if got := b.refused(removeFiles(inFolder("/srv/films", ""), "shared")); !strings.Contains(got, "Recipes uses the folder") {
		t.Errorf("the folder of a volume can go away: %q", got)
	}
	if _, err := b.listFiles(inVolume("films_share", "")); err == nil {
		t.Error("a volume shows the files of a folder")
	}

	// Nobody gets anywhere else, whatever an app has.
	for _, folder := range []string{"/home/alex", "/etc", "/", "/var/lib/docker", "/srv/films/holidays", "/srv/other", "", "srv", "/srv/../etc"} {
		if response, err := b.listFiles(inFolder(folder, "")); err == nil {
			t.Errorf("%q has %v", folder, response)
		}
	}
	if _, err := b.listFiles(inFolder("/srv", "films")); err == nil {
		t.Error("a disk is a folder on the disk of the system")
	}
	if got := b.filesIn(inFolder("/srv", "")); strings.Contains(got, "films") {
		t.Errorf("the disk of the system has %q", got)
	}

	list, err := b.listFiles(inFolder("/srv/films", "holidays"))
	if err != nil {
		t.Fatal(err)
	}
	if list.GetTitle() != "Films" || list.GetLocked() != "" || len(list.GetUsers()) != 3 || list.GetFiles()[0].GetSizeBytes() != 4 || !list.GetFiles()[0].GetText() {
		t.Errorf("the folder is %v", list)
	}

	if err := s.Host.Unplug("sdb"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.listFiles(inFolder("/srv/films", "")); err == nil || !strings.Contains(err.Error(), "The disk Films is missing. Connect it again.") {
		t.Errorf("without its disk: %v", err)
	}
	if response, err = b.api.ListFilePlaces(t.Context(), connect.NewRequest(&nodekeepv1.ListFilePlacesRequest{})); err != nil || response.Msg.GetDisks()[0].GetBlocked() == "" {
		t.Errorf("without its disk: %v, %v", response, err)
	}
}

func TestOnlyAdministratorsSeeFiles(t *testing.T) {
	s, b := admin(t)
	address := b.prepare(inVolume("recipes_data", ""), "recipes.db")
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	if _, err := sam.listFiles(inVolume("recipes_data", "")); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("ListFiles() = %v", err)
	}
	if _, err := sam.api.StartUpload(t.Context(), connect.NewRequest(&nodekeepv1.StartUploadRequest{Folder: inVolume("recipes_data", ""), Name: "a"})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("StartUpload() = %v", err)
	}
	if status, _, _ := sam.get(address, nil); status != http.StatusForbidden {
		t.Errorf("the download of another person has the status %d", status)
	}
	if status, _, _ := open(t, s, fake.Alex).get(address, nil); status != http.StatusUnauthorized {
		t.Errorf("the download without a sign-in has the status %d", status)
	}
}

func TestTextFiles(t *testing.T) {
	s, b := admin(t)
	name := s.volumeFile("recipes_data", "settings.json")
	put(t, name, `{"trash_days": 30}`)
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ShowFile{ShowFile: inVolume("recipes_data", "settings.json")}})
	result, err := b.api.GetRunResult(t.Context(), connect.NewRequest(&nodekeepv1.GetRunResultRequest{RunId: run.GetId()}))
	if err != nil || !strings.Contains(result.Msg.GetValue(), "trash_days") || result.Msg.GetFile().GetPath() != "settings.json" {
		t.Errorf("result = %v, %v", result, err)
	}

	change := func(file *nodekeepv1.ChangeFile) *nodekeepv1.Change {
		file.Volume = "recipes_data"
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeFile{ChangeFile: file}}
	}
	save := func(path, content, version string) *nodekeepv1.Change {
		return change(&nodekeepv1.ChangeFile{Path: path, Version: version, To: &nodekeepv1.ChangeFile_Content{Content: []byte(content)}})
	}
	before := content(t, name)
	if got := b.refused(save("settings.json", "{}", "older")); !strings.Contains(got, "Open it again") {
		t.Errorf("a file that has changed: %q", got)
	}
	run = b.must(save("settings.json", "{}", result.Msg.GetVersion()))
	if content(t, name) != "{}" {
		t.Error("the file has not changed")
	}
	b.undo(run)
	if content(t, name) != before {
		t.Errorf("after the undo, the file has %q", content(t, name))
	}
	b.undo(b.must(save("new/file.txt", "x", "")))
	if got := b.filesIn(inVolume("recipes_data", "new")); got != "" {
		t.Errorf("files = %q", got)
	}

	late := s.volumeFile("recipes_data", "late.txt")
	plan := b.plan(save("late.txt", "mine", ""))
	put(t, late, "of the app")
	if run := b.finish(plan); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || content(t, late) != "of the app" {
		t.Errorf("run = %v, and the file has %q", run, content(t, late))
	}
	b.refused(change(&nodekeepv1.ChangeFile{Path: "../../secret", To: &nodekeepv1.ChangeFile_CopyRunId{CopyRunId: "../x"}}))
}

// TestDatabaseStays checks that nobody changes the files of a database while it runs.
func TestDatabaseStays(t *testing.T) {
	s, b := admin(t)
	list, err := b.listFiles(inVolume("photos_data", ""))
	if err != nil || !strings.Contains(list.GetLocked(), "The database PostgreSQL of Photos runs") {
		t.Errorf("the volume is %v, %v", list, err)
	}
	if database := list.GetDatabase(); database.GetWorkload() != "photos" || database.GetContainer() != "photos-db" {
		t.Errorf("the database that has to stop is %v", database)
	}
	if status, _, body := b.get(b.prepare(inVolume("photos_data", ""), "settings.json"), nil); status != http.StatusOK || !strings.Contains(body, "trash_days") {
		t.Errorf("the download has the status %d and %q", status, body)
	}
	data := inVolume("photos_data", "")
	for _, change := range []*nodekeepv1.Change{
		addFolder(inVolume("photos_data", "new")), removeFiles(data, "albums"), moveFiles(data, data, "other", "albums"),
		moveFiles(data, inVolume("recipes_data", ""), "", "albums"), moveFiles(inVolume("recipes_data", ""), data, "", "recipes.db"),
		{Change: &nodekeepv1.Change_ChangeFile{ChangeFile: &nodekeepv1.ChangeFile{Volume: "photos_data", Path: "settings.json", To: &nodekeepv1.ChangeFile_Content{Content: []byte("{}")}}}},
	} {
		if got := b.refused(change); !strings.Contains(got, "Stop photos-db first") {
			t.Errorf("%v: %q", change, got)
		}
	}
	if _, err := b.upload(data, "a.txt", "a", false); err == nil {
		t.Error("a file is new in the folder of the database")
	}
	b.must(stop("photos", "photos-db"))
	if list, err := b.listFiles(data); err != nil || list.GetDatabase() != nil || list.GetLocked() != "" {
		t.Errorf("without the database, the volume is %v, %v", list, err)
	}
	b.must(removeFiles(data, "albums"))
	if _, err := os.Stat(s.volumeFile("photos_data", "albums")); err == nil {
		t.Error("the folder is still there")
	}
}

func TestChangeFiles(t *testing.T) {
	s, b, folder := withArchive(t)
	top := inFolder("/srv/films", "")
	run := b.must(addFolder(inFolder("/srv/films", "series")))
	if run.GetTitle() != "Add the folder series to Films" {
		t.Errorf("title = %q", run.GetTitle())
	}
	b.refused(addFolder(inFolder("/srv/films", "series")))
	b.undo(run)
	if got := b.filesIn(top); got != "holidays notes.txt" {
		t.Errorf("after the undo: %q", got)
	}
	for _, name := range []string{".config", "holidays/.config"} { // Its undo needs the whole name.
		run := b.must(addFolder(inFolder("/srv/films", name)))
		if base := path.Base(name); !strings.HasPrefix(run.GetTitle(), "Add the folder "+base+" to Films") {
			t.Errorf("title = %q", run.GetTitle())
		}
		b.undo(run)
		if _, err := os.Stat(filepath.Join(folder, name)); err == nil {
			t.Errorf("%s is still there", name)
		}
	}
	b.must(addFolder(inFolder("/srv/films", "series")))
	put(t, filepath.Join(folder, "series", "one", "1.mkv"), "first")

	run = b.must(moveFiles(top, top, "hello.txt", "notes.txt"))
	if run.GetTitle() != "Rename notes.txt to hello.txt" || content(t, filepath.Join(folder, "hello.txt")) != "hello" {
		t.Errorf("run = %v", run)
	}
	b.undo(run)
	run = b.must(moveFiles(top, inFolder("/srv/films", "series"), "", "notes.txt"))
	if content(t, filepath.Join(folder, "series", "notes.txt")) != "hello" {
		t.Errorf("run = %v", run)
	}
	b.undo(run)
	if got := b.filesIn(top); got != "holidays series notes.txt" {
		t.Errorf("after the undo: %q", got)
	}

	for want, change := range map[string]*nodekeepv1.Change{
		"cannot go into itself":        moveFiles(top, inFolder("/srv/films", "series/one"), "", "series"),
		"already":                      moveFiles(top, top, "series", "notes.txt"),
		"It is there already":          moveFiles(top, top, "", "notes.txt"),
		"Photos uses the folder":       removeFiles(top, "holidays"),
		"change its Compose file":      moveFiles(top, inFolder("/srv/films", "series"), "", "holidays"),
		"not there any more":           removeFiles(top, "gone"),
		"not the name of a file":       removeFiles(top, "../films"),
		"Choose a file":                removeFiles(top),
		"There is no folder":           moveFiles(top, inFolder("/srv/films", "nowhere"), "", "notes.txt"),
		"no slash":                     moveFiles(top, top, "a/b", "notes.txt"),
		"Only one file at a time":      moveFiles(top, top, "a", "notes.txt", "series"),
		"is a disk of its own":         removeFiles(inFolder("/srv", ""), "films"),
		"No app uses the folder /etc":  removeFiles(inFolder("/etc", ""), "passwd"),
		"on a disk in use":             moveFiles(top, inFolder("/etc", ""), "", "notes.txt"),
		"There is no volume named etc": moveFiles(top, inVolume("etc", ""), "", "notes.txt"),
	} {
		if got := b.refused(change); !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}

	plan := b.plan(removeFiles(top, "series", "notes.txt"))
	if plan.GetFinal() || len(plan.GetWarnings()) > 0 {
		t.Errorf("plan = %v", plan)
	}
	if _, log := b.follow(b.begin(plan)); !slices.Contains(log, "series") || !slices.Contains(log, "notes.txt") {
		t.Errorf("the run does not say what it removes: %q", log)
	}
	if got := b.filesIn(top); got != "holidays" {
		t.Errorf("files = %q", got)
	}
	if got := b.historyTitles(1)[0]; got != "Remove 2 files and folders from Films" {
		t.Errorf("history = %q", got)
	}

	// A folder with a link in it goes away, and what the link leads to stays.
	outside := filepath.Join(t.TempDir(), "secret")
	put(t, outside, "x")
	if err := os.Symlink(filepath.Dir(outside), s.volumeFile("recipes_data", "trick")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.listFiles(inVolume("recipes_data", "trick")); err == nil {
		t.Error("the page follows a link")
	}
	b.must(removeFiles(inVolume("recipes_data", ""), "trick"))
	if content(t, outside) != "x" {
		t.Error("the file outside has changed")
	}
	// An app that names the link as its folder does not start with it.
	if err := os.Symlink("/etc", filepath.Join(folder, "away")); err != nil {
		t.Fatal(err)
	}
	s.Engine.Mount("wiki", "/srv/films/away")
	b.must(removeFiles(top, "away"))
}

// onOtherDisk puts a volume on another file system, which every Linux has in its memory.
func onOtherDisk(t *testing.T, s *Stack, volume string) {
	t.Helper()
	other, err := os.MkdirTemp("/dev/shm", "nodekeep")
	if err != nil {
		t.Skip("there is no other file system: ", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(other) })
	if err := os.RemoveAll(s.Engine.Folder(volume)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, s.Engine.Folder(volume)); err != nil {
		t.Fatal(err)
	}
}

func TestMoveToAnotherDisk(t *testing.T) {
	s, b, folder := withArchive(t)
	onOtherDisk(t, s, "nobody_data")
	put(t, filepath.Join(folder, "series", "one", "1.mkv"), "first")
	top, other := inFolder("/srv/films", ""), inVolume("nobody_data", "")
	run := b.must(moveFiles(top, other, "", "series", "notes.txt"))
	if run.GetSteps()[0].GetTitle() != "Copy to the other disk" || content(t, s.volumeFile("nobody_data", "series/one/1.mkv")) != "first" {
		t.Errorf("run = %v", run)
	}
	if got := b.filesIn(top); got != "holidays" {
		t.Errorf("the old folder has %q", got)
	}
	b.undo(run)
	if got := b.filesIn(top) + ", " + b.filesIn(other); got != "holidays series notes.txt, " {
		t.Errorf("after the undo: %q", got)
	}

	// Without enough space, nothing changes.
	s.Host.SetSpace("/srv/films", 2<<40, 100)
	run = b.must(moveFiles(top, other, "", "series"))
	if run, _ := b.apply(moveFiles(other, top, "", "series")); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "only 100 B free") {
		t.Errorf("on a full disk: %v", run)
	}
	if got := b.filesIn(top) + ", " + b.filesIn(other); got != "holidays notes.txt, series" {
		t.Errorf("after the failure: %q", got)
	}
	s.Host.SetSpace("/srv/films", 2<<40, 1<<40)
	b.undo(run)

	// Another disk that somebody has mounted in the folder has its own space.
	s.Host.SetSpace("/srv/films/holidays", 2<<40, 100)
	put(t, s.volumeFile("nobody_data", "more"), "x")
	if run, _ := b.apply(moveFiles(other, inFolder("/srv/films", "holidays"), "", "more")); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Error("the files are on a disk without space")
	}
	b.must(removeFiles(other, "more"))

	// The power fails when the copy is there, and does not have its name yet.
	drafts := func() []string {
		names, err := filepath.Glob(s.volumeFile("nobody_data", ".nodekeep-*"))
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	b.killDuring(moveFiles(top, other, "", "series", "notes.txt"), func(string) bool { return len(drafts()) == 2 })
	b.restart(nil)
	if err := s.Agent.CleanFiles(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left := drafts(); len(left) > 0 {
		t.Errorf("%q is left", left)
	}
	if got := b.filesIn(top) + ", " + b.filesIn(other); got != "holidays series notes.txt, " {
		t.Errorf("after the power has failed: %q", got)
	}
	b.must(moveFiles(top, other, "", "series"))
}

// TestPowerFailsAfterMove ends the agent when the copies have their names, and the old files are still
// there.
func TestPowerFailsAfterMove(t *testing.T) {
	s, b, folder := withArchive(t)
	onOtherDisk(t, s, "nobody_data")
	top, other := inFolder("/srv/films", ""), inVolume("nobody_data", "")
	old := func(name string) string { return s.volumeFile("nobody_data", name) }
	interrupt := func() string {
		t.Helper()
		put(t, old("series/one/1.mkv"), "first")
		put(t, old("song.txt"), "la")
		return b.killDuring(moveFiles(other, top, "", "series", "song.txt"), func(event string) bool {
			_, err := os.Stat(filepath.Join(folder, "song.txt"))
			return err == nil && strings.Contains(event, "/volumes/nobody_data")
		})
	}
	clean := func() {
		t.Helper()
		if err := s.Agent.CleanFiles(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	id := interrupt()
	b.restart(nil)
	clean()
	if got := b.filesIn(top) + ", " + b.filesIn(other); got != "holidays series notes.txt song.txt, " {
		t.Errorf("after the power has failed: %q", got)
	}
	run, _ := b.follow(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetSummary() != "2 files and folders moved." {
		t.Errorf("run = %v", run)
	}
	b.undo(run)
	if got := b.filesIn(top) + ", " + b.filesIn(other); got != "holidays notes.txt, series song.txt" {
		t.Errorf("after the undo: %q", got)
	}

	// An app has changed one of the old files meanwhile. Nobody loses that.
	id = interrupt()
	time.Sleep(20 * time.Millisecond) // The clock of a file system is not exact.
	put(t, old("series/one/1.mkv"), "changed")
	b.restart(nil)
	clean()
	if got := content(t, old("series/one/1.mkv")) + ", " + b.filesIn(other); got != "changed, series" {
		t.Errorf("the old folder has %q", got)
	}
	if run, _ = b.follow(id); run.GetCanUndo() || !strings.HasSuffix(run.GetSummary(), "the old folder still has 1 file that somebody has changed after the copy.") {
		t.Errorf("run = %v", run)
	}

	// The old disk is away, and comes back.
	b.must(removeFiles(top, "series", "song.txt"))
	b.must(removeFiles(other, "series"))
	id = interrupt()
	b.restart(nil)
	s.changeFact(t, "file_draft", id, map[string]any{"from": map[string]any{"folder": "/srv/films"}, "names": []string{"notes.txt", "gone"}})
	s.withoutFilms(b, func() {
		clean()
		if run, _ = b.follow(id); run.GetCanUndo() || !strings.HasSuffix(run.GetSummary(), "The old files are not removed yet.") {
			t.Errorf("without the old disk: %v", run)
		}
	})
	clean()
	if run, _ = b.follow(id); !run.GetCanUndo() || strings.Contains(run.GetSummary(), "yet") {
		t.Errorf("with the old disk: %v", run)
	}
	if _, err := os.Stat(filepath.Join(folder, "notes.txt")); err == nil {
		t.Error("the old file is still there")
	}
}

// TestMoveBetweenApps moves files of one app to another one, and back.
func TestMoveBetweenApps(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give files to somebody")
	}
	s, b := admin(t)
	give := func(id int, names ...string) {
		t.Helper()
		for _, name := range names {
			if err := os.Chown(name, id, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	owners := func(volume string) (got string) {
		t.Helper()
		for _, name := range []string{"series", "series/a", "series/b"} {
			info, err := os.Stat(s.volumeFile(volume, name))
			if err != nil {
				t.Fatal(err)
			}
			uid, _ := owner.Of(info)
			got += strconv.Itoa(uid) + " "
		}
		return got
	}
	check := func() {
		t.Helper()
		put(t, s.volumeFile("recipes_data", "series/a"), "a")
		put(t, s.volumeFile("recipes_data", "series/b"), "b")
		give(1000, s.volumeFile("recipes_data"), s.volumeFile("recipes_data", "series"), s.volumeFile("recipes_data", "series/a"))
		give(999, s.volumeFile("recipes_data", "series/b"))
		give(33, s.volumeFile("nobody_data"))
		run := b.must(moveFiles(inVolume("recipes_data", ""), inVolume("nobody_data", ""), "films", "series"))
		if err := os.Symlink("films", s.volumeFile("nobody_data", "series")); err != nil {
			t.Fatal(err)
		}
		if got := owners("nobody_data"); got != "33 33 999 " {
			t.Errorf("the files belong to %s", got)
		}
		if err := os.Remove(s.volumeFile("nobody_data", "series")); err != nil {
			t.Fatal(err)
		}
		b.undo(run)
		if got := owners("recipes_data"); got != "1000 1000 999 " {
			t.Errorf("after the undo, the files belong to %s", got)
		}
	}
	check()
	onOtherDisk(t, s, "nobody_data")
	check()
}

var uploadTime = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

func (b *browser) startUpload(at *nodekeepv1.FilePath, name string, size int, replace bool, group string) (*nodekeepv1.StartUploadResponse, error) {
	response, err := b.api.StartUpload(b.Context(), connect.NewRequest(&nodekeepv1.StartUploadRequest{
		Folder: at, Name: name, SizeBytes: uint64(size), ChangeTime: timestamppb.New(uploadTime), Replace: replace, Group: group,
	}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

func (b *browser) writeUpload(id string, offset uint64, piece string) (uint64, error) {
	response, err := b.api.WriteUpload(b.Context(), connect.NewRequest(&nodekeepv1.WriteUploadRequest{Id: id, Offset: offset, Content: []byte(piece)}))
	if err != nil {
		return 0, err
	}
	return response.Msg.GetOffset(), nil
}

// hashOf does what a browser does.
func hashOf(data string, piece int) []byte {
	all := sha256.New()
	for part := range slices.Chunk([]byte(data), piece) {
		sum := sha256.Sum256(part)
		all.Write(sum[:])
	}
	return all.Sum(nil)
}

func (b *browser) finishUpload(id string, hash []byte, last bool) (string, error) {
	stream, err := b.api.FinishUpload(b.Context(), connect.NewRequest(&nodekeepv1.FinishUploadRequest{Id: id, Hash: hash, Last: last}))
	if err != nil {
		return "", err
	}
	defer stream.Close()
	name := ""
	for stream.Receive() {
		name = stream.Msg().GetName()
	}
	return name, stream.Err()
}

func (b *browser) upload(at *nodekeepv1.FilePath, name, data string, replace bool) (string, error) {
	begun, err := b.startUpload(at, name, len(data), replace, "group of "+name)
	if err != nil {
		return "", err
	}
	piece := int(begun.GetPieceBytes())
	for offset := begun.GetOffset(); offset < uint64(len(data)); {
		if offset, err = b.writeUpload(begun.GetId(), offset, data[offset:min(len(data), int(offset)+piece)]); err != nil {
			return "", err
		}
	}
	return b.finishUpload(begun.GetId(), hashOf(data, piece), true)
}

func TestUpload(t *testing.T) {
	s, b, folder := withArchive(t)
	top := inFolder("/srv/films", "")
	film := strings.Repeat("0123456789abcdef", 7<<20/16)
	name, err := b.upload(top, "film.mkv", film, false)
	if err != nil || name != "film.mkv" || content(t, filepath.Join(folder, name)) != film {
		t.Fatalf("upload() = %q, %v", name, err)
	}
	if info, err := os.Stat(filepath.Join(folder, name)); err != nil || !info.ModTime().Equal(uploadTime) {
		t.Errorf("the file is %v, %v", info, err)
	}
	if got := b.historyTitles(2); got[0] != "Add film.mkv to Films" || strings.HasPrefix(got[1], "Add") {
		t.Errorf("history = %q", got)
	}

	found, err := b.api.FindFiles(t.Context(), connect.NewRequest(&nodekeepv1.FindFilesRequest{Folder: top, Names: []string{"film.mkv", "other", "holidays/beach.txt", "holidays/new.txt"}}))
	if err != nil || strings.Join(found.Msg.GetNames(), " ") != "film.mkv holidays/beach.txt" {
		t.Errorf("FindFiles() = %v, %v", found, err)
	}
	if name, err := b.upload(top, "film.mkv", "another", false); err != nil || name != "film (2).mkv" {
		t.Errorf("upload() = %q, %v", name, err)
	}
	if name, err := b.upload(top, "film.mkv", "short", true); err != nil || name != "film.mkv" || content(t, filepath.Join(folder, name)) != "short" {
		t.Errorf("upload() = %q, %v", name, err)
	}
	if name, err := b.upload(top, "2024/may/empty.txt", "", false); err != nil || name != "2024/may/empty.txt" || content(t, filepath.Join(folder, name)) != "" {
		t.Errorf("upload() = %q, %v", name, err)
	}
	for _, name := range []string{"", "..", "../x", "a//b", "/a", "holidays", ".nodekeep-x", "notes.txt/x"} {
		if final, err := b.upload(top, name, "x", true); err == nil {
			t.Errorf("%q is there as %q", name, final)
		}
	}
	if _, err := b.upload(inFolder("/srv", ""), "films/x", "x", false); err == nil {
		t.Error("a file is under the disk")
	}

	// Several files are one entry, which names all of them.
	for i, name := range []string{"a.txt", "b.txt"} {
		begun, err := b.startUpload(top, "many/"+name, 1, false, "many")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.writeUpload(begun.GetId(), 0, "x"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.finishUpload(begun.GetId(), hashOf("x", 1), i == 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.history("")[0]; got.GetTitle() != "Add 2 files to Films" || got.GetDetail() != "2 B. many/a.txt, many/b.txt" {
		t.Errorf("history = %v", got)
	}

	// A folder with nothing in it comes too.
	empty := &nodekeepv1.StartUploadRequest{Folder: top, Name: "many/new/empty", EmptyFolder: true, Group: "empty"}
	for range 2 { // The page asks again if the answer does not arrive.
		begun, err := b.api.StartUpload(t.Context(), connect.NewRequest(empty))
		if err != nil {
			t.Fatal(err)
		}
		if name, err := b.finishUpload(begun.Msg.GetId(), hashOf("", 1), true); err != nil || name != "many/new/empty" {
			t.Errorf("finishUpload() = %q, %v", name, err)
		}
	}
	if got := b.historyTitles(2); b.filesIn(inFolder("/srv/films", "many/new")) != "empty" || got[0] != "Add many/new/empty to Films" || got[1] == got[0] {
		t.Errorf("history = %q", got)
	}
	empty.Name = "notes.txt"
	if _, err := b.api.StartUpload(t.Context(), connect.NewRequest(empty)); err == nil {
		t.Error("a folder has the name of a file")
	}

	// Another disk that somebody has mounted in the folder has its own space.
	s.Host.SetSpace("/srv/films/holidays", 2<<40, 1<<30)
	if _, err := b.upload(inFolder("/srv/films", "holidays"), "late.txt", "x", false); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Errorf("on a full disk in the folder: %v", err)
	}

	s.Host.SetSpace("/srv/films", 2<<40, 1<<30)
	if _, err := b.upload(top, "late.txt", "x", false); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Errorf("on a full disk: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(folder, ".nodekeep-*")); len(left) > 0 {
		t.Errorf("%q is left", left)
	}
}

// TestUploadGoesOn breaks an upload in every way.
func TestUploadGoesOn(t *testing.T) {
	s, b, folder := withArchive(t)
	top, film := inFolder("/srv/films", ""), strings.Repeat("x", 3<<20+10)
	group := "one"
	begin := func() *nodekeepv1.StartUploadResponse {
		t.Helper()
		begun, err := b.startUpload(top, "film.mkv", len(film), false, group)
		if err != nil {
			t.Fatal(err)
		}
		return begun
	}
	clean := func() {
		t.Helper()
		if err := s.Agent.CleanFiles(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	begun := begin()
	id, piece := begun.GetId(), int(begun.GetPieceBytes())
	draft := filepath.Join(folder, ".nodekeep-upload-"+id)
	for _, wrong := range []struct {
		offset  uint64
		content string
	}{{5, film[:piece]}, {0, film[:piece-1]}, {0, film[:piece+1]}} {
		if offset, err := b.writeUpload(id, wrong.offset, wrong.content); offset != 0 || err != nil {
			t.Errorf("a wrong piece ends at %d, %v", offset, err)
		}
	}
	if offset, err := b.writeUpload(id, 0, film[:piece]); offset != uint64(piece) || err != nil {
		t.Fatalf("the first piece ends at %d, %v", offset, err)
	}
	if got := b.filesIn(top); strings.Contains(got, "nodekeep") || strings.Contains(got, "film.mkv") {
		t.Errorf("the page shows %q", got)
	}
	list, err := b.listFiles(top)
	if err != nil || len(list.GetUploads()) != 1 || list.GetUploads()[0].GetDoneBytes() != uint64(piece) {
		t.Errorf("list = %v, %v", list, err)
	}
	if info, err := os.Stat(draft); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the draft is %v, %v", info, err)
	}
	if _, err := b.finishUpload(id, hashOf(film, piece), true); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("without its end: %v", err)
	}

	// The power fails in the middle of a piece.
	put(t, draft, film[:piece]+"yyy")
	s.again(b)
	if again := begin(); again.GetId() != id || again.GetOffset() != uint64(piece) {
		t.Errorf("after a restart, the file is at %v", again)
	}
	if _, err := b.writeUpload(id, uint64(piece), film[piece:]); err != nil {
		t.Fatal(err)
	}
	if name, err := b.finishUpload(id, hashOf(film, piece), true); err != nil || name != "film.mkv" {
		t.Errorf("finishUpload() = %q, %v", name, err)
	}
	// The answer has not arrived, so the page asks again.
	if name, err := b.finishUpload(id, hashOf(film, piece), true); err != nil || name != "film.mkv" {
		t.Errorf("finishUpload() = %q, %v", name, err)
	}
	// A page that was asleep even begins again. The file must not be there twice.
	if again := begin(); again.GetId() != id || again.GetOffset() != uint64(len(film)) {
		t.Errorf("a finished file is at %v", again)
	}
	if name, err := b.finishUpload(id, hashOf(film, piece), true); err != nil || name != "film.mkv" {
		t.Errorf("finishUpload() = %q, %v", name, err)
	}
	if got := b.filesIn(top); got != "holidays film.mkv notes.txt" {
		t.Errorf("files = %q", got)
	}
	if titles := b.historyTitles(2); titles[0] != "Add film.mkv to Films" || titles[1] == titles[0] {
		t.Errorf("history = %q", titles)
	}
	group = "two"

	// The disk has something else than the browser.
	id = begin().GetId()
	for offset := 0; offset < len(film); offset += piece {
		if _, err := b.writeUpload(id, uint64(offset), film[offset:min(offset+piece, len(film))]); err != nil {
			t.Fatal(err)
		}
	}
	draft = filepath.Join(folder, ".nodekeep-upload-"+id)
	put(t, draft, "y"+film[1:])
	if _, err := b.finishUpload(id, hashOf(film, piece), true); err == nil || !strings.Contains(err.Error(), "not the same as your file") {
		t.Errorf("with another content: %v", err)
	}
	if _, err := os.Stat(draft); err == nil {
		t.Error("the wrong file is still there")
	}

	// The agent ends after the last step.
	id = begin().GetId()
	if err := os.Remove(filepath.Join(folder, ".nodekeep-upload-"+id)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.finishUpload(id, nil, true); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("without a draft: %v", err)
	}
	s.changeFact(t, "upload", id, map[string]any{"final": "film.mkv"})
	if name, err := b.finishUpload(id, nil, true); err != nil || name != "film.mkv" {
		t.Errorf("finishUpload() = %q, %v", name, err)
	}

	// The same, but the page begins again, or does not come back.
	group = "three"
	id = begin().GetId()
	if err := os.Remove(filepath.Join(folder, ".nodekeep-upload-"+id)); err != nil {
		t.Fatal(err)
	}
	s.changeFact(t, "upload", id, map[string]any{"final": "film.mkv"})
	if again := begin(); again.GetOffset() != uint64(len(film)) {
		t.Errorf("a finished file is at %v", again)
	}
	s.changeFact(t, "upload", id, map[string]any{"done": nil})
	clean()
	s.changeFact(t, "upload", id, map[string]any{"done": time.Now().Add(-time.Hour)})
	clean()
	if titles := b.historyTitles(2); titles[0] != "Add film.mkv to Films" {
		t.Errorf("history = %q", titles)
	}
	group = "four"

	// Somebody gives up.
	id = begin().GetId()
	if _, err := b.api.CancelUpload(t.Context(), connect.NewRequest(&nodekeepv1.CancelUploadRequest{Id: id})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.writeUpload(id, 0, film[:piece]); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("after a cancel: %v", err)
	}
	// Somebody forgets it.
	id = begin().GetId()
	b.refused(removeFiles(inFolder("/srv", ""), "films"))
	yesterday := time.Now().Add(-25 * time.Hour)
	s.changeFact(t, "upload", id, map[string]any{"begun": yesterday})
	clean()
	draft = filepath.Join(folder, ".nodekeep-upload-"+id)
	if _, err := os.Stat(draft); err != nil {
		t.Errorf("a file that somebody adds is gone: %v", err)
	}
	if err := os.Chtimes(draft, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	// What is on a disk that is away stays until the disk is back.
	s.withoutFilms(b, func() {
		clean()
		if _, err := store.Fact[map[string]any](t.Context(), s.Store, "upload", id); err != nil {
			t.Errorf("nobody knows of the file on the disk any more: %v", err)
		}
	})
	clean()
	if left, _ := filepath.Glob(filepath.Join(folder, ".nodekeep-*")); len(left) > 0 {
		t.Errorf("%q is left", left)
	}
}

// TestUploadBelongsToOnePerson lets another administrator go on with an upload.
func TestUploadBelongsToOnePerson(t *testing.T) {
	s, b := admin(t)
	person := b.somebody("sam")
	b.must(savePerson(&nodekeepv1.Person{Id: person.GetId(), Name: person.GetName(), Email: person.GetEmail(), Groups: []string{"nodekeep-admins"}}))
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	at := inVolume("recipes_data", "")
	begun, err := b.startUpload(at, "a.txt", 1, false, "of alex")
	if err != nil {
		t.Fatal(err)
	}
	// The history would say that Alex has added what Sam has sent.
	if _, err := sam.writeUpload(begun.GetId(), 0, "x"); err == nil || !strings.Contains(err.Error(), "Somebody else adds this file") {
		t.Errorf("another person writes to the file: %v", err)
	}
	if _, err := sam.upload(at, "a.txt", "x", false); err != nil {
		t.Fatal(err)
	}
	if got := b.history("")[0]; got.GetTitle() != "Add a.txt to recipes_data" || !strings.HasPrefix(got.GetActor(), "Sam Example") {
		t.Errorf("history = %v", got)
	}
}

// changeFact changes what the agent has noted.
func (s *Stack) changeFact(t *testing.T, kind, id string, to map[string]any) {
	t.Helper()
	fact, err := store.Fact[map[string]any](context.Background(), s.Store, kind, id)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range to {
		fact[name] = value
	}
	if err := s.Store.SaveFact(context.Background(), kind, id, fact); err != nil {
		t.Fatal(err)
	}
}

func (b *browser) prepare(at *nodekeepv1.FilePath, names ...string) string {
	b.Helper()
	response, err := b.api.PrepareDownload(b.Context(), connect.NewRequest(&nodekeepv1.PrepareDownloadRequest{Folder: at, Names: names}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg.GetAddress()
}

func (b *browser) get(address string, header map[string]string) (int, http.Header, string) {
	b.Helper()
	request, err := http.NewRequestWithContext(b.Context(), http.MethodGet, b.stack.URL+"/api"+address, nil)
	if err != nil {
		b.Fatal(err)
	}
	for name, value := range header {
		request.Header.Set(name, value)
	}
	response, err := b.client.Do(request)
	if err != nil {
		b.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		b.Fatal(err)
	}
	return response.StatusCode, response.Header, string(body)
}

func TestDownload(t *testing.T) {
	s, b, folder := withArchive(t)
	top := inFolder("/srv/films", "")
	put(t, filepath.Join(folder, "Größe.html"), "<script>alert(1)</script>")
	address := b.prepare(top, "Größe.html")
	status, header, body := b.get(address, nil)
	if status != http.StatusOK || body != "<script>alert(1)</script>" {
		t.Errorf("status = %d, body = %q", status, body)
	}
	for name, want := range map[string]string{
		"Content-Type": "application/octet-stream", "Content-Disposition": "attachment; filename*=utf-8''Gr%C3%B6%C3%9Fe.html", "X-Content-Type-Options": "nosniff", "Accept-Ranges": "bytes",
	} {
		if got := strings.Join(header.Values(name), "|"); got != want {
			t.Errorf("%s = %q", name, got)
		}
	}
	status, _, body = b.get(address, map[string]string{"Range": "bytes=8-", "If-Range": header.Get("ETag")})
	if status != http.StatusPartialContent || body != "alert(1)</script>" {
		t.Errorf("status = %d, body = %q", status, body)
	}
	if got := b.historyTitles(2); got[0] != "Download Größe.html from Films" || got[1] == got[0] {
		t.Errorf("history = %q", got)
	}
	put(t, filepath.Join(folder, "Größe.html"), "another")
	if status, _, body = b.get(address, map[string]string{"Range": "bytes=2-", "If-Range": header.Get("ETag")}); status != http.StatusOK || body != "another" {
		t.Errorf("another file goes on with the status %d and %q", status, body)
	}

	if err := os.Symlink("/etc/passwd", filepath.Join(folder, "holidays", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(folder, "holidays", "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	status, header, body = b.get(b.prepare(top, "holidays", "notes.txt"), nil)
	if status != http.StatusOK || header.Get("Content-Disposition") != "attachment; filename=Films.zip" {
		t.Errorf("status = %d, header = %v", status, header)
	}
	if entry := b.history("")[0]; entry.GetDetail() != "holidays, notes.txt" {
		t.Errorf("the history does not say what it was: %v", entry)
	}
	archive, err := zip.NewReader(bytes.NewReader([]byte(body)), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, file := range archive.File {
		from, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(from)
		if err != nil {
			t.Fatal(err)
		}
		got[file.Name] = string(data)
	}
	want := map[string]string{"holidays/": "", "holidays/empty/": "", "holidays/beach.txt": "sand", "notes.txt": "hello"}
	if one, _ := json.Marshal(got); true {
		if two, _ := json.Marshal(want); !bytes.Equal(one, two) {
			t.Errorf("the archive has %s", one)
		}
	}

	for _, names := range [][]string{{}, {"link"}, {"gone"}, {"../x"}, {"holidays/beach.txt"}} {
		if _, err := b.api.PrepareDownload(t.Context(), connect.NewRequest(&nodekeepv1.PrepareDownloadRequest{Folder: inFolder("/srv/films", "holidays"), Names: names})); err == nil {
			t.Errorf("%q can be downloaded", names)
		}
	}
	for i := range 300 {
		put(t, filepath.Join(folder, "many", fmt.Sprintf("%0200d", i)), "")
	}
	many := strings.Split(b.filesIn(inFolder("/srv/films", "many")), " ")
	b.prepare(inFolder("/srv/films", "many"), many...)
	if entries := b.history(""); entries[2].GetTitle() != entries[0].GetTitle() || !strings.Contains(entries[2].GetDetail(), many[0]) || !strings.HasSuffix(entries[0].GetDetail(), many[len(many)-1]) {
		t.Errorf("the history does not name all files: %v", entries)
	}
	if status, _, _ := b.get("/download/unknown", nil); status != http.StatusNotFound {
		t.Errorf("an unknown address has the status %d", status)
	}
	s.again(b)
	if status, _, _ := b.get(address, nil); status != http.StatusOK {
		t.Errorf("after a restart of the agent, the status is %d", status)
	}
}

func TestFolderSizes(t *testing.T) {
	_, b, folder := withArchive(t)
	put(t, filepath.Join(folder, "holidays", "2026", "lake.txt"), "water")
	sizes := func(at *nodekeepv1.FilePath, names ...string) (map[string]uint64, error) {
		response, err := b.api.GetFolderSizes(t.Context(), connect.NewRequest(&nodekeepv1.GetFolderSizesRequest{Folder: at, Names: names}))
		if err != nil {
			return nil, err
		}
		return response.Msg.GetSizes(), nil
	}
	got, err := sizes(inFolder("/srv/films", ""), "holidays", "missing", "..", "nodekeep-volumes")
	if want := map[string]uint64{"holidays": 9}; err != nil || !maps.Equal(got, want) {
		t.Errorf("sizes = %v, %v; want %v", got, err, want)
	}
	if _, err := sizes(inFolder("/etc", ""), "ssh"); err == nil {
		t.Error("somebody can look into folders that are not for files")
	}
	places, err := b.api.ListFilePlaces(t.Context(), connect.NewRequest(&nodekeepv1.ListFilePlacesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, disk := range places.Msg.GetDisks() {
		if disk.GetUsedBytes() == 0 || disk.GetUsedBytes() > disk.GetSizeBytes() {
			t.Errorf("disk = %v", disk)
		}
	}
}
