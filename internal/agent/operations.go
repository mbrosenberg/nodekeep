package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// maxInitiatorBytes bounds the name of the user that the server passes on.
	maxInitiatorBytes = 512
	// restartTimeout bounds the restart of a container, which includes the time
	// that its configuration gives it to stop.
	restartTimeout = 10 * time.Minute
)

var errNoRepository = connect.NewError(connect.CodeFailedPrecondition, errors.New("no configuration repository is set up on this host"))

// gitopsError maps an error of the gitops package to one that is safe to return.
func gitopsError(ctx context.Context, err error) error {
	var blocked *gitops.BlockedError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, gitops.ErrInvalidName):
		return connect.NewError(connect.CodeInvalidArgument, gitops.ErrInvalidName)
	case errors.Is(err, gitops.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, gitops.ErrNotFound)
	case errors.Is(err, runs.ErrBusy):
		return connect.NewError(connect.CodeAborted, runs.ErrBusy)
	case errors.As(err, &blocked):
		return connect.NewError(connect.CodeFailedPrecondition, blocked)
	case errors.Is(err, docker.ErrUnavailable):
		slog.Warn("cannot compare a stack", "error", err)
		return connect.NewError(connect.CodeUnavailable, docker.ErrUnavailable)
	}
	slog.Error("cannot read the configuration repository", "error", err)
	// GetGitConfigStatus explains the reason.
	return connect.NewError(connect.CodeFailedPrecondition, errors.New("the configuration repository cannot be read"))
}

// checkInitiator validates the name of a user. It ends up in logs only, where it
// must not be able to pass for something else.
func checkInitiator(name string) error {
	if len(name) > maxInitiatorBytes || !utf8.ValidString(name) || strings.ContainsFunc(name, runs.Unprintable) {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid initiator"))
	}
	return nil
}

// checkRevision validates the commit that a request expects, if it names one.
func checkRevision(expected string) error {
	if expected != "" && !gitops.ValidRevision(expected) {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("expected_revision is not a full commit hash"))
	}
	return nil
}

// rootFile reads one of the files at the root of the configuration repository
// with parse. found is false if there is no such file, or no repository, and
// problem explains in a sentence why a file that is there cannot be used.
// failing remembers that the file could not be read, so that the reason is
// logged once, and not for each of the requests that ask again and again.
func rootFile[T any](ctx context.Context, engine *gitops.Engine, name string, failing *atomic.Bool, parse func([]byte) (T, error)) (value T, revision string, found bool, problem string) {
	if engine == nil {
		return value, "", false, ""
	}
	content, revision, found, err := engine.RootFile(ctx, name)
	if err != nil {
		// GetGitConfigStatus explains the state of the repository. The text of this
		// error may name paths of the host.
		if ctx.Err() == nil && !failing.Swap(true) {
			slog.Warn("cannot read a file of the configuration repository", "file", name, "error", err)
		}
		return value, "", true, "The file " + name + " of the configuration repository cannot be read."
	}
	failing.Store(false)
	if !found {
		return value, "", false, ""
	}
	parsed, err := parse(content)
	if err != nil {
		return value, revision, true, runs.Sentence("The file " + name + " cannot be used: " + err.Error())
	}
	return parsed, revision, true, ""
}

// started logs a run together with its initiator, whom the audit trail of the
// agent does not know.
func started(run runs.Run) *nodekeepv1.Run {
	slog.Info("run started", "run", run.ID, "kind", run.Kind, "target", run.Target, "initiator", run.Actor, "commit", run.CommitSHA)
	return runToProto(run)
}

var syncStates = map[gitops.SyncState]nodekeepv1.GitSyncState{
	gitops.SyncNever:   nodekeepv1.GitSyncState_GIT_SYNC_STATE_NOT_SYNCED,
	gitops.SyncRunning: nodekeepv1.GitSyncState_GIT_SYNC_STATE_SYNCING,
	gitops.SyncDone:    nodekeepv1.GitSyncState_GIT_SYNC_STATE_SYNCED,
	gitops.SyncDirty:   nodekeepv1.GitSyncState_GIT_SYNC_STATE_DIRTY,
	gitops.SyncFailed:  nodekeepv1.GitSyncState_GIT_SYNC_STATE_FAILED,
}

