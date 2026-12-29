package telemetry

import (
	"context"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

func outcome(succeeded bool) string {
	if succeeded {
		return OutcomeSucceeded
	}
	return OutcomeFailed
}

func countsFrom(counts *nodekeepv1.SeverityCounts) SeverityCounts {
	return SeverityCounts{
		Critical: int(counts.GetCritical()), High: int(counts.GetHigh()), Medium: int(counts.GetMedium()), Low: int(counts.GetLow()), Unknown: int(counts.GetUnknown()),
	}
}

// findingScope returns what a target belongs to. An older agent does not say,
// and knows no targets but images.
func findingScope(scope nodekeepv1.VulnerabilityScope) string {
	return enumNameOr(scope, "VULNERABILITY_SCOPE_", FindingApp)
}

func scanFrom(message *nodekeepv1.SecurityScan) *SecurityScan {
	if message == nil {
		return nil
	}
	scan := &SecurityScan{
		AgentRunID:        message.GetRunId(),
		FinishedAt:        message.GetFinishTime().AsTime(),
		TargetCount:       int(message.GetTargetCount()),
		FailedTargetCount: int(message.GetFailedTargetCount()),
		Counts:            countsFrom(message.GetCounts()),
		Vulnerabilities:   make([]Vulnerability, 0, len(message.GetVulnerabilities())),
		Images:            make([]ScannedImage, 0, len(message.GetImages())),
		WaivedCount:       int(message.GetWaivedCount()),
		Partial:           message.GetPartial(),
	}
	for _, item := range message.GetVulnerabilities() {
		finding := Vulnerability{
			ID: item.GetId(), Package: item.GetPackage(), InstalledVersion: item.GetInstalledVersion(), FixedVersion: item.GetFixedVersion(),
			Severity: enumName(item.GetSeverity(), "VULNERABILITY_SEVERITY_"), Target: item.GetTarget(), Title: item.GetTitle(),
			ContainerNames: list(item.GetContainerNames()), StackName: item.GetStackName(), Scope: findingScope(item.GetScope()), Waived: item.GetWaived(),
		}
		if waiver := item.GetWaiver(); waiver != nil {
			finding.Waiver = &FindingWaiver{Reason: waiver.GetReason(), ExpiresAt: optionalTime(waiver.GetExpireTime()), Expired: waiver.GetExpired()}
		}
		scan.Vulnerabilities = append(scan.Vulnerabilities, finding)
	}
	for _, item := range message.GetImages() {
		scan.Images = append(scan.Images, ScannedImage{
			Image: item.GetImage(), LastScannedAt: optionalTime(item.GetScanTime()), ContainerNames: list(item.GetContainerNames()), StackName: item.GetStackName(),
			Scope: findingScope(item.GetScope()), Counts: countsFrom(item.GetCounts()), Failed: item.GetFailed(),
		})
	}
	return scan
}

// Posture implements MaintenanceSource.
func (s *AgentSource) Posture(ctx context.Context) (Posture, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetSecurityPosture(ctx, connect.NewRequest(&nodekeepv1.GetSecurityPostureRequest{}))
	if err != nil {
		return Posture{}, translate(err)
	}
	certificate := resp.Msg.GetCertificate()
	posture := Posture{
		Scanner:  ToolStatus{Status: enumNameOr(resp.Msg.GetScannerState(), "TOOL_STATE_", ToolDegraded), Message: resp.Msg.GetScannerMessage()},
		LastScan: scanFrom(resp.Msg.GetLastScan()),
		Certificate: Certificate{
			Status:   enumNameOr(certificate.GetState(), "CERTIFICATE_STATE_", CertificateUnavailable),
			Subject:  certificate.GetSubject(),
			DNSNames: list(certificate.GetDnsNames()),
			Issuer:   certificate.GetIssuer(),
			Message:  certificate.GetMessage(),
		},
		Waivers:        make([]Waiver, 0, len(resp.Msg.GetWaivers())),
		WaiversMessage: resp.Msg.GetWaiversMessage(),
		ObservedAt:     resp.Msg.GetObserveTime().AsTime(),
	}
	for _, item := range resp.Msg.GetWaivers() {
		posture.Waivers = append(posture.Waivers, Waiver{
			CVEID: item.GetCveId(), Image: item.GetImage(), Stack: item.GetStack(), Reason: item.GetReason(),
			ExpiresAt: optionalTime(item.GetExpireTime()), Expired: item.GetExpired(), MatchCount: int(item.GetMatchCount()),
		})
	}
	if expires := optionalTime(certificate.GetExpireTime()); expires != nil {
		days := int(certificate.GetDaysRemaining())
		posture.Certificate.ExpiresAt, posture.Certificate.DaysRemaining = expires, &days
	}
	return posture, nil
}

// Backups implements MaintenanceSource.
func (s *AgentSource) Backups(ctx context.Context) (Backups, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetBackupStatus(ctx, connect.NewRequest(&nodekeepv1.GetBackupStatusRequest{}))
	if err != nil {
		return Backups{}, translate(err)
	}
	backups := Backups{
		Status:        enumNameOr(resp.Msg.GetState(), "BACKUP_STATE_", BackupsDegraded),
		Message:       resp.Msg.GetMessage(),
		Repository:    resp.Msg.GetRepository(),
		Paths:         list(resp.Msg.GetPaths()),
		SnapshotCount: int(resp.Msg.GetSnapshotCount()),
		Snapshots:     make([]Snapshot, 0, len(resp.Msg.GetSnapshots())),
		Schedule:      BackupSchedule{Backup: resp.Msg.GetBackupSchedule(), RestoreTest: resp.Msg.GetRestoreTestSchedule()},
		ObservedAt:    optionalTime(resp.Msg.GetObserveTime()),
	}
	for _, item := range resp.Msg.GetSnapshots() {
		backups.Snapshots = append(backups.Snapshots, Snapshot{
			ID: item.GetId(), CreatedAt: item.GetCreateTime().AsTime(), Hostname: item.GetHostname(), Tags: list(item.GetTags()), Paths: list(item.GetPaths()), SizeBytes: item.SizeBytes,
		})
	}
	if last := resp.Msg.GetLastBackup(); last != nil {
		backups.LastBackup = &BackupResult{
			AgentRunID: last.GetRunId(), FinishedAt: last.GetFinishTime().AsTime(), Status: outcome(last.GetSucceeded()), SnapshotID: last.GetSnapshotId(), Message: last.GetMessage(),
		}
	}
	if last := resp.Msg.GetLastRestoreTest(); last != nil {
		backups.LastRestoreTest = &RestoreTestResult{
			AgentRunID: last.GetRunId(), FinishedAt: last.GetFinishTime().AsTime(), Status: outcome(last.GetSucceeded()), SnapshotID: last.GetSnapshotId(),
			VerifiedFileCount: int(last.GetVerifiedFileCount()), DurationMS: last.GetDuration().AsDuration().Milliseconds(), Message: last.GetMessage(),
		}
	}
	return backups, nil
}

// Updates implements MaintenanceSource.
func (s *AgentSource) Updates(ctx context.Context) (Updates, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetUpdatesStatus(ctx, connect.NewRequest(&nodekeepv1.GetUpdatesStatusRequest{}))
	if err != nil {
		return Updates{}, translate(err)
	}
	updates := Updates{
		ToolStatus:     ToolStatus{Status: enumNameOr(resp.Msg.GetState(), "TOOL_STATE_", ToolDegraded), Message: resp.Msg.GetMessage()},
		HeldBackCount:  int(resp.Msg.GetHeldBackCount()),
		RebootRequired: resp.Msg.GetRebootRequired(),
		LastCheckedAt:  optionalTime(resp.Msg.GetCheckTime()),
		Schedule:       UpdateSchedule{Updates: resp.Msg.GetUpdateSchedule(), Reboot: resp.Msg.GetRebootSchedule()},
	}
	pending := make([]PackageUpdate, 0, len(resp.Msg.GetUpdates()))
	for _, item := range resp.Msg.GetUpdates() {
		pending = append(pending, PackageUpdate{
			Package: item.GetPackage(), CurrentVersion: item.GetCurrentVersion(), CandidateVersion: item.GetCandidateVersion(), Security: item.GetSecurity(), Origin: item.GetOrigin(),
		})
	}
	updates.SetUpdates(pending)
	return updates, nil
}

// StartScan implements operations.Executor.
func (s *AgentSource) StartScan(ctx context.Context, filter ScanFilter, actor string) (runs.Run, error) {
	resp, err := s.client.RunSecurityScan(ctx, connect.NewRequest(&nodekeepv1.RunSecurityScanRequest{
		Initiator: actor, Image: filter.Image, Container: filter.Container, Stack: filter.Stack,
	}))
	if err != nil {
		return runs.Run{}, translateAs(err, ErrNoTarget)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// StartBackup implements operations.Executor.
func (s *AgentSource) StartBackup(ctx context.Context, actor string) (runs.Run, error) {
	resp, err := s.client.RunBackup(ctx, connect.NewRequest(&nodekeepv1.RunBackupRequest{Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// StartRestoreTest implements operations.Executor.
func (s *AgentSource) StartRestoreTest(ctx context.Context, actor string) (runs.Run, error) {
	resp, err := s.client.RunRestoreTest(ctx, connect.NewRequest(&nodekeepv1.RunRestoreTestRequest{Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// StartUpdate implements operations.Executor.
func (s *AgentSource) StartUpdate(ctx context.Context, actor string) (runs.Run, error) {
	resp, err := s.client.ApplyHostUpdates(ctx, connect.NewRequest(&nodekeepv1.ApplyHostUpdatesRequest{Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// Baseline implements MaintenanceSource.
func (s *AgentSource) Baseline(ctx context.Context) (Baseline, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetBaselineStatus(ctx, connect.NewRequest(&nodekeepv1.GetBaselineStatusRequest{}))
	if err != nil {
		return Baseline{}, translate(err)
	}
	baseline := Baseline{
		Playbook: resp.Msg.GetPlaybook(),
		Runner:   ToolStatus{Status: enumNameOr(resp.Msg.GetState(), "TOOL_STATE_", ToolDegraded), Message: resp.Msg.GetMessage()},
	}
	controls := make([]BaselineControl, 0, len(resp.Msg.GetControls()))
	for _, item := range resp.Msg.GetControls() {
		controls = append(controls, BaselineControl{
			ID: item.GetId(), Name: item.GetName(), Category: item.GetCategory(),
			Status: enumNameOr(item.GetState(), "BASELINE_CONTROL_STATE_", BaselineUnknown), Summary: item.GetSummary(),
		})
	}
	baseline.SetControls(controls)
	if last := resp.Msg.GetLastResult(); last != nil {
		finished := last.GetFinishTime().AsTime()
		baseline.LastCheckedAt = &finished
		baseline.LastResult = &BaselineResult{
			AgentRunID: last.GetRunId(), FinishedAt: finished, Applied: last.GetKind() == nodekeepv1.RunKind_RUN_KIND_BASELINE_APPLY,
			Status: outcome(last.GetSucceeded()), Message: last.GetMessage(),
		}
	}
	return baseline, nil
}

// StartBaselineCheck implements operations.Executor.
func (s *AgentSource) StartBaselineCheck(ctx context.Context, actor string) (runs.Run, error) {
	resp, err := s.client.RunBaselineCheck(ctx, connect.NewRequest(&nodekeepv1.RunBaselineCheckRequest{Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// StartBaselineApply implements operations.Executor.
func (s *AgentSource) StartBaselineApply(ctx context.Context, actor string) (runs.Run, error) {
	resp, err := s.client.ApplyBaseline(ctx, connect.NewRequest(&nodekeepv1.ApplyBaselineRequest{Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}
