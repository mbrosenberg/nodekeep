package backup

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
)

func TestSSHKey(t *testing.T) {
	key, err := signingKey("recovery")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, privateKey(key), 0o600); err != nil {
		t.Fatal(err)
	}
	// OpenSSH itself has to understand the file.
	output, err := exec.CommandContext(t.Context(), "ssh-keygen", "-y", "-f", file).CombinedOutput()
	want, _, _ := strings.Cut(publicKey(key), " nodekeep")
	if err != nil || !strings.HasPrefix(string(output), want) {
		t.Errorf("ssh-keygen = %s, %v, want %s", output, err, want)
	}
	if other, _ := signingKey("another"); key.Equal(other) {
		t.Error("two recovery keys lead to the same key")
	}
}

func TestCheckTarget(t *testing.T) {
	protected := []string{"/var/lib/nodekeep"}
	for name, target := range map[string]Target{
		"nothing":             {},
		"the whole node":      {Folder: &Folder{Path: "/"}},
		"a folder of Debian":  {Folder: &Folder{Path: "/etc/../usr/backup"}},
		"a folder in memory":  {Folder: &Folder{Path: "/tmp/backup"}},
		"Nodekeep itself":     {Folder: &Folder{Path: "/var/lib/nodekeep/x"}},
		"an option as disk":   {Folder: &Folder{Disk: "x -o suid", Path: "/x"}},
		"an option as host":   {Server: &Server{Host: "-oProxyCommand=x", User: "backup", Path: "x"}},
		"an option as user":   {Server: &Server{Host: "nas.example.net", User: "-l", Path: "x"}},
		"no user":             {Server: &Server{Host: "nas.example.net", Path: "x"}},
		"no folder":           {Server: &Server{Host: "nas.example.net", User: "backup"}},
		"a quote in the path": {Server: &Server{Host: "nas.example.net", User: "backup", Path: `x" y`}},
		"an unknown protocol": {Bucket: &Bucket{Endpoint: "ftp://s3.example.net", Name: "backups"}},
		"no bucket":           {Bucket: &Bucket{Endpoint: "s3.example.net"}},
		"a password":          {REST: "https://alex:secret@backup.example.net"},
		"a program":           {REST: "rclone:x"},
	} {
		if err := target.Check(protected); err == nil {
			t.Errorf("Check() accepts %s", name)
		}
	}
	for _, target := range []Target{
		{Folder: &Folder{Path: "/mnt/backup"}}, {Folder: &Folder{Disk: "5A1E-0F6C", Path: "nodekeep"}},
		{Server: &Server{Host: "192.168.1.5", User: "backup", Path: "/srv/nodekeep"}}, {Server: &Server{Host: "2001:db8::5", User: "backup", Path: "nodekeep"}},
		{Bucket: &Bucket{Endpoint: "s3.example.net", Name: "backups", Path: "/home/"}}, {REST: "https://backup.example.net:8000/home"},
	} {
		if err := target.Check(protected); err != nil || target.Title() == "" {
			t.Errorf("Check(%+v) = %v", target, err)
		}
	}
}

func TestUntested(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2026, 5, day, 3, 0, 0, 0, time.UTC) }
	status := Status{Backups: []Backup{ // newest first
		{ID: "a3", Item: "photos", At: at(3)}, {ID: "b3", Item: "recipes", At: at(3)}, {ID: "a2", Item: "photos", At: at(2)}, {ID: "b2", Item: "recipes", At: at(2)},
	}}
	if got, _ := status.Untested(); got.ID != "a3" {
		t.Errorf("the first test is for %s", got.ID)
	}
	status.Tests = map[string]Test{"a2": {At: at(2)}}
	if got, _ := status.Untested(); got.ID != "b3" {
		t.Errorf("the next test is for %s", got.ID)
	}
	status.Tests["b3"] = Test{At: at(3)}
	if got, _ := status.Untested(); got.ID != "a3" {
		t.Errorf("the test after that is for %s", got.ID)
	}
	if _, ok := (Status{}).Untested(); ok {
		t.Error("there is something to test without backups")
	}
}

// lines is a log.
type lines []string

