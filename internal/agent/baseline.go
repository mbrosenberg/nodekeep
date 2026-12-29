package agent

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/baseline"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

var controlStates = map[baseline.State]nodekeepv1.BaselineControlState{
	baseline.Pass:    nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_PASS,
	baseline.Drifted: nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_DRIFTED,
	baseline.Failed:  nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_FAILED,
}

func (s *service) GetBaselineStatus(context.Context, *connect.Request[nodekeepv1.GetBaselineStatusRequest]) (*connect.Response[nodekeepv1.GetBaselineStatusResponse], error) {
	status := s.Baseline.Status()
	// Log changes only, because this RPC is polled.
	if failing := status.State != posture.Ready; s.baselineFailing.Swap(failing) != failing {
		slog.Warn("availability of the host baseline changed", "available", !failing, "reason", status.Problem)
	}
	response := &nodekeepv1.GetBaselineStatusResponse{
		State:    toolStates[status.State],
		Message:  runs.Sentence(status.Problem),
		Playbook: status.Playbook,
	}
	for _, control := range status.Controls {
		response.Controls = append(response.Controls, &nodekeepv1.BaselineControl{
			Id: control.ID, Name: control.Name, Category: control.Category, State: controlStates[control.State], Summary: control.Summary,
		})
	}
	if last := status.Last; last != nil {
		response.LastResult = &nodekeepv1.BaselineResult{
			RunId: last.Run, Kind: runKinds[last.Kind], FinishTime: timestamppb.New(last.FinishedAt), Succeeded: last.Problem == "", Message: runs.Sentence(last.Problem),
		}
	}
	return connect.NewResponse(response), nil
}

func (s *service) RunBaselineCheck(_ context.Context, req *connect.Request[nodekeepv1.RunBaselineCheckRequest]) (*connect.Response[nodekeepv1.RunBaselineCheckResponse], error) {
	run, err := start(req.Msg.GetInitiator(), s.Baseline.Check)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.RunBaselineCheckResponse{Run: run}), nil
}

func (s *service) ApplyBaseline(_ context.Context, req *connect.Request[nodekeepv1.ApplyBaselineRequest]) (*connect.Response[nodekeepv1.ApplyBaselineResponse], error) {
	run, err := start(req.Msg.GetInitiator(), s.Baseline.Apply)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.ApplyBaselineResponse{Run: run}), nil
}
