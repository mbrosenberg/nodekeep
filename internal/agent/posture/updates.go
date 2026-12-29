package posture

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/latest"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	aptGet = "apt-get"
	// checkAge is how long the list of updates is used.
	checkAge     = 5 * time.Minute
	checkTimeout = 2 * time.Minute
	// refreshTimeout bounds the download of the package lists, and upgradeTimeout
	// that of the packages and their installation.
	refreshTimeout = 10 * time.Minute
	upgradeTimeout = time.Hour

	rebootRequired = "/var/run/reboot-required"
)

// ErrNoPackageManager means that the host cannot be updated.
var ErrNoPackageManager = errors.New("this host has no apt-get")

// Update is a newer version of an installed package.
type Update struct {
	Package, Current, Candidate string
	Security                    bool
	// Origin names the archives that offer the update.
	Origin string
}

// UpdatesStatus describes the pending updates.
type UpdatesStatus struct {
	State ToolState
	// Problem explains a state that needs attention.
	Problem string
	// Updates contains security updates first, and is sorted by name.
	Updates []Update
	// HeldBack is the number of packages with an update that is not installed.
	HeldBack       int
	RebootRequired bool
	// CheckedAt is zero if no check has succeeded.
	CheckedAt time.Time
	// Schedule and RebootSchedule describe what others have planned.
	Schedule, RebootSchedule string
}

// UpdaterConfig describes when the host is updated.
type UpdaterConfig struct {
	Schedule, RebootSchedule string
}

type updateCheck struct {
	updates  []Update
	heldBack int
	at       time.Time
	err      error
}

// Updater updates the packages of Debian and its derivatives. It is safe for
// concurrent use.
type Updater struct {
	config     UpdaterConfig
	tracker    *runs.Tracker
	check      *latest.Value[updateCheck]
	rebootFile string

	mu      sync.Mutex
	problem string // of the last run
}

// NewUpdater returns an updater.
func NewUpdater(config UpdaterConfig, tracker *runs.Tracker) *Updater {
	return &Updater{config: config, tracker: tracker, check: latest.New(checkAge, checkTimeout, checkUpdates), rebootFile: rebootRequired}
}

// checkUpdates simulates an update. It uses the package lists of the last
// download and needs no privileges.
func checkUpdates(ctx context.Context, previous updateCheck) (updateCheck, bool) {
	output, err := command.Command{Env: command.Environment(), Timeout: checkTimeout, Args: []string{aptGet, "-s", "upgrade"}}.Output(ctx)
	if err != nil {
		previous.err = err
		return previous, false
	}
	result := updateCheck{at: time.Now().UTC()}
	result.updates, result.heldBack = parseSimulation(output)
	return result, true
}

var (
	// installLine matches a package with a newer version, for example:
	//
	//	Inst sudo [1.9.16p2-3] (1.9.16p2-4 Debian-Security:13/stable-security [amd64])
	installLine = regexp.MustCompile(`^Inst (\S+) \[([^]]+)\] \((\S+)(?: ([^\[)]*))?`)
	// totalsLine matches the summary that apt-get prints before it starts.
	totalsLine = regexp.MustCompile(`^(\d+) upgraded, .* (\d+) not upgraded\.`)
	// staleLine matches what apt-get update prints if it could not download all
	// package lists. It uses the old ones then, and still reports success.
	staleLine = regexp.MustCompile(`^W: Some index files failed to download`)
)