func (l *lines) Log(line string)  { *l = append(*l, line) }
func (l *lines) Warn(line string) { *l = append(*l, "! "+line) }

func testRepository(t *testing.T, folder, key string) repository {
	t.Helper()
	return repository{runner: command.Host{}, address: folder, key: key, env: []string{"RESTIC_CACHE_DIR=" + t.TempDir()}}
}

func TestAnotherKey(t *testing.T) {
	folder, memory := filepath.Join(t.TempDir(), "backups"), t.TempDir()
	first, second := testRepository(t, folder, "first"), testRepository(t, folder, "second")
	if err := first.prepare(t.Context(), memory, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := second.prepare(t.Context(), memory, "", nil); err != errWrongKey { //nolint:errorlint // It must not be wrapped.
		t.Errorf("prepare() without the key = %v", err)
	}
	if err := second.prepare(t.Context(), memory, "wrong", nil); err == nil || !strings.Contains(err.Error(), "does not open") {
		t.Errorf("prepare() with a wrong key = %v", err)
	}
	if err := second.prepare(t.Context(), memory, "first", nil); err != nil {
		t.Errorf("prepare() with the key = %v", err)
	}
	if backups, _, err := second.list(t.Context()); err != nil || len(backups) > 0 {
		t.Errorf("list() = %v, %v", backups, err)
	}
	if left, _ := os.ReadDir(memory); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestRestoreKeepsPermissions(t *testing.T) {
	r := testRepository(t, filepath.Join(t.TempDir(), "backups"), "key")
	if err := r.prepare(t.Context(), "", "", nil); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "a[1]", "_data")
	target := filepath.Join(t.TempDir(), "b", "_data")
	for _, dir := range []string{source, target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for file, content := range map[string]string{filepath.Join(source, "kept"): "1", filepath.Join(source, "secret"): "2", filepath.Join(target, "newer"): "3", filepath.Join(filepath.Dir(target), "beside"): "4"} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(source, 0o710); err != nil { //nolint:gosec // What the test looks for.
		t.Fatal(err)
	}
	var log lines
	id, err := r.save(t.Context(), &log, []string{source, filepath.Join(source, "..", "gone")}, []string{filepath.Join(source, "secret")}, []string{itemTag + "photos"}, "")
	if err != nil {
		t.Fatal(err, log)
	}
	backups, _, err := r.list(t.Context())
	if err != nil || len(backups) != 1 || backups[0].ID != id || backups[0].Item != "photos" {
		t.Fatalf("list() = %v, %v", backups, err)
	}
	if err := r.restore(t.Context(), &log, id, source, target, false); err != nil {
		t.Fatal(err, log)
	}
	names := func(dir string) string {
		entries, _ := os.ReadDir(dir)
		var list []string
		for _, entry := range entries {
			list = append(list, entry.Name())
		}
		return strings.Join(list, " ")
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0o710 || names(target) != "kept" || names(filepath.Dir(target)) != "_data beside" {
		t.Errorf("the folder has %v, %q, and next to it is %q, %v", info.Mode(), names(target), names(filepath.Dir(target)), err)
	}
	// A test of a backup leaves out what has secrets.
	all := t.TempDir()
	if err := r.restore(t.Context(), &log, id, "/", all, false, filepath.Join(source, "kept")); err != nil {
		t.Fatal(err, log)
	}
	if info, err := os.Stat(filepath.Join(all, source)); err != nil || !info.IsDir() || names(filepath.Join(all, source)) != "" {
		t.Errorf("the test has %q, %v", names(filepath.Join(all, source)), err)
	}
}

// TestIncompleteBackup finds out that a file is missing, and which backup that is.
func TestIncompleteBackup(t *testing.T) {
	r := testRepository(t, filepath.Join(t.TempDir(), "backups"), "key")
	if err := r.prepare(t.Context(), "", "", nil); err != nil {
		t.Fatal(err)
	}
	var log lines
	// Nobody can read the start of this file.
	id, err := r.save(t.Context(), &log, []string{fmt.Sprintf("/proc/%d/mem", os.Getpid())}, nil, []string{itemTag + "photos"}, "")
	if !errors.Is(err, errIncomplete) || id == "" {
		t.Fatalf("save() = %q, %v", id, err)
	}
	if err := r.forget(t.Context(), &log, id); err != nil {
		t.Error(err)
	}
	if backups, _, err := r.list(t.Context()); err != nil || len(backups) > 0 {
		t.Errorf("list() = %v, %v", backups, err)
	}
}

// TestFreeSpace removes drafts and a backup, whose files nobody needs any more.
func TestFreeSpace(t *testing.T) {
	folder, source := filepath.Join(t.TempDir(), "backups"), filepath.Join(t.TempDir(), "file")
	r := testRepository(t, folder, "key")
	if err := r.prepare(t.Context(), "", "", nil); err != nil {
		t.Fatal(err)
	}
	var log lines
	save := func(tags ...string) string {
		content := make([]byte, 1<<20)
		_, _ = rand.Read(content)
		if err := os.WriteFile(source, content, 0o600); err != nil {
			t.Fatal(err)
		}
		id, err := r.save(t.Context(), &log, []string{source}, nil, tags, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	drafts := []string{save(itemTag+"photos", draftTag), save(itemTag+"photos", draftTag)}
	last := save(itemTag + "photos")
	if err := r.keep(t.Context(), &log, drafts, false); err != nil {
		t.Fatal(err)
	}
	before := system.SizeOf(folder)
	if err := r.keep(t.Context(), &log, nil, true); err != nil {
		t.Fatal(err)
	}
	if after := system.SizeOf(folder); before < 3<<20 || after > 2<<20 {
		t.Errorf("the backups need %d bytes, and %d afterwards", before, after)
	}
	if backups, drafts, err := r.list(t.Context()); err != nil || len(drafts) > 0 || len(backups) != 1 || backups[0].ID != last {
		t.Errorf("list() = %v, %v, %v", backups, drafts, err)
	}
}

func TestApart(t *testing.T) {
	const memory = "/dev/shm" // On another file system than the root.
	if other, err := host.OnOtherDisk("/", memory); err != nil || !other {
		t.Skip("there is only one file system")
	}
	// The data of the node can have a file system of its own.
	b := &Backups{Platform: &platform.Platform{Dir: memory}}
	for folder, want := range map[string]bool{"/not-there/nodekeep": false, memory + "/nodekeep": false, "/proc/nodekeep": true} {
		if got, err := b.apart(folder); err != nil || got != want {
			t.Errorf("apart(%s) = %v, %v", folder, got, err)
		}
	}
	at := func(path string) *Target { return &Target{Folder: &Folder{Path: path}} }
	disk := &Target{Folder: &Folder{Disk: "5A1E-0F6C", Path: "/one"}}
	for name, test := range map[string]struct {
		one, two *Target
		want     bool
	}{
		"two folders of a file system": {at(memory + "/one"), at(memory + "/two"), true},
		"two file systems":             {at(memory + "/one"), at("/not-there/two"), false},
		"two folders of a disk":        {disk, &Target{Folder: &Folder{Disk: "5A1E-0F6C", Path: "/two"}}, true},
		"a disk and a folder":          {disk, at("/one"), false},
		"a server":                     {disk, &Target{REST: "https://a.example.net"}, false},
	} {
		if got, err := SameDisk(test.one, test.two); err != nil || got != test.want {
			t.Errorf("SameDisk() of %s = %v, %v", name, got, err)
		}
	}
}

// TestBackupsInFolderOfApp makes backups of a folder in which the backups are.
func TestBackupsInFolderOfApp(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "photo"), []byte("photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := testRepository(t, filepath.Join(folder, "backups"), "key")
	if err := errors.Join(r.prepare(t.Context(), "", "", nil), r.mark()); err != nil {
		t.Fatal(err)
	}
	var log lines
	id, err := r.save(t.Context(), &log, []string{folder}, nil, []string{itemTag + "photos"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.read(t.Context(), id, filepath.Join(folder, "photo")); err != nil {
		t.Error(err)
	}
	if _, err := r.read(t.Context(), id, filepath.Join(folder, "backups", "config")); err == nil {
		t.Error("the backup contains the backups")
	}
}

// answers is a runner that always gives the same answer.
type answers struct {
	command.Runner
	text string
}

func (a answers) Output(context.Context, command.Command) ([]byte, error) { return []byte(a.text), nil }

func TestServerKey(t *testing.T) {
	const rsa, ecdsa, ed25519 = "nas ssh-rsa cnNh\n", "nas ecdsa-sha2-nistp256 ZWNkc2E=\n", "nas ssh-ed25519 ZWQyNTUxOQ==\n"
	for output, want := range map[string]string{
		"# nas\n" + rsa + ed25519 + ecdsa: ed25519,
		rsa + ecdsa:                       ecdsa,
		rsa:                               rsa,
	} {
		server := &Server{Host: "nas"}
		if err := readServerKey(t.Context(), answers{text: output}, server); err != nil || server.Key+"\n" != want || !strings.HasPrefix(server.Fingerprint(), "SHA256:") {
			t.Errorf("the key is %q, %v, want %q", server.Key, err, want)
		}
	}
	if err := readServerKey(t.Context(), answers{text: "# nas\n"}, &Server{Host: "nas"}); err == nil {
		t.Error("a server without a key is accepted")
	}
}

// TestCopy copies backups to a second place, which has another way to be opened.
func TestCopy(t *testing.T) {
	source := filepath.Join(t.TempDir(), "file")
	from, to := testRepository(t, filepath.Join(t.TempDir(), "first"), "first"), testRepository(t, filepath.Join(t.TempDir(), "second"), "second")
	to.env = from.env
	if err := errors.Join(from.prepare(t.Context(), "", "", nil), to.prepare(t.Context(), "", "", &from)); err != nil {
		t.Fatal(err)
	}
	var log lines
	save := func(content string, tags ...string) string {
		if err := os.WriteFile(source, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		id, err := from.save(t.Context(), &log, []string{source}, nil, tags, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	copied := func() []Backup {
		if err := copyAll(t, &log, from, to); err != nil {
			t.Fatal(err)
		}
		backups, drafts, err := to.list(t.Context())
		if err != nil || len(drafts) > 0 {
			t.Fatalf("list() = %v, %v, %v", backups, drafts, err)
		}
		return backups
	}
	save("draft", itemTag+"photos", draftTag)
	save("one", itemTag+"photos", changeTag)
	save("two", itemTag+Node)
	if got := copied(); len(got) != 2 || got[0].Item != Node || !got[1].BeforeChange {
		t.Errorf("the copies are %+v", got)
	}
	log = nil
	if got := copied(); len(got) != 2 || len(log) > 0 {
		t.Errorf("the copies are %+v, and the log is %q", got, log)
	}
	save("three", itemTag+"photos")
	got := copied()
	if len(got) != 3 || len(log) != 1 || log[0] != "Copy 1 backup of photos" {
		t.Errorf("the copies are %+v, and the log is %q", got, log)
	}
	if content, err := to.read(t.Context(), got[0].ID, source); err != nil || string(content) != "three" {
		t.Errorf("the copy has %q, %v", content, err)
	}
	// Nobody may lose the copies because somebody has deleted the backups.
	if err := from.forget(t.Context(), &log, func() (ids []string) {
		backups, _, _ := from.list(t.Context())
		for _, b := range backups {
			ids = append(ids, b.ID)
		}
		return ids
	}()...); err != nil {
		t.Fatal(err)
	}
	if got := copied(); len(got) != 3 {
		t.Errorf("the copies are %+v", got)
	}
}

func TestCheckCopy(t *testing.T) {
	folder := Target{Folder: &Folder{Disk: "5A1E-0F6C", Path: "/nodekeep"}}
	bucket := func(endpoint string) Target { return Target{Bucket: &Bucket{Endpoint: endpoint, Name: "backups"}} }
	login, other := Login{"id", "key"}, Login{"id", "other"}
	for name, test := range map[string]struct {
		from, to  Target
		fromLogin Login
		toLogin   Login
		works     bool
	}{
		"a disk and a bucket":     {folder, bucket("https://a.example.net"), Login{}, login, true},
		"the same disk":           {folder, Target{Folder: &Folder{Disk: "5A1E-0F6C", Path: "/nodekeep", Name: "Another name"}}, Login{}, Login{}, false},
		"another folder":          {folder, Target{Folder: &Folder{Path: "/nodekeep"}}, Login{}, Login{}, true},
		"buckets with one key":    {bucket("https://a.example.net"), bucket("https://b.example.net"), login, login, true},
		"buckets with two keys":   {bucket("https://a.example.net"), bucket("https://b.example.net"), login, other, false},
		"the same REST server":    {Target{REST: "https://a.example.net/x"}, Target{REST: "https://a.example.net/x/"}, login, other, false},
		"two users of one server": {Target{REST: "https://a.example.net/x"}, Target{REST: "https://a.example.net/y"}, login, other, true},
	} {
		if err := CheckCopy(test.from, test.to, test.fromLogin, test.toLogin); (err == nil) != test.works {
			t.Errorf("%s: CheckCopy() = %v", name, err)
		}
	}
}

// TestLoginOfREST signs in at a REST server with the login of exactly that one.
func TestLoginOfREST(t *testing.T) {
	b := &Backups{Platform: &platform.Platform{Dir: t.TempDir()}}
	if err := os.Mkdir(filepath.Join(b.Platform.Dir, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := b.Platform.SetRecoveryKey("key"); err != nil {
		t.Fatal(err)
	}
	r, _, err := b.open(t.Context(), &Target{REST: "https://a.example.net/x"}, Login{"alex", "p@ss/word"})
	if err != nil || r.address != "rest:https://alex:p%40ss%2Fword@a.example.net/x/" || strings.Join(r.secrets, " ") != "p@ss/word p%40ss%2Fword" {
		t.Errorf("open() = %+v, %v", r, err)
	}
}

func TestUntouched(t *testing.T) {
	folder := t.TempDir()
	file, link := filepath.Join(folder, "file"), filepath.Join(t.TempDir(), "link")
	if err := errors.Join(os.WriteFile(file, []byte("one"), 0o600), os.Symlink(folder, link)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	since := time.Now()
	if !Untouched(since) || !Untouched(since, folder, link) || Untouched(since, folder, filepath.Join(folder, "gone")) {
		t.Error("the folder has changed, or one that is gone has not")
	}
	// A restoration sets the time of a file to an old one.
	if err := errors.Join(os.WriteFile(file, []byte("two"), 0o600), os.Chtimes(file, since.Add(-time.Hour), since.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if Untouched(since, folder) || Untouched(since, link) {
		t.Error("the folder has not changed")
	}
}

// TestLinkToBackups has a disk with a link on it that leads to the files of the node.
func TestLinkToBackups(t *testing.T) {
	// The disk itself can be behind a link.
	disk := filepath.Join(t.TempDir(), "disk")
	if err := errors.Join(os.Symlink(t.TempDir(), disk), os.MkdirAll(filepath.Join(disk, "good/one"), 0o700), os.Symlink("/etc", filepath.Join(disk, "bad")), os.Symlink("/etc", filepath.Join(disk, "good/bad"))); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]string{"/": "", "good/one": "", "/good/new/one": "", "/bad": "/bad on the disk is a link", "bad/ssh": "/bad on the disk is a link", "/good/bad/x": "/good/bad on the disk is a link", "/good/../bad": "/bad on the disk is a link"} {
		err := checkWay(disk, folder)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("checkWay(%s) = %v", folder, err)
		}
	}
}

// TestForeignVolumes has an app with a whole disk, to which the volumes of others have moved.
func TestForeignVolumes(t *testing.T) {
	disk := filepath.Join(t.TempDir(), "films")
	volumes := filepath.Join(disk, system.VolumesFolder)
	for _, name := range []string{"films_data", "photos_data", ".old/key"} {
		if err := os.MkdirAll(filepath.Join(volumes, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	own := Volume{Name: "films_data", Folder: filepath.Join(volumes, "films_data")}
	got := foreignVolumes(Record{Folders: []string{disk}, Volumes: []Volume{own}})
	if want := []string{filepath.Join(volumes, ".old"), filepath.Join(volumes, "photos_data")}; !slices.Equal(got, want) {
		t.Errorf("foreignVolumes() = %q, want %q", got, want)
	}
}
