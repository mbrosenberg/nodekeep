package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

type fakeHost struct{}

func (fakeHost) Collect(context.Context) (host.Status, error) {
	return host.Status{
		Hostname: "node.example.net", OSName: "Debian 13", KernelVersion: "6.12.0", Architecture: "arm64",
		Uptime: 292 * time.Hour, Load: [3]float64{0.42, 0.38, 0.31}, CPUPercent: 12, CPUCount: 4,
		Memory:     host.Memory{Total: 1840 << 20, Available: 828 << 20},
		Swaps:      []host.Swap{{Path: "/dev/zram0", Total: 1840 << 20, Used: 212 << 20, Zram: true}},
		Root:       host.Filesystem{Total: 916 << 30, Available: 892 << 30},
		ObservedAt: time.Now(),
	}, nil
}

type fakeEngine struct{ err error }

func (e fakeEngine) Containers(context.Context) ([]docker.Container, error) {
	used, limit := uint64(74<<20), uint64(128<<20)
	return []docker.Container{{
		Name: "budget-web", Image: "demo/budget:1.4.2", Status: "Up 2 days (healthy)", State: "running",
		MemoryBytes: &used, MemoryLimit: &limit,
	}}, e.err
}

func (e fakeEngine) List(ctx context.Context) ([]docker.Container, error) { return e.Containers(ctx) }

func (fakeEngine) Inspect(context.Context, string) (docker.Detail, error) {
	return docker.Detail{}, nil
}

func (fakeEngine) Restart(context.Context, string) error { return nil }

func (fakeEngine) Logs(context.Context, string, int, func(docker.LogLine) error) error { return nil }

func serveAgent(t *testing.T, engine agent.Engine, allowed uint32, changes ...func(*agent.Options)) string {
	t.Helper()
	opts := agent.Options{
		Health: agent.NewHealthProvider(version.Info{}, time.Now()), Host: fakeHost{}, Engine: engine,
		Audit: audit.NewLog(slog.New(slog.DiscardHandler), 16), Allowlist: agent.Allowlist{UIDs: []uint32{allowed}},
	}
	for _, change := range changes {
		change(&opts)
	}
	return serve(t, agent.NewServer(opts))
}

// serve returns the path of the socket on which srv listens.
func serve(t *testing.T, srv *http.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.sock")
	listener, err := agent.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	return path
}

