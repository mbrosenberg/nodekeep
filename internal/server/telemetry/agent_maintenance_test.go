package telemetry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/baseline"
	"github.com/mbrosenberg/nodekeep/internal/agent/baseline/baselinetest"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const snapshotID = "5f0c1e7a93bd42861f7e0c5da9b8347216ecf05d8a4b39c7721d60e8fb1a9c34"

type imageEngine struct{ posture.Engine }

func (imageEngine) List(context.Context) ([]docker.Container, error) {
	return []docker.Container{{ID: testID, Name: "photos-web", Image: "demo/photos:2.4.1", Stack: "photos"}}, nil
}

// maintainedHost runs an agent on a host whose programs are scripts.
func maintainedHost(t *testing.T) *AgentSource {
	t.Helper()
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	faketool.Install(t, "trivy", `echo '{"SchemaVersion": 2, "Results": [{"Vulnerabilities": [{"VulnerabilityID": "CVE-2099-0001", "PkgName": "libimage", "InstalledVersion": "2.4.0-r1", "FixedVersion": "2.4.0-r3", "Severity": "HIGH", "Title": "Out-of-bounds read"}]}]}'`)
	faketool.Install(t, "apt-get", `echo "1 upgraded, 0 newly installed, 0 to remove and 2 not upgraded."
if [ "$1" = "-s" ]; then echo "Inst openssl [3.5.4-1] (3.5.4-2 Debian-Security:13/stable-security [arm64])"; fi`)
	faketool.Install(t, "restic", `case "$*" in
*snapshots*) echo '[{"id": "`+snapshotID+`", "time": "2026-01-02T03:00:00Z", "hostname": "`+hostname+`", "tags": ["nodekeep"], "paths": ["/srv/stacks"]}]' ;;
*backup*) echo '{"message_type": "summary", "snapshot_id": "`+snapshotID+`"}' ;;
*stats*) echo '{"total_size": 1, "total_file_count": 1}' ;;
*restore*) while [ "$1" != "--target" ]; do shift; done; echo a > "$2/a" ;;
esac`)
	directory, tracker := t.TempDir(), runs.NewTracker()
	password := filepath.Join(directory, "password")
	if err := os.WriteFile(password, []byte("correct-horse"), 0o600); err != nil {
		t.Fatal(err)
	}
	backups, err := backup.New(backup.Config{
		Repository: "rest:https://alex:hunter2@backup.example.net/node", PasswordFile: password, Paths: []string{"/srv/stacks"}, TestDir: directory, Schedule: "Daily at 03:00",
	}, tracker)
	if err != nil {
		t.Fatal(err)
	}
	return serve(t, agent.Options{
		Runs: tracker, Backups: backups,
		Scanner: posture.NewScanner(posture.ScannerConfig{}, imageEngine{}, tracker), Updates: posture.NewUpdater(posture.UpdaterConfig{Schedule: "Sundays at 05:00"}, tracker),
		Baseline: baselinetest.New(t, tracker),
	})
}

// complete waits until a run has succeeded.
func complete(t *testing.T, source *AgentSource, run runs.Run, err error) runs.Run {
	t.Helper()
	if run = ended(t, source, run, err); run.Status != runs.StatusSucceeded || run.Actor != "alex" {
		t.Errorf("run = %+v", run)
	}
	return run
}

func TestPostureOfAgent(t *testing.T) {
	source := maintainedHost(t)
	posture, err := source.Posture(t.Context())
	if err != nil || posture.LastScan != nil || posture.Scanner != (ToolStatus{Status: ToolReady}) || posture.Certificate.Status != CertificateNotConfigured ||
		posture.Certificate.DNSNames == nil || posture.Certificate.ExpiresAt != nil || posture.Certificate.DaysRemaining != nil || posture.ObservedAt.IsZero() {
		t.Errorf("Posture() before the first scan = %+v, %v", posture, err)
	}
	started, err := source.StartScan(t.Context(), ScanFilter{}, "alex")
	run := complete(t, source, started, err)
	posture, err = source.Posture(t.Context())
	if err != nil || posture.LastScan == nil {
		t.Fatalf("Posture() = %+v, %v", posture, err)
	}
	want := []Vulnerability{{
		ID: "CVE-2099-0001", Package: "libimage", InstalledVersion: "2.4.0-r1", FixedVersion: "2.4.0-r3", Severity: SeverityHigh, Target: "demo/photos:2.4.1", Title: "Out-of-bounds read",
		ContainerNames: []string{"photos-web"}, StackName: "photos", Scope: FindingApp,
	}}
	scan := posture.LastScan
	if scan.AgentRunID != run.ID || scan.Counts != (SeverityCounts{High: 1}) || scan.TargetCount != 1 || scan.FinishedAt.IsZero() || !reflect.DeepEqual(scan.Vulnerabilities, want) || scan.Partial {
		t.Errorf("scan = %+v", scan)
	}
	wantImages := []ScannedImage{{
		Image: "demo/photos:2.4.1", LastScannedAt: scan.Images[0].LastScannedAt, ContainerNames: []string{"photos-web"}, StackName: "photos", Scope: FindingApp, Counts: SeverityCounts{High: 1},
	}}
	if !reflect.DeepEqual(scan.Images, wantImages) || scan.Images[0].LastScannedAt == nil || posture.Waivers == nil || len(posture.Waivers) != 0 {
		t.Errorf("images = %+v with waivers %+v, want %+v", scan.Images, posture.Waivers, wantImages)
	}
}

