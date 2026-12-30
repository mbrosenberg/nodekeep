package backup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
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
	if err := first.prepare(t.Context(), memory, ""); err != nil {
		t.Fatal(err)
	}
	if err := second.prepare(t.Context(), memory, ""); err != errWrongKey { //nolint:errorlint // It must not be wrapped.
		t.Errorf("prepare() without the key = %v", err)
	}
	if err := second.prepare(t.Context(), memory, "wrong"); err == nil || !strings.Contains(err.Error(), "does not open") {
		t.Errorf("prepare() with a wrong key = %v", err)
	}
	if err := second.prepare(t.Context(), memory, "first"); err != nil {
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
	if err := r.prepare(t.Context(), "", ""); err != nil {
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
}
