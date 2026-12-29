package agent

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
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
	return []docker.Container{{ID: testID, Name: "budget-web", State: "running", Health: "healthy", MemoryBytes: &used}}, e.err
}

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

// serveAgent runs an agent on a real Unix socket, so that the kernel reports the
// credentials of this test process.
func serveAgent(t *testing.T, allowlist Allowlist, engine Engine) (nodekeepv1connect.AgentServiceClient, *audit.Log) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.sock")
	listener, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	log := audit.NewLog(slog.New(slog.NewJSONHandler(io.Discard, nil)), 64)
	srv := NewServer(Options{
		Health:    NewHealthProvider(version.Info{Version: "1.2.3"}, time.Now()),
		Host:      fakeHost{},
		Engine:    engine,
		Audit:     log,
		Allowlist: allowlist,
	})
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	return agentclient.New(path), log
}

// calls invokes every RPC of the contract.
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
	}
}

func TestAuthorizedPeer(t *testing.T) {
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	for name, allowlist := range map[string]Allowlist{"by user": {UIDs: []uint32{uid}}, "by group": {GIDs: []uint32{gid}}} {
		t.Run(name, func(t *testing.T) {
			client, log := serveAgent(t, allowlist, fakeEngine{})
			for action, call := range calls(client) {
				err := call(t.Context())
				if action == "apps.status.read" {
					// Permitted, but not available before M2.
					if connect.CodeOf(err) != connect.CodeUnimplemented {
						t.Errorf("%s = %v, want unimplemented", action, err)
					}
				} else if err != nil {
					t.Errorf("%s = %v, want success", action, err)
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
	if len(events) != 7 {
		t.Errorf("got %d events, want 7", len(events))
	}
	if err := audit.Verify(events); err != nil {
		t.Error(err)
	}
}
