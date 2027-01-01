package agent

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	defaultHistory = 50
	maxHistory     = 200

	// streamInterval bounds how often a stream says what is new in a run.
	streamInterval = 100 * time.Millisecond
)

func (s *service) PlanChange(ctx context.Context, req *connect.Request[nodekeepv1.PlanChangeRequest]) (*connect.Response[nodekeepv1.PlanChangeResponse], error) {
	var plan *nodekeepv1.Plan
	var err error
	if user := callerFrom(ctx).User; req.Msg.GetRetryRunId() != "" {
		plan, err = s.Changes.PlanAgain(ctx, user, req.Msg.GetRetryRunId())
	} else {
		plan, err = s.Changes.Plan(ctx, user, req.Msg.GetChange())
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.PlanChangeResponse{Plan: plan}), nil
}

func (s *service) ApplyPlan(ctx context.Context, req *connect.Request[nodekeepv1.ApplyPlanRequest]) (*connect.Response[nodekeepv1.ApplyPlanResponse], error) {
	who := callerFrom(ctx)
	run, err := s.Changes.Apply(ctx, who.User, req.Msg.GetPlanId(), who.run)
	if err != nil {
		return nil, err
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
	result, err := s.Changes.Result(callerFrom(ctx).User, req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.GetRunResultResponse{Label: result.Label, Value: result.Value, Hint: result.Hint, Link: result.Link, File: result.File, Version: result.Version}), nil
}

func (s *service) StreamRun(ctx context.Context, req *connect.Request[nodekeepv1.StreamRunRequest], stream *connect.ServerStream[nodekeepv1.StreamRunResponse]) error {
	id, sent := req.Msg.GetRunId(), 0
	explained := false
	for {
		// The channel comes first: what changes after this line wakes the loop again.
		var changed <-chan struct{}
		running := s.Changes.Running(id)
		if running != nil {
			changed = running.Changed()
		}
		run, err := s.Changes.Run(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return change.ErrNoRun
		}
		if err != nil {
			return err
		}
		if running != nil && run.Status != store.RunRunning {
			// It has its result, but still keeps others from the same thing.
			select {
			case <-changed:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		lines, err := s.Store.Lines(ctx, id, sent)
		if err != nil {
			return err
		}
		sent += len(lines)
		response := &nodekeepv1.StreamRunResponse{Run: s.liveRun(ctx, run, running)}
		_, missing := s.Changes.Result(callerFrom(ctx).User, id)
		response.Run.HasResult = missing == nil
		if _, err := store.Fact[recorded](ctx, s.Store, factRecorded, id); err == nil {
			response.Run.Recorded = true
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		response.Lines = linesToProto(lines)
		if !explained && (running == nil || running.Explained()) {
			crashes, err := s.Store.Crashes(ctx, id)
			if err != nil {
				return err
			}
			explained, response.Crashes = true, crashesToProto(crashes)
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
	runs, who := &activity{service: s}, callerFrom(ctx)
	for {
		// The topics come first: what changes after this line wakes the loop again.
		topics := listener.Take()
		news, err := runs.next(ctx)
		if err != nil {
			return err
		}
		if err := stream.Send(&nodekeepv1.WatchEventsResponse{Topics: topics, Runs: news}); err != nil {
			return err
		}
		select {
		case <-listener.Changed:
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
		// Much changes at the same moment, such as the end of a run and the data that it is about.
		if err := wait.For(ctx, streamInterval); err != nil {
			return err
		}
		// A page can be open for longer than its session lasts, and must not see more then.
		if who.session != "" {
			if err := s.stillAdmin(ctx, who); err != nil {
				return err
			}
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
	var about *store.Subject
	if subject := req.Msg.GetSubject(); subject != nil {
		thing := change.Subject(subject.GetKind(), subject.GetName())
		about = &thing
	}
	entries, err := s.Store.History(ctx, before, size+1, req.Msg.GetQuery(), about)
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
			item.Run.CanRetry, item.Run.KeptUntil = s.Changes.CanRetry(run.ID), s.keptUntil(ctx, run)
		}
		response.Entries = append(response.Entries, item)
	}
	if _, problem := s.Store.LastAuditCheck(); problem != nil {
		response.IntegrityProblem = problem.Error()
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
		Summary: run.Summary, CanUndo: change.CanUndo(run), UndoneByRunId: run.UndoneBy, ParentRunId: run.Parent,
		Subjects: subjectsToProto(run.About), Change: run.Kind, Job: run.Job, Differences: differencesToProto(run.Differences),
	}
	if run.FinishedAt != nil {
		result.EndTime = timestamppb.New(*run.FinishedAt)
	}
	for step := range slices.Values(run.Steps) {
		item := &nodekeepv1.RunStep{Title: step.Title, Status: stepStatuses[step.Status], GoesBack: step.GoesBack, Result: step.Result}
		if step.Took > 0 {
			item.Took = durationpb.New(step.Took)
		}
		if !step.Started.IsZero() {
			item.StartTime = timestamppb.New(step.Started)
		}
		result.Steps = append(result.Steps, item)
	}
	return result
}

func linesToProto(lines []store.Line) []*nodekeepv1.RunLogLine {
	var list []*nodekeepv1.RunLogLine
	for _, line := range lines {
		item := &nodekeepv1.RunLogLine{Level: levels[line.Level], Text: line.Text}
		if !line.Time.IsZero() {
			item.Time = timestamppb.New(line.Time)
		}
		list = append(list, item)
	}
	return list
}

func crashesToProto(crashes []store.Crash) []*nodekeepv1.CrashReport {
	var list []*nodekeepv1.CrashReport
	for _, crash := range crashes {
		list = append(list, &nodekeepv1.CrashReport{
			Container: crash.Container, Workload: crash.Workload, Reason: crash.Reason, Hint: crash.Hint, MissingVariable: crash.Missing, Lines: linesToProto(crash.Lines),
		})
	}
	return list
}
