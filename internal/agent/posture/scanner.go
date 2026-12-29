// Package posture reports on the security of this host: known vulnerabilities in
// container images, the TLS certificate, and updates of the operating system.
package posture

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

const (
	trivy = "trivy"
	// imageTimeout bounds the scan of one image. The first one includes the
	// download of the vulnerability database.
	imageTimeout = 20 * time.Minute
	scanTimeout  = 2 * time.Hour
	// maxReportBytes bounds the report about one image.
	maxReportBytes = 64 << 20
	// maxVulnerabilities is how many findings are kept, as documented in the
	// contract. All of them are counted.
	maxVulnerabilities = 2000
	// maxFieldBytes and maxTitleBytes bound the texts of a finding.
	maxFieldBytes = 200
	maxTitleBytes = 300
)

// ErrNoTrivy means that images cannot be scanned.
var ErrNoTrivy = errors.New("Trivy is not installed on this host")

// ToolState tells whether a program of the host can be used.
type ToolState int

// Tool states. A degraded tool is installed, but its last use failed at least in
// part.
const (
	Ready ToolState = iota
	Unavailable
	Degraded
)

// Severity ranks vulnerabilities.
type Severity int

// Severities, from the least to the most severe.
const (
	Unknown Severity = iota
	Low
	Medium
	High
	Critical
)

var severities = map[string]Severity{"LOW": Low, "MEDIUM": Medium, "HIGH": High, "CRITICAL": Critical}

// Scope tells what a vulnerable package belongs to.
type Scope int

// Scopes of a finding.
const (
	// ScopeApp is an image of an application, or of a container without a stack.
	ScopeApp Scope = iota
	// ScopePlatform is an image of a platform stack.
	ScopePlatform
	// ScopeHost is the operating system of the host.
	ScopeHost
)

// HostTarget is the name of the host among the targets of a scan.
const HostTarget = "host"

// imageTarget returns the name of an image among the targets of a scan. An
// image that is called like the host gets the tag that the engine assumes for
// it, which names the same image: nothing but the host itself is HostTarget,
// and no name of an image makes Trivy read the files of the host.
func imageTarget(image string) string {
	if image == HostTarget {
		return image + ":latest"
	}
	return image
}

// Vulnerability is a known vulnerability of a package in an image, or on the
// host.
type Vulnerability struct {
	ID, Package, Installed string
	// Fixed is empty if there is no version without the vulnerability yet.
	Fixed    string
	Severity Severity
	// Image is the reference of the image, or HostTarget.
	Image string
	Title string
	// Containers are the names of the containers that run the image, sorted.
	Containers []string
	// Stack is the Compose project of those containers. It is empty if they have
	// none, or belong to several.
	Stack string
	Scope Scope
}

// Counts is the number of vulnerabilities by severity.
type Counts [Critical + 1]int

// Target is the state of one image, or of the host, across scans.
type Target struct {
	// Image is the reference of the image, or HostTarget.
	Image string
	// ScannedAt is the time of the last scan that succeeded, or zero.
	ScannedAt  time.Time
	Containers []string
	Stack      string
	Scope      Scope
	Counts     Counts
	// Failed tells that the last attempt failed. The findings of the scan before
	// it are kept.
	Failed bool
}

// Scan is what the scans so far have found. A scan of some images keeps the
// findings of the others.
type Scan struct {
	// Run is the last run that scanned something, and FinishedAt its end.
	Run        string
	FinishedAt time.Time
	Counts     Counts
	// Vulnerabilities is sorted by severity, most severe first.
	Vulnerabilities []Vulnerability
	// Images is the number of targets with findings of a scan that succeeded, and
	// Failed that of the targets whose last scan did not.
	Images, Failed int
	// Targets are all targets, sorted by name.
	Targets []Target
	// Partial tells that no scan has covered everything yet, so that nothing is
	// known about the targets that are not listed.
	Partial bool
}

// ScannerStatus describes Trivy and its last scan.
type ScannerStatus struct {
	State ToolState
	// Problem explains a state that needs attention.
	Problem string
	// Last is nil if there has been no scan.
	Last *Scan
}

// Engine knows the images of the containers.
type Engine interface {
	List(ctx context.Context) ([]docker.Container, error)
}

// ScannerConfig tells how to run Trivy.
type ScannerConfig struct {
	DockerSocket string
	// CacheDir is where Trivy keeps its vulnerability database. If it is empty,
	// Trivy decides.
	CacheDir string
	// Host tells that a scan of everything includes the packages of the
	// operating system of the host.
	Host bool
	// Classes returns what the stacks are for, which tells whether a container
	// belongs to the platform. The scanner asks for it once for every look at the
	// containers, so it may read a file. Without it, the names decide: see
	// stackclass.Default.
	Classes func() stackclass.Classes
}

