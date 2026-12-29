// Package backup makes backups of this host with restic, and tests whether they
// can be restored.
//
// The password of the repository never passes through this process: restic reads
// it from a file. Credentials for the repository do not appear in errors, logs,
// or states.
package backup

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/latest"
	"github.com/mbrosenberg/nodekeep/internal/agent/privatefile"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	restic = "restic"
	// tag marks the snapshots of Nodekeep.
	tag = "nodekeep"

	// listAge is how long the list of snapshots is used.
	listAge       = 5 * time.Minute
	listTimeout   = 2 * time.Minute
	maxListBytes  = 32 << 20
	backupTimeout = 6 * time.Hour
	testTimeout   = 6 * time.Hour

	// maxSnapshots is how many snapshots are returned.
	maxSnapshots = 50
)

var (
	// ErrNoRestic means that there can be no backups.
	ErrNoRestic = errors.New("restic is not installed on this host")
	// ErrNoPaths means that the configuration does not say what to back up.
	ErrNoPaths = errors.New("no paths to back up are configured")
)

// Config describes the backups of this host.
type Config struct {
	// Repository is the address of the restic repository. It may contain
	// credentials, in a form that New accepts: a user name and a password in a URL.
	Repository string
	// PasswordFile contains the password of the repository.
	PasswordFile string
	// Paths are backed up. Without any, the repository can be read only.
	Paths []string
	// TestDir is where snapshots are restored to for a test.
	TestDir string
	// CacheDir is where restic keeps its cache. If it is empty, restic decides.
	CacheDir string
	// Schedule and TestSchedule describe what others have planned.
	Schedule, TestSchedule string
}

// State is the state of the repository.
type State int

// Repository states. A degraded repository can be read, but the last backup or
// restore test has failed.
const (
	Healthy State = iota
	Degraded
	Unavailable
)

// Snapshot is a backup in the repository.
type Snapshot struct {
	ID          string
	CreatedAt   time.Time
	Hostname    string
	Tags, Paths []string
	// Size is that of all files. It is nil if restic did not record it.
	Size *uint64
	// content identifies the paths that were backed up, all of them.
	content string
}

// Result is the result of a backup.
type Result struct {
	// Run is empty if another program made the backup.
	Run        string
	FinishedAt time.Time
	Snapshot   string
	// Problem is empty if the backup succeeded.
	Problem string
}

// TestResult is the result of a restore test.
type TestResult struct {
	Run        string
	FinishedAt time.Time
	Snapshot   string
	// Files is the number of files that were verified.
	Files    int
	Duration time.Duration
	// Problem is empty if the test succeeded.
	Problem string
}

// Status describes the repository.
type Status struct {
	State State
	// Problem explains a state that needs attention.
	Problem    string
	Repository string
	Paths      []string
	// Snapshots are the latest ones, latest first. Count includes the others.
	Snapshots []Snapshot
	Count     int
	// LastBackup and LastTest are nil if there has been none.
	LastBackup             *Result
	LastTest               *TestResult
	Schedule, TestSchedule string
	// ListedAt is zero if the repository could not be read yet.
	ListedAt time.Time
}

// listing is the result of reading the repository. It is sorted, latest first.
type listing struct {
	snapshots []Snapshot
	at        time.Time
	err       error
}

// Restic uses a restic repository. It is safe for concurrent use.
type Restic struct {
	config   Config
	hostname string
	// content identifies the configured paths, like that of a snapshot.
	content string
	hide    redactor
	tracker *runs.Tracker
	list    *latest.Value[listing]

	mu         sync.Mutex
	lastBackup *Result
	lastTest   *TestResult
}

