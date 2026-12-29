package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

var scannedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func newScan(run string, ids ...string) telemetry.SecurityScan {
	scan := telemetry.SecurityScan{
		AgentRunID: run, FinishedAt: scannedAt, TargetCount: 8, FailedTargetCount: 1,
		Counts: telemetry.SeverityCounts{Critical: 1, High: 2, Medium: 3, Low: 4, Unknown: 5}, Vulnerabilities: []telemetry.Vulnerability{},
		Images: []telemetry.ScannedImage{
			{Image: "demo/photos:2.4.1", LastScannedAt: &scannedAt, ContainerNames: []string{"photos-web", "photos-worker"}, StackName: "photos", Scope: telemetry.FindingApp, Counts: telemetry.SeverityCounts{High: len(ids)}},
			{Image: "demo/traefik:3.8.1", ContainerNames: []string{"traefik"}, StackName: "traefik", Scope: telemetry.FindingPlatform, Failed: true},
			{Image: telemetry.HostTarget, LastScannedAt: &scannedAt, ContainerNames: []string{}, Scope: telemetry.FindingHost},
		},
	}
	for _, id := range ids {
		scan.Vulnerabilities = append(scan.Vulnerabilities, telemetry.Vulnerability{
			ID: id, Package: "libimage", InstalledVersion: "2.4.0-r1", FixedVersion: "2.4.0-r3", Severity: telemetry.SeverityHigh, Target: "demo/photos:2.4.1", Title: "Out-of-bounds read",
			ContainerNames: []string{"photos-web", "photos-worker"}, StackName: "photos", Scope: telemetry.FindingApp,
		})
	}
	return scan
}

func TestScans(t *testing.T) {
	store, _ := open(t)
	if scan, err := store.LastScan(t.Context()); err != nil || scan != nil {
		t.Errorf("LastScan() of an empty database = %+v, %v", scan, err)
	}
	first, second := newScan("run-1", "CVE-2099-0001", "CVE-2099-0002"), newScan("run-2", "CVE-2099-0003")
	for _, scan := range []telemetry.SecurityScan{first, second, first, newScan("run-2")} {
		if err := store.AddScan(t.Context(), scan); err != nil {
			t.Fatal(err)
		}
	}
	// The first result of a run counts, and storing an old one again changes nothing.
	if scan, err := store.LastScan(t.Context()); err != nil || !reflect.DeepEqual(scan, &second) {
		t.Errorf("LastScan() = %+v, %v; want %+v", scan, err, second)
	}
	var findings int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM vulnerabilities`).Scan(&findings); err != nil || findings != 1 {
		t.Errorf("%d vulnerabilities are stored, %v; want only the latest", findings, err)
	}

	clean := newScan("run-3")
	if err := store.AddScan(t.Context(), clean); err != nil {
		t.Fatal(err)
	}
	if scan, err := store.LastScan(t.Context()); err != nil || !reflect.DeepEqual(scan, &clean) {
		t.Errorf("LastScan() without findings = %+v, %v", scan, err)
	}
	var targets int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM scanned_images`).Scan(&targets); err != nil || targets != 3 {
		t.Errorf("%d targets are stored, %v; want only those of the latest scan", targets, err)
	}
	invalid := newScan("run-4", "CVE-2099-0004")
	invalid.Vulnerabilities[0].Severity = "severe"
	if err := store.AddScan(t.Context(), invalid); err == nil {
		t.Error("AddScan() accepts an unknown severity")
	}
	invalid = newScan("run-5")
	invalid.Images[0].Scope = "cluster"
	if err := store.AddScan(t.Context(), invalid); err == nil {
		t.Error("AddScan() accepts an unknown scope")
	}
	if scan, err := store.LastScan(t.Context()); err != nil || scan.AgentRunID != "run-3" {
		t.Errorf("a scan that cannot be stored left %+v, %v", scan, err)
	}
}

