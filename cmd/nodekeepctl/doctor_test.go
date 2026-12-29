package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

// stubAgent answers with fixed messages. An RPC without one fails.
type stubAgent struct {
	nodekeepv1connect.UnimplementedAgentServiceHandler
	health     *nodekeepv1.GetHealthResponse
	containers *nodekeepv1.ListContainersResponse
	secrets    *nodekeepv1.GetSecretsStatusResponse
	config     *nodekeepv1.GetGitConfigStatusResponse
	baseline   *nodekeepv1.GetBaselineStatusResponse
}

func answer[T any](message *T) (*connect.Response[T], error) {
	if message == nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("something is broken"))
	}
	return connect.NewResponse(message), nil
}

func (a *stubAgent) GetHealth(context.Context, *connect.Request[nodekeepv1.GetHealthRequest]) (*connect.Response[nodekeepv1.GetHealthResponse], error) {
	return answer(a.health)
}

func (a *stubAgent) ListContainers(context.Context, *connect.Request[nodekeepv1.ListContainersRequest]) (*connect.Response[nodekeepv1.ListContainersResponse], error) {
	return answer(a.containers)
}

func (a *stubAgent) GetSecretsStatus(context.Context, *connect.Request[nodekeepv1.GetSecretsStatusRequest]) (*connect.Response[nodekeepv1.GetSecretsStatusResponse], error) {
	return answer(a.secrets)
}

func (a *stubAgent) GetGitConfigStatus(context.Context, *connect.Request[nodekeepv1.GetGitConfigStatusRequest]) (*connect.Response[nodekeepv1.GetGitConfigStatusResponse], error) {
	return answer(a.config)
}

func (a *stubAgent) GetBaselineStatus(context.Context, *connect.Request[nodekeepv1.GetBaselineStatusRequest]) (*connect.Response[nodekeepv1.GetBaselineStatusResponse], error) {
	return answer(a.baseline)
}

// healthyAgent returns an agent on a host without problems.
func healthyAgent() *stubAgent {
	drifted := uint32(0)
	return &stubAgent{
		health: &nodekeepv1.GetHealthResponse{Status: nodekeepv1.HealthStatus_HEALTH_STATUS_SERVING, Version: version.Get().Version, StartTime: timestamppb.Now()},
		containers: &nodekeepv1.ListContainersResponse{DockerAvailable: true, Containers: []*nodekeepv1.Container{
			{State: nodekeepv1.ContainerState_CONTAINER_STATE_RUNNING}, {State: nodekeepv1.ContainerState_CONTAINER_STATE_EXITED},
		}},
		secrets: &nodekeepv1.GetSecretsStatusResponse{Configured: true, Reachable: true, Initialized: true, Version: "2.7.4"},
		config: &nodekeepv1.GetGitConfigStatusResponse{
			Branch: "main", Head: &nodekeepv1.GitCommit{Sha: "c4e8a17000000000000000000000000000000000"}, SyncState: nodekeepv1.GitSyncState_GIT_SYNC_STATE_SYNCED, StackCount: 5, DriftCount: &drifted,
		},
		baseline: &nodekeepv1.GetBaselineStatusResponse{
			State: nodekeepv1.ToolState_TOOL_STATE_READY, Playbook: "site.yml", LastResult: &nodekeepv1.BaselineResult{Succeeded: true},
			Controls: []*nodekeepv1.BaselineControl{{State: nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_PASS}, {}},
		},
	}
}

func serveStub(t *testing.T, stub *stubAgent) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(nodekeepv1connect.NewAgentServiceHandler(stub))
	return serve(t, &http.Server{Handler: mux})
}

func TestDoctor(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"doctor", "--socket", serveStub(t, healthyAgent())}, &out, io.Discard); err != nil {
		t.Errorf("doctor = %v", err)
	}
	for _, want := range []string{
		"[ok]      Agent socket", "[ok]      Agent  ", "1 of 2 containers running", "Version 2.7.4, unsealed", "main at c4e8a17, 5 stacks", "1 of 2 controls pass",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "→") {
		t.Errorf("there are hints for a healthy host:\n%s", out.String())
	}
}

