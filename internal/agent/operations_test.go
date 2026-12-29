package agent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// ownUser permits the user of the test process.
func ownUser() Allowlist { return Allowlist{UIDs: []uint32{uint32(os.Getuid())}} }

// waitForRun polls a run until it ends, and returns it with its log.
func waitForRun(t *testing.T, client nodekeepv1connect.AgentServiceClient, id string) (*nodekeepv1.Run, []*nodekeepv1.RunLogLine) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		resp, err := client.GetRun(t.Context(), connect.NewRequest(&nodekeepv1.GetRunRequest{Id: id}))
		if err != nil {
			t.Fatal(err)
		}
		if run := resp.Msg.GetRun(); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_RUNNING {
			logs, err := client.GetRunLogs(t.Context(), connect.NewRequest(&nodekeepv1.GetRunLogsRequest{Id: id}))
			if err != nil {
				t.Fatal(err)
			}
			return run, logs.Msg.GetLines()
		}
	}
	t.Fatal("the run did not end")
	return nil, nil
}

func TestOperations(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})

	sync, err := client.SyncGitConfig(t.Context(), connect.NewRequest(&nodekeepv1.SyncGitConfigRequest{Initiator: "alex@example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	run, _ := waitForRun(t, client, sync.Msg.GetRun().GetId())
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetKind() != nodekeepv1.RunKind_RUN_KIND_GIT_SYNC || run.GetInitiator() != "alex@example.com" || run.GetFinishTime() == nil {
		t.Errorf("sync = %v", run)
	}

	status, err := client.GetGitConfigStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetGitConfigStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := status.Msg; got.GetSyncState() != nodekeepv1.GitSyncState_GIT_SYNC_STATE_SYNCED || got.GetHead().GetSubject() != "Add Budget" || got.GetHead().GetSha() != run.GetRevision() || got.GetStackCount() != 1 || got.DriftCount == nil {
		t.Errorf("status after the sync = %v", got)
	}

	restart, err := client.RestartContainer(t.Context(), connect.NewRequest(&nodekeepv1.RestartContainerRequest{ContainerId: testID[:12]}))
	if err != nil {
		t.Fatal(err)
	}
	run, lines := waitForRun(t, client, restart.Msg.GetRun().GetId())
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetTarget() != "budget-web" || len(lines) != 2 {
		t.Errorf("restart = %v with %d log lines", run, len(lines))
	}

	list, err := client.ListRuns(t.Context(), connect.NewRequest(&nodekeepv1.ListRunsRequest{Limit: 1}))
	if err != nil || len(list.Msg.GetRuns()) != 1 || list.Msg.GetRuns()[0].GetId() != run.GetId() {
		t.Errorf("ListRuns() = %v, %v; want the restart", list, err)
	}
}

func TestInvalidOperations(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	apply := func(req *nodekeepv1.ApplyStackRequest) error {
		_, err := client.ApplyStack(t.Context(), connect.NewRequest(req))
		return err
	}
	restart := func(req *nodekeepv1.RestartContainerRequest) error {
		_, err := client.RestartContainer(t.Context(), connect.NewRequest(req))
		return err
	}
	for name, tt := range map[string]struct {
		err  error
		want connect.Code
	}{
		"stack name with a path": {apply(&nodekeepv1.ApplyStackRequest{Name: "../budget"}), connect.CodeInvalidArgument},
		"option as stack name":   {apply(&nodekeepv1.ApplyStackRequest{Name: "--file"}), connect.CodeInvalidArgument},
		"unknown stack":          {apply(&nodekeepv1.ApplyStackRequest{Name: "photos"}), connect.CodeNotFound},
		"short revision":         {apply(&nodekeepv1.ApplyStackRequest{Name: "budget", ExpectedRevision: "abc1234"}), connect.CodeInvalidArgument},
		"outdated revision":      {apply(&nodekeepv1.ApplyStackRequest{Name: "budget", ExpectedRevision: strings.Repeat("a", 40)}), connect.CodeFailedPrecondition},
		"forged log line":        {apply(&nodekeepv1.ApplyStackRequest{Name: "budget", Initiator: "alex\nroot"}), connect.CodeInvalidArgument},
		"reversed initiator":     {apply(&nodekeepv1.ApplyStackRequest{Name: "budget", Initiator: "alex\u202eroot"}), connect.CodeInvalidArgument},
		"split initiator":        {apply(&nodekeepv1.ApplyStackRequest{Name: "budget", Initiator: "alex\u2028root"}), connect.CodeInvalidArgument},
		"hidden initiator":       {apply(&nodekeepv1.ApplyStackRequest{Name: "budget", Initiator: "al\u200bex"}), connect.CodeInvalidArgument},
		"long initiator":         {restart(&nodekeepv1.RestartContainerRequest{ContainerId: testID, Initiator: strings.Repeat("a", 600)}), connect.CodeInvalidArgument},
		"container name":         {restart(&nodekeepv1.RestartContainerRequest{ContainerId: "budget-web"}), connect.CodeInvalidArgument},
		"unknown container":      {restart(&nodekeepv1.RestartContainerRequest{ContainerId: "ffffffffffff"}), connect.CodeNotFound},
	} {
		if got := connect.CodeOf(tt.err); got != tt.want {
			t.Errorf("%s: %v, want %v", name, tt.err, tt.want)
		}
	}
	list, err := client.ListRuns(t.Context(), connect.NewRequest(&nodekeepv1.ListRunsRequest{}))
	if err != nil || len(list.Msg.GetRuns()) != 0 {
		t.Errorf("runs after invalid requests = %v, %v; want none", list, err)
	}
}

func TestWithoutRepository(t *testing.T) {
	client, _ := serveOptions(t, Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: runs.NewTracker()})
	status, err := client.GetGitConfigStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetGitConfigStatusRequest{}))
	if err != nil || status.Msg.GetSyncState() != nodekeepv1.GitSyncState_GIT_SYNC_STATE_NOT_CONFIGURED {
		t.Errorf("status = %v, %v; want not configured", status, err)
	}
	if _, err := client.ListStacks(t.Context(), connect.NewRequest(&nodekeepv1.ListStacksRequest{})); err != nil {
		t.Errorf("ListStacks() = %v, want an empty list", err)
	}
	for _, action := range []string{"git.sync", "stacks.diff", "stacks.apply"} {
		if err := calls(client)[action](t.Context()); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("%s = %v, want failed precondition", action, err)
		}
	}
}