// New returns a client for a repository. It checks the configuration, but does not
// contact the repository.
//
// It refuses an address in which it cannot tell credentials from the rest, such as
// one with a query or with settings for rclone, because it could not keep them out
// of logs and states. The error does not repeat the address.
func New(config Config, tracker *runs.Tracker) (*Restic, error) {
	if config.Repository == "" || strings.ContainsFunc(config.Repository, unicode.IsControl) {
		return nil, errors.New("the address of the repository is missing or invalid")
	}
	hide, err := newRedactor(config.Repository)
	if err != nil {
		return nil, err
	}
	for name, path := range map[string]string{"password file": config.PasswordFile, "directory for restore tests": config.TestDir} {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("the %s must be an absolute path", name)
		}
	}
	for _, path := range config.Paths {
		if !filepath.IsAbs(path) || strings.ContainsFunc(path, unicode.IsControl) {
			return nil, fmt.Errorf("the path to back up %q must be absolute", path)
		}
	}
	hostname, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	r := &Restic{config: config, hostname: hostname, content: content(config.Paths), hide: hide, tracker: tracker}
	r.list = latest.New(listAge, listTimeout, func(ctx context.Context, previous listing) (listing, bool) {
		snapshots, err := r.snapshots(ctx)
		if err != nil {
			// The previous list is still useful.
			previous.err = err
			return previous, false
		}
		return listing{snapshots: snapshots, at: time.Now().UTC()}, true
	})
	return r, nil
}

// Status describes the repository, without waiting long for a slow one.
func (r *Restic) Status(ctx context.Context) Status {
	status := Status{
		Repository: r.hide.label, Paths: r.config.Paths, Schedule: r.config.Schedule, TestSchedule: r.config.TestSchedule,
	}
	r.mu.Lock()
	status.LastBackup, status.LastTest = r.lastBackup, r.lastTest
	r.mu.Unlock()
	if !command.Installed(restic) {
		status.State, status.Problem = Unavailable, ErrNoRestic.Error()
		return status
	}
	list, known := r.list.Get(ctx)
	if !known {
		status.State, status.Problem = Unavailable, "the repository has not answered yet"
		return status
	}
	status.Snapshots, status.Count, status.ListedAt = list.snapshots[:min(len(list.snapshots), maxSnapshots)], len(list.snapshots), list.at
	// Another program, such as a timer, may have made a later backup.
	if own := r.latest(list.snapshots); own != nil && (status.LastBackup == nil || own.CreatedAt.After(status.LastBackup.FinishedAt)) {
		status.LastBackup = &Result{FinishedAt: own.CreatedAt, Snapshot: own.ID}
	}
	switch {
	case list.err != nil:
		status.State, status.Problem = Unavailable, "the repository cannot be read: "+list.err.Error()
	case status.LastBackup != nil && status.LastBackup.Problem != "":
		status.State, status.Problem = Degraded, "the last backup failed: "+status.LastBackup.Problem
	case status.LastTest != nil && status.LastTest.Problem != "":
		status.State, status.Problem = Degraded, "the last restore test failed: "+status.LastTest.Problem
	}
	return status
}

// latest returns the latest snapshot of this host with the configured paths, or
// nil. Other hosts can use the same repository, and other programs can back up
// other paths of this host: a restore test of such a snapshot would say nothing
// about the backups that are configured here. Without configured paths, every
// snapshot of this host counts.
//
// The name of the host and the paths are what the snapshot says about itself.
// Whoever can write to the repository can write anything there, so this tells
// snapshots apart, and does not prove where one comes from.
func (r *Restic) latest(snapshots []Snapshot) *Snapshot {
	index := slices.IndexFunc(snapshots, func(snapshot Snapshot) bool {
		return snapshot.Hostname == r.hostname && (len(r.config.Paths) == 0 || snapshot.content == r.content)
	})
	if index < 0 {
		return nil
	}
	return &snapshots[index]
}

// content returns a text that is the same for the same set of paths, however they
// are written and ordered.
func content(paths []string) string {
	clean := make([]string, 0, len(paths))
	for _, path := range paths {
		// Quoted, so that no path can pass for several.
		clean = append(clean, strconv.Quote(filepath.Clean(path)))
	}
	slices.Sort(clean)
	return strings.Join(slices.Compact(clean), " ")
}

