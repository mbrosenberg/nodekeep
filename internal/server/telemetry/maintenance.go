package telemetry

import (
	"context"
	"time"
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

// Vulnerability is a known vulnerability of a package in an image.
type Vulnerability struct {
	ID               string `json:"id"`
	Package          string `json:"package"`
	InstalledVersion string `json:"installed_version"`
	FixedVersion     string `json:"fixed_version"`
	Severity         string `json:"severity"`
	Target           string `json:"target"`
	Title            string `json:"title"`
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
	ObservedAt  time.Time     `json:"observed_at"`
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
