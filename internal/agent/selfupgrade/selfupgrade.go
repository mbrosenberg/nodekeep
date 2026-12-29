// Package selfupgrade upgrades Nodekeep on this host, and tells whether there is
// a newer release.
//
// The upgrade itself is the work of the upgrade script that the installation
// brought along: it downloads the release, compares its checksum, makes a
// backup, and restores it if the new version does not become healthy. This
// package only starts that script, in a unit of systemd of its own, because the
// script restarts the agent. A caller chooses a version and nothing else. The
// version reaches the script as a single argument, and no shell reads it.
package selfupgrade

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/latest"
	"github.com/mbrosenberg/nodekeep/internal/agent/privatefile"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// unit is the transient unit of systemd that runs the upgrade script. Its name
	// is fixed, so systemd refuses a second upgrade while one is at work.
	unit = "nodekeep-self-upgrade"
	// shell reads the upgrade script.
	shell = "/bin/bash"

	// The files in the state directory: the copy of the upgrade script that runs,
	// what it prints, and the record of the upgrade.
	scriptFile = "upgrade.sh"
	logFile    = "upgrade.log"
	stateFile  = "state.json"

	// upgradeTimeout bounds how long a run waits for the upgrade script. The
	// script itself goes on.
	upgradeTimeout = 45 * time.Minute
	// unitTimeout bounds a question to systemd.
	unitTimeout = 5 * time.Second
	// tailInterval is the time between two looks at the output of the script.
	tailInterval = time.Second
	// staleAfter is when an upgrade counts as over even though systemd cannot
	// tell.
	staleAfter = 2 * time.Hour

	// maxScriptBytes bounds the upgrade script, which is a few thousand lines at
	// most.
	maxScriptBytes = 1 << 20

	writableByOthers = 0o022
)

// Errors returned by Start.
var (
	// ErrInvalidVersion means that the wanted version is not a release.
	ErrInvalidVersion = errors.New("a version has the form v1.2.3")
	// ErrNotNewer means that the wanted version is not newer than this agent, or
	// that this agent does not know its own version.
	ErrNotNewer = errors.New("the version is not newer than the one that is running")
)

// UnavailableError explains why this host cannot upgrade itself. The text is fit
// for users.
type UnavailableError struct{ Reason string }

func (e *UnavailableError) Error() string { return e.Reason }

// validPath matches the paths that are passed to systemd as part of a setting,
// where spaces and percent signs have a meaning.
var validPath = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)

// Config describes the installation.
type Config struct {
	// Version is the version of this agent, with or without a leading "v". A
	// development build has none that counts, and cannot upgrade itself.
	Version string
	// Script is the absolute path of the upgrade script of the installation.
	// Without it, the host cannot upgrade itself.
	Script string
	// StateDir is a directory that only the agent uses. It is created when needed.
	StateDir string
	// CheckReleases tells whether the agent may ask GitHub for the latest
	// release.
	CheckReleases bool
	// ReleasesURL replaces the address of the latest release, for tests.
	ReleasesURL string
	// Transport replaces how the address is reached, for tests.
	Transport http.RoundTripper
	// SystemdRunCommand and SystemctlCommand are the programs to run, by default
	// "systemd-run" and "systemctl".
	SystemdRunCommand, SystemctlCommand string
}

// State is the progress of an upgrade, as the record of the upgrade names it.
type State string

// States of an upgrade.
const (
	StateRunning State = "running"
	// StateSucceeded means that the wanted version runs.
	StateSucceeded State = "succeeded"
	// StateFailed means that another version runs than the wanted one. If the
	// script got as far as installing the new one, it has restored the old one.
	StateFailed State = "failed"
)

// Upgrade is the last upgrade that this host has started. Unlike a run, it
// survives the restart of the agent that every upgrade brings.
type Upgrade struct {
	// RunID is the run that started the upgrade.
	RunID string
	State State
	// Target and Previous are versions with a leading "v".
	Target, Previous string
	Initiator        string
	StartedAt        time.Time
	// FinishedAt is zero while the upgrade is in progress.
	FinishedAt time.Time
	// Message is the result in a sentence. It is empty while the upgrade is in
	// progress.
	Message string
}

