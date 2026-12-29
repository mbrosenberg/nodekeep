package gitops

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// gitTimeout bounds commands that work on the local copy only.
	gitTimeout = 15 * time.Second
	// fetchTimeout bounds the transfer from the remote.
	fetchTimeout = 2 * time.Minute
	// maxListedCommits bounds the commits that the log of a sync names.
	maxListedCommits = 20
	// remoteName is the only remote that Nodekeep uses.
	remoteName = "origin"
)

// Commit is the commit that defines the desired state.
type Commit struct {
	SHA     string
	Subject string
	Author  string
	Time    time.Time
}

func (c Commit) short() string { return shortSHA(c.SHA) }

func shortSHA(sha string) string { return sha[:min(7, len(sha))] }

var (
	validBranch   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
	validRevision = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

// ValidRevision reports whether text is a full object name of a commit.
func ValidRevision(text string) bool { return validRevision.MatchString(text) }

// git runs a Git command in the repository and returns its output. Settings that
// could make Git run other programs are switched off.
func (e *Engine) git(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	argv := append([]string{
		e.config.GitCommand, "--no-optional-locks",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "protocol.ext.allow=never",
		"-c", "gc.auto=0",
		"-c", "maintenance.auto=false",
	}, args...)
	out, err := command.Command{
		Dir: e.config.Directory,
		Env: command.Environment(
			"GIT_TERMINAL_PROMPT=0",
			// Never use a repository that merely contains the directory.
			"GIT_CEILING_DIRECTORIES="+filepath.Dir(e.config.Directory),
		),
		Timeout: timeout,
		Args:    argv,
	}.Output(ctx)
	return strings.TrimSpace(out), err
}

// head returns the commit that is checked out.
func (e *Engine) head(ctx context.Context) (Commit, error) {
	out, err := e.git(ctx, gitTimeout, "log", "-1", "--no-show-signature", "--format=%H%x00%ct%x00%an%x00%s", "HEAD", "--")
	if err != nil {
		return Commit{}, err
	}
	fields := strings.SplitN(out, "\x00", 4)
	if len(fields) != 4 || !ValidRevision(fields[0]) {
		return Commit{}, errors.New("git returned an unexpected commit")
	}
	seconds, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return Commit{}, errors.New("git returned an unexpected commit")
	}
	return Commit{SHA: fields[0], Time: time.Unix(seconds, 0).UTC(), Author: runs.CleanText(fields[2]), Subject: runs.CleanText(fields[3])}, nil
}

var errDirty = errors.New("the local copy contains changes that are not committed")

// check returns errDirty if the files differ from the commit, and another error
// if the wrong branch is checked out. It waits while a sync replaces files, which
// would look like local changes. The caller must not hold e.files.
func (e *Engine) check(ctx context.Context) error {
	e.files.RLock()
	defer e.files.RUnlock()
	branch, err := e.git(ctx, gitTimeout, "rev-parse", "--abbrev-ref", "HEAD", "--")
	if err != nil {
		return err
	}
	// With "--", rev-parse prints the separator as well.
	if branch, _, _ = strings.Cut(branch, "\n"); branch != e.config.Branch {
		return fmt.Errorf("the local copy is on branch %s instead of %s", branch, e.config.Branch)
	}
	changes, err := e.git(ctx, gitTimeout, "status", "--porcelain", "--untracked-files=normal", "--")
	if err != nil {
		return err
	}
	if changes != "" {
		return errDirty
	}
	return nil
}

// remote returns the address of the remote as it is configured, or an empty
// string if there is none.
func (e *Engine) remote(ctx context.Context) string {
	// Git reports a missing setting as an error.
	address, err := e.git(ctx, gitTimeout, "config", "--get", "remote."+remoteName+".url")
	if err != nil {
		return ""
	}
	return address
}

// sync fetches the branch and moves the local copy forward.
func (e *Engine) sync(ctx context.Context, log *runs.Log) (runs.Result, error) {
	if err := e.check(ctx); err != nil {
		return runs.Result{}, err
	}
	before, err := e.head(ctx)
	if err != nil {
		return runs.Result{}, err
	}
	log.Info("Current commit is %s: %s", before.short(), before.Subject)
	address := e.remote(ctx)
	if address == "" {
		log.Info("The repository has no remote, so there is nothing to fetch")
		return runs.Result{Summary: "Using local commit " + before.short(), CommitSHA: before.SHA}, nil
	}

	log.Info("Fetching %s from %s", e.config.Branch, command.WithoutCredentials(address))
	tracking := "refs/remotes/" + remoteName + "/" + e.config.Branch
	if _, err := e.git(ctx, fetchTimeout, "fetch", "--no-tags", "--no-recurse-submodules", "--",
		remoteName, "+refs/heads/"+e.config.Branch+":"+tracking); err != nil {
		return runs.Result{}, err
	}
	// The number of commits on each side only.
	counts, err := e.git(ctx, gitTimeout, "rev-list", "--left-right", "--count", "HEAD..."+tracking, "--")
	if err != nil {
		return runs.Result{}, err
	}
	var ahead, behind int
	if _, err := fmt.Sscan(counts, &ahead, &behind); err != nil {
		return runs.Result{}, errors.New("git returned an unexpected count")
	}
	switch {
	case ahead > 0 && behind > 0:
		return runs.Result{}, fmt.Errorf("the local copy and the remote have diverged: %s only here, %s only there", runs.Count(ahead, "commit", "commits"), runs.Count(behind, "commit", "commits"))
	case ahead > 0:
		log.Warn("The local copy has %s that the remote does not have", runs.Count(ahead, "commit", "commits"))
		fallthrough
	case behind == 0:
		return runs.Result{Summary: "Already up to date at " + before.short(), CommitSHA: before.SHA}, nil
	}

	subjects, err := e.git(ctx, gitTimeout, "log", "--no-show-signature", "--max-count="+strconv.Itoa(maxListedCommits), "--format=%h %s", "HEAD.."+tracking, "--")
	if err != nil {
		return runs.Result{}, err
	}
	for line := range strings.Lines(subjects) {
		log.Info("New commit %s", line)
	}
	if err := e.forward(ctx, tracking); err != nil {
		return runs.Result{}, err
	}
	after, err := e.head(ctx)
	if err != nil {
		return runs.Result{}, err
	}
	log.Info("Current commit is now %s", after.short())
	return runs.Result{Summary: fmt.Sprintf("Updated to %s with %s", after.short(), runs.Count(behind, "commit", "commits")), CommitSHA: after.SHA}, nil
}

// forward moves the branch and the files to a later commit. Nobody reads the
// files meanwhile.
func (e *Engine) forward(ctx context.Context, revision string) error {
	e.files.Lock()
	defer e.files.Unlock()
	_, err := e.git(ctx, gitTimeout, "merge", "--ff-only", "--quiet", "--", revision)
	return err
}
