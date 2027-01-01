package stack

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func restoreFiles(id, part, path string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreFiles{RestoreFiles: &nodekeepv1.RestoreFiles{What: &nodekeepv1.BackupPath{Id: id, Part: part, Path: path}}}}
}

func (b *browser) backupFiles(id, part, path string) ([]*nodekeepv1.BackupFile, error) {
	response, err := b.api.ListBackupFiles(b.Context(), connect.NewRequest(&nodekeepv1.ListBackupFilesRequest{Folder: &nodekeepv1.BackupPath{Id: id, Part: part, Path: path}}))
	if err != nil {
		return nil, err
	}
	return response.Msg.GetFiles(), nil
}

func (b *browser) download(id, part, path string) ([]byte, error) {
	stream, err := b.api.DownloadBackup(b.Context(), connect.NewRequest(&nodekeepv1.DownloadBackupRequest{File: &nodekeepv1.BackupPath{Id: id, Part: part, Path: path}}))
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	var content []byte
	for stream.Receive() {
		content = append(content, stream.Msg().GetContent()...)
	}
	return content, stream.Err()
}

func TestFilesOfBackup(t *testing.T) {
	_, b, photo := withBackups(t)
	b.must(backUp("photos", "@node"))
	id := b.saved("photos")[0].GetId()
	parts, err := b.backupFiles(id, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, part := range parts {
		kinds = append(kinds, part.GetKind()+" "+part.GetName())
		if want := part.GetKind() == "Volume"; part.GetRestorable() != want {
			t.Errorf("%s can come back: %v", part.GetName(), part.GetRestorable())
		}
	}
	for _, want := range []string{"Volume photos_data", "Database as SQL photos-db.sql"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("the parts are %q, without %q", kinds, want)
		}
	}

	files, err := b.backupFiles(id, "photos_data", "albums")
	if i := slices.IndexFunc(files, func(f *nodekeepv1.BackupFile) bool { return f.GetName() == "holiday.txt" }); err != nil || i < 0 ||
		files[i].GetFolder() || !files[i].GetRestorable() || files[i].GetSizeBytes() != uint64(len(read(photo))) || files[i].GetChangeTime() == nil {
		t.Errorf("files = %v, %v", files, err)
	}
	for _, unknown := range []string{"missing", "albums/holiday.txt", "../../etc"} {
		if _, err := b.backupFiles(id, "photos_data", unknown); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("%s: %v", unknown, err)
		}
	}
	if _, err := b.backupFiles(b.saved("@node")[0].GetId(), "", ""); err == nil {
		t.Error("the files of Nodekeep itself can be seen")
	}

	if content, err := b.download(id, "photos_data", "albums/holiday.txt"); err != nil || string(content) != read(photo) {
		t.Errorf("the download has %q, %v", content, err)
	}
	if content, err := b.download(id, "photos-db.sql", ""); err != nil || !strings.Contains(string(content), "CREATE TABLE") {
		t.Errorf("the database has %q, %v", content, err)
	}
	content, err := b.download(id, "photos_data", "albums")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(archive.File, func(f *zip.File) bool {
		file, err := f.Open()
		if err != nil {
			return false
		}
		defer file.Close()
		content, _ := io.ReadAll(file)
		return strings.HasSuffix(f.Name, "albums/holiday.txt") && string(content) == read(photo)
	}) {
		t.Errorf("the archive does not have the file")
	}
	if _, err := b.download(id, "photos_data", "missing"); err == nil {
		t.Error("a file that is not there can be downloaded")
	}
	history, err := b.api.ListHistory(t.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{Query: "holiday.txt"}))
	if err != nil || len(history.Msg.GetEntries()) == 0 || !strings.HasPrefix(history.Msg.GetEntries()[0].GetTitle(), "Download photos_data/albums/holiday.txt from the backup of photos") {
		t.Errorf("the history does not show the download: %v, %v", history, err)
	}
}