// Status compares this host with the latest release.
type Status struct {
	// Available tells whether Start can work.
	Available bool
	// Message is a sentence that explains why the host cannot upgrade itself, or
	// else why the latest release is not known.
	Message string
	// Current is the version of this agent with a leading "v". It is empty for a
	// development build.
	Current string
	// Latest is the latest release with a leading "v", or empty if it is not known.
	Latest          string
	UpdateAvailable bool
	// ReleaseURL is the page of the latest release, and ReleaseNotes its notes in
	// Markdown.
	ReleaseURL, ReleaseNotes string
	PublishedAt              time.Time
	// CheckedAt is when the releases were last read. It is zero if they were not.
	CheckedAt time.Time
	// Last is nil if this host has not started an upgrade.
	Last *Upgrade
}

// Upgrader is safe for concurrent use.
type Upgrader struct {
	config  Config
	tracker *runs.Tracker
	// current is the version of this agent, if known says so.
	current version
	known   bool

	client   *http.Client
	releases *latest.Value[releaseCheck]
	// releaseTimeout and tailInterval are variable for tests.
	releaseTimeout time.Duration
	tailInterval   time.Duration

	// mu protects the record of the upgrade.
	mu sync.Mutex
}

// New returns an upgrader that records its runs with tracker.
func New(config Config, tracker *runs.Tracker) *Upgrader {
	config.SystemdRunCommand = cmp.Or(config.SystemdRunCommand, "systemd-run")
	config.SystemctlCommand = cmp.Or(config.SystemctlCommand, "systemctl")
	config.ReleasesURL = cmp.Or(config.ReleasesURL, latestRelease)
	if filepath.IsAbs(config.StateDir) {
		config.StateDir = filepath.Clean(config.StateDir)
	}
	u := &Upgrader{
		config: config, tracker: tracker,
		client:         newClient(config.Transport),
		releaseTimeout: releaseTimeout, tailInterval: tailInterval,
	}
	u.current, u.known = currentVersion(config.Version)
	u.releases = latest.New(releaseAge, checkTimeout, u.checkRelease)
	return u
}

// Status returns what is known about the latest release and the last upgrade.
// Problems are part of the result.
func (u *Upgrader) Status(ctx context.Context) Status {
	var status Status
	if u.known {
		status.Current = u.current.String()
	}
	err := u.ready()
	if status.Available = err == nil; err != nil {
		status.Message = err.Error()
	}

	note := "The search for a newer release is switched off."
	if u.config.CheckReleases {
		check, checked := u.releases.Get(ctx)
		switch {
		case !checked:
			note = "The first search for a newer release is still in progress."
		case check.err != nil:
			note = runs.Sentence("cannot look for a newer release: " + check.err.Error())
		default:
			note = ""
		}
		if !check.at.IsZero() {
			found := check.release
			status.Latest, status.ReleaseURL, status.ReleaseNotes = found.version.String(), found.url, found.notes
			status.PublishedAt, status.CheckedAt = found.publishedAt, check.at
			status.UpdateAvailable = u.known && u.current.compare(found.version) < 0
		}
	}
	status.Message = cmp.Or(status.Message, note)
	status.Last = u.last(ctx)
	return status
}

// ready returns an *UnavailableError unless this host can upgrade itself.
func (u *Upgrader) ready() error {
	unavailable := func(format string, args ...any) error {
		return &UnavailableError{runs.Sentence(fmt.Sprintf(format, args...))}
	}
	switch {
	case u.config.Script == "":
		return unavailable("the agent was started without the upgrade script, so this host cannot upgrade itself")
	case !validPath.MatchString(u.config.StateDir):
		return unavailable("the agent has no state directory for upgrades whose path consists of letters, digits, periods, hyphens, and underscores")
	case !u.known:
		return unavailable("this agent is a development build without a version, so it cannot upgrade itself")
	}
	script, err := openScript(u.config.Script)
	if err != nil {
		return unavailable("%s", err)
	}
	script.Close()
	if !command.Installed(u.config.SystemdRunCommand) {
		return unavailable("this host cannot upgrade itself, because %s is not installed", u.config.SystemdRunCommand)
	}
	return nil
}

// trusted returns an error if someone other than root, or the user of this
// process, can change what info describes.
func trusted(info fs.FileInfo, path string) error {
	if !privatefile.Owned(info) {
		return fmt.Errorf("%s must belong to root", path)
	}
	// Nobody can replace the entries of others in a sticky directory.
	if info.Mode().Perm()&writableByOthers != 0 && (!info.IsDir() || info.Mode()&fs.ModeSticky == 0) {
		return fmt.Errorf("%s must not be writable by its group or by others", path)
	}
	return nil
}