// Filter limits a scan to the images of some containers. Several fields select
// the containers that match all of them, and none selects every container.
type Filter struct {
	// Image is the image of a container, as the engine reports it.
	Image string
	// Container is the name or the ID of a container.
	Container string
	// Stack is a Compose project.
	Stack string
}

func (f Filter) empty() bool { return f == Filter{} }

// Errors of a filter.
var (
	ErrInvalidFilter = errors.New("a scan is limited by the image, the name or ID, or the stack of a container on this host")
	ErrNoMatch       = errors.New("no container on this host matches")
)

var (
	// filterImage matches what the engine reports as the image of a container,
	// and filterContainer a name or an ID. Neither starts with a hyphen, which
	// would make an option of it.
	filterImage     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,511}$`)
	filterContainer = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)
	filterStack     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// check returns ErrInvalidFilter unless every field that is set has the form of
// what it stands for. Nothing of a filter reaches a program: it only selects
// among the containers that the engine lists.
func (f Filter) check() error {
	switch {
	case f.Image != "" && (!filterImage.MatchString(f.Image) || strings.Contains(f.Image, "..")),
		f.Container != "" && !filterContainer.MatchString(f.Container),
		f.Stack != "" && !filterStack.MatchString(f.Stack):
		return ErrInvalidFilter
	}
	return nil
}

// matches reports whether the filter selects a container.
func (f Filter) matches(container docker.Container) bool {
	// The image as the engine reports it, or as a scan names it.
	if f.Image != "" && f.Image != container.Image && f.Image != imageTarget(container.Image) {
		return false
	}
	if f.Stack != "" && f.Stack != container.Stack {
		return false
	}
	if f.Container == "" || f.Container == container.Name {
		return true
	}
	return docker.ValidID(f.Container) && strings.HasPrefix(container.ID, f.Container)
}

// Scanner looks for known vulnerabilities in the images of the containers. It is
// safe for concurrent use.
type Scanner struct {
	config  ScannerConfig
	engine  Engine
	tracker *runs.Tracker

	mu sync.Mutex
	// targets holds the findings by image. The agent forgets them when it stops.
	targets map[string]*scanned
	// lastRun and finishedAt describe the last run that scanned something.
	lastRun    string
	finishedAt time.Time
	problem    string
	// complete tells that a scan has covered everything.
	complete bool
}

// scanned is what is known about one target.
type scanned struct {
	Target
	vulnerabilities []Vulnerability
}

// NewScanner returns a scanner that has not scanned anything.
func NewScanner(config ScannerConfig, engine Engine, tracker *runs.Tracker) *Scanner {
	return &Scanner{config: config, engine: engine, tracker: tracker, targets: map[string]*scanned{}}
}

// Status returns the state of Trivy and what the scans have found.
func (s *Scanner) Status() ScannerStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := ScannerStatus{Problem: s.problem, Last: s.result()}
	switch {
	case !command.Installed(trivy):
		status.State, status.Problem = Unavailable, ErrNoTrivy.Error()
	case s.problem != "":
		status.State = Degraded
	}
	return status
}

// result puts the findings of all targets together, or returns nil if there was
// no scan. The caller holds s.mu.
func (s *Scanner) result() *Scan {
	if s.lastRun == "" {
		return nil
	}
	result := &Scan{Run: s.lastRun, FinishedAt: s.finishedAt, Partial: !s.complete}
	for _, name := range slices.Sorted(maps.Keys(s.targets)) {
		target := s.targets[name]
		result.Targets = append(result.Targets, target.Target)
		if target.Failed {
			result.Failed++
		}
		if target.ScannedAt.IsZero() {
			continue
		}
		if !target.Failed {
			result.Images++
		}
		for severity, count := range target.Counts {
			result.Counts[severity] += count
		}
		result.Vulnerabilities = append(result.Vulnerabilities, target.vulnerabilities...)
	}
	slices.SortStableFunc(result.Vulnerabilities, func(a, b Vulnerability) int {
		return cmp.Or(cmp.Compare(b.Severity, a.Severity), strings.Compare(a.Image, b.Image), strings.Compare(a.Package, b.Package), strings.Compare(a.ID, b.ID))
	})
	if len(result.Vulnerabilities) > maxVulnerabilities {
		result.Vulnerabilities = slices.Clone(result.Vulnerabilities[:maxVulnerabilities])
	}
	return result
}

// plan is what one run scans.
type plan struct {
	// targets are the images, and perhaps the host, with their containers.
	targets []Target
	// complete tells that the run covers everything, so that what it does not
	// find is gone.
	complete bool
}

// plan lists the targets that a filter selects.
func (s *Scanner) plan(ctx context.Context, filter Filter) (plan, error) {
	containers, err := s.engine.List(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("cannot list containers", "error", err)
			err = docker.ErrUnavailable
		}
		return plan{}, err
	}
	// The containers of every image, also of those that the filter leaves out:
	// a finding names all containers that run the image.
	byImage := map[string]*Target{}
	stacks := map[string]map[string]bool{}
	selected := map[string]bool{}
	var classes stackclass.Classes
	if s.config.Classes != nil {
		classes = s.config.Classes()
	}
	for _, container := range containers {
		image := imageTarget(container.Image)
		target := byImage[image]
		if target == nil {
			target = &Target{Image: image}
			byImage[image], stacks[image] = target, map[string]bool{}
		}
		target.Containers = append(target.Containers, container.Name)
		stacks[image][container.Stack] = true
		if classes.Container(container.Stack, container.Name).Scope == stackclass.Platform {
			target.Scope = ScopePlatform
		}
		if filter.matches(container) {
			selected[image] = true
		}
	}
	result := plan{complete: filter.empty()}
	for _, image := range slices.Sorted(maps.Keys(selected)) {
		target := byImage[image]
		slices.Sort(target.Containers)
		target.Containers = slices.Compact(target.Containers)
		if len(stacks[image]) == 1 {
			for stack := range stacks[image] {
				target.Stack = stack
			}
		}
		result.targets = append(result.targets, *target)
	}
	if result.complete && s.config.Host {
		result.targets = append(result.targets, Target{Image: HostTarget, Scope: ScopeHost})
	}
	return result, nil
}

// Start begins a run that scans the images of the containers that the filter
// selects. It returns ErrInvalidFilter and ErrNoMatch for a filter that cannot
// select anything, and starts nothing then.
func (s *Scanner) Start(ctx context.Context, actor string, filter Filter) (runs.Run, error) {
	if err := filter.check(); err != nil {
		return runs.Run{}, err
	}
	if !command.Installed(trivy) {
		return runs.Run{}, ErrNoTrivy
	}
	if !filter.empty() {
		// Answer now what a run would only find out later.
		selection, err := s.plan(ctx, filter)
		if err != nil {
			return runs.Run{}, err
		}
		if len(selection.targets) == 0 {
			return runs.Run{}, ErrNoMatch
		}
	}
	run := runs.Run{Kind: runs.KindSecurityScan, Target: runs.TargetImages, Actor: actor}
	return s.tracker.StartHeavy(run, scanTimeout, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		summary, err := s.scan(ctx, log, filter)
		if err != nil {
			s.mu.Lock()
			s.problem = "the last scan failed: " + err.Error()
			s.mu.Unlock()
			return runs.Result{}, err
		}
		return runs.Result{Summary: summary}, nil
	})
}

// summary describes what one run has found.
func summary(counts Counts, images, failed int) string {
	total := 0
	for _, count := range counts {
		total += count
	}
	text := fmt.Sprintf("Found %s in %s, %d critical and %d high", runs.Count(total, "vulnerability", "vulnerabilities"), runs.Count(images, "image", "images"), counts[Critical], counts[High])
	if failed > 0 {
		text += fmt.Sprintf("; %s could not be scanned", runs.Count(failed, "image", "images"))
	}
	return text
}

// scan scans what the filter selects, and returns a summary, unless nothing
// could be scanned.
func (s *Scanner) scan(ctx context.Context, log *runs.Log, filter Filter) (string, error) {
	selection, err := s.plan(ctx, filter)
	if err != nil {
		return "", err
	}
	if len(selection.targets) == 0 && !selection.complete {
		// The containers are gone since the run was started.
		return "", ErrNoMatch
	}

	var (
		counts      Counts
		done        = map[string]*scanned{}
		failed      []Target
		lastProblem string
	)
	for i, target := range selection.targets {
		log.Info("Scanning %s (%d of %d)", target.Image, i+1, len(selection.targets))
		found, err := s.scanTarget(ctx, target)
		switch {
		case ctx.Err() != nil:
			return "", ctx.Err()
		case err != nil:
			log.Warn("Cannot scan %s: %s", target.Image, err)
			failed = append(failed, target)
			lastProblem = err.Error()
			continue
		}
		target.ScannedAt = time.Now().UTC()
		for i := range found {
			// The name of the target as it is, so that a finding is found by it.
			found[i].Image, found[i].Containers, found[i].Stack, found[i].Scope = target.Image, target.Containers, target.Stack, target.Scope
			target.Counts[found[i].Severity]++
			counts[found[i].Severity]++
		}
		done[target.Image] = &scanned{Target: target, vulnerabilities: found}
		log.Info("%s: %d critical, %d high, %d medium, %d low", target.Image, target.Counts[Critical], target.Counts[High], target.Counts[Medium], target.Counts[Low])
	}

	if len(failed) > 0 && len(done) == 0 {
		// What the scans before have found stays as it is.
		return "", fmt.Errorf("no image could be scanned: %s", lastProblem)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	targets := s.targets
	if selection.complete {
		// What is neither scanned nor failed has no container any more.
		targets, s.complete = map[string]*scanned{}, true
	}
	for _, target := range failed {
		before := s.targets[target.Image]
		if before == nil {
			before = &scanned{}
		}
		// The findings and the time of the scan before stay.
		before.Image, before.Containers, before.Stack, before.Scope, before.Failed = target.Image, target.Containers, target.Stack, target.Scope, true
		targets[target.Image] = before
	}
	maps.Copy(targets, done)
	s.targets, s.lastRun, s.finishedAt, s.problem = targets, log.Run(), time.Now().UTC(), ""
	result := s.result()
	if result.Failed > 0 {
		s.problem = fmt.Sprintf("%d of %d images could not be scanned", result.Failed, len(result.Targets))
	}
	if len(result.Vulnerabilities) == maxVulnerabilities {
		log.Warn("Only the %d most severe vulnerabilities are listed", maxVulnerabilities)
	}
	return summary(counts, len(done), len(failed)), nil
}

// scanTarget returns the vulnerabilities of one image, or of the host, each of
// them once. The scope of the target decides which of the two it is, and never
// a name: the names of images come from the engine.
func (s *Scanner) scanTarget(ctx context.Context, target Target) ([]Vulnerability, error) {
	if target.Scope == ScopeHost {
		return s.report(ctx, target.Image, "rootfs",
			// The packages of the operating system only, and nothing of the
			// containers, whose images are scanned by themselves.
			"--pkg-types", "os", "--skip-dirs", "/proc", "--skip-dirs", "/sys", "--skip-dirs", "/dev", "--skip-dirs", "/run",
			"--skip-dirs", "/var/lib/docker", "--skip-dirs", "/var/lib/containerd", "--", "/")
	}
	// Only what is on this host. Otherwise, Trivy would ask registries.
	return s.report(ctx, target.Image, "image", "--image-src", "docker", "--", target.Image)
}

// report asks Trivy about a target with one of its commands, and reads its
// report. arguments are what only this command takes.
func (s *Scanner) report(ctx context.Context, target, subcommand string, arguments ...string) ([]Vulnerability, error) {
	env := command.Environment(
		"DOCKER_HOST=unix://"+s.config.DockerSocket,
		// Send nothing about this host to the authors of Trivy.
		"TRIVY_DISABLE_TELEMETRY=true", "TRIVY_SKIP_VERSION_CHECK=true",
		// Trivy exports the complete image to a file. /tmp is often in memory, which
		// is scarce, and counts toward the limit of this service.
		"TMPDIR="+cmp.Or(os.Getenv("TMPDIR"), "/var/tmp"),
	)
	if s.config.CacheDir != "" {
		env = append(env, "TRIVY_CACHE_DIR="+filepath.Join(s.config.CacheDir, "trivy"))
	}
	report, err := command.Command{
		Env:       env,
		Timeout:   imageTimeout,
		Args:      append([]string{trivy, subcommand, "--quiet", "--format", "json", "--scanners", "vuln", "--timeout", imageTimeout.String()}, arguments...),
		MaxOutput: maxReportBytes,
	}.OutputBytes(ctx)
	if err != nil {
		return nil, err
	}
	return parseReport(report, target)
}

// parseReport reads the JSON report of Trivy about an image.
func parseReport(data []byte, image string) ([]Vulnerability, error) {
	var report struct {
		SchemaVersion int
		Results       []struct {
			Vulnerabilities []struct {
				VulnerabilityID, PkgName, InstalledVersion, FixedVersion, Severity, Title string
			}
		}
	}
	if err := json.Unmarshal(data, &report); err != nil || report.SchemaVersion == 0 {
		return nil, errors.New("Trivy returned a report that cannot be read")
	}
	var found []Vulnerability
	field := func(text string) string { return runs.Truncate(runs.CleanText(text), maxFieldBytes) }
	for _, result := range report.Results {
		for _, item := range result.Vulnerabilities {
			found = append(found, Vulnerability{
				ID: field(item.VulnerabilityID), Package: field(item.PkgName), Installed: field(item.InstalledVersion), Fixed: field(item.FixedVersion),
				Severity: severities[item.Severity], Image: field(image), Title: runs.Truncate(runs.CleanText(item.Title), maxTitleBytes),
			})
		}
	}
	// The same package can be installed in several places of an image.
	seen := map[[3]string]bool{}
	return slices.DeleteFunc(found, func(item Vulnerability) bool {
		key := [3]string{item.ID, item.Package, item.Installed}
		if seen[key] {
			return true
		}
		seen[key] = true
		return false
	}), nil
}
