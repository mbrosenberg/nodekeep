package agent

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

var errNoBackups = connect.NewError(connect.CodeFailedPrecondition, errors.New("backups are not set up on this host"))

// start validates the initiator of a request and begins a run. The other errors
// of begin tell what is missing on this host, and are safe to return.
func start(initiator string, begin func(actor string) (runs.Run, error)) (*nodekeepv1.Run, error) {
	if err := checkInitiator(initiator); err != nil {
		return nil, err
	}
	run, err := begin(initiator)
	if errors.Is(err, runs.ErrBusy) {
		return nil, connect.NewError(connect.CodeAborted, err)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return started(run), nil
}

// timestamp returns nil if the time is not known.
func timestamp(at time.Time) *timestamppb.Timestamp {
	if at.IsZero() {
		return nil
	}
	return timestamppb.New(at)
}

var toolStates = map[posture.ToolState]nodekeepv1.ToolState{
	posture.Ready:       nodekeepv1.ToolState_TOOL_STATE_READY,
	posture.Unavailable: nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE,
	posture.Degraded:    nodekeepv1.ToolState_TOOL_STATE_DEGRADED,
}

var severities = map[posture.Severity]nodekeepv1.VulnerabilitySeverity{
	posture.Low:      nodekeepv1.VulnerabilitySeverity_VULNERABILITY_SEVERITY_LOW,
	posture.Medium:   nodekeepv1.VulnerabilitySeverity_VULNERABILITY_SEVERITY_MEDIUM,
	posture.High:     nodekeepv1.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH,
	posture.Critical: nodekeepv1.VulnerabilitySeverity_VULNERABILITY_SEVERITY_CRITICAL,
}

var certificateStates = map[posture.CertificateState]nodekeepv1.CertificateState{
	posture.CertificateNotConfigured: nodekeepv1.CertificateState_CERTIFICATE_STATE_NOT_CONFIGURED,
	posture.CertificateValid:         nodekeepv1.CertificateState_CERTIFICATE_STATE_VALID,
	posture.CertificateExpiring:      nodekeepv1.CertificateState_CERTIFICATE_STATE_EXPIRING,
	posture.CertificateExpired:       nodekeepv1.CertificateState_CERTIFICATE_STATE_EXPIRED,
	posture.CertificateUnavailable:   nodekeepv1.CertificateState_CERTIFICATE_STATE_UNAVAILABLE,
}

func scanToProto(scan *posture.Scan) *nodekeepv1.SecurityScan {
	if scan == nil {
		return nil
	}
	message := &nodekeepv1.SecurityScan{
		RunId:      scan.Run,
		FinishTime: timestamppb.New(scan.FinishedAt),
		Counts: &nodekeepv1.SeverityCounts{
			Critical: uint32(scan.Counts[posture.Critical]), High: uint32(scan.Counts[posture.High]), Medium: uint32(scan.Counts[posture.Medium]),
			Low: uint32(scan.Counts[posture.Low]), Unknown: uint32(scan.Counts[posture.Unknown]),
		},
		TargetCount:       uint32(scan.Images),
		FailedTargetCount: uint32(scan.Failed),
	}
	for _, item := range scan.Vulnerabilities {
		message.Vulnerabilities = append(message.Vulnerabilities, &nodekeepv1.Vulnerability{
			Id: item.ID, Package: item.Package, InstalledVersion: item.Installed, FixedVersion: item.Fixed,
			Severity: severities[item.Severity], Target: item.Image, Title: item.Title,
		})
	}
	return message
}

func (s *service) GetSecurityPosture(context.Context, *connect.Request[nodekeepv1.GetSecurityPostureRequest]) (*connect.Response[nodekeepv1.GetSecurityPostureResponse], error) {
	now := time.Now()
	scanner, certificate := s.Scanner.Status(), posture.ReadCertificate(s.CertificateFile, now)
	return connect.NewResponse(&nodekeepv1.GetSecurityPostureResponse{
		ScannerState:   toolStates[scanner.State],
		ScannerMessage: runs.Sentence(scanner.Problem),
		LastScan:       scanToProto(scanner.Last),
		Certificate: &nodekeepv1.Certificate{
			State:         certificateStates[certificate.State],
			Subject:       certificate.Subject,
			DnsNames:      certificate.DNSNames,
			Issuer:        certificate.Issuer,
			ExpireTime:    timestamp(certificate.ExpiresAt),
			DaysRemaining: int32(certificate.Days),
			Message:       runs.Sentence(certificate.Problem),
		},
		ObserveTime: timestamppb.New(now),
	}), nil
}

func (s *service) RunSecurityScan(_ context.Context, req *connect.Request[nodekeepv1.RunSecurityScanRequest]) (*connect.Response[nodekeepv1.RunSecurityScanResponse], error) {
	run, err := start(req.Msg.GetInitiator(), s.Scanner.Start)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.RunSecurityScanResponse{Run: run}), nil
}