// openScript opens the upgrade script, which runs as root: nobody else may be
// able to change it, or to put another file in its place. The checks are about
// the open file, so what is read from it is what was checked.
func openScript(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("the path of the upgrade script %q is not absolute", path)
	}
	path = filepath.Clean(path)
	missing := fmt.Errorf("the upgrade script %s does not exist", path)
	directory, err := os.Stat(filepath.Dir(path))
	if err != nil || !directory.IsDir() {
		return nil, missing
	}
	if err := trusted(directory, filepath.Dir(path)); err != nil {
		return nil, err
	}
	// Not through a symbolic link, and a named pipe does not block.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, missing
	case errors.Is(err, syscall.ELOOP):
		return nil, fmt.Errorf("the upgrade script %s must be a regular file, not a symbolic link", path)
	case err != nil:
		return nil, fmt.Errorf("the upgrade script %s cannot be opened", path)
	}
	info, err := file.Stat()
	switch {
	case err != nil:
		err = fmt.Errorf("the upgrade script %s cannot be read", path)
	case !info.Mode().IsRegular():
		err = fmt.Errorf("the upgrade script %s must be a regular file", path)
	case info.Size() == 0 || info.Size() > maxScriptBytes:
		err = fmt.Errorf("the upgrade script %s is empty or too large", path)
	default:
		err = trusted(info, path)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// openStateDir creates the state directory, and checks that nobody else has
// access to it: the script in it runs as root.
func (u *Upgrader) openStateDir() error {
	directory := u.config.StateDir
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("the state directory %s cannot be created", directory)
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || !privatefile.Owned(info) || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("the state directory %s must belong to root, and nobody else may have access to it (mode 0700)", directory)
	}
	return nil
}

// activity is what systemd says about the unit of the upgrade.
type activity int

const (
	inactive activity = iota
	active
	// unknown means that systemd did not answer.
	unknown
)

// unitActivity asks systemd whether the upgrade script is at work. A host
// without systemctl has no such unit.
func (u *Upgrader) unitActivity(ctx context.Context) activity {
	if !command.Installed(u.config.SystemctlCommand) {
		return inactive
	}
	_, err := command.Command{
		Env: command.Environment(), Timeout: unitTimeout,
		Args: []string{u.config.SystemctlCommand, "is-active", "--quiet", unit + ".service"},
	}.Output(ctx)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return active
	// 3 stands for a unit that is not active, and 4 for one that systemd does not
	// know, which is the case once a transient unit has ended.
	case errors.As(err, &exit) && (exit.ExitCode() == 3 || exit.ExitCode() == 4):
		return inactive
	}
	return unknown
}

// Start begins a run that upgrades Nodekeep to a version of the form v1.2.3,
// which must be newer than this agent. Problems that are known in advance are
// returned as an error, and nothing is started: ErrInvalidVersion, ErrNotNewer,
// an *UnavailableError, and runs.ErrBusy if an upgrade is in progress.
func (u *Upgrader) Start(version, actor string) (runs.Run, error) {
	// First, and before the text is used for anything.
	target, ok := parseVersion(version)
	switch {
	case !ok:
		return runs.Run{}, ErrInvalidVersion
	case !u.known:
		return runs.Run{}, fmt.Errorf("%w: this agent is a development build without a version", ErrNotNewer)
	// An older version could not read the database, and the same one changes
	// nothing.
	case u.current.compare(target) >= 0:
		return runs.Run{}, ErrNotNewer
	}
	if err := u.ready(); err != nil {
		return runs.Run{}, err
	}
	if err := u.openStateDir(); err != nil {
		return runs.Run{}, &UnavailableError{runs.Sentence(err.Error())}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*unitTimeout)
	defer cancel()
	if u.unitActivity(ctx) == active {
		return runs.Run{}, runs.ErrBusy
	}
	// systemd may not tell, for example while the upgrade keeps the host busy.
	// Then the record of an upgrade in progress stands: a start would remove the
	// output of that upgrade, and replace its record by one of a failure.
	if last := u.last(ctx); last != nil && last.State == StateRunning {
		return runs.Run{}, runs.ErrBusy
	}
	run := runs.Run{Kind: runs.KindSelfUpgrade, Target: runs.TargetHost, Actor: actor}
	return u.tracker.Start(run, upgradeTimeout, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		return runs.Result{}, u.upgrade(ctx, log, target, actor)
	})
}