func (s *service) GetGitConfigStatus(ctx context.Context, _ *connect.Request[nodekeepv1.GetGitConfigStatusRequest]) (*connect.Response[nodekeepv1.GetGitConfigStatusResponse], error) {
	response := &nodekeepv1.GetGitConfigStatusResponse{SyncState: nodekeepv1.GitSyncState_GIT_SYNC_STATE_NOT_CONFIGURED, ObserveTime: timestamppb.Now()}
	if s.GitOps == nil {
		return connect.NewResponse(response), nil
	}
	status, err := s.GitOps.Status(ctx)
	if err != nil {
		return nil, gitopsError(ctx, err)
	}
	response.Repository, response.Branch = status.Repository, status.Branch
	response.SyncState, response.Message = syncStates[status.State], status.Message
	if head := status.Head; head != nil {
		response.Head = &nodekeepv1.GitCommit{Sha: head.SHA, Subject: head.Subject, Author: head.Author, CommitTime: timestamppb.New(head.Time)}
	}
	response.SyncTime = timestamp(status.SyncedAt)
	response.StackCount = uint32(status.Stacks)
	if status.Drifted != nil {
		count := uint32(*status.Drifted)
		response.DriftCount = &count
	}
	return connect.NewResponse(response), nil
}

func (s *service) SyncGitConfig(ctx context.Context, req *connect.Request[nodekeepv1.SyncGitConfigRequest]) (*connect.Response[nodekeepv1.SyncGitConfigResponse], error) {
	if err := checkInitiator(req.Msg.GetInitiator()); err != nil {
		return nil, err
	}
	if s.GitOps == nil {
		return nil, errNoRepository
	}
	run, err := s.GitOps.Sync(req.Msg.GetInitiator())
	if err != nil {
		return nil, gitopsError(ctx, err)
	}
	return connect.NewResponse(&nodekeepv1.SyncGitConfigResponse{Run: started(run)}), nil
}

var drifts = map[gitops.Drift]nodekeepv1.StackDrift{
	gitops.DriftInSync:  nodekeepv1.StackDrift_STACK_DRIFT_IN_SYNC,
	gitops.DriftDrifted: nodekeepv1.StackDrift_STACK_DRIFT_DRIFTED,
	gitops.DriftMissing: nodekeepv1.StackDrift_STACK_DRIFT_MISSING,
	gitops.DriftFailed:  nodekeepv1.StackDrift_STACK_DRIFT_FAILED,
}

func stackToProto(stack gitops.Stack) *nodekeepv1.Stack {
	return &nodekeepv1.Stack{
		Name:              stack.Name,
		Path:              stack.Path,
		Drift:             drifts[stack.Drift],
		Message:           stack.Message,
		Services:          stack.Services,
		Images:            stack.Images,
		ChangeCount:       uint32(stack.Changes),
		RunningContainers: uint32(stack.Running),
		TotalContainers:   uint32(stack.Total),
		Scope:             stackScopes[stack.Class.Scope],
		Role:              stackRoles[stack.Class.Role],
	}
}

func (s *service) ListStacks(ctx context.Context, _ *connect.Request[nodekeepv1.ListStacksRequest]) (*connect.Response[nodekeepv1.ListStacksResponse], error) {
	response := &nodekeepv1.ListStacksResponse{ObserveTime: timestamppb.Now()}
	if s.GitOps == nil {
		return connect.NewResponse(response), nil
	}
	list, err := s.GitOps.Stacks(ctx)
	if err != nil {
		return nil, gitopsError(ctx, err)
	}
	response.DockerAvailable, response.Revision = list.DockerAvailable, list.Revision
	for _, stack := range list.Stacks {
		response.Stacks = append(response.Stacks, stackToProto(stack))
	}
	return connect.NewResponse(response), nil
}

var serviceStates = map[gitops.ServiceState]nodekeepv1.ServiceState{
	gitops.ServiceInSync:     nodekeepv1.ServiceState_SERVICE_STATE_IN_SYNC,
	gitops.ServiceDrifted:    nodekeepv1.ServiceState_SERVICE_STATE_DRIFTED,
	gitops.ServiceMissing:    nodekeepv1.ServiceState_SERVICE_STATE_MISSING,
	gitops.ServiceUnexpected: nodekeepv1.ServiceState_SERVICE_STATE_UNEXPECTED,
}

