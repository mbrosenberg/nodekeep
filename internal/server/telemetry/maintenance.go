package telemetry

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/waivers"
)

// States of a program that the host agent uses. A degraded one is installed, but
// its last use failed at least in part.
const (
	ToolReady       = "ready"
	ToolDegraded    = "degraded"
	ToolUnavailable = "unavailable"
)

// Severities of vulnerabilities.
const (
	SeverityCritical = "critical"
	SeverityHigh     = "high"
	SeverityMedium   = "medium"
	SeverityLow      = "low"
	SeverityUnknown  = "unknown"
)

// Outcomes of a backup or restore test.
const (
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
)

// ToolStatus describes a program that the host agent uses.
type ToolStatus struct {
	Status string `json:"status"`
	// Message explains a state that needs attention.
	Message string `json:"message"`
}

// SeverityCounts is the number of vulnerabilities by severity.
type SeverityCounts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Unknown  int `json:"unknown"`
}

// What a vulnerable package belongs to.
const (
	FindingHost     = "host"
	FindingPlatform = "platform"
	FindingApp      = "app"
)

// HostTarget is the target of the findings in the operating system of the host.
const HostTarget = "host"

// Vulnerability is a known vulnerability of a package in an image, or in the
// operating system of the host.
type Vulnerability struct {
	ID               string `json:"id"`
	Package          string `json:"package"`
	InstalledVersion string `json:"installed_version"`
	FixedVersion     string `json:"fixed_version"`
	Severity         string `json:"severity"`
	// Target is the image, or HostTarget.
	Target string `json:"target"`
	Title  string `json:"title"`
	// ContainerNames are the containers that run the image, sorted.
	ContainerNames []string `json:"container_names"`
	// StackName is empty if they have no stack, or several.
	StackName string `json:"stack_name"`
	Scope     string `json:"scope"`
	// Waived tells that a waiver which has not expired covers the finding. Waiver
	// is the entry that names it, expired or not, or nil.
	Waived bool           `json:"waived"`
	Waiver *FindingWaiver `json:"waiver"`
}

// FindingWaiver is the part of a waiver that a finding shows.
type FindingWaiver struct {
	Reason string `json:"reason"`
	// ExpiresAt is nil if the waiver never expires.
	ExpiresAt *time.Time `json:"expires_at"`
	Expired   bool       `json:"expired"`
}

// Waiver is an entry of waivers.yaml in the configuration repository.
type Waiver struct {
	CVEID string `json:"cve_id"`
	// Image and Stack limit the waiver. Empty means no limit.
	Image     string     `json:"image"`
	Stack     string     `json:"stack"`
	Reason    string     `json:"reason"`
	ExpiresAt *time.Time `json:"expires_at"`
	Expired   bool       `json:"expired"`
	// MatchCount is the number of listed findings that the waiver names.
	MatchCount int `json:"match_count"`
}

// ScannedImage is the state of one target of the scans.
type ScannedImage struct {
	// Image is the reference of the image, or HostTarget.
	Image string `json:"image"`
	// LastScannedAt is nil if no scan of the target has succeeded.
	LastScannedAt  *time.Time     `json:"last_scanned_at"`
	ContainerNames []string       `json:"container_names"`
	StackName      string         `json:"stack_name"`
	Scope          string         `json:"scope"`
	Counts         SeverityCounts `json:"counts"`
	// Failed tells that the last attempt to scan the target failed.
	Failed bool `json:"failed"`
}

// ScanFilter limits a scan to the images of some containers. Without any field,
// the scan covers every container.
type ScanFilter struct {
	Image     string `json:"image"`
	Container string `json:"container"`
	Stack     string `json:"stack"`
}

// Empty reports whether the filter selects everything.
func (f ScanFilter) Empty() bool { return f == ScanFilter{} }

// shortID matches the start of the ID of a container, as a filter may name it.
var shortID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// Matches reports whether the filter selects a container: every field that is
// set must fit. A container is named by its name, or by the start of its ID.
//
// The host agent lists an image that is called like HostTarget with the tag
// "latest", which names the same image, so that only the host is that target.
// A filter may name such an image either way.
func (f ScanFilter) Matches(container Container) bool {
	if f.Image != "" && f.Image != container.Image && (container.Image != HostTarget || f.Image != HostTarget+":latest") {
		return false
	}
	if f.Stack != "" && f.Stack != container.Stack {
		return false
	}
	if f.Container == "" || f.Container == container.Name {
		return true
	}
	return shortID.MatchString(f.Container) && strings.HasPrefix(container.ID, f.Container)
}