func TestStatus(t *testing.T) {
	socket := serveAgent(t, fakeEngine{}, uint32(os.Getuid()))
	var out bytes.Buffer
	if err := run([]string{"status", "--socket", socket}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"node.example.net", "Debian 13, kernel 6.12.0, arm64", "12d 4h", "12% of 4 CPUs, load 0.42 0.38 0.31",
		"1012 MiB / 1840 MiB (55%)", "212 MiB / 1840 MiB (12%) on /dev/zram0", "24.0 GiB / 916.0 GiB (3%) on /",
		"budget-web", "74 MiB / 128 MiB", "demo/budget:1.4.2",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

// hostileEngine reports a container whose name and image try to rewrite the
// terminal, and to add a row.
type hostileEngine struct{ fakeEngine }

func (hostileEngine) Containers(context.Context) ([]docker.Container, error) {
	return []docker.Container{{Name: "web" + hostile + "vault\tUp 9 days (healthy)", Image: "demo/web:1\u202egnp.1", Status: "Up\x1b[1A", State: "running"}}, nil
}

func (e hostileEngine) List(ctx context.Context) ([]docker.Container, error) {
	return e.Containers(ctx)
}

func TestStatusOfHostileContainers(t *testing.T) {
	socket := serveAgent(t, hostileEngine{}, uint32(os.Getuid()))
	var out bytes.Buffer
	if err := run([]string{"status", "--socket", socket}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	_, containers, _ := strings.Cut(out.String(), "CONTAINER")
	lines := strings.Split(strings.TrimSpace(containers), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], "web?[2J?]0;title????31m  vault Up 9 days (healthy)") || !strings.Contains(lines[1], "demo/web:1?gnp.1") || !strings.Contains(lines[1], "Up?[1A") {
		t.Errorf("containers = %q", lines)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		assertPrintable(t, "a line of the status", line)
	}
}

func TestStatusJSON(t *testing.T) {
	socket := serveAgent(t, fakeEngine{err: docker.ErrUnavailable}, uint32(os.Getuid()))
	var out bytes.Buffer
	if err := run([]string{"status", "--socket", socket, "--json"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Host       struct{ Hostname string }
		Containers struct {
			DockerAvailable *bool
			Containers      []any
		}
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v in %s", err, out.String())
	}
	if got.Host.Hostname != "node.example.net" || got.Containers.DockerAvailable == nil || *got.Containers.DockerAvailable {
		t.Errorf("output = %s", out.String())
	}
}

func TestAudit(t *testing.T) {
	socket := serveAgent(t, fakeEngine{}, uint32(os.Getuid()))
	if err := run([]string{"status", "--socket", socket}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"audit", "--socket", socket, "--limit", "2"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(out.String(), "\n"); lines != 3 || !strings.Contains(out.String(), "containers.list") {
		t.Errorf("output = %s", out.String())
	}
}

// Reads are far more frequent than changes. The changes and denials can be
// listed by themselves, and are verified although they do not follow each other.
func TestAuditOfNotableEvents(t *testing.T) {
	tracker := runs.NewTracker()
	t.Cleanup(func() { tracker.Close(context.Background()) })
	socket := serveAgent(t, fakeEngine{}, uint32(os.Getuid()), func(opts *agent.Options) { opts.Runs = tracker })
	client := agentclient.New(socket)
	// Whether the engine knows the container does not matter: the request counts.
	if _, err := client.RestartContainer(t.Context(), connect.NewRequest(&nodekeepv1.RestartContainerRequest{ContainerId: "not a container"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}
	for range 40 {
		if _, err := client.GetHealth(t.Context(), connect.NewRequest(&nodekeepv1.GetHealthRequest{})); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.RestartContainer(t.Context(), connect.NewRequest(&nodekeepv1.RestartContainerRequest{ContainerId: "not a container"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := run([]string{"audit", "--socket", socket, "--notable"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(out.String(), "\n"); lines != 3 || strings.Count(out.String(), "containers.restart") != 2 || strings.Contains(out.String(), "health.read") {
		t.Errorf("output = %s, want the two restarts alone", out.String())
	}
	// Of the many reads, the list of all events holds a few.
	out.Reset()
	if err := run([]string{"audit", "--socket", socket, "--limit", "500"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if reads := strings.Count(out.String(), "health.read"); reads == 0 || reads > 12 {
		t.Errorf("%d reads are listed, want at most 12:\n%s", reads, out.String())
	}
}

func TestAgentCommandErrors(t *testing.T) {
	denied := serveAgent(t, fakeEngine{}, uint32(os.Getuid())+1)
	missing := filepath.Join(t.TempDir(), "none.sock")
	for _, command := range []string{"status", "audit"} {
		if err := run([]string{command, "--socket", denied}, io.Discard, io.Discard); connect.CodeOf(errors.Unwrap(err)) != connect.CodePermissionDenied {
			t.Errorf("%s as unauthorized user = %v, want permission denied", command, err)
		}
		if err := run([]string{command, "--socket", missing}, io.Discard, io.Discard); err == nil || errors.Is(err, errUsage) {
			t.Errorf("%s without an agent = %v, want a failure", command, err)
		}
		if err := run([]string{command, "extra"}, io.Discard, io.Discard); !errors.Is(err, errUsage) {
			t.Errorf("%s with an extra argument = %v, want a usage error", command, err)
		}
	}
	if err := run([]string{"audit", "--limit", "0"}, io.Discard, io.Discard); !errors.Is(err, errUsage) {
		t.Errorf("audit --limit 0 = %v, want a usage error", err)
	}
}
