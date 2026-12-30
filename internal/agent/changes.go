package agent

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/identity"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	defaultHistory = 50
	maxHistory     = 200

	// streamInterval bounds how often a stream says what is new in a run.
	streamInterval = 100 * time.Millisecond
)

func (s *service) PlanChange(ctx context.Context, req *connect.Request[nodekeepv1.PlanChangeRequest]) (*connect.Response[nodekeepv1.PlanChangeResponse], error) {
	plan, err := s.Changes.Plan(ctx, callerFrom(ctx).User, req.Msg.GetChange())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.PlanChangeResponse{Plan: plan}), nil
}

func (s *service) GetPlan(ctx context.Context, req *connect.Request[nodekeepv1.GetPlanRequest]) (*connect.Response[nodekeepv1.GetPlanResponse], error) {
	plan, err := s.Changes.Waiting(callerFrom(ctx).User, req.Msg.GetPlanId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.GetPlanResponse{Plan: plan}), nil
}

func (s *service) ApplyPlan(ctx context.Context, req *connect.Request[nodekeepv1.ApplyPlanRequest]) (*connect.Response[nodekeepv1.ApplyPlanResponse], error) {
	who := callerFrom(ctx)
	run, err := s.Changes.Apply(ctx, who.User, req.Msg.GetPlanId(), func(nonce string, made time.Time) error {
		if who.session == "" { // root on the host
			return nil
		}
		user, err := s.Identity.Confirm(ctx, req.Msg.GetIdToken(), nonce, made)
		if err != nil {
			return err
		}
		// The groups may have changed since the user signed in.
		if user.Subject != who.Subject || !user.In(platform.AdminGroup) {
			return errors.Join(identity.ErrDenied, errors.New("someone else has confirmed the plan"))
		}
		return nil
	})
	if errors.Is(err, identity.ErrDenied) {
		record := store.AuditRecord{Actor: who.Actor(), Action: "plan.confirm", Target: "Confirm a change", Outcome: store.OutcomeDenied, Detail: err.Error()}
		if err := s.Store.AppendLimitedAudit(ctx, who.Subject, record); err != nil {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	if who.run != nil {
		who.run.Adopt(run.ID)
	}
	return connect.NewResponse(&nodekeepv1.ApplyPlanResponse{Run: runToProto(run)}), nil
}

func (s *service) CancelRun(_ context.Context, req *connect.Request[nodekeepv1.CancelRunRequest]) (*connect.Response[nodekeepv1.CancelRunResponse], error) {
	if err := s.Changes.Cancel(req.Msg.GetRunId()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.CancelRunResponse{}), nil
}

func (s *service) KeepRun(_ context.Context, req *connect.Request[nodekeepv1.KeepRunRequest]) (*connect.Response[nodekeepv1.KeepRunResponse], error) {
	if err := s.Changes.Keep(req.Msg.GetRunId()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.KeepRunResponse{}), nil
}

func (s *service) GetRunResult(ctx context.Context, req *connect.Request[nodekeepv1.GetRunResultRequest]) (*connect.Response[nodekeepv1.GetRunResultResponse], error) {
	who := callerFrom(ctx)
	result, err := s.Changes.Result(who.User, req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	if who.run != nil {
		who.run.Conceal(result.Value)
	}
	return connect.NewResponse(&nodekeepv1.GetRunResultResponse{Label: result.Label, Value: result.Value, Hint: result.Hint, Link: result.Link, File: result.File}), nil
}

func (s *service) StreamRun(ctx context.Context, req *connect.Request[nodekeepv1.StreamRunRequest], stream *connect.ServerStream[nodekeepv1.StreamRunResponse]) error {
	id, sent := req.Msg.GetRunId(), 0
	for {
		// The channel comes first: what changes after this line wakes the loop again.
		var changed <-chan struct{}
		running := s.Changes.Running(id)
		if running != nil {
			changed = running.Changed()
		}
		run, err := s.Store.Run(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return change.ErrNoRun
		}
		if err != nil {
			return err
		}
		lines, err := s.Store.Lines(ctx, id, sent)
		if err != nil {
			return err
		}
		sent += len(lines)
		response := &nodekeepv1.StreamRunResponse{Run: runToProto(run)}
		response.Run.Terminal = s.terminals.has(id)
		if running != nil {
			if trial := running.Question(); trial != nil {
				response.Run.Trial = &nodekeepv1.Trial{Question: trial.Text, EndTime: timestamppb.New(trial.Until)}
			}
		}
		for _, line := range lines {
			response.Lines = append(response.Lines, &nodekeepv1.RunLogLine{Time: timestamppb.New(line.Time), Level: levels[line.Level], Text: line.Text})
		}
		if err := stream.Send(response); err != nil {
			return err
		}
		if running == nil {
			return nil
		}
		running.Watched()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
		// Programs write many lines at once. One message for all of them is enough.
		time.Sleep(streamInterval)
	}
}

func (s *service) WatchEvents(ctx context.Context, _ *connect.Request[nodekeepv1.WatchEventsRequest], stream *connect.ServerStream[nodekeepv1.WatchEventsResponse]) error {
	listener := s.Events.Listen()
	defer listener.Close()
	// Proxies close connections that stay silent.
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		if err := stream.Send(&nodekeepv1.WatchEventsResponse{Topics: listener.Take()}); err != nil {
			return err
		}
		select {
		case <-listener.Changed:
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *service) ListHistory(ctx context.Context, req *connect.Request[nodekeepv1.ListHistoryRequest]) (*connect.Response[nodekeepv1.ListHistoryResponse], error) {
	size := int(req.Msg.GetPageSize())
	if size == 0 {
		size = defaultHistory
	}
	if size > maxHistory {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("page_size is too large"))
	}
	var before int64
	if token := req.Msg.GetPageToken(); token != "" {
		var err error
		if before, err = strconv.ParseInt(token, 10, 64); err != nil || before <= 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid page_token"))
		}
	}
	entries, err := s.Store.History(ctx, before, size+1, req.Msg.GetQuery())
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListHistoryResponse{}
	if len(entries) > size {
		entries = entries[:size]
		response.NextPageToken = strconv.FormatInt(entries[size-1].Sequence, 10)
	}
	var ids []string
	for _, entry := range entries {
		if entry.RunID != "" {
			ids = append(ids, entry.RunID)
		}
	}
	runs, err := s.Store.Runs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		item := &nodekeepv1.HistoryEntry{
			Time: timestamppb.New(entry.OccurredAt), Actor: entry.Actor, Title: entry.Target, Detail: entry.Detail,
			Denied: entry.Outcome == store.OutcomeDenied,
		}
		if run, ok := runs[entry.RunID]; ok {
			item.Run = runToProto(run)
		}
		response.Entries = append(response.Entries, item)
	}
	if check, ok := s.Store.LastAuditCheck(); ok && check.Err != nil {
		response.IntegrityProblem = check.Err.Error()
	}
	return connect.NewResponse(response), nil
}

var levels = map[string]nodekeepv1.LogLevel{
	store.LevelInfo:    nodekeepv1.LogLevel_LOG_LEVEL_INFO,
	store.LevelWarning: nodekeepv1.LogLevel_LOG_LEVEL_WARNING,
	store.LevelError:   nodekeepv1.LogLevel_LOG_LEVEL_ERROR,
}

var runStatuses = map[string]nodekeepv1.RunStatus{
	store.RunRunning:   nodekeepv1.RunStatus_RUN_STATUS_RUNNING,
	store.RunSucceeded: nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED,
	store.RunFailed:    nodekeepv1.RunStatus_RUN_STATUS_FAILED,
	store.RunCanceled:  nodekeepv1.RunStatus_RUN_STATUS_CANCELED,
}

var stepStatuses = map[string]nodekeepv1.StepStatus{
	store.StepPending: nodekeepv1.StepStatus_STEP_STATUS_PENDING,
	store.StepRunning: nodekeepv1.StepStatus_STEP_STATUS_RUNNING,
	store.StepDone:    nodekeepv1.StepStatus_STEP_STATUS_DONE,
	store.StepFailed:  nodekeepv1.StepStatus_STEP_STATUS_FAILED,
	store.StepUndone:  nodekeepv1.StepStatus_STEP_STATUS_UNDONE,
}

func runToProto(run store.Run) *nodekeepv1.Run {
	result := &nodekeepv1.Run{
		Id: run.ID, Title: run.Title, Actor: run.Actor, Status: runStatuses[run.Status], StartTime: timestamppb.New(run.StartedAt),
		Summary: run.Summary, CanUndo: change.CanUndo(run), UndoneByRunId: run.UndoneBy,
	}
	if run.FinishedAt != nil {
		result.EndTime = timestamppb.New(*run.FinishedAt)
	}
	for step := range slices.Values(run.Steps) {
		result.Steps = append(result.Steps, &nodekeepv1.RunStep{Title: step.Title, Status: stepStatuses[step.Status]})
	}
	return result
}
