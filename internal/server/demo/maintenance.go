package demo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// How long ago the latest scan, backup, and restore test ended when the demo
// starts. The history contains their runs.
const (
	scanAgo   = 7 * time.Hour
	backupAgo = 6 * time.Hour
	testAgo   = 5 * time.Hour
)

const (
	backupRepository = "rest:https://backup.example.net/node"
	stacksPath       = "/srv/stacks"
	// testedFiles is the number of files in each synthetic snapshot.
	testedFiles = 1284
	testTook    = 41 * time.Second

	certificateDays = 61
)

// vulnerabilities are synthetic. Each disappears once no container uses its image
// any more.
var vulnerabilities = []telemetry.Vulnerability{
	{ID: "CVE-2099-0001", Package: "libimage", InstalledVersion: "2.4.0-r1", FixedVersion: "2.4.0-r3", Severity: telemetry.SeverityHigh, Target: "demo/photos:2.4.1", Title: "Out-of-bounds read while parsing image metadata"},
	{ID: "CVE-2099-0002", Package: "http-kit", InstalledVersion: "5.1.0", FixedVersion: "5.1.2", Severity: telemetry.SeverityMedium, Target: "demo/budget:1.4.2", Title: "Slow requests can exhaust the connection pool"},
	{ID: "CVE-2099-0003", Package: "pdf-tools", InstalledVersion: "24.08.0-r2", FixedVersion: "24.08.0-r4", Severity: telemetry.SeverityMedium, Target: "demo/docs:1.8.0", Title: "Excessive memory use with crafted documents"},
	{ID: "CVE-2099-0004", Package: "markdown-lite", InstalledVersion: "0.12.3", FixedVersion: "0.12.4", Severity: telemetry.SeverityMedium, Target: "demo/notes:3.1.0", Title: "Quadratic run time with nested lists"},
	{ID: "CVE-2099-0005", Package: "yaml-reader", InstalledVersion: "3.0.1", Severity: telemetry.SeverityMedium, Target: "demo/recipes:0.9.6", Title: "Uncontrolled recursion in aliases"},
}

var pendingUpdates = []telemetry.PackageUpdate{
	{Package: "libc6", CurrentVersion: "2.41-12", CandidateVersion: "2.41-12+deb13u1", Security: true, Origin: "Debian-Security:13/stable-security"},
	{Package: "openssl", CurrentVersion: "3.5.4-1~deb13u1", CandidateVersion: "3.5.4-1~deb13u2", Security: true, Origin: "Debian-Security:13/stable-security"},
	{Package: "sudo", CurrentVersion: "1.9.16p2-3", CandidateVersion: "1.9.16p2-3+deb13u1", Security: true, Origin: "Debian-Security:13/stable-security"},
}

// maintenance is the state of scans, backups, and updates.
type maintenance struct {
	scan      telemetry.SecurityScan
	snapshots []telemetry.Snapshot // latest first
	backup    telemetry.BackupResult
	test      telemetry.RestoreTestResult
	updates   []telemetry.PackageUpdate
	checkedAt time.Time
}

func newSnapshot(at time.Time, path string, size uint64, tags ...string) telemetry.Snapshot {
	at = at.UTC().Truncate(time.Second)
	sum := sha256.Sum256([]byte("nodekeep-demo/" + path + "/" + at.String()))
	return telemetry.Snapshot{ID: hex.EncodeToString(sum[:]), CreatedAt: at, Hostname: "node.example.net", Tags: tags, Paths: []string{path}, SizeBytes: &size}
}