func TestRestoreFiles(t *testing.T) {
	s, b, photo := withBackups(t)
	before, late := read(photo), filepath.Join(filepath.Dir(photo), "late.txt")
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	write(t, photo, "damaged")
	write(t, late, "late")
	// The app may have given the folder other rights since then.
	if err := os.Chmod(filepath.Dir(photo), 0o711); err != nil { //nolint:gosec // What the test looks for.
		t.Fatal(err)
	}
	run := b.must(restoreFiles(id, "photos_data", "albums/holiday.txt"))
	if info, err := os.Stat(filepath.Dir(photo)); err != nil || info.Mode().Perm() != 0o711 {
		t.Errorf("the folder of the file has the rights %v, %v", info.Mode(), err)
	}
	if read(photo) != before || read(late) != "late" {
		t.Errorf("after the restoration, the files have %q and %q", read(photo), read(late))
	}
	if !s.Engine.Find("photos-web").Running || !s.Engine.Find("photos-db").Running {
		t.Error("the app does not run")
	}
	b.undo(run)
	if read(photo) != "damaged" {
		t.Errorf("after the undo, the file has %q", read(photo))
	}

	for _, wrong := range []*nodekeepv1.Change{
		restoreFiles(id, "photos-db.sql", ""), restoreFiles(id, "photos_data", "missing/file"), restoreFiles(id, "recipes_data", ""), restoreFiles("0", "photos_data", ""),
	} {
		b.refused(wrong)
	}
}

// TestRestoreFolder brings back a folder that is gone, and all of a volume.
func TestRestoreFolder(t *testing.T) {
	_, b, photo := withBackups(t)
	before, albums := read(photo), filepath.Dir(photo)
	other := filepath.Join(filepath.Dir(albums), "other.txt")
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	write(t, other, "other")
	if err := os.RemoveAll(albums); err != nil {
		t.Fatal(err)
	}
	run := b.must(restoreFiles(id, "photos_data", "albums/holiday.txt"))
	if read(photo) != before {
		t.Errorf("the file has %q", read(photo))
	}
	b.undo(run) // This removes the folder again, and nothing else.
	if _, err := os.Lstat(albums); err == nil || read(other) != "other" {
		t.Errorf("after the undo: %v, and the other file has %q", err, read(other))
	}

	run = b.must(restoreFiles(id, "photos_data", ""))
	if read(photo) != before || read(other) != "" {
		t.Errorf("after the restoration, the files have %q and %q", read(photo), read(other))
	}
	b.undo(run)
	if read(photo) != "" || read(other) != "other" {
		t.Errorf("after the undo, the files have %q and %q", read(photo), read(other))
	}
}

// TestRestoreFilesThroughLink does not let an app lead Nodekeep out of its volume.
func TestRestoreFilesThroughLink(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(backUp("photos"))
	change := restoreFiles(b.saved("photos")[0].GetId(), "photos_data", "albums/holiday.txt")
	plan := b.plan(change)
	outside := t.TempDir()
	if err := os.RemoveAll(filepath.Dir(photo)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Dir(photo)); err != nil {
		t.Fatal(err)
	}
	b.refused(change)
	if run := b.finish(plan); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if entries, _ := os.ReadDir(outside); len(entries) > 0 {
		t.Errorf("outside of the volume, there is %v", entries)
	}
	if !s.Engine.Find("photos-web").Running {
		t.Error("the app does not run")
	}
}

func TestRestoreFilesThatFails(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(backUp("photos"))
	write(t, photo, "today")
	plan := b.plan(restoreFiles(b.saved("photos")[0].GetId(), "photos_data", "albums/holiday.txt"))
	s.Host.BrokenBackups = true
	if run := b.finish(plan); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || read(photo) != "today" {
		t.Errorf("run = %v, and the file has %q", run, read(photo))
	}
	if !s.Engine.Find("photos-web").Running {
		t.Error("the app does not run")
	}
}

// TestDumpThatFails has a backup without the database as SQL.
func TestDumpThatFails(t *testing.T) {
	s, b, _ := withBackups(t)
	s.Engine.BreakDumps()
	b.must(backUp("photos"))
	parts, err := b.backupFiles(b.saved("photos")[0].GetId(), "", "")
	if err != nil || len(parts) == 0 || slices.ContainsFunc(parts, func(f *nodekeepv1.BackupFile) bool { return f.GetKind() == "Database as SQL" }) {
		t.Errorf("parts = %v, %v", parts, err)
	}
}

// withFolder lets Photos use a folder or a file of the node.
func withFolder(b *browser, path string) {
	b.Helper()
	app := b.app("photos")
	compose := strings.Replace(app.GetCompose(), "data:/var/lib/postgresql", "data:/var/lib/postgresql, '"+path+":/shared'", 1)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose}}})
}

