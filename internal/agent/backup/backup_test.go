package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/agent/latest"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
)

const (
	password    = "correct-horse"
	repoSecret  = "hunter2/with@signs"
	repository  = "rest:https://alex:" + repoSecret + "@backup.example.net/node"
	label       = "rest:https://backup.example.net/node"
	newID       = "5f0c1e7a93bd42861f7e0c5da9b8347216ecf05d8a4b39c7721d60e8fb1a9c34"
	oldID       = "0a4b39c7721d60e8fb1a9c345f0c1e7a93bd42861f7e0c5da9b8347216ecf05d"
	otherHostID = "ffffc7721d60e8fb1a9c345f0c1e7a93bd42861f7e0c5da9b8347216ecf05d00"
)

// script answers like restic. $FILES files are restored.
const script = `
echo "$RESTIC_PASSWORD_FILE $RESTIC_REPOSITORY $RESTIC_CACHE_DIR|$*" >> "$LAB/calls"
case "$*" in
*snapshots*) cat "$LAB/snapshots" ;;
*backup*)
  echo '{"message_type":"status","percent_done":0}'
  echo '{"message_type":"status","percent_done":0.5}'
  echo '{"message_type":"summary","total_files_processed":1284,"total_bytes_processed":2147483648,"data_added":1536,"snapshot_id":"` + newID + `"}'
  ;;
*stats*) echo '{"total_size":10,"total_file_count":4,"snapshots_count":1}' ;;
*restore*)
  while [ "$1" != "--target" ]; do shift; done
  stat -c %a "$2" > "$LAB/mode"
  mkdir -p "$2/srv/stacks"; echo a > "$2/srv/stacks/a"; [ -e "$LAB/lossy" ] || echo b > "$2/srv/stacks/b"
  chmod 500 "$2/srv/stacks"
  ;;
esac
`

// lab is a host with a fake restic.
type lab struct {
	t       *testing.T
	dir     string
	restic  *Restic
	tracker *runs.Tracker
}

func newLab(t *testing.T, script string) *lab {
	t.Helper()
	l := &lab{t: t, dir: t.TempDir(), tracker: runs.NewTracker()}
	faketool.Install(t, "restic", "LAB="+l.dir+"\n"+script)
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	l.write("password", password)
	l.write("snapshots", fmt.Sprintf(`[
		{"id": %q, "time": "2026-01-01T03:00:00Z", "hostname": %q, "tags": ["nodekeep"], "paths": ["/srv/stacks"]},
		{"id": %q, "time": "2026-01-02T03:00:00+01:00", "hostname": %q, "tags": ["nodekeep"], "paths": ["/srv/stacks"], "summary": {"total_bytes_processed": 2048}},
		{"id": %q, "time": "2026-01-03T03:00:00Z", "hostname": "other.example.net", "paths": ["/srv"]}
	]`, oldID, hostname, newID, hostname, otherHostID))
	l.mkdir("restore")
	l.restic, err = New(Config{
		Repository: repository, PasswordFile: l.path("password"), Paths: []string{"/srv/stacks", "/etc"}, TestDir: l.path("restore"),
		CacheDir: "/var/cache/nodekeep", Schedule: "Daily at 03:00", TestSchedule: "Sundays at 04:00",
	}, l.tracker)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (l *lab) path(name string) string { return filepath.Join(l.dir, name) }

func (l *lab) write(name, text string) {
	l.t.Helper()
	if err := os.WriteFile(l.path(name), []byte(text), 0o600); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lab) mkdir(name string) {
	l.t.Helper()
	if err := os.MkdirAll(l.path(name), 0o700); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lab) read(name string) string {
	l.t.Helper()
	data, err := os.ReadFile(l.path(name))
	if err != nil {
		l.t.Fatal(err)
	}
	return string(data)
}

func (l *lab) status() Status { return l.restic.Status(l.t.Context()) }

// finish performs a run, and checks that nothing in it reveals credentials.
func (l *lab) finish(start func(string) (runs.Run, error)) (runs.Run, string) {
	l.t.Helper()
	run, err := start("alex@example.com")
	run, log := runstest.Finished(l.t, l.tracker, run, err)
	status := l.status()
	for _, secret := range []string{password, repoSecret, "hunter2", "signs@"} {
		if text := fmt.Sprintf("%+v %+v %+v %+v %s", run, status, status.LastBackup, status.LastTest, log); strings.Contains(text, secret) {
			l.t.Errorf("%q is visible in %s", secret, text)
		}
	}
	return run, log
}

func TestStatus(t *testing.T) {
	l := newLab(t, script)
	status := l.status()
	if status.State != Healthy || status.Problem != "" || status.Repository != label || !slices.Equal(status.Paths, []string{"/srv/stacks", "/etc"}) ||
		status.Schedule != "Daily at 03:00" || status.TestSchedule != "Sundays at 04:00" || status.ListedAt.IsZero() || status.LastTest != nil {
		t.Errorf("status = %+v", status)
	}
	if status.Count != 3 || status.Snapshots[0].ID != otherHostID || status.Snapshots[2].ID != oldID || status.Snapshots[2].Size != nil {
		t.Errorf("snapshots = %+v", status.Snapshots)
	}
	want := time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)
	if snapshot := status.Snapshots[1]; snapshot.ID != newID || snapshot.CreatedAt != want || !slices.Equal(snapshot.Tags, []string{"nodekeep"}) || snapshot.Size == nil || *snapshot.Size != 2048 {
		t.Errorf("snapshot = %+v", snapshot)
	}
	// A timer has made it, and not this agent.
	if last := status.LastBackup; last == nil || *last != (Result{FinishedAt: want, Snapshot: newID}) {
		t.Errorf("last backup = %+v", last)
	}

	calls := l.read("calls")
	if want := l.path("password") + " " + repository + " /var/cache/nodekeep/restic|--json --no-lock snapshots\n"; calls != want {
		t.Errorf("restic was called with %q, want %q", calls, want)
	}
}