// TestUpgradeKeepsScan applies the migration for the targets of a scan to a
// database that has a scan from before.
func TestUpgradeKeepsScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	schema := `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT;`
	for version, name := range []string{"0001_init", "0002_runs_m2", "0003_step_up_m3", "0004_m4_posture_backups_updates", "0005_m5_baseline"} {
		migration, err := migrationFiles.ReadFile("migrations/" + name + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		schema += string(migration) + fmt.Sprintf("INSERT INTO schema_migrations VALUES (%d, 0);", version+1)
	}
	if _, err := db.Exec(schema + `
		INSERT INTO security_scans (id, agent_run_id, finished_at, target_count, failed_target_count, critical, high, medium, low, unknown) VALUES (1, 'run-1', 1000000, 2, 0, 0, 1, 0, 0, 0);
		INSERT INTO vulnerabilities VALUES (1, 0, 'CVE-2099-0001', 'libimage', '2.4.0-r1', '2.4.0-r3', 'high', 'demo/photos:2.4.1', 'Out-of-bounds read');`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Nobody knows the containers of an old finding, or the targets of its scan.
	want := &telemetry.SecurityScan{
		AgentRunID: "run-1", FinishedAt: time.Unix(1, 0).UTC(), TargetCount: 2, Counts: telemetry.SeverityCounts{High: 1},
		Vulnerabilities: []telemetry.Vulnerability{{
			ID: "CVE-2099-0001", Package: "libimage", InstalledVersion: "2.4.0-r1", FixedVersion: "2.4.0-r3", Severity: telemetry.SeverityHigh,
			Target: "demo/photos:2.4.1", Title: "Out-of-bounds read", ContainerNames: []string{}, Scope: telemetry.FindingApp,
		}},
		Images: []telemetry.ScannedImage{},
	}
	if scan, err := store.LastScan(t.Context()); err != nil || !reflect.DeepEqual(scan, want) {
		t.Errorf("LastScan() after the upgrade = %+v, %v; want %+v", scan, err, want)
	}
	if err := store.AddScan(t.Context(), newScan("run-2", "CVE-2099-0002")); err != nil {
		t.Errorf("AddScan() after the upgrade = %v", err)
	}
}

func TestBackupResults(t *testing.T) {
	store, _ := open(t)
	if backup, err := store.LastBackup(t.Context()); err != nil || backup != nil {
		t.Errorf("LastBackup() of an empty database = %+v, %v", backup, err)
	}
	if test, err := store.LastRestoreTest(t.Context()); err != nil || test != nil {
		t.Errorf("LastRestoreTest() of an empty database = %+v, %v", test, err)
	}
	backup := telemetry.BackupResult{AgentRunID: "run-1", FinishedAt: scannedAt, Status: telemetry.OutcomeSucceeded, SnapshotID: "5f0c1e7a"}
	failed := telemetry.BackupResult{AgentRunID: "run-3", FinishedAt: scannedAt.Add(time.Hour), Status: telemetry.OutcomeFailed, Message: "The repository is locked."}
	test := telemetry.RestoreTestResult{AgentRunID: "run-2", FinishedAt: scannedAt, Status: telemetry.OutcomeSucceeded, SnapshotID: "5f0c1e7a", VerifiedFileCount: 1284, DurationMS: 41000}
	for _, result := range []telemetry.BackupResult{backup, failed, backup} {
		if err := store.AddBackup(t.Context(), result); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AddRestoreTest(t.Context(), test); err != nil {
		t.Fatal(err)
	}
	if got, err := store.LastBackup(t.Context()); err != nil || !reflect.DeepEqual(got, &failed) {
		t.Errorf("LastBackup() = %+v, %v; want %+v", got, err, failed)
	}
	if got, err := store.LastRestoreTest(t.Context()); err != nil || !reflect.DeepEqual(got, &test) {
		t.Errorf("LastRestoreTest() = %+v, %v; want %+v", got, err, test)
	}
}

func TestResultsAreBounded(t *testing.T) {
	store, _ := open(t)
	for i := range maxResults + 5 {
		run := fmt.Sprintf("run-%d", i)
		if err := store.AddScan(t.Context(), newScan(run)); err != nil {
			t.Fatal(err)
		}
		if err := store.AddBackup(t.Context(), telemetry.BackupResult{AgentRunID: run, FinishedAt: scannedAt.Add(time.Duration(i)), Status: telemetry.OutcomeSucceeded}); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"security_scans", "backup_results"} {
		var count int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != maxResults {
			t.Errorf("%s has %d rows, %v; want %d", table, count, err, maxResults)
		}
	}
}

func TestUpdateChecks(t *testing.T) {
	store, _ := open(t)
	if check, err := store.LastUpdateCheck(t.Context()); err != nil || check != nil {
		t.Errorf("LastUpdateCheck() of an empty database = %+v, %v", check, err)
	}
	update := func(name string, security bool) telemetry.PackageUpdate {
		return telemetry.PackageUpdate{Package: name, CurrentVersion: "1", CandidateVersion: "2", Security: security, Origin: "Debian-Security:13/stable-security"}
	}
	first := UpdateCheck{CheckedAt: scannedAt, Updates: []telemetry.PackageUpdate{update("openssl", true), update("curl", false)}, HeldBackCount: 1, RebootRequired: true}
	second := UpdateCheck{CheckedAt: scannedAt.Add(time.Hour), Updates: []telemetry.PackageUpdate{}}
	for _, step := range []struct{ save, want UpdateCheck }{{first, first}, {second, second}, {first, second}} {
		if err := store.SaveUpdateCheck(t.Context(), step.save); err != nil {
			t.Fatal(err)
		}
		if got, err := store.LastUpdateCheck(t.Context()); err != nil || !reflect.DeepEqual(got, &step.want) {
			t.Errorf("LastUpdateCheck() = %+v, %v; want %+v", got, err, step.want)
		}
	}
}

// TestReadsAreConsistent checks that nobody sees a scan or a search for updates
// without its entries while a new one replaces it.
func TestReadsAreConsistent(t *testing.T) {
	store, _ := open(t)
	const rounds = 60
	save := func(round int) error {
		check := UpdateCheck{CheckedAt: scannedAt.Add(time.Duration(round) * time.Second), HeldBackCount: round}
		scan := newScan(fmt.Sprintf("run-%d", round))
		scan.TargetCount = round
		// The number of entries tells to which round they belong.
		for range round%7 + 1 {
			check.Updates = append(check.Updates, telemetry.PackageUpdate{Package: "openssl"})
			scan.Vulnerabilities = append(scan.Vulnerabilities, telemetry.Vulnerability{ID: "CVE-2099-0001", Severity: telemetry.SeverityHigh})
		}
		return errors.Join(store.SaveUpdateCheck(t.Context(), check), store.AddScan(t.Context(), scan))
	}
	if err := save(0); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() {
		var err error
		for round := 1; round < rounds && err == nil; round++ {
			err = save(round)
		}
		written <- err
	}()
	for {
		check, err := store.LastUpdateCheck(t.Context())
		if err != nil || len(check.Updates) != check.HeldBackCount%7+1 {
			t.Fatalf("LastUpdateCheck() = %+v, %v; want the updates of the same check", check, err)
		}
		scan, err := store.LastScan(t.Context())
		if err != nil || len(scan.Vulnerabilities) != scan.TargetCount%7+1 {
			t.Fatalf("LastScan() = %+v, %v; want the vulnerabilities of the same scan", scan, err)
		}
		select {
		case err := <-written:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
	}
}