// SecurityScan is the result of a scan.
type SecurityScan struct {
	// AgentRunID is the ID under which nodekeep-agent performed the scan.
	AgentRunID        string         `json:"-"`
	FinishedAt        time.Time      `json:"finished_at"`
	TargetCount       int            `json:"target_count"`
	FailedTargetCount int            `json:"failed_target_count"`
	Counts            SeverityCounts `json:"counts"`
	// Vulnerabilities are sorted, most severe first. Some may be missing if there
	// are too many.
	Vulnerabilities []Vulnerability `json:"vulnerabilities"`
	// Images are all targets that the scans so far have covered, sorted by name.
	Images []ScannedImage `json:"images"`
	// WaivedCount is the number of listed findings that an active waiver covers.
	WaivedCount int `json:"waived_count"`
	// Partial tells that the source has only scanned some of the targets since
	// it started, and knows nothing about the others. See Merged.
	Partial bool `json:"-"`
}

// MaxVulnerabilities bounds the findings that a scan lists.
const MaxVulnerabilities = 2000

// severityRanks orders the severities, most severe first.
var severityRanks = map[string]int{SeverityCritical: 0, SeverityHigh: 1, SeverityMedium: 2, SeverityLow: 3, SeverityUnknown: 4}

func (c *SeverityCounts) add(other SeverityCounts) {
	c.Critical += other.Critical
	c.High += other.High
	c.Medium += other.Medium
	c.Low += other.Low
	c.Unknown += other.Unknown
}

// count adds one finding of the given severity.
func (c *SeverityCounts) count(severity string) {
	switch severity {
	case SeverityCritical:
		c.Critical++
	case SeverityHigh:
		c.High++
	case SeverityMedium:
		c.Medium++
	case SeverityLow:
		c.Low++
	default:
		c.Unknown++
	}
}

// Merged returns the scan together with what an earlier one knows about the
// targets that this one does not name. A host agent that was restarted has
// forgotten its findings, and a scan of one image afterwards says nothing about
// the others. Only a partial scan is completed that way. One that covers
// everything replaces the earlier one, and with it the targets that are gone.
//
// A scan that was stored before the targets were lists findings, and no targets.
// Its findings in images that this scan does not name stay as well, and count
// one by one: nobody knows more about those images.
func (s SecurityScan) Merged(earlier *SecurityScan) SecurityScan {
	if !s.Partial || earlier == nil {
		return s
	}
	known := make(map[string]bool, len(s.Images))
	for _, image := range s.Images {
		known[image.Image] = true
	}
	merged := s
	merged.Images, merged.Vulnerabilities = slices.Clone(s.Images), slices.Clone(s.Vulnerabilities)
	kept := map[string]bool{}
	for _, image := range earlier.Images {
		if known[image.Image] {
			continue
		}
		kept[image.Image] = true
		merged.Images = append(merged.Images, image)
		merged.Counts.add(image.Counts)
		switch {
		case image.Failed:
			merged.FailedTargetCount++
		case image.LastScannedAt != nil:
			merged.TargetCount++
		}
	}
	unlisted := map[string]bool{}
	for _, finding := range earlier.Vulnerabilities {
		if known[finding.Target] {
			continue
		}
		// What a waiver says about it may be out of date. ApplyWaivers tells.
		finding.Waived, finding.Waiver = false, nil
		merged.Vulnerabilities = append(merged.Vulnerabilities, finding)
		if !kept[finding.Target] {
			unlisted[finding.Target] = true
			merged.Counts.count(finding.Severity)
		}
	}
	merged.TargetCount += len(unlisted)
	slices.SortFunc(merged.Images, func(a, b ScannedImage) int { return strings.Compare(a.Image, b.Image) })
	slices.SortStableFunc(merged.Vulnerabilities, func(a, b Vulnerability) int {
		return cmp.Or(cmp.Compare(severityRanks[a.Severity], severityRanks[b.Severity]), strings.Compare(a.Target, b.Target), strings.Compare(a.Package, b.Package), strings.Compare(a.ID, b.ID))
	})
	if len(merged.Vulnerabilities) > MaxVulnerabilities {
		merged.Vulnerabilities = merged.Vulnerabilities[:MaxVulnerabilities]
	}
	return merged
}