var diffFields = map[gitops.Field]nodekeepv1.DiffField{
	gitops.FieldImage:       nodekeepv1.DiffField_DIFF_FIELD_IMAGE,
	gitops.FieldPorts:       nodekeepv1.DiffField_DIFF_FIELD_PORTS,
	gitops.FieldMemoryLimit: nodekeepv1.DiffField_DIFF_FIELD_MEMORY_LIMIT,
	gitops.FieldCPULimit:    nodekeepv1.DiffField_DIFF_FIELD_CPU_LIMIT,
	gitops.FieldEnvKeys:     nodekeepv1.DiffField_DIFF_FIELD_ENV_KEYS,
}

func (s *service) DiffStack(ctx context.Context, req *connect.Request[nodekeepv1.DiffStackRequest]) (*connect.Response[nodekeepv1.DiffStackResponse], error) {
	if s.GitOps == nil {
		return nil, errNoRepository
	}
	diff, err := s.GitOps.Diff(ctx, req.Msg.GetName())
	if err != nil {
		return nil, gitopsError(ctx, err)
	}
	response := &nodekeepv1.DiffStackResponse{Stack: stackToProto(diff.Stack), Revision: diff.Revision, ObserveTime: timestamppb.Now()}
	for _, service := range diff.Services {
		item := &nodekeepv1.ServiceDiff{Service: service.Service, State: serviceStates[service.State]}
		for _, field := range service.Fields {
			item.Fields = append(item.Fields, &nodekeepv1.FieldDiff{Field: diffFields[field.Field], Changed: field.Changed, Desired: field.Desired, Live: field.Live})
		}
		response.Services = append(response.Services, item)
	}
	return connect.NewResponse(response), nil
}

func (s *service) ApplyStack(ctx context.Context, req *connect.Request[nodekeepv1.ApplyStackRequest]) (*connect.Response[nodekeepv1.ApplyStackResponse], error) {
	if err := checkInitiator(req.Msg.GetInitiator()); err != nil {
		return nil, err
	}
	if err := checkRevision(req.Msg.GetExpectedRevision()); err != nil {
		return nil, err
	}
	if s.GitOps == nil {
		return nil, errNoRepository
	}
	run, err := s.GitOps.Apply(ctx, req.Msg.GetName(), req.Msg.GetExpectedRevision(), req.Msg.GetInitiator())
	if err != nil {
		return nil, gitopsError(ctx, err)
	}
	return connect.NewResponse(&nodekeepv1.ApplyStackResponse{Run: started(run)}), nil
}

func (s *service) RestartContainer(ctx context.Context, req *connect.Request[nodekeepv1.RestartContainerRequest]) (*connect.Response[nodekeepv1.RestartContainerResponse], error) {
	if err := checkInitiator(req.Msg.GetInitiator()); err != nil {
		return nil, err
	}
	id := req.Msg.GetContainerId()
	if !docker.ValidID(id) {
		return nil, connect.NewError(connect.CodeInvalidArgument, docker.ErrInvalidID)
	}
	containers, err := s.Engine.List(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		slog.Warn("cannot list containers", "error", err)
		return nil, connect.NewError(connect.CodeUnavailable, docker.ErrUnavailable)
	}
	index := slices.IndexFunc(containers, func(container docker.Container) bool { return strings.HasPrefix(container.ID, id) })
	if index < 0 {
		return nil, connect.NewError(connect.CodeNotFound, docker.ErrNotFound)
	}
	container := containers[index]
	run, err := s.Runs.Start(runs.Run{Kind: runs.KindContainerRestart, Target: container.Name, Actor: req.Msg.GetInitiator()}, restartTimeout,
		func(ctx context.Context, log *runs.Log) (runs.Result, error) {
			log.Info("Restarting %s (%.12s)", container.Name, container.ID)
			if err := s.Engine.Restart(ctx, container.ID); err != nil {
				if ctx.Err() == nil {
					slog.Warn("cannot restart a container", "container", container.Name, "error", err)
				}
				return runs.Result{}, err
			}
			log.Info("The engine has started %s again", container.Name)
			return runs.Result{Summary: fmt.Sprintf("Restarted %s", container.Name)}, nil
		})
	if err != nil {
		return nil, connect.NewError(connect.CodeAborted, err)
	}
	return connect.NewResponse(&nodekeepv1.RestartContainerResponse{Run: started(run)}), nil
}