var backupStates = map[backup.State]nodekeepv1.BackupState{
	backup.Healthy:     nodekeepv1.BackupState_BACKUP_STATE_HEALTHY,
	backup.Degraded:    nodekeepv1.BackupState_BACKUP_STATE_DEGRADED,
	backup.Unavailable: nodekeepv1.BackupState_BACKUP_STATE_UNAVAILABLE,
}

func (s *service) GetBackupStatus(ctx context.Context, _ *connect.Request[nodekeepv1.GetBackupStatusRequest]) (*connect.Response[nodekeepv1.GetBackupStatusResponse], error) {
	if s.Backups == nil {
		return connect.NewResponse(&nodekeepv1.GetBackupStatusResponse{State: nodekeepv1.BackupState_BACKUP_STATE_NOT_CONFIGURED}), nil
	}
	status := s.Backups.Status(ctx)
	// Log changes only, because this RPC is polled.
	if failing := status.State == backup.Unavailable; s.backupsFailing.Swap(failing) != failing {
		slog.Warn("availability of the backup repository changed", "available", !failing, "reason", status.Problem)
	}
	response := &nodekeepv1.GetBackupStatusResponse{
		State:               backupStates[status.State],
		Message:             runs.Sentence(status.Problem),
		Repository:          status.Repository,
		Paths:               status.Paths,
		SnapshotCount:       uint32(status.Count),
		BackupSchedule:      status.Schedule,
		RestoreTestSchedule: status.TestSchedule,
		ObserveTime:         timestamp(status.ListedAt),
	}
	for _, snapshot := range status.Snapshots {
		response.Snapshots = append(response.Snapshots, &nodekeepv1.BackupSnapshot{
			Id: snapshot.ID, CreateTime: timestamppb.New(snapshot.CreatedAt), Hostname: snapshot.Hostname, Tags: snapshot.Tags, Paths: snapshot.Paths, SizeBytes: snapshot.Size,
		})
	}
	if last := status.LastBackup; last != nil {
		response.LastBackup = &nodekeepv1.BackupResult{
			RunId: last.Run, FinishTime: timestamppb.New(last.FinishedAt), Succeeded: last.Problem == "", SnapshotId: last.Snapshot, Message: runs.Sentence(last.Problem),
		}
	}
	if last := status.LastTest; last != nil {
		response.LastRestoreTest = &nodekeepv1.RestoreTestResult{
			RunId: last.Run, FinishTime: timestamppb.New(last.FinishedAt), Succeeded: last.Problem == "", SnapshotId: last.Snapshot,
			VerifiedFileCount: uint64(last.Files), Duration: durationpb.New(last.Duration), Message: runs.Sentence(last.Problem),
		}
	}
	return connect.NewResponse(response), nil
}

func (s *service) RunBackup(_ context.Context, req *connect.Request[nodekeepv1.RunBackupRequest]) (*connect.Response[nodekeepv1.RunBackupResponse], error) {
	if s.Backups == nil {
		return nil, errNoBackups
	}
	run, err := start(req.Msg.GetInitiator(), s.Backups.Backup)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.RunBackupResponse{Run: run}), nil
}

func (s *service) RunRestoreTest(_ context.Context, req *connect.Request[nodekeepv1.RunRestoreTestRequest]) (*connect.Response[nodekeepv1.RunRestoreTestResponse], error) {
	if s.Backups == nil {
		return nil, errNoBackups
	}
	run, err := start(req.Msg.GetInitiator(), s.Backups.Test)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.RunRestoreTestResponse{Run: run}), nil
}

func (s *service) GetUpdatesStatus(ctx context.Context, _ *connect.Request[nodekeepv1.GetUpdatesStatusRequest]) (*connect.Response[nodekeepv1.GetUpdatesStatusResponse], error) {
	status := s.Updates.Status(ctx)
	if failing := status.State != posture.Ready; s.updatesFailing.Swap(failing) != failing {
		slog.Warn("availability of host updates changed", "available", !failing, "reason", status.Problem)
	}
	response := &nodekeepv1.GetUpdatesStatusResponse{
		State:          toolStates[status.State],
		Message:        runs.Sentence(status.Problem),
		HeldBackCount:  uint32(status.HeldBack),
		RebootRequired: status.RebootRequired,
		CheckTime:      timestamp(status.CheckedAt),
		UpdateSchedule: status.Schedule,
		RebootSchedule: status.RebootSchedule,
	}
	for _, update := range status.Updates {
		response.Updates = append(response.Updates, &nodekeepv1.PackageUpdate{
			Package: update.Package, CurrentVersion: update.Current, CandidateVersion: update.Candidate, Security: update.Security, Origin: update.Origin,
		})
	}
	return connect.NewResponse(response), nil
}

func (s *service) ApplyHostUpdates(_ context.Context, req *connect.Request[nodekeepv1.ApplyHostUpdatesRequest]) (*connect.Response[nodekeepv1.ApplyHostUpdatesResponse], error) {
	run, err := start(req.Msg.GetInitiator(), s.Updates.Apply)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.ApplyHostUpdatesResponse{Run: run}), nil
}