// TestScopedScanOfAgent scans the image of one container on an agent that knows
// nothing else, which the server must be able to tell.
func TestScopedScanOfAgent(t *testing.T) {
	source := maintainedHost(t)
	for name, filter := range map[string]ScanFilter{
		"unknown container": {Container: "notes-web"},
		"unknown stack":     {Stack: "notes"},
		"other image":       {Image: "demo/notes:3.1.0", Container: "photos-web"},
	} {
		if _, err := source.StartScan(t.Context(), filter, "alex"); !errors.Is(err, ErrNoTarget) {
			t.Errorf("scan of an %s = %v, want ErrNoTarget", name, err)
		}
	}
	for name, filter := range map[string]ScanFilter{
		"option":         {Image: "--config=/etc/passwd"},
		"path":           {Image: "demo/../photos"},
		"shell":          {Container: "photos-web; reboot"},
		"stack in a way": {Stack: "../photos"},
	} {
		if _, err := source.StartScan(t.Context(), filter, "alex"); !errors.Is(err, ErrInvalid) {
			t.Errorf("scan with an %s = %v, want ErrInvalid", name, err)
		}
	}
	started, err := source.StartScan(t.Context(), ScanFilter{Container: "photos-web", Stack: "photos"}, "alex")
	run := complete(t, source, started, err)
	posture, err := source.Posture(t.Context())
	if err != nil || posture.LastScan == nil || posture.LastScan.AgentRunID != run.ID || !posture.LastScan.Partial || len(posture.LastScan.Images) != 1 {
		t.Fatalf("Posture() after a scan of one container = %+v, %v; want a partial scan", posture.LastScan, err)
	}
	started, err = source.StartScan(t.Context(), ScanFilter{}, "alex")
	complete(t, source, started, err)
	posture, err = source.Posture(t.Context())
	if err != nil || posture.LastScan.Partial {
		t.Errorf("Posture() after a scan of everything = %+v, %v; want a complete scan", posture.LastScan, err)
	}
	// JSON would show a nil list as null, where the contract promises a list.
	if found := nilSlices(reflect.ValueOf(posture), "Posture"); len(found) > 0 {
		t.Errorf("nil lists %q", found)
	}
}

func TestBackupsOfAgent(t *testing.T) {
	source := maintainedHost(t)
	started, err := source.StartBackup(t.Context(), "alex")
	backup := complete(t, source, started, err)
	started, err = source.StartRestoreTest(t.Context(), "alex")
	test := complete(t, source, started, err)

	backups, err := source.Backups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if backups.Status != BackupsHealthy || backups.Message != "" || backups.Repository != "rest:https://backup.example.net/node" || backups.SnapshotCount != 1 || backups.ObservedAt == nil ||
		!slices.Equal(backups.Paths, []string{"/srv/stacks"}) || backups.Schedule != (BackupSchedule{Backup: "Daily at 03:00"}) {
		t.Errorf("Backups() = %+v", backups)
	}
	if want := (Snapshot{ID: snapshotID, CreatedAt: backups.Snapshots[0].CreatedAt, Hostname: backups.Snapshots[0].Hostname, Tags: []string{"nodekeep"}, Paths: []string{"/srv/stacks"}}); !reflect.DeepEqual(backups.Snapshots[0], want) {
		t.Errorf("snapshot = %+v, want %+v", backups.Snapshots[0], want)
	}
	if last := backups.LastBackup; last == nil || last.AgentRunID != backup.ID || last.Status != OutcomeSucceeded || last.SnapshotID != snapshotID {
		t.Errorf("last backup = %+v", last)
	}
	if last := backups.LastRestoreTest; last == nil || last.AgentRunID != test.ID || last.Status != OutcomeSucceeded || last.VerifiedFileCount != 1 {
		t.Errorf("last restore test = %+v", last)
	}
}

