package agent

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/baseline/baselinetest"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao/openbaotest"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	"github.com/mbrosenberg/nodekeep/internal/agent/selfupgrade"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

const testID = "0123456789abcdef"

type fakeHost struct{}

func (fakeHost) Collect(context.Context) (host.Status, error) {
	return host.Status{
		Hostname: "node.example.net", CPUPercent: 12, CPUCount: 4, Uptime: 292 * time.Hour, ObservedAt: time.Now(),
		Swaps: []host.Swap{{Path: "/dev/zram0", Total: 100, Used: 10, Zram: true}},
	}, nil
}

type fakeEngine struct{ err error }

func (e fakeEngine) Containers(context.Context) ([]docker.Container, error) {
	used := uint64(74 << 20)
	return []docker.Container{{
		ID: testID, Name: "budget-web", Image: "demo/budget:1.4.2", State: "running", Health: "healthy", MemoryBytes: &used, Stack: "budget", Service: "web",
	}}, e.err
}

func (e fakeEngine) List(ctx context.Context) ([]docker.Container, error) { return e.Containers(ctx) }

// Inspect describes a container that is confined in every way but one: it
// publishes a port to other hosts.
func (e fakeEngine) Inspect(context.Context, string) (docker.Detail, error) {
	return docker.Detail{
		Image: "demo/budget:1.4.2", State: "running", MemoryLimit: 256 << 20,
		Confinement: docker.Confinement{
			User: "10001:10001", ReadonlyRootfs: true, CapDrop: []string{"ALL"}, NoNewPrivileges: true, NetworkMode: "budget_default", Networks: []string{"budget_default"},
			Published: []docker.PublishedPort{{HostPort: 8080, Port: 8080, Protocol: "tcp"}},
		},
	}, e.err
}

func (e fakeEngine) Restart(context.Context, string) error { return e.err }

func (e fakeEngine) Logs(_ context.Context, id string, tail int, yield func(docker.LogLine) error) error {
	if id != testID {
		return docker.ErrNotFound
	}
	for i := range min(tail, 3) {
		if err := yield(docker.LogLine{Time: time.Unix(int64(i), 0), Stderr: i == 1, Message: "line"}); err != nil {
			return err
		}
	}
	return e.err
}

