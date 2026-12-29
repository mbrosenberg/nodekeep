package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
)

// How often the state of a run is requested. The agent audits each request, so a
// long run is polled less often after a while.
const (
	fastPolls    = 20
	fastInterval = 300 * time.Millisecond
	slowInterval = time.Second
)

var controlStates = map[nodekeepv1.BaselineControlState]string{
	nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_PASS:    "pass",
	nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_DRIFTED: "drifted",
	nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_FAILED:  "failed",
}

// baselineCheck compares the host with its playbook. There is no command for an
// apply, because that requires the step-up of the web interface. In an emergency,
// root can run ansible-playbook.
func baselineCheck(args []string, stdout, stderr io.Writer) error {
	flags := newAgentFlags("baseline check", 20*time.Minute, stderr)
	if err := parse(flags.FlagSet, args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *flags.timeout)
	defer cancel()

	client := agentclient.New(*flags.socket)
	started, err := client.RunBaselineCheck(ctx, connect.NewRequest(&nodekeepv1.RunBaselineCheckRequest{Initiator: "nodekeepctl"}))
	if err != nil {
		return fmt.Errorf("start the check: %w", err)
	}
	fmt.Fprintln(stderr, "Comparing the host with its baseline. This changes nothing.")
	run, err := waitForRun(ctx, client, started.Msg.GetRun())
	if err != nil {
		return fmt.Errorf("follow the check: %w", err)
	}
	status, err := client.GetBaselineStatus(ctx, connect.NewRequest(&nodekeepv1.GetBaselineStatusRequest{}))
	if err != nil {
		return fmt.Errorf("read the baseline: %w", err)
	}
	if *flags.json {
		err = writeJSON(stdout, map[string]proto.Message{"run": run, "baseline": status.Msg})
	} else {
		err = printBaseline(stdout, run, status.Msg)
	}
	if err != nil {
		return err
	}
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		return errors.New("the check did not succeed: " + run.GetSummary())
	}
	if _, differing := countControls(status.Msg.GetControls()); differing > 0 {
		return errors.New("the host differs from its baseline")
	}
	return nil
}

// countControls counts the controls that pass, and those that do not. An unknown
// state counts as neither.
func countControls(controls []*nodekeepv1.BaselineControl) (passed, differing int) {
	for _, control := range controls {
		switch control.GetState() {
		case nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_PASS:
			passed++
		case nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_UNSPECIFIED:
		default:
			differing++
		}
	}
	return passed, differing
}

func waitForRun(ctx context.Context, client nodekeepv1connect.AgentServiceClient, run *nodekeepv1.Run) (*nodekeepv1.Run, error) {
	interval := fastInterval
	for polls := 0; run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_RUNNING; polls++ {
		if polls == fastPolls {
			interval = slowInterval
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		response, err := client.GetRun(ctx, connect.NewRequest(&nodekeepv1.GetRunRequest{Id: run.GetId()}))
		if err != nil {
			return nil, err
		}
		run = response.Msg.GetRun()
	}
	return run, nil
}

func printBaseline(w io.Writer, run *nodekeepv1.Run, status *nodekeepv1.GetBaselineStatusResponse) error {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "STATUS\tCONTROL\tCATEGORY\tSUMMARY")
	for _, control := range status.GetControls() {
		state := controlStates[control.GetState()]
		if state == "" {
			state = "unknown"
		}
		// The playbook names the controls, and Ansible explains their state.
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", state, printable(control.GetName()), printable(control.GetCategory()), printable(control.GetSummary()))
	}
	if err := table.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\n%s\n", printable(run.GetSummary()))
	return err
}
