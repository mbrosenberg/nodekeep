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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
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

// Vulnerability is a known vulnerability of a package in an image.
type Vulnerability struct {
	ID, Package, Installed string
	// Fixed is empty if there is no version without the vulnerability yet.
	Fixed    string
	Severity Severity
	Image    string
	Title    string
}

// Counts is the number of vulnerabilities by severity.
type Counts [Critical + 1]int

// Scan is the result of a scan.
type Scan struct {
	Run        string
	FinishedAt time.Time
	Counts     Counts
	// Vulnerabilities is sorted by severity, most severe first.
	Vulnerabilities []Vulnerability
	// Images were scanned. Failed ones are not included.
	Images, Failed int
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
}

// Scanner looks for known vulnerabilities in the images of the containers. It is
// safe for concurrent use.
type Scanner struct {
	config  ScannerConfig
	engine  Engine
	tracker *runs.Tracker

	mu      sync.Mutex
	last    *Scan
	problem string
}

// NewScanner returns a scanner that has not scanned anything.
func NewScanner(config ScannerConfig, engine Engine, tracker *runs.Tracker) *Scanner {
	return &Scanner{config: config, engine: engine, tracker: tracker}
}

// Status returns the state of Trivy and the last scan.
func (s *Scanner) Status() ScannerStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := ScannerStatus{Problem: s.problem, Last: s.last}
	switch {
	case !command.Installed(trivy):
		status.State, status.Problem = Unavailable, ErrNoTrivy.Error()
	case s.problem != "":
		status.State = Degraded
	}
	return status
}

// Start begins a run that scans the image of each container.
func (s *Scanner) Start(actor string) (runs.Run, error) {
	if !command.Installed(trivy) {
		return runs.Run{}, ErrNoTrivy
	}
	run := runs.Run{Kind: runs.KindSecurityScan, Target: runs.TargetImages, Actor: actor}
	return s.tracker.StartHeavy(run, scanTimeout, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		scan, err := s.scan(ctx, log)
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			s.problem = "the last scan failed: " + err.Error()
			return runs.Result{}, err
		}
		s.last, s.problem = scan, ""
		if scan.Failed > 0 {
			s.problem = fmt.Sprintf("%d of %d images could not be scanned", scan.Failed, scan.Images+scan.Failed)
		}
		return runs.Result{Summary: scan.summary()}, nil
	})
}

func (s *Scan) summary() string {
	total := 0
	for _, count := range s.Counts {
		total += count
	}
	text := fmt.Sprintf("Found %s in %s, %d critical and %d high", runs.Count(total, "vulnerability", "vulnerabilities"), runs.Count(s.Images, "image", "images"), s.Counts[Critical], s.Counts[High])
	if s.Failed > 0 {
		text += fmt.Sprintf("; %s could not be scanned", runs.Count(s.Failed, "image", "images"))
	}
	return text
}

// scan returns the result, unless no image could be scanned.
func (s *Scanner) scan(ctx context.Context, log *runs.Log) (*Scan, error) {
	containers, err := s.engine.List(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("cannot list containers", "error", err)
			err = docker.ErrUnavailable
		}
		return nil, err
	}
	var images []string
	for _, container := range containers {
		images = append(images, container.Image)
	}
	slices.Sort(images)
	images = slices.Compact(images)

	result, lastProblem := &Scan{Run: log.Run()}, ""
	for i, image := range images {
		log.Info("Scanning %s (%d of %d)", image, i+1, len(images))
		found, err := s.scanImage(ctx, image)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case err != nil:
			log.Warn("Cannot scan %s: %s", image, err)
			result.Failed++
			lastProblem = err.Error()
			continue
		}
		var counts Counts
		for _, vulnerability := range found {
			counts[vulnerability.Severity]++
			result.Counts[vulnerability.Severity]++
		}
		result.Images++
		result.Vulnerabilities = append(result.Vulnerabilities, found...)
		log.Info("%s: %d critical, %d high, %d medium, %d low", image, counts[Critical], counts[High], counts[Medium], counts[Low])
	}
	if result.Failed > 0 && result.Images == 0 {
		return nil, fmt.Errorf("no image could be scanned: %s", lastProblem)
	}
	slices.SortStableFunc(result.Vulnerabilities, func(a, b Vulnerability) int {
		return cmp.Or(cmp.Compare(b.Severity, a.Severity), strings.Compare(a.Image, b.Image), strings.Compare(a.Package, b.Package), strings.Compare(a.ID, b.ID))
	})
	if len(result.Vulnerabilities) > maxVulnerabilities {
		log.Warn("Only the %d most severe vulnerabilities are listed", maxVulnerabilities)
		result.Vulnerabilities = slices.Clone(result.Vulnerabilities[:maxVulnerabilities])
	}
	result.FinishedAt = time.Now().UTC()
	return result, nil
}

// scanImage returns the vulnerabilities of one image, each of them once.
func (s *Scanner) scanImage(ctx context.Context, image string) ([]Vulnerability, error) {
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
		Env:     env,
		Timeout: imageTimeout,
		Args: []string{
			trivy, "image", "--quiet", "--format", "json", "--scanners", "vuln", "--timeout", imageTimeout.String(),
			// Only what is on this host. Otherwise, Trivy would ask registries.
			"--image-src", "docker", "--", image,
		},
		MaxOutput: maxReportBytes,
	}.OutputBytes(ctx)
	if err != nil {
		return nil, err
	}
	return parseReport(report, image)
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