// newRepository creates a configuration repository with the stack budget and
// returns its path.
func newRepository(t *testing.T) string {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "nodekeep-config")
	stack := filepath.Join(directory, "stacks", "budget")
	if err := os.MkdirAll(stack, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(stack, "compose.yaml"): "services:\n  web:\n    image: demo/budget:1.4.2\n",
		filepath.Join(directory, "waivers.yaml"): `version: 1
waivers:
  - cve_id: CVE-2099-0001
    image: demo/budget
    reason: The service never calls the vulnerable function.
    expires_at: 2099-12-31
  - cve_id: CVE-2099-0002
    stack: notes
    reason: Accepted until the next release.
    expires_at: 2020-01-31
`,
		filepath.Join(directory, "firewall.yaml"): `version: 1
rules:
  - {port: 22, proto: tcp, action: limit, comment: SSH}
  - {port: "80,443", proto: tcp, action: allow, comment: Reverse proxy}
`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main"},
		{"add", "--all"},
		{"-c", "user.name=Alex", "-c", "user.email=alex@example.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "--message=Add Budget"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = directory
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	return directory
}

// serveAgent runs an agent on a real Unix socket, so that the kernel reports the
// credentials of this test process.
func serveAgent(t *testing.T, allowlist Allowlist, engine fakeEngine) (nodekeepv1connect.AgentServiceClient, *audit.Log) {
	t.Helper()
	tracker := runs.NewTracker()
	config, err := gitops.New(gitops.Config{Directory: newRepository(t), Branch: "main", DockerCommand: "true"}, engine, tracker)
	if err != nil {
		t.Fatal(err)
	}
	store := openbaotest.New(t)
	for _, topic := range []string{"written", "deleted"} {
		store.Entries["apps/budget/"+topic] = &openbaotest.Entry{Values: map[string]string{"KEY": "value"}, Version: 1}
	}
	opts := Options{Engine: engine, Allowlist: allowlist, Runs: tracker, GitOps: config, Secrets: newStoreClient(t, store)}
	addPosture(t, &opts)
	return serveOptions(t, opts)
}

// addPosture sets up scans, backups, updates, and the baseline with programs that
// do nothing but succeed. No test may use the real ones, least of all apt-get.
func addPosture(t *testing.T, opts *Options) {
	t.Helper()
	const snapshot = "5f0c1e7a93bd42861f7e0c5da9b8347216ecf05d8a4b39c7721d60e8fb1a9c34"
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	faketool.Install(t, "trivy", `echo '{"SchemaVersion": 2, "Results": [{"Vulnerabilities": [{"VulnerabilityID": "CVE-2099-0001", "PkgName": "libimage", "InstalledVersion": "2.4.0-r1", "FixedVersion": "2.4.0-r3", "Severity": "HIGH", "Title": "Out-of-bounds read"}]}]}'`)
	faketool.Install(t, "apt-get", `echo "2 upgraded, 0 newly installed, 0 to remove and 3 not upgraded."
if [ "$1" = "-s" ]; then echo "Inst openssl [3.5.4-1] (3.5.4-2 Debian-Security:13/stable-security [arm64])"; fi`)
	faketool.Install(t, "restic", `case "$*" in
*snapshots*) echo '[{"id": "`+snapshot+`", "time": "2026-01-02T03:00:00Z", "hostname": "`+hostname+`", "tags": ["nodekeep"], "paths": ["/srv/stacks"], "summary": {"total_bytes_processed": 2048}}]' ;;
*backup*) echo '{"message_type": "summary", "snapshot_id": "`+snapshot+`"}' ;;
*stats*) echo '{"total_size": 1, "total_file_count": 1}' ;;
*restore*) while [ "$1" != "--target" ]; do shift; done; echo a > "$2/a" ;;
esac`)
	directory := t.TempDir()
	password := filepath.Join(directory, "password")
	if err := os.WriteFile(password, []byte("correct-horse"), 0o600); err != nil {
		t.Fatal(err)
	}
	if opts.Backups, err = backup.New(backup.Config{
		Repository: "rest:https://alex:hunter2@backup.example.net/node", PasswordFile: password, Paths: []string{"/srv/stacks"}, TestDir: directory,
		Schedule: "Daily at 03:00", TestSchedule: "Sundays at 04:00",
	}, opts.Runs); err != nil {
		t.Fatal(err)
	}
	opts.Scanner = posture.NewScanner(posture.ScannerConfig{}, opts.Engine, opts.Runs)
	opts.Updates = posture.NewUpdater(posture.UpdaterConfig{Schedule: "Sundays at 05:00", RebootSchedule: "Sundays at 05:30"}, opts.Runs)
	opts.Baseline = baselinetest.New(t, opts.Runs)

	// A firewall that is on, with a rule for SSH and one that nobody has declared.
	// Every change succeeds, and is written to the file that the test may read.
	firewallCalls = filepath.Join(directory, "ufw-calls")
	faketool.Install(t, "ufw", `case "$*" in
"status verbose") printf 'Status: active\nDefault: deny (incoming), allow (outgoing), disabled (routed)\n' ;;
"show added") printf "Added user rules (see 'ufw status' for running firewall):\nufw limit 22/tcp comment 'SSH'\nufw allow 9000/tcp\n" ;;
*) echo "$*" >> '`+firewallCalls+`'; echo "Rules updated" ;;
esac`)
	faketool.Install(t, "sshd", `echo "port 22"`)
	opts.Firewall = firewall.New(firewall.Config{}, opts.Runs)

	// An installation whose upgrade script never gets to run: systemd takes the
	// unit and reports that it is not active.
	script := filepath.Join(directory, "upgrade.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	upgradeCalls = filepath.Join(directory, "systemd-run-calls")
	faketool.Install(t, "systemd-run", `for argument; do printf '%s\n' "$argument" >> '`+upgradeCalls+`'; done`)
	faketool.Install(t, "systemctl", "exit 3")
	opts.SelfUpgrade = selfupgrade.New(selfupgrade.Config{Version: "1.2.3", Script: script, StateDir: filepath.Join(directory, "self-upgrade")}, opts.Runs)
}

// firewallCalls and upgradeCalls are the files in which the programs that stand
// for UFW and systemd-run record what they were asked to do. Tests that install
// programs cannot run in parallel, so one of each is enough.
var firewallCalls, upgradeCalls string

// newStoreClient returns a client for a fake OpenBao server.
func newStoreClient(t *testing.T, store *openbaotest.Server) *openbao.Client {
	t.Helper()
	client, err := openbao.New(openbao.Config{Address: store.URL, TokenFile: openbaotest.WriteFile(t, openbaotest.Token)})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func budgetSecret(topic string) *nodekeepv1.SecretPath {
	return &nodekeepv1.SecretPath{Scope: nodekeepv1.SecretScope_SECRET_SCOPE_APPS, Target: "budget", Topic: topic}
}

// serveOptions fills in what the tests have in common.
func serveOptions(t *testing.T, opts Options) (nodekeepv1connect.AgentServiceClient, *audit.Log) {
	t.Helper()
	path, log := serveSocket(t, opts)
	return agentclient.New(path), log
}

// serveSocket is like serveOptions, but returns the path of the socket.
func serveSocket(t *testing.T, opts Options) (string, *audit.Log) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.sock")
	listener, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	log := audit.NewLog(slog.New(slog.NewJSONHandler(io.Discard, nil)), 64)
	opts.Health, opts.Host, opts.Audit = NewHealthProvider(version.Info{Version: "1.2.3"}, time.Now()), fakeHost{}, log
	srv := NewServer(opts)
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() {
		_ = srv.Close()
		if opts.Runs != nil {
			opts.Runs.Close(context.Background())
		}
	})
	return path, log
}

// calls invokes every RPC of the contract. Those that refer to a run fail with
// CodeNotFound.
func calls(client nodekeepv1connect.AgentServiceClient) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"health.read": func(ctx context.Context) error {
			_, err := client.GetHealth(ctx, connect.NewRequest(&nodekeepv1.GetHealthRequest{}))
			return err
		},
		"host.status.read": func(ctx context.Context) error {
			_, err := client.GetHostStatus(ctx, connect.NewRequest(&nodekeepv1.GetHostStatusRequest{}))
			return err
		},
		"apps.status.read": func(ctx context.Context) error {
			_, err := client.ListAppStatuses(ctx, connect.NewRequest(&nodekeepv1.ListAppStatusesRequest{}))
			return err
		},
		"containers.list": func(ctx context.Context) error {
			_, err := client.ListContainers(ctx, connect.NewRequest(&nodekeepv1.ListContainersRequest{}))
			return err
		},
		"containers.logs.read": func(ctx context.Context) error {
			stream, err := client.StreamContainerLogs(ctx, connect.NewRequest(&nodekeepv1.StreamContainerLogsRequest{ContainerId: testID}))
			if err != nil {
				return err
			}
			defer stream.Close()
			for stream.Receive() {
			}
			return stream.Err()
		},
		"audit.list": func(ctx context.Context) error {
			_, err := client.ListAuditEvents(ctx, connect.NewRequest(&nodekeepv1.ListAuditEventsRequest{}))
			return err
		},
		"git.status.read": func(ctx context.Context) error {
			_, err := client.GetGitConfigStatus(ctx, connect.NewRequest(&nodekeepv1.GetGitConfigStatusRequest{}))
			return err
		},
		"git.sync": func(ctx context.Context) error {
			_, err := client.SyncGitConfig(ctx, connect.NewRequest(&nodekeepv1.SyncGitConfigRequest{Initiator: "alex@example.com"}))
			return err
		},
		"stacks.list": func(ctx context.Context) error {
			_, err := client.ListStacks(ctx, connect.NewRequest(&nodekeepv1.ListStacksRequest{}))
			return err
		},
		"stacks.diff": func(ctx context.Context) error {
			_, err := client.DiffStack(ctx, connect.NewRequest(&nodekeepv1.DiffStackRequest{Name: "budget"}))
			return err
		},
		"stacks.apply": func(ctx context.Context) error {
			_, err := client.ApplyStack(ctx, connect.NewRequest(&nodekeepv1.ApplyStackRequest{Name: "budget", Initiator: "alex@example.com"}))
			return err
		},
		"containers.restart": func(ctx context.Context) error {
			_, err := client.RestartContainer(ctx, connect.NewRequest(&nodekeepv1.RestartContainerRequest{ContainerId: testID, Initiator: "alex@example.com"}))
			return err
		},
		"runs.list": func(ctx context.Context) error {
			_, err := client.ListRuns(ctx, connect.NewRequest(&nodekeepv1.ListRunsRequest{}))
			return err
		},
		"runs.read": func(ctx context.Context) error {
			_, err := client.GetRun(ctx, connect.NewRequest(&nodekeepv1.GetRunRequest{Id: "none"}))
			return err
		},
		"runs.logs.read": func(ctx context.Context) error {
			_, err := client.GetRunLogs(ctx, connect.NewRequest(&nodekeepv1.GetRunLogsRequest{Id: "none"}))
			return err
		},
		"secrets.status.read": func(ctx context.Context) error {
			_, err := client.GetSecretsStatus(ctx, connect.NewRequest(&nodekeepv1.GetSecretsStatusRequest{}))
			return err
		},
		"secrets.list": func(ctx context.Context) error {
			_, err := client.ListSecrets(ctx, connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
			return err
		},
		"secrets.write": func(ctx context.Context) error {
			_, err := client.PutSecret(ctx, connect.NewRequest(&nodekeepv1.PutSecretRequest{Path: budgetSecret("written"), Values: map[string]string{"KEY": "value"}}))
			return err
		},
		"secrets.delete": func(ctx context.Context) error {
			_, err := client.DeleteSecret(ctx, connect.NewRequest(&nodekeepv1.DeleteSecretRequest{Path: budgetSecret("deleted")}))
			return err
		},
		"posture.read": func(ctx context.Context) error {
			_, err := client.GetSecurityPosture(ctx, connect.NewRequest(&nodekeepv1.GetSecurityPostureRequest{}))
			return err
		},
		"posture.scan": func(ctx context.Context) error {
			_, err := client.RunSecurityScan(ctx, connect.NewRequest(&nodekeepv1.RunSecurityScanRequest{Initiator: "alex@example.com"}))
			return err
		},
		"backups.status.read": func(ctx context.Context) error {
			_, err := client.GetBackupStatus(ctx, connect.NewRequest(&nodekeepv1.GetBackupStatusRequest{}))
			return err
		},
		"backups.run": func(ctx context.Context) error {
			_, err := client.RunBackup(ctx, connect.NewRequest(&nodekeepv1.RunBackupRequest{Initiator: "alex@example.com"}))
			return err
		},
		"backups.restore_test": func(ctx context.Context) error {
			_, err := client.RunRestoreTest(ctx, connect.NewRequest(&nodekeepv1.RunRestoreTestRequest{Initiator: "alex@example.com"}))
			return err
		},
		"updates.status.read": func(ctx context.Context) error {
			_, err := client.GetUpdatesStatus(ctx, connect.NewRequest(&nodekeepv1.GetUpdatesStatusRequest{}))
			return err
		},
		"baseline.status.read": func(ctx context.Context) error {
			_, err := client.GetBaselineStatus(ctx, connect.NewRequest(&nodekeepv1.GetBaselineStatusRequest{}))
			return err
		},
		"baseline.check": func(ctx context.Context) error {
			_, err := client.RunBaselineCheck(ctx, connect.NewRequest(&nodekeepv1.RunBaselineCheckRequest{Initiator: "alex@example.com"}))
			return err
		},
		"baseline.apply": func(ctx context.Context) error {
			_, err := client.ApplyBaseline(ctx, connect.NewRequest(&nodekeepv1.ApplyBaselineRequest{Initiator: "alex@example.com"}))
			return err
		},
		"updates.apply": func(ctx context.Context) error {
			_, err := client.ApplyHostUpdates(ctx, connect.NewRequest(&nodekeepv1.ApplyHostUpdatesRequest{Initiator: "alex@example.com"}))
			return err
		},
		"containers.hardening.read": func(ctx context.Context) error {
			_, err := client.GetContainerHardening(ctx, connect.NewRequest(&nodekeepv1.GetContainerHardeningRequest{}))
			return err
		},
		"images.updates.read": func(ctx context.Context) error {
			_, err := client.GetImageUpdates(ctx, connect.NewRequest(&nodekeepv1.GetImageUpdatesRequest{}))
			return err
		},
		// The review and the apply ask for different tags, so that each of them is a
		// change whichever comes first.
		"images.update.review": func(ctx context.Context) error {
			_, err := client.ReviewImageUpdate(ctx, connect.NewRequest(&nodekeepv1.ReviewImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.5.0"}))
			return err
		},
		"images.update.apply": func(ctx context.Context) error {
			_, err := client.ApplyImageUpdate(ctx, connect.NewRequest(&nodekeepv1.ApplyImageUpdateRequest{Stack: "budget", Service: "web", Tag: "1.6.0", Initiator: "alex@example.com"}))
			return err
		},
		"firewall.status.read": func(ctx context.Context) error {
			_, err := client.GetFirewallStatus(ctx, connect.NewRequest(&nodekeepv1.GetFirewallStatusRequest{}))
			return err
		},
		"firewall.apply": func(ctx context.Context) error {
			_, err := client.ApplyFirewall(ctx, connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{Initiator: "alex@example.com"}))
			return err
		},
		"self_upgrade.status.read": func(ctx context.Context) error {
			_, err := client.GetSelfUpgradeStatus(ctx, connect.NewRequest(&nodekeepv1.GetSelfUpgradeStatusRequest{}))
			return err
		},
		"self_upgrade.apply": func(ctx context.Context) error {
			_, err := client.ApplySelfUpgrade(ctx, connect.NewRequest(&nodekeepv1.ApplySelfUpgradeRequest{Version: "v1.2.4", Initiator: "alex@example.com"}))
			return err
		},
	}
}

func TestAuthorizedPeer(t *testing.T) {
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	for name, allowlist := range map[string]Allowlist{"by user": {UIDs: []uint32{uid}}, "by group": {GIDs: []uint32{gid}}} {
		t.Run(name, func(t *testing.T) {
			client, log := serveAgent(t, allowlist, fakeEngine{})
			for action, call := range calls(client) {
				err := call(t.Context())
				switch action {
				case "apps.status.read": // permitted, but replaced by stacks.list
					if connect.CodeOf(err) != connect.CodeUnimplemented {
						t.Errorf("%s = %v, want unimplemented", action, err)
					}
				case "runs.read", "runs.logs.read":
					if connect.CodeOf(err) != connect.CodeNotFound {
						t.Errorf("%s = %v, want not found", action, err)
					}
				default:
					if err != nil {
						t.Errorf("%s = %v, want success", action, err)
					}
				}
				event := log.Recent(1)[0]
				if event.Action != action || !event.Allowed {
					t.Errorf("%s was recorded as %+v", action, event.Record)
				}
				if want := (audit.Peer{UID: uid, GID: gid, PID: int32(os.Getpid())}); event.Peer == nil || *event.Peer != want {
					t.Errorf("%s recorded peer %+v, want %+v", action, event.Peer, want)
				}
			}
		})
	}
}

func TestUnauthorizedPeer(t *testing.T) {
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	for name, allowlist := range map[string]Allowlist{"empty allowlist": {}, "other IDs": {UIDs: []uint32{uid + 1}, GIDs: []uint32{gid + 1}}} {
		t.Run(name, func(t *testing.T) {
			client, log := serveAgent(t, allowlist, fakeEngine{})
			for action, call := range calls(client) {
				before := len(log.Recent(64))
				if err := call(t.Context()); connect.CodeOf(err) != connect.CodePermissionDenied {
					t.Errorf("%s = %v, want permission denied", action, err)
				}
				events := log.Recent(64)
				if len(events) != before+1 {
					t.Fatalf("%s produced %d audit events, want 1", action, len(events)-before)
				}
				if event := events[0]; event.Action != action || event.Allowed || event.Peer == nil || event.Peer.UID != uid || event.Reason == "" {
					t.Errorf("%s was recorded as %+v", action, event.Record)
				}
			}
		})
	}
}

func TestMissingCredentialsAreDenied(t *testing.T) {
	log := audit.NewLog(slog.New(slog.DiscardHandler), 4)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(Options{
		Health: NewHealthProvider(version.Info{}, time.Now()), Audit: log, Allowlist: Allowlist{UIDs: []uint32{0, uint32(os.Getuid())}},
	})
	go func() { _ = srv.Serve(listener) }()
	defer srv.Close()

	client := nodekeepv1connect.NewAgentServiceClient(http.DefaultClient, "http://"+listener.Addr().String())
	if _, err := client.GetHealth(t.Context(), connect.NewRequest(&nodekeepv1.GetHealthRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("call over TCP = %v, want permission denied", err)
	}
	if events := log.Recent(4); len(events) != 1 || events[0].Peer != nil || events[0].Allowed {
		t.Errorf("audit events = %+v", events)
	}
}

func TestListContainersWithoutEngine(t *testing.T) {
	client, _ := serveAgent(t, Allowlist{UIDs: []uint32{uint32(os.Getuid())}}, fakeEngine{err: docker.ErrUnavailable})
	resp, err := client.ListContainers(t.Context(), connect.NewRequest(&nodekeepv1.ListContainersRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Msg.GetDockerAvailable() || len(resp.Msg.GetContainers()) != 0 {
		t.Errorf("response = %v, want an empty, unavailable list", resp.Msg)
	}
}

func TestStreamContainerLogs(t *testing.T) {
	client, _ := serveAgent(t, Allowlist{UIDs: []uint32{uint32(os.Getuid())}}, fakeEngine{})
	stream, err := client.StreamContainerLogs(t.Context(), connect.NewRequest(&nodekeepv1.StreamContainerLogsRequest{ContainerId: testID, Tail: 2}))
	if err != nil {
		t.Fatal(err)
	}
	var streams []nodekeepv1.LogStream
	for stream.Receive() {
		streams = append(streams, stream.Msg().GetStream())
	}
	if err := stream.Err(); err != nil || len(streams) != 2 || streams[1] != nodekeepv1.LogStream_LOG_STREAM_STDERR {
		t.Errorf("streams = %v, %v", streams, err)
	}

	for name, tt := range map[string]struct {
		id   string
		tail uint32
		want connect.Code
	}{
		"unknown container": {"ffffffffffff", 1, connect.CodeNotFound},
		"tail too large":    {testID, maxLogLines + 1, connect.CodeInvalidArgument},
	} {
		stream, err := client.StreamContainerLogs(t.Context(), connect.NewRequest(&nodekeepv1.StreamContainerLogsRequest{ContainerId: tt.id, Tail: tt.tail}))
		if err == nil {
			for stream.Receive() {
			}
			err = stream.Err()
		}
		if connect.CodeOf(err) != tt.want {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
	}
}

func TestAuditEventsSurviveTransport(t *testing.T) {
	client, _ := serveAgent(t, Allowlist{UIDs: []uint32{uint32(os.Getuid())}}, fakeEngine{})
	for _, call := range calls(client) {
		_ = call(t.Context())
	}
	resp, err := client.ListAuditEvents(t.Context(), connect.NewRequest(&nodekeepv1.ListAuditEventsRequest{Limit: 100}))
	if err != nil {
		t.Fatal(err)
	}
	var events []audit.Event
	for _, message := range resp.Msg.GetEvents() {
		events = append(events, audit.FromProto(message))
	}
	// One for each RPC, and the call above.
	if want := len(calls(client)) + 1; len(events) != want {
		t.Errorf("got %d events, want %d", len(events), want)
	}
	if err := audit.Verify(events); err != nil {
		t.Error(err)
	}
}
