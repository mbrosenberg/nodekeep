package telemetry

import (
	"context"
	"slices"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// Git implements Source.
func (s *AgentSource) Git(ctx context.Context) (GitStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetGitConfigStatus(ctx, connect.NewRequest(&nodekeepv1.GetGitConfigStatusRequest{}))
	if err != nil {
		return GitStatus{}, translate(err)
	}
	message := resp.Msg
	status := GitStatus{
		Repository: message.GetRepository(),
		Branch:     message.GetBranch(),
		SyncState:  enumName(message.GetSyncState(), "GIT_SYNC_STATE_"),
		Message:    message.GetMessage(),
		StackCount: int(message.GetStackCount()),
		ObservedAt: message.GetObserveTime().AsTime(),
	}
	if status.SyncState == "unknown" {
		status.SyncState = SyncFailed
	}
	if head := message.GetHead(); head != nil {
		status.Commit = &GitCommit{SHA: head.GetSha(), Message: head.GetSubject(), Author: head.GetAuthor(), Timestamp: head.GetCommitTime().AsTime()}
	}
	if message.GetSyncTime() != nil {
		at := message.GetSyncTime().AsTime()
		status.SyncedAt = &at
	}
	if message.DriftCount != nil {
		count := int(message.GetDriftCount())
		status.DriftCount = &count
	}
	return status, nil
}

func stackFrom(message *nodekeepv1.Stack) Stack {
	stack := Stack{
		Name:              message.GetName(),
		Path:              message.GetPath(),
		Message:           message.GetMessage(),
		Services:          list(message.GetServices()),
		Images:            list(message.GetImages()),
		ChangeCount:       int(message.GetChangeCount()),
		RunningContainers: int(message.GetRunningContainers()),
		TotalContainers:   int(message.GetTotalContainers()),
	}
	if drift := enumName(message.GetDrift(), "STACK_DRIFT_"); drift != "unknown" {
		stack.Drift = &drift
	}
	return stack
}

// list returns items, or an empty slice instead of nil, which JSON encodes as
// null.
func list(items []string) []string { return append([]string{}, items...) }

// Stacks implements Source.
func (s *AgentSource) Stacks(ctx context.Context) (StackList, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.ListStacks(ctx, connect.NewRequest(&nodekeepv1.ListStacksRequest{}))
	if err != nil {
		return StackList{}, translate(err)
	}
	result := StackList{
		DockerAvailable: resp.Msg.GetDockerAvailable(),
		CommitSHA:       resp.Msg.GetRevision(),
		Stacks:          make([]Stack, 0, len(resp.Msg.GetStacks())),
		ObservedAt:      resp.Msg.GetObserveTime().AsTime(),
	}
	for _, stack := range resp.Msg.GetStacks() {
		result.Stacks = append(result.Stacks, stackFrom(stack))
	}
	return result, nil
}

// StackDiff implements Source.
func (s *AgentSource) StackDiff(ctx context.Context, name string) (StackDiff, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.DiffStack(ctx, connect.NewRequest(&nodekeepv1.DiffStackRequest{Name: name}))
	if err != nil {
		return StackDiff{}, translateAs(err, ErrNoStack)
	}
	diff := StackDiff{
		Stack:      stackFrom(resp.Msg.GetStack()),
		CommitSHA:  resp.Msg.GetRevision(),
		Services:   make([]ServiceDiff, 0, len(resp.Msg.GetServices())),
		ObservedAt: resp.Msg.GetObserveTime().AsTime(),
	}
	for _, message := range resp.Msg.GetServices() {
		service := ServiceDiff{Service: message.GetService(), State: enumName(message.GetState(), "SERVICE_STATE_"), Fields: []FieldDiff{}}
		for _, field := range message.GetFields() {
			// A newer agent may compare more than this version knows.
			if name := enumName(field.GetField(), "DIFF_FIELD_"); slices.Contains(fields, name) {
				service.Fields = append(service.Fields, FieldDiff{Field: name, Changed: field.GetChanged(), Desired: list(field.GetDesired()), Live: list(field.GetLive())})
			}
		}
		diff.Services = append(diff.Services, service)
	}
	return diff, nil
}

var fields = []string{FieldImage, FieldPorts, FieldMemoryLimit, FieldCPULimit, FieldEnvKeys}

// StartSync implements operations.Executor.
func (s *AgentSource) StartSync(ctx context.Context, actor string) (runs.Run, error) {
	resp, err := s.client.SyncGitConfig(ctx, connect.NewRequest(&nodekeepv1.SyncGitConfigRequest{Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// StartApply implements operations.Executor.
func (s *AgentSource) StartApply(ctx context.Context, stack, commit, actor string) (runs.Run, error) {
	resp, err := s.client.ApplyStack(ctx, connect.NewRequest(&nodekeepv1.ApplyStackRequest{Name: stack, ExpectedRevision: commit, Initiator: actor}))
	if err != nil {
		return runs.Run{}, translateAs(err, ErrNoStack)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// StartRestart implements operations.Executor.
func (s *AgentSource) StartRestart(ctx context.Context, containerID, actor string) (runs.Run, error) {
	resp, err := s.client.RestartContainer(ctx, connect.NewRequest(&nodekeepv1.RestartContainerRequest{ContainerId: containerID, Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// Run implements operations.Executor.
func (s *AgentSource) Run(ctx context.Context, id string) (runs.Run, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetRun(ctx, connect.NewRequest(&nodekeepv1.GetRunRequest{Id: id}))
	if err != nil {
		return runs.Run{}, translateAs(err, runs.ErrNotFound)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// RunLogs implements operations.Executor.
func (s *AgentSource) RunLogs(ctx context.Context, id string, after int) ([]runs.LogLine, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetRunLogs(ctx, connect.NewRequest(&nodekeepv1.GetRunLogsRequest{Id: id, AfterSequence: uint32(after)}))
	if err != nil {
		return nil, translateAs(err, runs.ErrNotFound)
	}
	lines := make([]runs.LogLine, 0, len(resp.Msg.GetLines()))
	for _, message := range resp.Msg.GetLines() {
		line := runs.LogLine{Sequence: int(message.GetSequence()), Timestamp: message.GetLogTime().AsTime(), Level: runs.LevelInfo, Message: message.GetMessage()}
		switch message.GetLevel() {
		case nodekeepv1.RunLogLevel_RUN_LOG_LEVEL_WARN:
			line.Level = runs.LevelWarn
		case nodekeepv1.RunLogLevel_RUN_LOG_LEVEL_ERROR:
			line.Level = runs.LevelError
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// runFrom converts what the server needs to know about a run of the agent.
func runFrom(message *nodekeepv1.Run) runs.Run {
	run := runs.Run{
		ID:        message.GetId(),
		Target:    message.GetTarget(),
		Actor:     message.GetInitiator(),
		Status:    enumName(message.GetStatus(), "RUN_STATUS_"),
		StartedAt: message.GetStartTime().AsTime(),
		Summary:   message.GetSummary(),
		CommitSHA: message.GetRevision(),
	}
	if message.GetFinishTime() != nil {
		at := message.GetFinishTime().AsTime()
		run.FinishedAt = &at
	}
	return run
}