func TestUpdatesOfAgent(t *testing.T) {
	source := maintainedHost(t)
	updates, err := source.Updates(t.Context())
	want := []PackageUpdate{{Package: "openssl", CurrentVersion: "3.5.4-1", CandidateVersion: "3.5.4-2", Security: true, Origin: "Debian-Security:13/stable-security"}}
	if err != nil || updates.Status != ToolReady || !slices.Equal(updates.Updates, want) || updates.TotalCount != 1 || updates.SecurityCount != 1 || updates.HeldBackCount != 2 ||
		updates.LastCheckedAt == nil || updates.Schedule.Updates != "Sundays at 05:00" {
		t.Errorf("Updates() = %+v, %v", updates, err)
	}
	started, err := source.StartUpdate(t.Context(), "alex")
	if run := complete(t, source, started, err); !strings.HasPrefix(run.Summary, "Updated 1 package") {
		t.Errorf("run = %+v", run)
	}
}

func TestBaselineOfAgent(t *testing.T) {
	source := maintainedHost(t)
	baseline, err := source.Baseline(t.Context())
	if err != nil || baseline.Playbook != "site.yml" || baseline.Status != BaselineUnknown || baseline.Runner != (ToolStatus{Status: ToolReady}) || baseline.LastCheckedAt != nil || len(baseline.Controls) != 2 {
		t.Errorf("Baseline() before the first check = %+v, %v", baseline, err)
	}
	for _, tt := range []struct {
		start   func(context.Context, string) (runs.Run, error)
		applied bool
		status  string
	}{{source.StartBaselineCheck, false, BaselineDrifted}, {source.StartBaselineApply, true, BaselinePass}} {
		started, err := tt.start(t.Context(), "alex")
		run := complete(t, source, started, err)
		baseline, err := source.Baseline(t.Context())
		if err != nil || baseline.Status != tt.status || baseline.Controls[1].Status != tt.status || baseline.Controls[0].Status != BaselinePass || baseline.LastCheckedAt == nil {
			t.Fatalf("Baseline() = %+v, %v", baseline, err)
		}
		if last := baseline.LastResult; last == nil || last.AgentRunID != run.ID || last.Applied != tt.applied || last.Status != OutcomeSucceeded {
			t.Errorf("last result = %+v", last)
		}
	}
}

func TestMaintenanceIsNotSetUp(t *testing.T) {
	faketool.Hide(t)
	tracker := runs.NewTracker()
	source := serve(t, agent.Options{
		Runs: tracker, Scanner: posture.NewScanner(posture.ScannerConfig{}, imageEngine{}, tracker), Updates: posture.NewUpdater(posture.UpdaterConfig{}, tracker),
		Baseline: baseline.New(baseline.Config{}, tracker),
	})
	if posture, err := source.Posture(t.Context()); err != nil || posture.Scanner != (ToolStatus{ToolUnavailable, "Trivy is not installed on this host."}) {
		t.Errorf("Posture() = %+v, %v", posture, err)
	}
	if backups, err := source.Backups(t.Context()); err != nil || backups.Status != BackupsNotConfigured || backups.Snapshots == nil || backups.Paths == nil || backups.ObservedAt != nil {
		t.Errorf("Backups() = %+v, %v", backups, err)
	}
	if updates, err := source.Updates(t.Context()); err != nil || updates.Status != ToolUnavailable || updates.Updates == nil || updates.LastCheckedAt != nil {
		t.Errorf("Updates() = %+v, %v", updates, err)
	}
	if state, err := source.Baseline(t.Context()); err != nil || state.Status != BaselineUnknown || state.Playbook != "" || state.Controls == nil || state.LastResult != nil ||
		state.Runner != (ToolStatus{ToolUnavailable, "No baseline is set up on this host."}) {
		t.Errorf("Baseline() = %+v, %v", state, err)
	}
	for name, start := range map[string]func() (runs.Run, error){
		"No baseline is set up on this host.":  func() (runs.Run, error) { return source.StartBaselineCheck(t.Context(), "alex") },
		"Trivy is not installed on this host.": func() (runs.Run, error) { return source.StartScan(t.Context(), ScanFilter{}, "alex") },
		"Backups are not set up on this host.": func() (runs.Run, error) { return source.StartBackup(t.Context(), "alex") },
		"This host has no apt-get.":            func() (runs.Run, error) { return source.StartUpdate(t.Context(), "alex") },
	} {
		var conflict *ConflictError
		if _, err := start(); !errors.As(err, &conflict) || conflict.Reason != name {
			t.Errorf("error = %v, want %q", err, name)
		}
	}
}
