package telemetry

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

const testID = "0123456789abcdef"

var observed = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

type fakeHost struct{}

func (fakeHost) Collect(context.Context) (host.Status, error) {
	return host.Status{
		Hostname: "node.example.net", OSName: "Debian 13", KernelVersion: "6.12.0", Architecture: "arm64",
		Uptime: time.Hour, Load: [3]float64{1, 2, 3}, CPUPercent: 12, CPUCount: 4,
		Memory:     host.Memory{Total: 100, Available: 60},
		Swaps:      []host.Swap{{Path: "/dev/zram0", Total: 50, Used: 5, Zram: true}, {Path: "/swapfile", Total: 50, Used: 1}},
		Root:       host.Filesystem{Total: 1000, Available: 900},
		ObservedAt: observed,
	}, nil
}

type fakeEngine struct{}

func (fakeEngine) Containers(context.Context) ([]docker.Container, error) {
	used := uint64(74)
	return []docker.Container{{
		ID: testID, Name: "budget-web", Image: "demo/budget:1.4.2", Status: "Up 2 days", State: "running", Health: "none",
		Stack: "budget", Service: "web", CreatedAt: observed, MemoryBytes: &used,
	}, {ID: "other", State: "new state", Health: "new health", CreatedAt: observed}}, nil
}

func (fakeEngine) Logs(_ context.Context, id string, _ int, yield func(docker.LogLine) error) error {
	if id != testID {
		return docker.ErrNotFound
	}
	return errors.Join(yield(docker.LogLine{Time: observed, Message: "one"}), yield(docker.LogLine{Stderr: true, Message: "two"}))
}

func (fakeEngine) List(context.Context) ([]docker.Container, error) {
	return []docker.Container{{ID: testID, Name: "budget-web", Stack: "budget", Service: "web"}}, nil
}

func (fakeEngine) Inspect(context.Context, string) (docker.Detail, error) {
	return docker.Detail{Image: "demo/budget:1.4.2", State: "running"}, nil
}

func (fakeEngine) Restart(context.Context, string) error { return nil }

func groupOf(stack string) string {
	if stack == "budget" {
		return GroupApplication
	}
	return GroupPlatform
}

func newAgentSource(t *testing.T) *AgentSource {
	t.Helper()
	return serve(t, agent.Options{Runs: runs.NewTracker()})
}

// serve runs an agent and fills in what the tests have in common.
func serve(t *testing.T, opts agent.Options) *AgentSource {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.sock")
	listener, err := agent.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	opts.Health, opts.Host, opts.Engine = agent.NewHealthProvider(version.Info{}, time.Now()), fakeHost{}, fakeEngine{}
	opts.Audit = audit.NewLog(slog.New(slog.NewTextHandler(io.Discard, nil)), 8)
	opts.Allowlist = agent.Allowlist{UIDs: []uint32{uint32(os.Getuid())}}
	srv := agent.NewServer(opts)
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() {
		_ = srv.Close()
		opts.Runs.Close(context.Background())
	})
	return NewAgentSource(agentclient.New(path), groupOf)
}

func TestAgentSource(t *testing.T) {
	source := newAgentSource(t)

	gotHost, err := source.Host(t.Context())
	wantHost := Host{
		Hostname: "node.example.net", OS: "Debian 13", Kernel: "6.12.0", Arch: "arm64", UptimeSeconds: 3600,
		CPUPercent: 12, CPUCount: 4, LoadAverage: [3]float64{1, 2, 3},
		Memory: Usage{TotalBytes: 100, UsedBytes: 40, AvailableBytes: 60}, Swap: SwapUsage{TotalBytes: 100, UsedBytes: 6},
		RootDisk: Usage{TotalBytes: 1000, UsedBytes: 100, AvailableBytes: 900}, ObservedAt: observed,
	}
	if err != nil || gotHost != wantHost {
		t.Errorf("Host() = %+v, %v; want %+v", gotHost, err, wantHost)
	}

	list, err := source.Containers(t.Context())
	if err != nil || !list.DockerAvailable || len(list.Containers) != 2 {
		t.Fatalf("Containers() = %+v, %v", list, err)
	}
	used := uint64(74)
	want := Container{
		ID: testID, Name: "budget-web", Image: "demo/budget:1.4.2", Status: "Up 2 days", State: "running", Health: "none",
		Stack: "budget", Service: "web", CreatedAt: observed, MemoryBytes: &used,
		Group: GroupApplication, Scope: ScopeApp, Role: "app",
	}
	if !reflect.DeepEqual(list.Containers[0], want) {
		t.Errorf("container = %+v, want %+v", list.Containers[0], want)
	}
	if other := list.Containers[1]; other.Group != GroupPlatform {
		t.Errorf("group of a container without a stack = %q, want %q", other.Group, GroupPlatform)
	}
	if other := list.Containers[1]; other.State != "unknown" || other.Health != "unknown" {
		t.Errorf("unrecognized state = %q, health = %q; want unknown", other.State, other.Health)
	}

	lines, err := source.Logs(t.Context(), testID, 10)
	if wantLines := []LogLine{{&observed, "stdout", "one"}, {nil, "stderr", "two"}}; err != nil || !reflect.DeepEqual(lines, wantLines) {
		t.Errorf("Logs() = %+v, %v; want %+v", lines, err, wantLines)
	}
	if _, err := source.Logs(t.Context(), "ffffffffffff", 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("Logs() of an unknown container = %v, want ErrNotFound", err)
	}
}

func TestAgentSourceWithoutAgent(t *testing.T) {
	source := NewAgentSource(agentclient.New(filepath.Join(t.TempDir(), "none.sock")), groupOf)
	_, hostErr := source.Host(t.Context())
	_, listErr := source.Containers(t.Context())
	_, logsErr := source.Logs(t.Context(), testID, 1)
	for _, err := range []error{hostErr, listErr, logsErr} {
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("error = %v, want ErrUnavailable", err)
		}
	}
}

type countingSource struct {
	Source
	calls atomic.Int64
	git   int
	err   error
}

func (s *countingSource) Git(context.Context) (GitStatus, error) {
	s.git++
	return GitStatus{}, nil
}

func (s *countingSource) Host(context.Context) (Host, error) {
	s.calls.Add(1)
	return Host{Hostname: "node.example.net"}, s.err
}

func (s *countingSource) Containers(context.Context) (ContainerList, error) {
	return ContainerList{}, nil
}

func TestCache(t *testing.T) {
	source := &countingSource{}
	cache := NewCache(source, time.Hour)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if got, err := cache.Host(t.Context()); err != nil || got.Hostname == "" {
				t.Errorf("Host() = %+v, %v", got, err)
			}
		})
	}
	wg.Wait()
	if got := source.calls.Load(); got != 1 {
		t.Errorf("source was called %d times, want once", got)
	}

	failing := &countingSource{err: ErrUnavailable}
	cache = NewCache(failing, time.Hour)
	for range 2 {
		if _, err := cache.Host(t.Context()); !errors.Is(err, ErrUnavailable) {
			t.Errorf("Host() = %v, want ErrUnavailable", err)
		}
	}
	if got := failing.calls.Load(); got != 2 {
		t.Errorf("errors were cached: %d calls, want 2", got)
	}
}