// snapshotID matches the ID of a snapshot, which is a SHA-256 hash.
var snapshotID = regexp.MustCompile(`^[0-9a-f]{64}$`)

var errAnswer = errors.New("restic returned an answer that cannot be read")

// command returns a restic command. The repository and its credentials are in the
// environment, because every user can see the arguments of a process.
func (r *Restic) command(timeout time.Duration, args ...string) (command.Command, error) {
	info, err := os.Stat(r.config.PasswordFile)
	if err != nil {
		return command.Command{}, fmt.Errorf("the password file cannot be used: %w", err)
	}
	if err := privatefile.Check(info, r.config.PasswordFile); err != nil {
		return command.Command{}, err
	}
	env := append(command.Environment(
		"RESTIC_REPOSITORY="+r.config.Repository,
		"RESTIC_PASSWORD_FILE="+r.config.PasswordFile,
		// One line of progress in ten seconds.
		"RESTIC_PROGRESS_FPS=0.1",
	), command.Variables(backendVariables)...)
	if r.config.CacheDir != "" {
		env = append(env, "RESTIC_CACHE_DIR="+filepath.Join(r.config.CacheDir, "restic"))
	}
	return command.Command{
		Env: env, Timeout: timeout, MaxOutput: maxListBytes, Args: append([]string{restic, "--json"}, args...),
		Diagnostic: func(line string) string {
			if message, ok := parseMessage(line); ok {
				return r.hide.text(message.failure())
			}
			return r.hide.text(line)
		},
	}, nil
}

// stream runs a restic command and copies its progress and problems to log,
// without credentials. It returns the summary, which is empty if there is none.
func (r *Restic) stream(ctx context.Context, cmd command.Command, log *runs.Log) (summary message, err error) {
	// Each percentage is logged once. The progress of a long job would fill the log,
	// and what matters at the end would be discarded.
	logged := 0
	err = cmd.Stream(ctx, func(line string) string {
		m, ok := parseMessage(line)
		if !ok {
			line = r.hide.text(line)
			log.Warn("%s", line)
			return line
		}
		switch m.Type {
		case "status":
			if percent := int(100 * m.PercentDone); percent > logged {
				log.Info("%d%% done", percent)
				logged = percent
			}
		case "error":
			log.Warn("%s", r.hide.text(m.Error.Message))
		case "summary":
			summary = m
		}
		return r.hide.text(m.failure())
	})
	return summary, err
}

// query runs a restic command that only reads, and decodes its output.
func (r *Restic) query(ctx context.Context, result any, args ...string) error {
	// Without a lock, reading works while a backup is in progress, and with
	// credentials that do not permit writing.
	cmd, err := r.command(listTimeout, append([]string{"--no-lock"}, args...)...)
	if err != nil {
		return err
	}
	output, err := cmd.OutputBytes(ctx)
	if err != nil {
		return err
	}
	if json.Unmarshal(output, result) != nil {
		return errAnswer
	}
	return nil
}