func TestDoctorFindsProblems(t *testing.T) {
	drifted := uint32(2)
	for name, test := range map[string]struct {
		change func(*stubAgent)
		// want is the result, the check, and a part of its summary and of its hint.
		want [4]string
	}{
		"agent not ready":   {func(a *stubAgent) { a.health.Status = nodekeepv1.HealthStatus_HEALTH_STATUS_NOT_SERVING }, [4]string{resultFailed, "Agent", "not ready", "journalctl"}},
		"other version":     {func(a *stubAgent) { a.health.Version = "0.1.0" }, [4]string{resultWarning, "Agent", "0.1.0", "systemctl restart nodekeep-agent"}},
		"no Docker":         {func(a *stubAgent) { a.containers.DockerAvailable = false }, [4]string{resultFailed, "Container engine", "cannot reach", "systemctl start docker"}},
		"no OpenBao":        {func(a *stubAgent) { a.secrets.Configured = false }, [4]string{resultSkipped, "OpenBao", "Not set up", "NODEKEEP_AGENT_OPENBAO_ADDR"}},
		"OpenBao is down":   {func(a *stubAgent) { a.secrets.Reachable, a.secrets.Message = false, "Connection refused." }, [4]string{resultFailed, "OpenBao", "Connection refused", "container runs"}},
		"OpenBao is new":    {func(a *stubAgent) { a.secrets.Initialized = false }, [4]string{resultFailed, "OpenBao", "Not initialized", "bao operator init"}},
		"OpenBao is sealed": {func(a *stubAgent) { a.secrets.Sealed = true }, [4]string{resultFailed, "OpenBao", "Sealed", "bao operator unseal"}},
		"OpenBao refuses":   {func(a *stubAgent) { a.secrets.Message = "Permission denied." }, [4]string{resultWarning, "OpenBao", "Permission denied", "policy"}},
		"no repository":     {func(a *stubAgent) { a.config.SyncState = nodekeepv1.GitSyncState_GIT_SYNC_STATE_NOT_CONFIGURED }, [4]string{resultSkipped, "Git configuration", "Not set up", "NODEKEEP_AGENT_CONFIG_REPO"}},
		"failed sync": {func(a *stubAgent) {
			a.config.SyncState, a.config.Message = nodekeepv1.GitSyncState_GIT_SYNC_STATE_FAILED, "Timed out."
		}, [4]string{resultFailed, "Git configuration", "Timed out", "remote"}},
		"changed clone": {func(a *stubAgent) {
			a.config.SyncState, a.config.Message = nodekeepv1.GitSyncState_GIT_SYNC_STATE_DIRTY, "Has changes."
		}, [4]string{resultWarning, "Git configuration", "Has changes", "reset the clone"}},
		"unreadable clone": {func(a *stubAgent) { a.config.Head, a.config.Message = nil, "No commits." }, [4]string{resultFailed, "Git configuration", "No commits", "branch"}},
		"drift":            {func(a *stubAgent) { a.config.DriftCount = &drifted }, [4]string{resultWarning, "Git configuration", "2 not in sync", "web interface"}},
		"no baseline":      {func(a *stubAgent) { a.baseline.Playbook = "" }, [4]string{resultSkipped, "Host baseline", "Not set up", "NODEKEEP_AGENT_BASELINE_DIR"}},
		"no Ansible": {func(a *stubAgent) {
			a.baseline.State, a.baseline.Message = nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE, "Not installed."
		}, [4]string{resultWarning, "Host baseline", "Not installed", "baseline check"}},
		"unchecked baseline": {func(a *stubAgent) { a.baseline.LastResult = nil }, [4]string{resultSkipped, "Host baseline", "Not checked", "baseline check"}},
		"drifted baseline": {func(a *stubAgent) {
			a.baseline.Controls[1].State = nodekeepv1.BaselineControlState_BASELINE_CONTROL_STATE_DRIFTED
		}, [4]string{resultWarning, "Host baseline", "1 of 2", "differences"}},
		"broken RPC": {func(a *stubAgent) { a.secrets = nil }, [4]string{resultFailed, "OpenBao", "something is broken", "journalctl"}},
	} {
		t.Run(name, func(t *testing.T) {
			stub := healthyAgent()
			test.change(stub)
			var out bytes.Buffer
			err := run([]string{"doctor", "--json", "--socket", serveStub(t, stub)}, &out, io.Discard)
			if (err != nil) != (test.want[0] == resultFailed) || errors.Is(err, errUsage) {
				t.Errorf("doctor = %v", err)
			}
			var report struct{ Checks []diagnosis }
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatalf("%v in %s", err, out.String())
			}
			if len(report.Checks) != 6 {
				t.Errorf("%d checks, want 6", len(report.Checks))
			}
			for _, item := range report.Checks {
				if item.Name != test.want[1] {
					if item.Result != resultOK {
						t.Errorf("unrelated check = %+v", item)
					}
				} else if item.Result != test.want[0] || !strings.Contains(item.Summary, test.want[2]) || !strings.Contains(item.Hint, test.want[3]) {
					t.Errorf("check = %+v, want %q", item, test.want)
				}
			}
		})
	}
}

func TestDoctorWithoutAgent(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	open := serveStub(t, healthyAgent())
	if err := os.Chmod(open, 0o666); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		socket  string
		wants   []string
		failure string // empty if the command succeeds
	}{
		"missing socket":    {filepath.Join(dir, "none.sock"), []string{"does not exist", "systemctl enable --now nodekeep-agent.socket", "[failed]  Agent ", "[skipped] OpenBao"}, "2 checks failed"},
		"no socket":         {file, []string{"is not a socket", "[skipped] Host baseline"}, "2 checks failed"},
		"unauthorized user": {serveAgent(t, fakeEngine{}, uint32(os.Getuid())+1), []string{"[ok]      Agent socket", "refuses this user", "NODEKEEP_AGENT_ALLOWED_UID", "[skipped] OpenBao"}, "1 check failed"},
		"open socket":       {open, []string{"[warning] Agent socket", "SocketMode=0660"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := run([]string{"doctor", "--socket", test.socket}, &out, io.Discard)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != test.failure {
				t.Errorf("doctor = %q, want %q", got, test.failure)
			}
			for _, want := range test.wants {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out.String())
				}
			}
		})
	}
}
