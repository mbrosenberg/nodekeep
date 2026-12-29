package agent

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/selfupgrade"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// noSelfUpgrade explains an agent that was built into something else than the
// installation that the upgrade script maintains.
const noSelfUpgrade = "This host cannot upgrade Nodekeep by itself."

var selfUpgradeStates = map[selfupgrade.State]nodekeepv1.SelfUpgradeState{
	selfupgrade.StateRunning:   nodekeepv1.SelfUpgradeState_SELF_UPGRADE_STATE_RUNNING,
	selfupgrade.StateSucceeded: nodekeepv1.SelfUpgradeState_SELF_UPGRADE_STATE_SUCCEEDED,
	selfupgrade.StateFailed:    nodekeepv1.SelfUpgradeState_SELF_UPGRADE_STATE_FAILED,
}

func (s *service) GetSelfUpgradeStatus(ctx context.Context, _ *connect.Request[nodekeepv1.GetSelfUpgradeStatusRequest]) (*connect.Response[nodekeepv1.GetSelfUpgradeStatusResponse], error) {
	if s.SelfUpgrade == nil {
		return connect.NewResponse(&nodekeepv1.GetSelfUpgradeStatusResponse{State: nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE, Message: noSelfUpgrade}), nil
	}
	status := s.SelfUpgrade.Status(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetSelfUpgradeStatusResponse{
		State:           nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE,
		Message:         status.Message,
		CurrentVersion:  status.Current,
		LatestVersion:   status.Latest,
		UpdateAvailable: status.UpdateAvailable,
		ReleaseUrl:      status.ReleaseURL,
		ReleaseNotes:    status.ReleaseNotes,
		PublishTime:     timestamp(status.PublishedAt),
		CheckTime:       timestamp(status.CheckedAt),
	}
	if status.Available {
		response.State = nodekeepv1.ToolState_TOOL_STATE_READY
	}
	if last := status.Last; last != nil {
		response.LastUpgrade = &nodekeepv1.SelfUpgrade{
			RunId: last.RunID, State: selfUpgradeStates[last.State], TargetVersion: last.Target, PreviousVersion: last.Previous, Initiator: last.Initiator,
			StartTime: timestamp(last.StartedAt), FinishTime: timestamp(last.FinishedAt), Message: last.Message,
		}
	}
	return connect.NewResponse(response), nil
}

func (s *service) ApplySelfUpgrade(_ context.Context, req *connect.Request[nodekeepv1.ApplySelfUpgradeRequest]) (*connect.Response[nodekeepv1.ApplySelfUpgradeResponse], error) {
	if err := checkInitiator(req.Msg.GetInitiator()); err != nil {
		return nil, err
	}
	if s.SelfUpgrade == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(noSelfUpgrade))
	}
	run, err := s.SelfUpgrade.Start(req.Msg.GetVersion(), req.Msg.GetInitiator())
	switch {
	case err == nil:
	case errors.Is(err, selfupgrade.ErrInvalidVersion):
		return nil, connect.NewError(connect.CodeInvalidArgument, selfupgrade.ErrInvalidVersion)
	case errors.Is(err, runs.ErrBusy):
		return nil, connect.NewError(connect.CodeAborted, runs.ErrBusy)
	case errors.Is(err, selfupgrade.ErrNotNewer):
		return nil, connect.NewError(connect.CodeFailedPrecondition, selfupgrade.ErrNotNewer)
	default:
		// Every other error of Start is about this host, and fit for users: an
		// UnavailableError, or a script that cannot be started.
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&nodekeepv1.ApplySelfUpgradeResponse{Run: started(run)}), nil
}