// TestRestoreFolderOfNode brings back a folder that is gone, and removes it again.
func TestRestoreFolderOfNode(t *testing.T) {
	_, b, _ := withBackups(t)
	folder := filepath.Join(t.TempDir(), "shared")
	list, other := filepath.Join(folder, "list.txt"), filepath.Join(folder, "other.txt")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, list, "before")
	withFolder(b, folder)
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()

	write(t, list, "today")
	write(t, other, "other")
	run := b.must(restoreFiles(id, folder, ""))
	if read(list) != "before" || read(other) != "other" {
		t.Errorf("after the restoration, the files have %q and %q", read(list), read(other))
	}
	b.undo(run)
	if read(list) != "today" || read(other) != "other" {
		t.Errorf("after the undo, the files have %q and %q", read(list), read(other))
	}

	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	run = b.must(restoreFiles(id, folder, ""))
	if read(list) != "before" {
		t.Errorf("the file has %q", read(list))
	}
	undone := b.must(undo(run))
	if _, err := os.Lstat(folder); err == nil {
		t.Error("the folder is still there after the undo")
	}
	b.undo(undone)
	if read(list) != "before" {
		t.Errorf("after the undo of the undo, the file has %q", read(list))
	}
}

// TestRestoreFileOfNode has an app that uses a single file of the node.
func TestRestoreFileOfNode(t *testing.T) {
	_, b, _ := withBackups(t)
	dir := t.TempDir()
	file, beside := filepath.Join(dir, "settings.ini"), filepath.Join(dir, "beside.ini")
	write(t, file, "before")
	withFolder(b, file)
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	parts, err := b.backupFiles(id, "", "")
	if i := slices.IndexFunc(parts, func(f *nodekeepv1.BackupFile) bool { return f.GetName() == file }); err != nil || i < 0 || parts[i].GetFolder() || !parts[i].GetRestorable() {
		t.Errorf("parts = %v, %v", parts, err)
	}
	if content, err := b.download(id, file, ""); err != nil || string(content) != "before" {
		t.Errorf("the download has %q, %v", content, err)
	}
	write(t, file, "today")
	write(t, beside, "beside")
	run := b.must(restoreFiles(id, file, ""))
	if read(file) != "before" || read(beside) != "beside" {
		t.Errorf("after the restoration, the files have %q and %q", read(file), read(beside))
	}
	b.undo(run)
	if read(file) != "today" || read(beside) != "beside" {
		t.Errorf("after the undo, the files have %q and %q", read(file), read(beside))
	}
}

// TestRestoreFilesThatOthersUse keeps the files as they are, because they would change under
// another container.
func TestRestoreFilesThatOthersUse(t *testing.T) {
	s, b, photo := withBackups(t)
	folder := t.TempDir()
	list := filepath.Join(folder, "list.txt")
	write(t, list, "before")
	withFolder(b, folder)
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	write(t, photo, "today")
	write(t, list, "today")

	plan := b.plan(restoreFiles(id, "photos_data", "albums/holiday.txt"))
	s.Engine.Attach("recipes-web", "photos_data")
	if run := b.finish(plan); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "also uses photos_data") {
		t.Errorf("run = %v", run)
	}
	s.Engine.Mount("wiki", filepath.Dir(folder))
	if problem := b.refused(restoreFiles(id, folder, "list.txt")); !strings.Contains(problem, "also uses "+folder) {
		t.Errorf("problem = %q", problem)
	}
	if read(photo) != "today" || read(list) != "today" {
		t.Errorf("the files have %q and %q", read(photo), read(list))
	}
	b.must(stop("", "wiki"))
	b.must(restoreFiles(id, folder, "list.txt"))
	if read(list) != "before" {
		t.Errorf("the file has %q", read(list))
	}
}

// TestRestoreFilesOfBrokenApp brings back one of several damaged files. The database starts
// only after the other container, whose network it uses.
func TestRestoreFilesOfBrokenApp(t *testing.T) {
	s, b, photo := withBackups(t)
	before := read(photo)
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	write(t, photo, "damaged")
	s.Engine.Join("photos-db", "photos-web")
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Broken = true })
	b.must(restoreFiles(id, "photos_data", "albums/holiday.txt"))
	if read(photo) != before {
		t.Errorf("the file has %q", read(photo))
	}
	if !s.Engine.Find("photos-web").Running || !s.Engine.Find("photos-db").Running {
		t.Error("the app does not run")
	}
}

// TestRestoreFilesOfStoppedApp does not start what nobody uses.
func TestRestoreFilesOfStoppedApp(t *testing.T) {
	s, b, photo := withBackups(t)
	before := read(photo)
	b.must(backUp("photos"))
	b.must(stop("photos", ""))
	write(t, photo, "damaged")
	b.must(restoreFiles(b.saved("photos")[0].GetId(), "photos_data", "albums/holiday.txt"))
	if read(photo) != before || s.Engine.Find("photos-web").Running || s.Engine.Find("photos-db").Running {
		t.Errorf("the file has %q, and the app runs: %v", read(photo), s.Engine.Find("photos-web").Running)
	}
}