var runKinds = map[string]nodekeepv1.RunKind{
	runs.KindGitSync:          nodekeepv1.RunKind_RUN_KIND_GIT_SYNC,
	runs.KindStackApply:       nodekeepv1.RunKind_RUN_KIND_STACK_APPLY,
	runs.KindContainerRestart: nodekeepv1.RunKind_RUN_KIND_CONTAINER_RESTART,
	runs.KindSecurityScan:     nodekeepv1.RunKind_RUN_KIND_SECURITY_SCAN,
	runs.KindBackup:           nodekeepv1.RunKind_RUN_KIND_BACKUP,
	runs.KindRestoreTest:      nodekeepv1.RunKind_RUN_KIND_RESTORE_TEST,
	runs.KindHostUpdates:      nodekeepv1.RunKind_RUN_KIND_HOST_UPDATES,
	runs.KindBaselineCheck:    nodekeepv1.RunKind_RUN_KIND_BASELINE_CHECK,
	runs.KindBaselineApply:    nodekeepv1.RunKind_RUN_KIND_BASELINE_APPLY,
	runs.KindFirewallApply:    nodekeepv1.RunKind_RUN_KIND_FIREWALL_APPLY,
	runs.KindImageUpdate:      nodekeepv1.RunKind_RUN_KIND_IMAGE_UPDATE,
	runs.KindSelfUpgrade:      nodekeepv1.RunKind_RUN_KIND_SELF_UPGRADE,
}

var runStatuses = map[string]nodekeepv1.RunStatus{
	runs.StatusRunning:   nodekeepv1.RunStatus_RUN_STATUS_RUNNING,
	runs.StatusSucceeded: nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED,
	runs.StatusFailed:    nodekeepv1.RunStatus_RUN_STATUS_FAILED,
	runs.StatusCanceled:  nodekeepv1.RunStatus_RUN_STATUS_CANCELED,
}

func runToProto(run runs.Run) *nodekeepv1.Run {
	message := &nodekeepv1.Run{
		Id:        run.ID,
		Kind:      runKinds[run.Kind],
		Target:    run.Target,
		Initiator: run.Actor,
		Status:    runStatuses[run.Status],
		StartTime: timestamppb.New(run.StartedAt),
		Summary:   run.Summary,
		Revision:  run.CommitSHA,
	}
	if run.FinishedAt != nil {
		message.FinishTime = timestamppb.New(*run.FinishedAt)
	}
	return message
}

func (s *service) ListRuns(_ context.Context, req *connect.Request[nodekeepv1.ListRunsRequest]) (*connect.Response[nodekeepv1.ListRunsResponse], error) {
	count, err := limit(req.Msg.GetLimit(), defaultRuns, maxRuns)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("limit: %w", err))
	}
	response := &nodekeepv1.ListRunsResponse{}
	for _, run := range s.Runs.List(count) {
		response.Runs = append(response.Runs, runToProto(run))
	}
	return connect.NewResponse(response), nil
}

func (s *service) GetRun(_ context.Context, req *connect.Request[nodekeepv1.GetRunRequest]) (*connect.Response[nodekeepv1.GetRunResponse], error) {
	run, err := s.Runs.Get(req.Msg.GetId())
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	return connect.NewResponse(&nodekeepv1.GetRunResponse{Run: runToProto(run)}), nil
}

var logLevels = map[string]nodekeepv1.RunLogLevel{
	runs.LevelInfo:  nodekeepv1.RunLogLevel_RUN_LOG_LEVEL_INFO,
	runs.LevelWarn:  nodekeepv1.RunLogLevel_RUN_LOG_LEVEL_WARN,
	runs.LevelError: nodekeepv1.RunLogLevel_RUN_LOG_LEVEL_ERROR,
}

func (s *service) GetRunLogs(_ context.Context, req *connect.Request[nodekeepv1.GetRunLogsRequest]) (*connect.Response[nodekeepv1.GetRunLogsResponse], error) {
	lines, err := s.Runs.Logs(req.Msg.GetId(), int(min(req.Msg.GetAfterSequence(), runs.MaxLogLines)))
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	response := &nodekeepv1.GetRunLogsResponse{}
	for _, line := range lines {
		response.Lines = append(response.Lines, &nodekeepv1.RunLogLine{
			Sequence: uint32(line.Sequence), LogTime: timestamppb.New(line.Timestamp), Level: logLevels[line.Level], Message: line.Message,
		})
	}
	return connect.NewResponse(response), nil
}
