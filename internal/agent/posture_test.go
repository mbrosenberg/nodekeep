package agent

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/baseline"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

func TestSecurityScan(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	before, err := client.GetSecurityPosture(t.Context(), connect.NewRequest(&nodekeepv1.GetSecurityPostureRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if before.Msg.GetScannerState() != nodekeepv1.ToolState_TOOL_STATE_READY || before.Msg.GetLastScan() != nil ||
		before.Msg.GetCertificate().GetState() != nodekeepv1.CertificateState_CERTIFICATE_STATE_NOT_CONFIGURED || before.Msg.GetCertificate().GetExpireTime() != nil {
		t.Errorf("posture before the first scan = %v", before.Msg)
	}

	started, err := client.RunSecurityScan(t.Context(), connect.NewRequest(&nodekeepv1.RunSecurityScanRequest{Initiator: "alex@example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	run, _ := waitForRun(t, client, started.Msg.GetRun().GetId())
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetKind() != nodekeepv1.RunKind_RUN_KIND_SECURITY_SCAN || run.GetInitiator() != "alex@example.com" {
		t.Errorf("run = %v", run)
	}
	after, err := client.GetSecurityPosture(t.Context(), connect.NewRequest(&nodekeepv1.GetSecurityPostureRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	scan := after.Msg.GetLastScan()
	if scan.GetRunId() != run.GetId() || scan.GetCounts().GetHigh() != 1 || scan.GetTargetCount() != 1 || len(scan.GetVulnerabilities()) != 1 {
		t.Fatalf("scan = %v", scan)
	}
	if found := scan.GetVulnerabilities()[0]; found.GetId() != "CVE-2099-0001" || found.GetSeverity() != nodekeepv1.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH || found.GetTarget() != "demo/budget:1.4.2" {
		t.Errorf("vulnerability = %v", found)
	}
}

func TestBackups(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	backup, err := client.RunBackup(t.Context(), connect.NewRequest(&nodekeepv1.RunBackupRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	test, err := client.RunRestoreTest(t.Context(), connect.NewRequest(&nodekeepv1.RunRestoreTestRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for id, kind := range map[string]nodekeepv1.RunKind{
		backup.Msg.GetRun().GetId(): nodekeepv1.RunKind_RUN_KIND_BACKUP, test.Msg.GetRun().GetId(): nodekeepv1.RunKind_RUN_KIND_RESTORE_TEST,
	} {
		if run, log := waitForRun(t, client, id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetKind() != kind {
			t.Errorf("run = %v\n%v", run, log)
		}
	}
	status, err := client.GetBackupStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetBackupStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	message := status.Msg
	if message.GetState() != nodekeepv1.BackupState_BACKUP_STATE_HEALTHY || message.GetRepository() != "rest:https://backup.example.net/node" || message.GetSnapshotCount() != 1 ||
		message.GetSnapshots()[0].GetSizeBytes() != 2048 || message.GetBackupSchedule() != "Daily at 03:00" || message.GetRestoreTestSchedule() != "Sundays at 04:00" {
		t.Errorf("status = %v", message)
	}
	if last := message.GetLastBackup(); last.GetRunId() != backup.Msg.GetRun().GetId() || !last.GetSucceeded() {
		t.Errorf("last backup = %v", last)
	}
	if last := message.GetLastRestoreTest(); last.GetRunId() != test.Msg.GetRun().GetId() || !last.GetSucceeded() || last.GetVerifiedFileCount() != 1 {
		t.Errorf("last restore test = %v", last)
	}
	if text := message.String(); strings.Contains(text, "hunter2") || strings.Contains(text, "correct-horse") {
		t.Errorf("the status contains credentials: %s", text)
	}
}

func TestHostUpdates(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	status, err := client.GetUpdatesStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetUpdatesStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if message := status.Msg; message.GetState() != nodekeepv1.ToolState_TOOL_STATE_READY || message.GetHeldBackCount() != 3 || message.GetCheckTime() == nil ||
		len(message.GetUpdates()) != 1 || !message.GetUpdates()[0].GetSecurity() || message.GetUpdateSchedule() != "Sundays at 05:00" || message.GetRebootSchedule() != "Sundays at 05:30" {
		t.Errorf("status = %v", message)
	}
	started, err := client.ApplyHostUpdates(t.Context(), connect.NewRequest(&nodekeepv1.ApplyHostUpdatesRequest{Initiator: "alex@example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	if run, log := waitForRun(t, client, started.Msg.GetRun().GetId()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetKind() != nodekeepv1.RunKind_RUN_KIND_HOST_UPDATES || !strings.HasPrefix(run.GetSummary(), "Updated 2 packages") {
		t.Errorf("run = %v\n%v", run, log)
	}
}

// TestMissingTools checks a host without any of the optional programs.
func TestMissingTools(t *testing.T) {
	faketool.Hide(t)
	tracker := runs.NewTracker()
	client, _ := serveOptions(t, Options{
		Engine: fakeEngine{}, Allowlist: ownUser(), Runs: tracker,
		Scanner: posture.NewScanner(posture.ScannerConfig{}, fakeEngine{}, tracker), Updates: posture.NewUpdater(posture.UpdaterConfig{}, tracker),
		Baseline:        baseline.New(baseline.Config{}, tracker),
		CertificateFile: "/nonexistent/certificate.pem",
	})
	scan, err := client.GetSecurityPosture(t.Context(), connect.NewRequest(&nodekeepv1.GetSecurityPostureRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if message := scan.Msg; message.GetScannerState() != nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE || message.GetScannerMessage() != "Trivy is not installed on this host." ||
		message.GetCertificate().GetState() != nodekeepv1.CertificateState_CERTIFICATE_STATE_UNAVAILABLE || message.GetCertificate().GetMessage() == "" {
		t.Errorf("posture = %v", message)
	}
	backups, err := client.GetBackupStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetBackupStatusRequest{}))
	if err != nil || backups.Msg.GetState() != nodekeepv1.BackupState_BACKUP_STATE_NOT_CONFIGURED {
		t.Errorf("backups = %v, %v", backups, err)
	}
	updates, err := client.GetUpdatesStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetUpdatesStatusRequest{}))
	if err != nil || updates.Msg.GetState() != nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE || updates.Msg.GetCheckTime() != nil {
		t.Errorf("updates = %v, %v", updates, err)
	}
	status, err := client.GetBaselineStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetBaselineStatusRequest{}))
	if err != nil || status.Msg.GetState() != nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE || status.Msg.GetMessage() != "No baseline is set up on this host." || status.Msg.GetPlaybook() != "" {
		t.Errorf("baseline = %v, %v", status, err)
	}

	for _, action := range []string{"posture.scan", "backups.run", "backups.restore_test", "updates.apply", "baseline.check", "baseline.apply"} {
		if err := calls(client)[action](t.Context()); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("%s = %v, want a failed precondition", action, err)
		}
	}
}

func TestInitiatorsAreChecked(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	const invalid = "alex\nroot"
	for name, call := range map[string]func(context.Context) error{
		"scan": func(ctx context.Context) error {
			_, err := client.RunSecurityScan(ctx, connect.NewRequest(&nodekeepv1.RunSecurityScanRequest{Initiator: invalid}))
			return err
		},
		"backup": func(ctx context.Context) error {
			_, err := client.RunBackup(ctx, connect.NewRequest(&nodekeepv1.RunBackupRequest{Initiator: invalid}))
			return err
		},
		"restore test": func(ctx context.Context) error {
			_, err := client.RunRestoreTest(ctx, connect.NewRequest(&nodekeepv1.RunRestoreTestRequest{Initiator: invalid}))
			return err
		},
		"baseline check": func(ctx context.Context) error {
			_, err := client.RunBaselineCheck(ctx, connect.NewRequest(&nodekeepv1.RunBaselineCheckRequest{Initiator: invalid}))
			return err
		},
		"baseline": func(ctx context.Context) error {
			_, err := client.ApplyBaseline(ctx, connect.NewRequest(&nodekeepv1.ApplyBaselineRequest{Initiator: invalid}))
			return err
		},
		"updates": func(ctx context.Context) error {
			_, err := client.ApplyHostUpdates(ctx, connect.NewRequest(&nodekeepv1.ApplyHostUpdatesRequest{Initiator: invalid}))
			return err
		},
	} {
		if err := call(t.Context()); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s = %v, want an invalid argument", name, err)
		}
	}
}