func initialMaintenance(now time.Time) maintenance {
	nightly := now.Add(-backupAgo)
	snapshots := []telemetry.Snapshot{
		newSnapshot(nightly, stacksPath, 2147*mib, "nodekeep"),
		newSnapshot(nightly.Add(-day), stacksPath, 2139*mib, "nodekeep"),
		newSnapshot(now.Add(-49*time.Hour-10*time.Minute), stacksPath+"/photos", 1630*mib, "photos", "before-update"),
		newSnapshot(nightly.Add(-2*day), stacksPath, 2118*mib, "nodekeep"),
		newSnapshot(nightly.Add(-3*day), stacksPath, 2102*mib, "nodekeep"),
		newSnapshot(nightly.Add(-4*day), stacksPath, 2096*mib, "nodekeep"),
	}
	at := func(ago time.Duration) time.Time { return now.Add(-ago).UTC().Truncate(time.Second) }
	return maintenance{
		scan:      scanImages(containers, "", at(scanAgo)),
		snapshots: snapshots,
		backup:    telemetry.BackupResult{FinishedAt: at(backupAgo), Status: telemetry.OutcomeSucceeded, SnapshotID: snapshots[0].ID},
		test: telemetry.RestoreTestResult{
			FinishedAt: at(testAgo), Status: telemetry.OutcomeSucceeded, SnapshotID: snapshots[0].ID, VerifiedFileCount: testedFiles, DurationMS: testTook.Milliseconds(),
		},
		updates:   pendingUpdates,
		checkedAt: at(4 * time.Minute),
	}
}