// TestRestoreFolderWithBackups keeps the backups that are below a folder. No backup has them.
func TestRestoreFolderWithBackups(t *testing.T) {
	s, b, photo := withBackups(t)
	backups := filepath.Join(filepath.Dir(photo), "backups")
	if err := os.Mkdir(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(backups, ".nodekeep-backups"), "")
	write(t, filepath.Join(backups, "config"), "config")
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	for _, c := range []*nodekeepv1.Change{restoreFiles(id, "photos_data", ""), restoreFiles(id, "photos_data", "albums"), restoreApp(id, false)} {
		if run := b.finish(b.plan(c)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "has backups of Nodekeep") {
			t.Errorf("run = %v", run)
		}
	}
	if read(filepath.Join(backups, "config")) != "config" || !s.Engine.Find("photos-web").Running {
		t.Error("the backups are gone, or the app does not run")
	}
	b.must(restoreFiles(id, "photos_data", "albums/holiday.txt"))
}

// TestStrangeNames has a file whose name is not in UTF-8, which restic cannot find again.
func TestStrangeNames(t *testing.T) {
	_, b, photo := withBackups(t)
	strange := filepath.Join(filepath.Dir(photo), "caf\xe9.txt")
	write(t, strange, "coffee")
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	files, err := b.backupFiles(id, "photos_data", "albums")
	i := slices.IndexFunc(files, func(f *nodekeepv1.BackupFile) bool { return strings.HasPrefix(f.GetName(), "caf") })
	if err != nil || i < 0 || files[i].GetRestorable() {
		t.Fatalf("files = %v, %v", files, err)
	}
	b.refused(restoreFiles(id, "photos_data", "albums/"+files[i].GetName()))
	write(t, strange, "tea")
	b.must(restoreFiles(id, "photos_data", "albums"))
	if read(strange) != "coffee" {
		t.Errorf("the file has %q", read(strange))
	}
}

// TestNoDumpOfSkippedData leaves out a database whose data the user wants in no backup.
func TestNoDumpOfSkippedData(t *testing.T) {
	_, b, _ := withBackups(t)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SkipBackupParts{SkipBackupParts: &nodekeepv1.SkipBackupParts{App: "photos", Part: "photos_data", Skip: true}}})
	b.must(backUp("photos"))
	parts, err := b.backupFiles(b.saved("photos")[0].GetId(), "", "")
	if err != nil || slices.ContainsFunc(parts, func(f *nodekeepv1.BackupFile) bool {
		return f.GetKind() == "Database as SQL" || f.GetKind() == "Volume"
	}) {
		t.Errorf("parts = %v, %v", parts, err)
	}
}

// TestHistoryHasEachDownload does not let anybody hide one among many others.
func TestHistoryHasEachDownload(t *testing.T) {
	_, b, _ := withBackups(t)
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()
	const downloads = 12
	for range downloads {
		if _, err := b.download(id, "photos-db.sql", ""); err != nil {
			t.Fatal(err)
		}
	}
	history, err := b.api.ListHistory(t.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{Query: "Download photos-db.sql"}))
	if err != nil || len(history.Msg.GetEntries()) != downloads {
		t.Errorf("the history has %d downloads, %v", len(history.Msg.GetEntries()), err)
	}
}

// TestRestoreFilesThatIsCanceled cancels the run once the file is back, while the app starts.
func TestRestoreFilesThatIsCanceled(t *testing.T) {
	s, b, photo := withBackups(t)
	before := read(photo)
	b.must(backUp("photos"))
	write(t, photo, "today")
	id := b.begin(b.plan(restoreFiles(b.saved("photos")[0].GetId(), "photos_data", "albums/holiday.txt")))
	for deadline := time.Now().Add(time.Minute); read(photo) != before || !s.Engine.Runs("photos-web"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the file does not come back")
		}
	}
	if _, err := b.api.CancelRun(t.Context(), connect.NewRequest(&nodekeepv1.CancelRunRequest{RunId: id})); err != nil {
		t.Fatal(err)
	}
	if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_CANCELED || read(photo) != "today" {
		t.Errorf("run = %v, and the file has %q", run, read(photo))
	}
	if !s.Engine.Find("photos-web").Running || !s.Engine.Find("photos-db").Running {
		t.Error("the app does not run")
	}
}