func TestBackup(t *testing.T) {
	l := newLab(t, script)
	run, log := l.finish(l.restic.Backup)
	if run.Status != runs.StatusSucceeded || run.Summary != "Backed up 1284 files with 2.0 GiB, 1.5 KiB new" || run.Kind != runs.KindBackup {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if !strings.Contains(log, "info 50% done") || strings.Contains(log, " 0% done") || !strings.Contains(log, "Backing up /srv/stacks, /etc to "+label) {
		t.Errorf("log = %s", log)
	}
	if last := l.status().LastBackup; last == nil || last.Run != run.ID || last.Snapshot != newID || last.Problem != "" {
		t.Errorf("last backup = %+v", last)
	}
	_, arguments, _ := strings.Cut(l.read("calls"), "|")
	if arguments, _, _ = strings.Cut(arguments, "\n"); arguments != "--json backup --tag nodekeep -- /srv/stacks /etc" {
		t.Errorf("restic was called with %q", arguments)
	}
}

func TestFailedBackups(t *testing.T) {
	for name, tt := range map[string]struct{ script, want, snapshot string }{
		"incomplete": {`
echo '{"message_type":"error","error":{"message":"open /etc/shadow: permission denied"},"during":"archival","item":"/etc/shadow"}'
echo '{"message_type":"summary","snapshot_id":"` + newID + `"}'
echo '{"message_type":"exit_error","code":3,"message":"Warning: at least one source file could not be read"}' >&2; exit 3`,
			"snapshot 5f0c1e7a is incomplete, because some files could not be read", newID},
		"wrong password": {`
echo 'Stat(<config/>) returned error, retrying: Head "https://alex:hunter2%2Fwith%40signs@backup.example.net/node/config"' >&2
printf '%s\n' '{"message_type":"exit_error","code":12,"message":"Fatal: wrong password or no key found\n` + repository + `"}' >&2; exit 12`,
			"wrong password or no key found: exit status 12", ""},
		"credentials": {`echo "cannot connect to $RESTIC_REPOSITORY" >&2; exit 1`, "cannot connect to " + label + ": exit status 1", ""},
		"password":    {`echo "401 for user alex with ` + repoSecret + `" >&2; exit 1`, "401 for user alex with ***: exit status 1", ""},
		"no snapshot": {"exit 0", "restic did not report a snapshot", ""},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t, "case \"$*\" in *snapshots*) echo '[]'; exit ;; esac\n"+tt.script)
			if run, log := l.finish(l.restic.Backup); run.Status != runs.StatusFailed || run.Summary != tt.want {
				t.Errorf("run = %+v\n%s", run, log)
			}
			status := l.status()
			if status.State != Degraded || status.Problem != "the last backup failed: "+tt.want || status.LastBackup.Problem != tt.want || status.LastBackup.Snapshot != tt.snapshot {
				t.Errorf("status = %+v, last backup = %+v", status, status.LastBackup)
			}
		})
	}
}