// copyScript puts a copy of the upgrade script into the state directory, and
// returns its path. The upgrade replaces the files of the installation, the
// script among them, while it reads it.
func (u *Upgrader) copyScript() (string, error) {
	script, err := openScript(u.config.Script)
	if err != nil {
		return "", err
	}
	defer script.Close()
	content, err := io.ReadAll(io.LimitReader(script, maxScriptBytes+1))
	if err != nil || len(content) == 0 || len(content) > maxScriptBytes {
		return "", fmt.Errorf("the upgrade script %s cannot be read", u.config.Script)
	}
	if err := writeFile(u.config.StateDir, scriptFile, 0o700, content); err != nil {
		return "", fmt.Errorf("the upgrade script cannot be copied to %s", u.config.StateDir)
	}
	return filepath.Join(u.config.StateDir, scriptFile), nil
}

// upgrade starts the upgrade script and waits for it. It always returns an
// error: a script that succeeds has restarted the agent, and this run with it.
// The record of the upgrade tells the next agent what to look for.
func (u *Upgrader) upgrade(ctx context.Context, log *runs.Log, target version, actor string) error {
	if err := u.openStateDir(); err != nil {
		return err
	}
	script, err := u.copyScript()
	if err != nil {
		return err
	}
	output := filepath.Join(u.config.StateDir, logFile)
	// systemd writes to the start of the file, and keeps what is behind that.
	if err := os.Remove(output); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the output of the last upgrade in %s cannot be removed", u.config.StateDir)
	}
	started := record{
		RunID: log.Run(), State: StateRunning, Target: target.String(), Previous: u.current.String(),
		Initiator: actor, StartedAt: time.Now().UTC().Truncate(time.Microsecond),
	}
	if err := u.save(started); err != nil {
		return err
	}

	log.Info("Upgrading Nodekeep from %s to %s", u.current, target)
	log.Info("The upgrade restarts the agent, which ends this run. The upgrade status tells the result afterwards")
	lines := &tail{path: output, yield: func(line string) { log.Info("%s", line) }}
	stop := lines.follow(u.tailInterval)
	err = command.Command{
		Env: command.Environment(),
		// The run ends first, so that its context tells why the command has ended.
		Timeout: upgradeTimeout + time.Minute,
		Args: []string{
			u.config.SystemdRunCommand,
			"--unit=" + unit, "--description=Nodekeep upgrade to " + target.String(),
			// Without --collect, a failed unit would stay and block the next upgrade.
			"--collect", "--wait", "--quiet",
			// Not a pipe to this process: the script would lose its output, and end,
			// as soon as it restarts the agent.
			"--property=StandardOutput=file:" + output, "--property=StandardError=inherit",
			// Docker Compose looks for its settings there.
			"--setenv=HOME=/root",
			"--", shell, script, "--version", target.String(),
		},
	}.Stream(ctx, func(line string) string {
		line = command.WithoutCredentials(line)
		log.Warn("%s", line)
		return line
	})
	stop()
	if ctx.Err() != nil {
		// The agent is being restarted, which is the plan, or the script takes longer
		// than this run waits. It goes on in both cases, and whoever reads the
		// status next finds out how it ended.
		return cmp.Or(err, ctx.Err())
	}

	reason := lines.reason()
	switch {
	case err == nil && reason != "":
		err = fmt.Errorf("the upgrade script has ended, but Nodekeep %s is still running: %s", u.current, reason)
	case err == nil:
		err = fmt.Errorf("the upgrade script has ended, but Nodekeep %s is still running", u.current)
	case reason != "":
		err = fmt.Errorf("the upgrade to %s failed: %s", target, reason)
	default:
		err = fmt.Errorf("the upgrade to %s failed: %w", target, err)
	}
	started.finish(StateFailed, runs.Sentence(err.Error()))
	if saveErr := u.save(started); saveErr != nil {
		log.Warn("%s", runs.Sentence(saveErr.Error()))
	}
	return err
}
