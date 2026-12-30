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

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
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
	run := b.must(restoreFiles(id, "photos_data", "albums/holiday.txt"))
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
	s.Host.BrokenDumps = true
	b.must(backUp("photos"))
	parts, err := b.backupFiles(b.saved("photos")[0].GetId(), "", "")
	if err != nil || len(parts) == 0 || slices.ContainsFunc(parts, func(f *nodekeepv1.BackupFile) bool { return f.GetKind() == "Database as SQL" }) {
		t.Errorf("parts = %v, %v", parts, err)
	}
}
