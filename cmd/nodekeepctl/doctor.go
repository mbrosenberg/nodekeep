package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

// Results of a check. Only a failed one makes the command fail.
const (
	resultOK      = "ok"
	resultWarning = "warning"
	resultFailed  = "failed"
	// resultSkipped means that the component is not set up, or cannot be examined.
	resultSkipped = "skipped"
)

// diagnosis is the result of one check.
type diagnosis struct {
	Name    string `json:"name"`
	Result  string `json:"result"`
	Summary string `json:"summary"`
	// Hint tells what to do about it.
	Hint string `json:"hint,omitempty"`
}

const (
	agentHint = "Read the log of the agent: journalctl -u nodekeep-agent"
	// agentSettings is the file with the options of the agent.
	agentSettings = "/etc/nodekeep/agent.env"
)

func doctor(args []string, stdout, stderr io.Writer) error {
	flags := newAgentFlags("doctor", 20*time.Second, stderr)
	if err := parse(flags.FlagSet, args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *flags.timeout)
	defer cancel()

	list := diagnose(ctx, *flags.socket)
	var err error
	if *flags.json {
		err = encodeJSON(stdout, map[string][]diagnosis{"checks": list})
	} else {
		err = printDiagnoses(stdout, list)
	}
	if err != nil {
		return err
	}
	failed := 0
	for _, item := range list {
		if item.Result == resultFailed {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%s failed", runs.Count(failed, "check", "checks"))
	}
	return nil
}

func printDiagnoses(w io.Writer, list []diagnosis) error {
	var out strings.Builder
	for _, item := range list {
		// A summary can repeat what the agent, or a program that it runs, says.
		fmt.Fprintf(&out, "%-9s %-17s %s\n", "["+item.Result+"]", item.Name, printable(item.Summary))
		if item.Hint != "" {
			fmt.Fprintf(&out, "%-27s → %s\n", "", printable(item.Hint))
		}
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// diagnose performs all checks. The later ones need the agent.
func diagnose(ctx context.Context, socket string) []diagnosis {
	list := []diagnosis{checkSocket(socket)}
	client := agentclient.New(socket)
	health, reachable := checkAgent(ctx, client)
	list = append(list, health)
	for _, check := range []struct {
		name string
		run  func(context.Context, nodekeepv1connect.AgentServiceClient) (diagnosis, error)
	}{
		{"Container engine", checkEngine},
		{"OpenBao", checkSecrets},
		{"Git configuration", checkConfig},
		{"Host baseline", checkBaseline},
	} {
		item := diagnosis{Result: resultSkipped, Summary: "Unknown, because the agent does not answer"}
		if reachable {
			var err error
			if item, err = check.run(ctx, client); err != nil {
				item = diagnosis{Result: resultFailed, Summary: "The agent cannot tell: " + reason(err), Hint: agentHint}
			}
		}
		item.Name = check.name
		list = append(list, item)
	}
	return list
}

// reason returns the message of an error without its code.
func reason(err error) string {
	var remote *connect.Error
	if errors.As(err, &remote) {
		return remote.Message()
	}
	return err.Error()
}

// checkSocket examines the file. Connecting to it is up to checkAgent.
func checkSocket(path string) diagnosis {
	item := diagnosis{Name: "Agent socket", Result: resultFailed}
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		item.Summary = path + " does not exist"
		item.Hint = "Start the socket: systemctl enable --now nodekeep-agent.socket"
	case err != nil:
		item.Summary = "Cannot read " + path + ": " + err.Error()
		item.Hint = "Run this command as root"
	case info.Mode()&fs.ModeSocket == 0:
		item.Summary = path + " is not a socket"
		item.Hint = "Remove it, and start the socket: systemctl restart nodekeep-agent.socket"
	case info.Mode().Perm()&0o007 != 0:
		item.Result = resultWarning
		item.Summary = fmt.Sprintf("%s has mode %04o, so every user can open it", path, info.Mode().Perm())
		item.Hint = "Set SocketMode=0660 in nodekeep-agent.socket, and restart it. The agent still checks the user of each caller"
	default:
		item.Result = resultOK
		item.Summary = fmt.Sprintf("%s has mode %04o", path, info.Mode().Perm())
	}
	return item
}

// checkAgent also tells whether the agent answers this user at all.
func checkAgent(ctx context.Context, client nodekeepv1connect.AgentServiceClient) (diagnosis, bool) {
	item := diagnosis{Name: "Agent", Result: resultFailed}
	response, err := client.GetHealth(ctx, connect.NewRequest(&nodekeepv1.GetHealthRequest{}))
	switch {
	case connect.CodeOf(err) == connect.CodePermissionDenied:
		item.Summary = "The agent refuses this user"
		item.Hint = "Run this command as root, or add the user to NODEKEEP_AGENT_ALLOWED_UID in " + agentSettings
	case errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EACCES):
		item.Summary = "This user may not open the socket"
		item.Hint = "Run this command as root"
	case err != nil:
		item.Summary = "The agent does not answer: " + reason(err)
		item.Hint = "Look at the service: systemctl status nodekeep-agent.socket nodekeep-agent"
	case response.Msg.GetStatus() != nodekeepv1.HealthStatus_HEALTH_STATUS_SERVING:
		item.Summary, item.Hint = "The agent runs, but is not ready", agentHint
	case response.Msg.GetVersion() != version.Get().Version:
		item.Result = resultWarning
		item.Summary = fmt.Sprintf("The agent has version %s, and nodekeepctl %s", response.Msg.GetVersion(), version.Get().Version)
		item.Hint = "Restart the agent after an upgrade: systemctl restart nodekeep-agent"
	default:
		item.Result = resultOK
		item.Summary = fmt.Sprintf("Version %s, running since %s", response.Msg.GetVersion(), response.Msg.GetStartTime().AsTime().Format(time.RFC3339))
	}
	return item, err == nil
}

func checkEngine(ctx context.Context, client nodekeepv1connect.AgentServiceClient) (diagnosis, error) {
	response, err := client.ListContainers(ctx, connect.NewRequest(&nodekeepv1.ListContainersRequest{}))
	if err != nil {
		return diagnosis{}, err
	}
	if !response.Msg.GetDockerAvailable() {
		return diagnosis{Result: resultFailed, Summary: "The agent cannot reach Docker", Hint: "Start it: systemctl start docker"}, nil
	}
	running, containers := 0, response.Msg.GetContainers()
	for _, container := range containers {
		if container.GetState() == nodekeepv1.ContainerState_CONTAINER_STATE_RUNNING {
			running++
		}
	}
	return diagnosis{Result: resultOK, Summary: fmt.Sprintf("%d of %s running", running, runs.Count(len(containers), "container", "containers"))}, nil
}

func checkSecrets(ctx context.Context, client nodekeepv1connect.AgentServiceClient) (diagnosis, error) {
	response, err := client.GetSecretsStatus(ctx, connect.NewRequest(&nodekeepv1.GetSecretsStatusRequest{}))
	if err != nil {
		return diagnosis{}, err
	}
	status := response.Msg
	switch {
	case !status.GetConfigured():
		return diagnosis{Result: resultSkipped, Summary: "Not set up", Hint: "Set NODEKEEP_AGENT_OPENBAO_ADDR in " + agentSettings + " to manage secrets"}, nil
	case !status.GetReachable():
		return diagnosis{Result: resultFailed, Summary: "Not reachable: " + status.GetMessage(), Hint: "Check that the container runs, and NODEKEEP_AGENT_OPENBAO_ADDR in " + agentSettings}, nil
	case !status.GetInitialized():
		return diagnosis{Result: resultFailed, Summary: "Not initialized", Hint: "Initialize it once, and store the recovery keys offline: bao operator init"}, nil
	case status.GetSealed():
		return diagnosis{Result: resultFailed, Summary: "Sealed, so no secret can be read", Hint: "Unseal it with bao operator unseal, or check the key of the automatic seal and restart the container"}, nil
	case status.GetMessage() != "":
		return diagnosis{Result: resultWarning, Summary: status.GetMessage(), Hint: "Check the policy and the credentials of the agent in OpenBao"}, nil
	}
	return diagnosis{Result: resultOK, Summary: "Version " + status.GetVersion() + ", unsealed"}, nil
}

func checkConfig(ctx context.Context, client nodekeepv1connect.AgentServiceClient) (diagnosis, error) {
	response, err := client.GetGitConfigStatus(ctx, connect.NewRequest(&nodekeepv1.GetGitConfigStatusRequest{}))
	if err != nil {
		return diagnosis{}, err
	}
	status := response.Msg
	switch status.GetSyncState() {
	case nodekeepv1.GitSyncState_GIT_SYNC_STATE_NOT_CONFIGURED:
		return diagnosis{Result: resultSkipped, Summary: "Not set up", Hint: "Set NODEKEEP_AGENT_CONFIG_REPO in " + agentSettings + " to compare and apply stacks"}, nil
	case nodekeepv1.GitSyncState_GIT_SYNC_STATE_FAILED:
		return diagnosis{Result: resultFailed, Summary: status.GetMessage(), Hint: "Check the remote, its credentials, and the network drop-in of the agent"}, nil
	case nodekeepv1.GitSyncState_GIT_SYNC_STATE_DIRTY:
		return diagnosis{Result: resultWarning, Summary: status.GetMessage(), Hint: "Commit changes in the remote instead, and reset the clone on this host"}, nil
	}
	if status.GetHead() == nil {
		return diagnosis{Result: resultFailed, Summary: status.GetMessage(), Hint: "Check the clone and its branch"}, nil
	}
	item := diagnosis{Result: resultOK, Summary: fmt.Sprintf("%s at %.7s, %s", status.GetBranch(), status.GetHead().GetSha(), runs.Count(int(status.GetStackCount()), "stack", "stacks"))}
	if drifted := int(status.GetDriftCount()); drifted > 0 {
		item.Result = resultWarning
		item.Summary += fmt.Sprintf(", %d not in sync", drifted)
		item.Hint = "Review and apply the changes under Apps in the web interface"
	}
	return item, nil
}

func checkBaseline(ctx context.Context, client nodekeepv1connect.AgentServiceClient) (diagnosis, error) {
	response, err := client.GetBaselineStatus(ctx, connect.NewRequest(&nodekeepv1.GetBaselineStatusRequest{}))
	if err != nil {
		return diagnosis{}, err
	}
	status := response.Msg
	const check = "Run nodekeepctl baseline check"
	switch {
	case status.GetPlaybook() == "":
		return diagnosis{Result: resultSkipped, Summary: "Not set up", Hint: "Set NODEKEEP_AGENT_BASELINE_DIR in " + agentSettings + " to check the host"}, nil
	case status.GetState() != nodekeepv1.ToolState_TOOL_STATE_READY:
		return diagnosis{Result: resultWarning, Summary: status.GetMessage(), Hint: "Correct this, and then run nodekeepctl baseline check"}, nil
	case status.GetLastResult() == nil:
		return diagnosis{Result: resultSkipped, Summary: "Not checked since the agent started", Hint: check}, nil
	}
	passed, differing := countControls(status.GetControls())
	item := diagnosis{Result: resultOK, Summary: fmt.Sprintf("%d of %s", passed, runs.Count(len(status.GetControls()), "control passes", "controls pass"))}
	if differing > 0 {
		item.Result, item.Hint = resultWarning, check+" to see the differences"
	}
	return item, nil
}