// snapshots lists the repository, latest snapshot first.
func (r *Restic) snapshots(ctx context.Context) ([]Snapshot, error) {
	var list []struct {
		ID       string    `json:"id"`
		Time     time.Time `json:"time"`
		Hostname string    `json:"hostname"`
		Tags     []string  `json:"tags"`
		Paths    []string  `json:"paths"`
		Summary  *struct {
			Bytes uint64 `json:"total_bytes_processed"`
		} `json:"summary"`
	}
	if err := r.query(ctx, &list, "snapshots"); err != nil {
		return nil, err
	}
	snapshots := make([]Snapshot, 0, len(list))
	for _, item := range list {
		// The ID becomes an argument of restic, and a part of states and logs.
		if !snapshotID.MatchString(item.ID) {
			return nil, errAnswer
		}
		snapshot := Snapshot{
			ID: item.ID, CreatedAt: item.Time.UTC(), Hostname: runs.CleanText(item.Hostname), Tags: cleanTexts(item.Tags), Paths: cleanTexts(item.Paths),
			content: content(item.Paths),
		}
		if item.Summary != nil {
			snapshot.Size = &item.Summary.Bytes
		}
		snapshots = append(snapshots, snapshot)
	}
	slices.SortStableFunc(snapshots, func(a, b Snapshot) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return snapshots, nil
}

// maxTexts bounds the tags and paths of a snapshot.
const maxTexts = 20

func cleanTexts(texts []string) []string {
	var clean []string
	for _, text := range texts[:min(len(texts), maxTexts)] {
		clean = append(clean, runs.CleanText(text))
	}
	return clean
}

// message is a line that restic writes with --json.
type message struct {
	Type string `json:"message_type"`

	// status
	PercentDone float64 `json:"percent_done"`
	// error
	Item  string `json:"item"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
	// exit_error
	Message string `json:"message"`
	// summary of a backup
	SnapshotID string `json:"snapshot_id"`
	Files      uint64 `json:"total_files_processed"`
	Bytes      uint64 `json:"total_bytes_processed"`
	Added      uint64 `json:"data_added"`
}

func parseMessage(line string) (message, bool) {
	var m message
	if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &m) != nil || m.Type == "" {
		return message{}, false
	}
	return m, true
}

// failure returns why restic failed, or an empty string if that is not what the
// message is about.
func (m message) failure() string {
	if m.Type != "exit_error" {
		return ""
	}
	// The other lines repeat the address of the repository.
	first, _, _ := strings.Cut(m.Message, "\n")
	return strings.TrimPrefix(first, "Fatal: ")
}

// Backup begins a run that backs up the configured paths.
func (r *Restic) Backup(actor string) (runs.Run, error) {
	switch {
	case !command.Installed(restic):
		return runs.Run{}, ErrNoRestic
	case len(r.config.Paths) == 0:
		return runs.Run{}, ErrNoPaths
	}
	run := runs.Run{Kind: runs.KindBackup, Target: runs.TargetBackups, Actor: actor}
	return r.tracker.StartHeavy(run, backupTimeout, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		defer r.list.Invalidate()
		result := Result{Run: log.Run()}
		summary, err := r.backup(ctx, log, &result)
		result.FinishedAt = time.Now().UTC()
		if err != nil {
			result.Problem = err.Error()
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.lastBackup = &result
		return runs.Result{Summary: summary}, err
	})
}

// incomplete is the exit code of restic if it created a snapshot, but could not
// read all files.
const incomplete = 3

func (r *Restic) backup(ctx context.Context, log *runs.Log, result *Result) (string, error) {
	cmd, err := r.command(backupTimeout, append([]string{"backup", "--tag", tag, "--"}, r.config.Paths...)...)
	if err != nil {
		return "", err
	}
	log.Info("Backing up %s to %s", strings.Join(r.config.Paths, ", "), r.hide.label)
	summary, err := r.stream(ctx, cmd, log)
	if summary.SnapshotID != "" && !snapshotID.MatchString(summary.SnapshotID) {
		return "", errAnswer
	}
	result.Snapshot = summary.SnapshotID
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == incomplete && summary.SnapshotID != "":
		return "", fmt.Errorf("snapshot %.8s is incomplete, because some files could not be read", summary.SnapshotID)
	case err != nil:
		return "", err
	case summary.SnapshotID == "":
		return "", errors.New("restic did not report a snapshot")
	}
	log.Info("Created snapshot %.8s", summary.SnapshotID)
	return fmt.Sprintf("Backed up %s with %s, %s new", runs.Count(int(summary.Files), "file", "files"), size(summary.Bytes), size(summary.Added)), nil
}

// size formats a number of bytes for users.
func size(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value, prefix := float64(bytes)/unit, 0
	for value >= unit && prefix < 4 {
		value /= unit
		prefix++
	}
	return fmt.Sprintf("%.1f %ciB", value, "KMGTP"[prefix])
}
