package agent

import (
	"testing"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func TestBaseline(t *testing.T) {
	client, _ := serveAgent(t, ownUser(), fakeEngine{})
	status := func() *nodekeepv1.GetBaselineStatusResponse {
		t.Helper()
		response, err := client.GetBaselineStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetBaselineStatusRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	if message := status(); message.GetState() != nodekeepv1.ToolState_TOOL_STATE_READY || message.GetPlaybook() != "site.yml" || message.GetLastResult() != nil || len(message.GetControls()) != 2 ||
		message.GetControls()[0].GetState() != nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_UNSPECIFIED {
		t.Errorf("status before the first check = %v", message)
	}

	check, err := client.RunBaselineCheck(t.Context(), connect.NewRequest(&nodekeepv1.RunBaselineCheckRequest{Initiator: "alex@example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	run, log := waitForRun(t, client, check.Msg.GetRun().GetId())
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetKind() != nodekeepv1.RunKind_RUN_KIND_BASELINE_CHECK || run.GetTarget() != "host" || run.GetInitiator() != "alex@example.com" {
		t.Errorf("run = %v\n%v", run, log)
	}
	message := status()
	if last := message.GetLastResult(); last.GetRunId() != run.GetId() || last.GetKind() != run.GetKind() || !last.GetSucceeded() || last.GetFinishTime() == nil {
		t.Errorf("last result = %v", last)
	}
	if control := message.GetControls()[1]; control.GetId() != "docker-log-rotation" || control.GetName() == "" || control.GetCategory() != "Containers" || control.GetSummary() == "" ||
		control.GetState() != nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_DRIFTED {
		t.Errorf("control = %v", control)
	}

	apply, err := client.ApplyBaseline(t.Context(), connect.NewRequest(&nodekeepv1.ApplyBaselineRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if run, log := waitForRun(t, client, apply.Msg.GetRun().GetId()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetKind() != nodekeepv1.RunKind_RUN_KIND_BASELINE_APPLY {
		t.Errorf("run = %v\n%v", run, log)
	}
	if control := status().GetControls()[1]; control.GetState() != nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_PASS {
		t.Errorf("control after the apply = %v", control)
	}
}