func parseSimulation(output string) (updates []Update, heldBack int) {
	for line := range strings.Lines(output) {
		if match := installLine.FindStringSubmatch(line); match != nil {
			origin := strings.TrimSpace(match[4])
			updates = append(updates, Update{
				Package: match[1], Current: match[2], Candidate: match[3], Origin: origin,
				// Debian names the archive Debian-Security, and Ubuntu the suite
				// <release>-security.
				Security: strings.Contains(strings.ToLower(origin), "-security"),
			})
		} else if match := totalsLine.FindStringSubmatch(line); match != nil {
			heldBack, _ = strconv.Atoi(match[2])
		}
	}
	slices.SortFunc(updates, func(a, b Update) int {
		if a.Security != b.Security {
			if a.Security {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Package, b.Package)
	})
	return updates, heldBack
}

// Status returns the pending updates.
func (u *Updater) Status(ctx context.Context) UpdatesStatus {
	_, err := os.Stat(u.rebootFile)
	status := UpdatesStatus{RebootRequired: err == nil, Schedule: u.config.Schedule, RebootSchedule: u.config.RebootSchedule}
	if !command.Installed(aptGet) {
		status.State, status.Problem = Unavailable, ErrNoPackageManager.Error()
		return status
	}
	check, known := u.check.Get(ctx)
	if !known {
		status.State, status.Problem = Degraded, "the first search for updates is still in progress"
		return status
	}
	status.Updates, status.HeldBack, status.CheckedAt = check.updates, check.heldBack, check.at
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case check.err != nil:
		status.State, status.Problem = Degraded, "cannot look for updates: "+check.err.Error()
	case u.problem != "":
		status.State, status.Problem = Degraded, "the last update failed: "+u.problem
	}
	return status
}

// Apply begins a run that updates all packages. It installs no additional
// packages, removes none, and does not reboot the host. If some package lists
// cannot be downloaded, it installs what it can, and the run fails, because updates
// may be missing.
func (u *Updater) Apply(actor string) (runs.Run, error) {
	if !command.Installed(aptGet) {
		return runs.Run{}, ErrNoPackageManager
	}
	run := runs.Run{Kind: runs.KindHostUpdates, Target: runs.TargetHost, Actor: actor}
	return u.tracker.StartHeavy(run, refreshTimeout+upgradeTimeout, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		// Even a run that fails may have installed something.
		defer u.check.Invalidate()
		summary, err := u.apply(ctx, log)
		u.mu.Lock()
		defer u.mu.Unlock()
		u.problem = ""
		if err != nil {
			u.problem = err.Error()
		}
		return runs.Result{Summary: summary}, err
	})
}

func (u *Updater) apply(ctx context.Context, log *runs.Log) (summary string, err error) {
	env := command.Environment(
		"DEBIAN_FRONTEND=noninteractive", "APT_LISTCHANGES_FRONTEND=none",
		// needrestart only lists the services that use old libraries. Otherwise, it
		// could restart this agent, since apt-get belongs to it, and end the update.
		"NEEDRESTART_MODE=l",
	)
	upgraded, stale := 0, false
	copyLine := func(line string) string {
		line = command.WithoutCredentials(line)
		if strings.HasPrefix(line, "W: ") {
			log.Warn("%s", line)
		} else {
			log.Info("%s", line)
		}
		stale = stale || staleLine.MatchString(line)
		if match := totalsLine.FindStringSubmatch(line); match != nil {
			upgraded, _ = strconv.Atoi(match[1])
		}
		return line
	}

	log.Info("Downloading the package lists")
	if err := (command.Command{
		Env: env, Timeout: refreshTimeout,
		Args: []string{aptGet, "-q", "-o", "DPkg::Lock::Timeout=300", "update"},
	}).Stream(ctx, copyLine); err != nil {
		return "", err
	}
	log.Info("Installing updates")
	if err := (command.Command{
		Env: env, Timeout: upgradeTimeout,
		Args: []string{
			aptGet, "-q", "-y", "-o", "DPkg::Lock::Timeout=300",
			// Nobody can answer questions. Keep configuration files that were changed
			// on this host, and replace the others.
			"-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold",
			"upgrade",
		},
	}).Stream(ctx, copyLine); err != nil {
		return "", err
	}

	summary = "Updated " + runs.Count(upgraded, "package", "packages")
	if upgraded == 0 {
		summary = "All packages are up to date"
	}
	if _, err := os.Stat(u.rebootFile); err == nil {
		log.Warn("The host has to be rebooted to complete the updates")
		summary += "; a reboot is required"
	}
	if stale {
		return "", fmt.Errorf("some package lists could not be downloaded, so updates may be missing (%s with the available ones)", runs.Count(upgraded, "package updated", "packages updated"))
	}
	return summary, nil
}