// TestProgressOfLongBackup checks that the log has room for what happens at the end.
func TestProgressOfLongBackup(t *testing.T) {
	l := newLab(t, `
case "$*" in *snapshots*) echo '[]'; exit ;; esac
i=0; while [ $i -lt 3000 ]; do echo '{"message_type":"status","percent_done":0.4242}'; i=$((i+1)); done
echo '{"message_type":"status","percent_done":1}'
echo '{"message_type":"summary","snapshot_id":"`+newID+`"}'
`)
	run, log := l.finish(l.restic.Backup)
	if run.Status != runs.StatusSucceeded || strings.Count(log, "42% done") != 1 || !strings.Contains(log, "100% done") || !strings.Contains(log, "Created snapshot 5f0c1e7a") {
		t.Errorf("run = %+v\n%s", run, log)
	}
}

func leftovers(t *testing.T, l *lab) []fs.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(l.path("restore"))
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestRestoreTest(t *testing.T) {
	l := newLab(t, script)
	l.mkdir("restore/" + testPrefix + "interrupted/srv")
	l.mkdir("restore/other")
	run, log := l.finish(l.restic.Test)
	if run.Status != runs.StatusSucceeded || run.Summary != "Restored and verified 2 files of snapshot 5f0c1e7a" || run.Kind != runs.KindRestoreTest {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if mode := l.read("mode"); mode != "700\n" {
		t.Errorf("mode of the temporary directory = %s, want 700", mode)
	}
	if entries := leftovers(t, l); len(entries) != 1 || entries[0].Name() != "other" {
		t.Errorf("after the test, the directory contains %v", entries)
	}
	if !strings.Contains(log, "Deleted the files of an interrupted test") || !strings.Contains(log, "Deleted the restored files") {
		t.Errorf("log = %s", log)
	}
	if calls := l.read("calls"); !strings.Contains(calls, "|--json --no-lock stats --mode restore-size "+newID+"\n") ||
		!strings.Contains(calls, "|--json restore --verify --target "+l.path("restore/"+testPrefix)) || !strings.Contains(calls, " -- "+newID+"\n") {
		t.Errorf("calls = %s", calls)
	}
	last := l.status().LastTest
	if last == nil || last.Run != run.ID || last.Snapshot != newID || last.Files != 2 || last.Problem != "" || last.Duration <= 0 {
		t.Errorf("last test = %+v", last)
	}
}

func TestRemoveLeftovers(t *testing.T) {
	l := newLab(t, script)
	l.mkdir("restore/other")
	l.write("restore/"+testPrefix+"file", "not a directory")
	if err := os.Symlink(l.path("restore/other"), l.path("restore/"+testPrefix+"link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		l.mkdir("restore/" + testPrefix + name + "/srv")
		l.write("restore/"+testPrefix+name+"/srv/secret", "x")
		if err := os.Chmod(l.path("restore/"+testPrefix+name+"/srv"), 0o500); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := l.restic.RemoveLeftovers(); count != 2 || err != nil {
		t.Errorf("RemoveLeftovers() = %d, %v; want 2", count, err)
	}
	if entries := leftovers(t, l); len(entries) != 3 {
		t.Errorf("the directory contains %v; want only what is not from a test", entries)
	}
	l.restic.config.TestDir = l.path("missing")
	if count, err := l.restic.RemoveLeftovers(); count != 0 || err != nil {
		t.Errorf("RemoveLeftovers() without the directory = %d, %v", count, err)
	}
}

func TestFailedRestoreTests(t *testing.T) {
	for name, tt := range map[string]struct{ script, want string }{
		"missing file": {"touch $LAB/lossy", "the snapshot contains 4 files and directories, but 3 were restored"},
		"no snapshot":  {`case "$*" in *snapshots*) echo '[]'; exit ;; esac`, "the repository contains no snapshot of this host"},
		"no space":     {`case "$*" in *stats*) echo '{"total_size":4611686018427387904}'; exit ;; esac`, "of free space, but the test needs 4096.0 PiB"},
		"corruption": {`case "$*" in *restore\ --verify*) echo '{"message_type":"exit_error","code":1,"message":"Fatal: There were 1 errors"}' >&2; exit 1 ;; esac`,
			"There were 1 errors: exit status 1"},
		"other answer": {`case "$*" in *stats*) echo oops; exit ;; esac`, "restic returned an answer that cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t, tt.script+"\n"+script)
			if run, log := l.finish(l.restic.Test); run.Status != runs.StatusFailed || !strings.Contains(run.Summary, tt.want) {
				t.Errorf("run = %+v\n%s", run, log)
			}
			if entries := leftovers(t, l); len(entries) != 0 {
				t.Errorf("after the test, the directory contains %v", entries)
			}
			if status := l.status(); status.State != Degraded || status.LastTest.Files != 0 || !strings.Contains(status.Problem, tt.want) {
				t.Errorf("status = %+v", status)
			}
		})
	}
}

func TestUnreadableRepository(t *testing.T) {
	l := newLab(t, script)
	l.status()
	// The list from before stays available.
	if err := os.Chmod(l.path("password"), 0o644); err != nil {
		t.Fatal(err)
	}
	l.restic.list.Invalidate()
	status := l.status()
	if status.State != Unavailable || !strings.Contains(status.Problem, "password must be a regular file that belongs to root") || status.Count != 3 || status.ListedAt.IsZero() {
		t.Errorf("status = %+v", status)
	}
	if run, _ := l.finish(l.restic.Backup); run.Status != runs.StatusFailed || !strings.Contains(run.Summary, "must be a regular file") {
		t.Errorf("run = %+v", run)
	}
}

func TestSlowRepository(t *testing.T) {
	l := newLab(t, "")
	l.restic.list = latest.New(time.Minute, time.Minute, func(ctx context.Context, previous listing) (listing, bool) {
		<-t.Context().Done()
		return previous, false
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if status := l.restic.Status(ctx); status.State != Unavailable || status.Problem != "the repository has not answered yet" {
		t.Errorf("status = %+v", status)
	}
}

func TestWithoutRestic(t *testing.T) {
	l := newLab(t, "")
	l.restic.config.Paths = nil
	if _, err := l.restic.Backup(""); !errors.Is(err, ErrNoPaths) {
		t.Errorf("Backup() without paths = %v", err)
	}
	faketool.Hide(t)
	if status := l.status(); status.State != Unavailable || status.Problem != ErrNoRestic.Error() || status.Repository != label {
		t.Errorf("status = %+v", status)
	}
	for name, start := range map[string]func(string) (runs.Run, error){"Backup": l.restic.Backup, "Test": l.restic.Test} {
		if _, err := start(""); !errors.Is(err, ErrNoRestic) {
			t.Errorf("%s() = %v, want %v", name, err, ErrNoRestic)
		}
	}
}

func TestConfig(t *testing.T) {
	valid := Config{Repository: "/srv/backup", PasswordFile: "/etc/nodekeep/restic-password", TestDir: "/var/tmp", Paths: []string{"/srv"}}
	if _, err := New(valid, nil); err != nil {
		t.Errorf("New() = %v", err)
	}
	for name, change := range map[string]func(*Config){
		"no repository": func(c *Config) { c.Repository = "" }, "line break": func(c *Config) { c.Repository = "a\nb" },
		"no password": func(c *Config) { c.PasswordFile = "" }, "relative directory": func(c *Config) { c.TestDir = "tmp" },
		"relative path": func(c *Config) { c.Paths = []string{"/srv", "--exclude=/srv"} },
	} {
		config := valid
		change(&config)
		if _, err := New(config, nil); err == nil {
			t.Errorf("%s: New() = nil error", name)
		}
	}
}

func TestLabels(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-secret")
	for repository, want := range map[string]string{
		"/srv/backup@home":                              "/srv/backup@home",
		"rest:http://localhost:8000/":                   "rest:http://localhost:8000/",
		"rest:https://user:p/a@ss@host.example.net/a":   "rest:https://host.example.net/a",
		"s3:https://s3.example.net/bucket/node?token=1": "s3:https://s3.example.net/bucket/node",
		"s3:s3.example.net/bucket":                      "s3:s3.example.net/bucket",
		"sftp:backup@backup.example.net:/srv":           "sftp:backup.example.net:/srv",
		"sftp://backup@backup.example.net:22//srv":      "sftp://backup.example.net:22//srv",
		"rclone:remote:node":                            "rclone:remote:node",
	} {
		hide := newRedactor(repository)
		if hide.label != want {
			t.Errorf("label of %q = %q, want %q", repository, hide.label, want)
		}
		if got := hide.text("a backup to " + repository + " with aws-secret"); got != "a backup to "+want+" with ***" {
			t.Errorf("text() with %q = %q", repository, got)
		}
	}
}

// TestWithRestic performs all operations with the real program, if there is one.
func TestWithRestic(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic is not installed")
	}
	l := &lab{t: t, dir: t.TempDir(), tracker: runs.NewTracker()}
	l.write("password", password)
	l.mkdir("restore")
	l.mkdir("data/empty")
	l.write("data/a", "a")
	l.write("data/b", strings.Repeat("b", 3<<20))
	if err := errors.Join(os.Symlink("a", l.path("data/link")), os.Link(l.path("data/a"), l.path("data/hard"))); err != nil {
		t.Fatal(err)
	}
	var err error
	if l.restic, err = New(Config{
		Repository: l.path("repository"), PasswordFile: l.path("password"), Paths: []string{l.path("data")}, TestDir: l.path("restore"), CacheDir: l.path("cache"),
	}, l.tracker); err != nil {
		t.Fatal(err)
	}
	if status := l.status(); status.State != Unavailable || !strings.Contains(status.Problem, "repository does not exist") {
		t.Errorf("status without a repository = %+v", status)
	}
	init := exec.Command("restic", "init")
	init.Env = append(os.Environ(), "RESTIC_REPOSITORY="+l.path("repository"), "RESTIC_PASSWORD_FILE="+l.path("password"), "RESTIC_CACHE_DIR="+l.path("cache"))
	if output, err := init.CombinedOutput(); err != nil {
		t.Fatalf("restic init: %v\n%s", err, output)
	}
	if run, log := l.finish(l.restic.Backup); run.Status != runs.StatusSucceeded || !strings.HasPrefix(run.Summary, "Backed up 3 files with 3.0 MiB") {
		t.Errorf("backup = %+v\n%s", run, log)
	}
	if run, log := l.finish(l.restic.Test); run.Status != runs.StatusSucceeded || !strings.HasPrefix(run.Summary, "Restored and verified 3 files") {
		t.Errorf("restore test = %+v\n%s", run, log)
	}
	status := l.status()
	if status.State != Healthy || status.Count != 1 || status.LastBackup.Snapshot != status.Snapshots[0].ID || status.LastTest.Files != 3 {
		t.Errorf("status = %+v", status)
	}
	if entries := leftovers(t, l); len(entries) != 0 {
		t.Errorf("after the test, the directory contains %v", entries)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(l.path("data/a"), 0); err != nil {
			t.Fatal(err)
		}
		if run, log := l.finish(l.restic.Backup); run.Status != runs.StatusFailed || !strings.Contains(run.Summary, "is incomplete") || !strings.Contains(log, "permission denied") {
			t.Errorf("incomplete backup = %+v\n%s", run, log)
		}
	}
}