// ApplyWaivers marks the findings of the scan that list names, at the time now,
// and returns list with the number of findings of each entry. A source that
// knows the waivers does this itself. This is for a scan that comes from the
// store, where no waiver is kept: they belong to the repository, and change
// without a scan.
func (s *SecurityScan) ApplyWaivers(list []Waiver, now time.Time) []Waiver {
	accepted := make([]waivers.Waiver, 0, len(list))
	counted := make([]Waiver, 0, len(list))
	for _, entry := range list {
		waiver := waivers.Waiver{ID: entry.CVEID, Image: entry.Image, Stack: entry.Stack, Reason: entry.Reason}
		if entry.ExpiresAt != nil {
			waiver.ExpiresAt = *entry.ExpiresAt
		}
		accepted = append(accepted, waiver)
		entry.MatchCount, entry.Expired = 0, waiver.Expired(now)
		counted = append(counted, entry)
	}
	s.WaivedCount = 0
	for index := range s.Vulnerabilities {
		finding := &s.Vulnerabilities[index]
		finding.Waived, finding.Waiver = false, nil
		position := waivers.Find(accepted, finding.ID, finding.Target, finding.StackName, now)
		if position < 0 {
			continue
		}
		entry := &counted[position]
		entry.MatchCount++
		finding.Waiver = &FindingWaiver{Reason: entry.Reason, ExpiresAt: entry.ExpiresAt, Expired: entry.Expired}
		if finding.Waived = !entry.Expired; finding.Waived {
			s.WaivedCount++
		}
	}
	return counted
}

// States of the TLS certificate.
const (
	CertificateNotConfigured = "not_configured"
	CertificateValid         = "valid"
	CertificateExpiring      = "expiring"
	CertificateExpired       = "expired"
	CertificateUnavailable   = "unavailable"
)

// Certificate describes the TLS certificate of the host. ExpiresAt and
// DaysRemaining are nil if it cannot be read.
type Certificate struct {
	Status        string     `json:"status"`
	Subject       string     `json:"subject"`
	DNSNames      []string   `json:"dns_names"`
	Issuer        string     `json:"issuer"`
	ExpiresAt     *time.Time `json:"expires_at"`
	DaysRemaining *int       `json:"days_remaining"`
	Message       string     `json:"message"`
}

// Posture describes the security of the host.
type Posture struct {
	Scanner ToolStatus `json:"scanner"`
	// LastScan is nil if there has been none.
	LastScan    *SecurityScan `json:"last_scan"`
	Certificate Certificate   `json:"certificate"`
	// Waivers are the entries of waivers.yaml, in the order of the file.
	// WaiversMessage explains a file that cannot be used.
	Waivers        []Waiver  `json:"waivers"`
	WaiversMessage string    `json:"waivers_message"`
	ObservedAt     time.Time `json:"observed_at"`
}

// States of the backup repository.
const (
	BackupsNotConfigured = "not_configured"
	BackupsHealthy       = "healthy"
	BackupsDegraded      = "degraded"
	BackupsUnavailable   = "unavailable"
)

// Snapshot is a backup in the repository. SizeBytes is nil if it is unknown.
type Snapshot struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Hostname  string    `json:"hostname"`
	Tags      []string  `json:"tags"`
	Paths     []string  `json:"paths"`
	SizeBytes *uint64   `json:"size_bytes"`
}

// BackupResult is the result of a backup.
type BackupResult struct {
	// AgentRunID is empty if another program made the backup.
	AgentRunID string    `json:"-"`
	FinishedAt time.Time `json:"finished_at"`
	Status     string    `json:"status"`
	SnapshotID string    `json:"snapshot_id"`
	Message    string    `json:"message"`
}

// RestoreTestResult is the result of a restore test.
type RestoreTestResult struct {
	AgentRunID        string    `json:"-"`
	FinishedAt        time.Time `json:"finished_at"`
	Status            string    `json:"status"`
	SnapshotID        string    `json:"snapshot_id"`
	VerifiedFileCount int       `json:"verified_file_count"`
	DurationMS        int64     `json:"duration_ms"`
	Message           string    `json:"message"`
}

// BackupSchedule describes in words when backups and restore tests are planned.
type BackupSchedule struct {
	Backup      string `json:"backup"`
	RestoreTest string `json:"restore_test"`
}