func TestOperationsWithoutDocker(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{err: docker.ErrUnavailable})
	for _, action := range []string{"stacks.diff", "containers.restart"} {
		if err := calls(client)[action](t.Context()); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Errorf("%s = %v, want unavailable", action, err)
		}
	}
	list, err := client.ListStacks(t.Context(), connect.NewRequest(&nodekeepv1.ListStacksRequest{}))
	if err != nil || list.Msg.GetDockerAvailable() || len(list.Msg.GetStacks()) != 1 || list.Msg.GetStacks()[0].GetDrift() != nodekeepv1.StackDrift_STACK_DRIFT_UNSPECIFIED {
		t.Errorf("ListStacks() = %v, %v; want a stack with unknown drift", list, err)
	}
}

// slowEngine does not finish a restart until it is told to.
type slowEngine struct {
	fakeEngine
	release chan struct{}
}

func (e slowEngine) Restart(ctx context.Context, _ string) error {
	select {
	case <-e.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestConcurrentRestarts(t *testing.T) {
	engine := slowEngine{release: make(chan struct{})}
	client, _ := serveOptions(t, Options{Engine: engine, Allowlist: ownUser(), Runs: runs.NewTracker()})
	first, err := client.RestartContainer(t.Context(), connect.NewRequest(&nodekeepv1.RestartContainerRequest{ContainerId: testID}))
	if err != nil {
		t.Fatal(err)
	}
	restart := calls(client)["containers.restart"]
	if err := restart(t.Context()); connect.CodeOf(err) != connect.CodeAborted {
		t.Errorf("second restart = %v, want aborted", err)
	}
	close(engine.release)
	waitForRun(t, client, first.Msg.GetRun().GetId())
	if err := restart(t.Context()); err != nil {
		t.Errorf("restart after the first has ended = %v", err)
	}
}