// images returns the images of containers, sorted by name.
func images(containers []container) []string {
	var names []string
	for i := range containers {
		names = append(names, containers[i].reference())
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// scanImages returns what a scan of the containers finds.
func scanImages(containers []container, runID string, at time.Time) telemetry.SecurityScan {
	targets := images(containers)
	scan := telemetry.SecurityScan{AgentRunID: runID, FinishedAt: at, TargetCount: len(targets), Vulnerabilities: []telemetry.Vulnerability{}}
	for _, item := range vulnerabilities {
		if !slices.Contains(targets, item.Target) {
			continue
		}
		scan.Vulnerabilities = append(scan.Vulnerabilities, item)
		if item.Severity == telemetry.SeverityHigh {
			scan.Counts.High++
		} else {
			scan.Counts.Medium++
		}
	}
	return scan
}

// Posture implements telemetry.MaintenanceSource.
func (s *Source) Posture(context.Context) (telemetry.Posture, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	// Only full days count, so the number stays the same for most of the first day.
	expires := s.started.Add(certificateDays*day + 23*time.Hour).UTC().Truncate(time.Second)
	days, scan := int(expires.Sub(now)/day), s.maintenance.scan
	return telemetry.Posture{
		Scanner:  telemetry.ToolStatus{Status: telemetry.ToolReady},
		LastScan: &scan,
		Certificate: telemetry.Certificate{
			Status: telemetry.CertificateValid, Subject: "home.example.dev", DNSNames: []string{"home.example.dev", "*.home.example.dev"},
			Issuer: "Example CA R1", ExpiresAt: &expires, DaysRemaining: &days,
		},
		ObservedAt: now,
	}, nil
}

// Backups implements telemetry.MaintenanceSource.
func (s *Source) Backups(context.Context) (telemetry.Backups, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, backup, test := time.Now().UTC(), s.maintenance.backup, s.maintenance.test
	return telemetry.Backups{
		Status: telemetry.BackupsHealthy, Repository: backupRepository, Paths: []string{stacksPath},
		SnapshotCount: len(s.maintenance.snapshots), Snapshots: slices.Clone(s.maintenance.snapshots),
		LastBackup: &backup, LastRestoreTest: &test,
		Schedule: telemetry.BackupSchedule{Backup: "Daily at 03:00", RestoreTest: "Sundays at 04:00"}, ObservedAt: &now,
	}, nil
}

// Updates implements telemetry.MaintenanceSource.
func (s *Source) Updates(context.Context) (telemetry.Updates, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	checked := s.maintenance.checkedAt
	updates := telemetry.Updates{
		ToolStatus: telemetry.ToolStatus{Status: telemetry.ToolReady}, RebootRequired: true, LastCheckedAt: &checked,
		Schedule: telemetry.UpdateSchedule{Updates: "Sundays at 05:00", Reboot: "Sundays at 05:30, if required"},
	}
	updates.SetUpdates(append([]telemetry.PackageUpdate{}, s.maintenance.updates...))
	return updates, nil
}

// StartScan implements operations.Executor.
func (s *Source) StartScan(_ context.Context, actor string) (runs.Run, error) {
	run := runs.Run{Kind: runs.KindSecurityScan, Target: runs.TargetImages, Actor: actor}
	return s.start(run, func(id string, step func(string, ...any)) string {
		s.mu.Lock()
		scanned := slices.Clone(s.live)
		s.mu.Unlock()
		targets := images(scanned)
		for i, image := range targets {
			step("Scanning %s (%d of %d)", image, i+1, len(targets))
		}
		scan := scanImages(scanned, id, time.Now().UTC())
		s.mu.Lock()
		defer s.mu.Unlock()
		s.maintenance.scan = scan
		return fmt.Sprintf("Found %s in %d images, %d critical and %d high", runs.Count(len(scan.Vulnerabilities), "vulnerability", "vulnerabilities"), len(targets), scan.Counts.Critical, scan.Counts.High)
	})
}

// StartBackup implements operations.Executor.
func (s *Source) StartBackup(_ context.Context, actor string) (runs.Run, error) {
	run := runs.Run{Kind: runs.KindBackup, Target: runs.TargetBackups, Actor: actor}
	return s.start(run, func(id string, step func(string, ...any)) string {
		step("Backing up %s to %s", stacksPath, backupRepository)
		for _, percent := range []int{18, 47, 79, 100} {
			step("%d%% done", percent)
		}
		snapshot := newSnapshot(time.Now(), stacksPath, 2151*mib, "nodekeep")
		step("Created snapshot %.8s", snapshot.ID)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.maintenance.snapshots = slices.Insert(s.maintenance.snapshots, 0, snapshot)
		// Visitors of a public demo can make many.
		s.maintenance.snapshots = s.maintenance.snapshots[:min(len(s.maintenance.snapshots), 50)]
		s.maintenance.backup = telemetry.BackupResult{AgentRunID: id, FinishedAt: time.Now().UTC(), Status: telemetry.OutcomeSucceeded, SnapshotID: snapshot.ID}
		return fmt.Sprintf("Backed up %d files with 2.1 GiB, 18.4 MiB new", testedFiles)
	})
}

// StartRestoreTest implements operations.Executor.
func (s *Source) StartRestoreTest(_ context.Context, actor string) (runs.Run, error) {
	run := runs.Run{Kind: runs.KindRestoreTest, Target: runs.TargetBackups, Actor: actor}
	return s.start(run, func(id string, step func(string, ...any)) string {
		started := time.Now()
		s.mu.Lock()
		snapshot := s.maintenance.snapshots[0].ID
		s.mu.Unlock()
		step("Restoring snapshot %.8s with 2.1 GiB to a temporary directory", snapshot)
		for _, percent := range []int{26, 64, 100} {
			step("%d%% done", percent)
		}
		step("Verified the content of %d files", testedFiles)
		step("Deleted the restored files")
		s.mu.Lock()
		defer s.mu.Unlock()
		s.maintenance.test = telemetry.RestoreTestResult{
			AgentRunID: id, FinishedAt: time.Now().UTC(), Status: telemetry.OutcomeSucceeded, SnapshotID: snapshot,
			VerifiedFileCount: testedFiles, DurationMS: time.Since(started).Milliseconds(),
		}
		return fmt.Sprintf("Restored and verified %d files of snapshot %.8s", testedFiles, snapshot)
	})
}

// StartUpdate implements operations.Executor.
func (s *Source) StartUpdate(_ context.Context, actor string) (runs.Run, error) {
	run := runs.Run{Kind: runs.KindHostUpdates, Target: runs.TargetHost, Actor: actor}
	return s.start(run, func(_ string, step func(string, ...any)) string {
		s.mu.Lock()
		pending := s.maintenance.updates
		s.mu.Unlock()
		step("Downloading the package lists")
		step("Installing updates")
		step("%d upgraded, 0 newly installed, 0 to remove and 0 not upgraded.", len(pending))
		for _, update := range pending {
			step("Setting up %s (%s) ...", update.Package, update.CandidateVersion)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.maintenance.updates, s.maintenance.checkedAt = nil, time.Now().UTC()
		if len(pending) == 0 {
			return "All packages are up to date; a reboot is required"
		}
		return "Updated " + runs.Count(len(pending), "package", "packages") + "; a reboot is required"
	})
}