// Backups describes the backups of the host.
type Backups struct {
	Status        string   `json:"status"`
	Message       string   `json:"message"`
	Repository    string   `json:"repository"`
	Paths         []string `json:"paths"`
	SnapshotCount int      `json:"snapshot_count"`
	// Snapshots are the latest ones, latest first.
	Snapshots       []Snapshot         `json:"snapshots"`
	LastBackup      *BackupResult      `json:"last_backup"`
	LastRestoreTest *RestoreTestResult `json:"last_restore_test"`
	Schedule        BackupSchedule     `json:"schedule"`
	// ObservedAt is nil if the repository could not be read yet.
	ObservedAt *time.Time `json:"observed_at"`
}

// PackageUpdate is an update for an installed package.
type PackageUpdate struct {
	Package          string `json:"package"`
	CurrentVersion   string `json:"current_version"`
	CandidateVersion string `json:"candidate_version"`
	Security         bool   `json:"security"`
	Origin           string `json:"origin"`
}

// UpdateSchedule describes in words when updates and reboots are planned.
type UpdateSchedule struct {
	Updates string `json:"updates"`
	Reboot  string `json:"reboot"`
}

// Updates describes the pending updates of the operating system.
type Updates struct {
	ToolStatus
	Updates        []PackageUpdate `json:"updates"`
	TotalCount     int             `json:"total_count"`
	SecurityCount  int             `json:"security_count"`
	HeldBackCount  int             `json:"held_back_count"`
	RebootRequired bool            `json:"reboot_required"`
	// LastCheckedAt is nil if no check has succeeded.
	LastCheckedAt *time.Time     `json:"last_checked_at"`
	Schedule      UpdateSchedule `json:"schedule"`
}

// SetUpdates stores a list of updates together with its counts.
func (u *Updates) SetUpdates(list []PackageUpdate) {
	u.Updates, u.TotalCount, u.SecurityCount = list, len(list), 0
	for _, update := range list {
		if update.Security {
			u.SecurityCount++
		}
	}
}

// States of a control of the host baseline, and of the baseline as a whole.
const (
	BaselinePass    = "pass"
	BaselineDrifted = "drifted"
	BaselineFailed  = "failed"
	BaselineUnknown = "unknown"
)

// BaselineControl is one requirement of the host baseline.
type BaselineControl struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Status   string `json:"status"`
	Summary  string `json:"summary"`
}

// BaselineResult is the result of the last run of the baseline.
type BaselineResult struct {
	AgentRunID string
	FinishedAt time.Time
	// Applied tells whether the run was an apply instead of a check.
	Applied bool
	// Status is OutcomeSucceeded or OutcomeFailed. A check that finds drift
	// succeeds.
	Status, Message string
}

// Baseline describes how the host compares with its Ansible playbook.
type Baseline struct {
	// Playbook is empty if no baseline is set up.
	Playbook string `json:"playbook"`
	// Status is that of the control that needs the most attention.
	Status string     `json:"status"`
	Runner ToolStatus `json:"runner"`
	// LastCheckedAt is when the controls were examined, by a check or an apply.
	LastCheckedAt *time.Time `json:"last_checked_at"`
	// LastAppliedAt comes from the store, because a source knows only the last run.
	LastAppliedAt *time.Time        `json:"last_applied_at"`
	Controls      []BaselineControl `json:"controls"`
	// LastResult is nil if the host agent does not know it.
	LastResult *BaselineResult `json:"-"`
}

// SetControls stores the controls together with the status that follows.
func (b *Baseline) SetControls(controls []BaselineControl) {
	b.Controls, b.Status = controls, BaselineUnknown
	found := map[string]bool{}
	for _, control := range controls {
		found[control.Status] = true
	}
	for _, status := range []string{BaselineFailed, BaselineDrifted, BaselineUnknown, BaselinePass} {
		if found[status] {
			b.Status = status
			return
		}
	}
}

// MaintenanceSource provides the state of scans, backups, updates, and the host
// baseline, as far as the host agent knows it. Results from before its start are missing.
type MaintenanceSource interface {
	Posture(ctx context.Context) (Posture, error)
	Backups(ctx context.Context) (Backups, error)
	Updates(ctx context.Context) (Updates, error)
	Baseline(ctx context.Context) (Baseline, error)
}
