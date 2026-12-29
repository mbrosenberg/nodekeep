package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/baseline"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/imageupdate"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao"
	"github.com/mbrosenberg/nodekeep/internal/agent/posture"
	"github.com/mbrosenberg/nodekeep/internal/agent/selfupgrade"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// Limits of list requests, as documented in the contract.
const (
	defaultLogLines    = 200
	maxLogLines        = 1000
	defaultAuditEvents = 50
	maxAuditEvents     = 500
	defaultRuns        = 20
	maxRuns            = 100
	maxRequestBytes    = 64 << 10
)

// HostCollector takes snapshots of the host.
type HostCollector interface {
	Collect(ctx context.Context) (host.Status, error)
}

// Engine reads the state of the container engine and restarts containers.
type Engine interface {
	Containers(ctx context.Context) ([]docker.Container, error)
	List(ctx context.Context) ([]docker.Container, error)
	// Inspect returns the settings of a container, without the values of its
	// environment variables.
	Inspect(ctx context.Context, id string) (docker.Detail, error)
	Restart(ctx context.Context, id string) error
	Logs(ctx context.Context, id string, tail int, yield func(docker.LogLine) error) error
}

// Options are the dependencies of the agent's HTTP handler.
type Options struct {
	Health    *HealthProvider
	Host      HostCollector
	Engine    Engine
	Audit     *audit.Log
	Allowlist Allowlist
	// Runs performs operations in the background.
	Runs *runs.Tracker
	// GitOps is nil if no configuration repository is set up.
	GitOps *gitops.Engine
	// Secrets is nil if no OpenBao server is set up.
	Secrets *openbao.Client
	Scanner *posture.Scanner
	// CertificateFile is empty if no certificate is watched.
	CertificateFile string
	// Backups is nil if no restic repository is set up.
	Backups  *backup.Restic
	Updates  *posture.Updater
	Baseline *baseline.Baseline
	// ControlNetwork is the name of the network of Nodekeep and the identity
	// provider in the container engine. It is empty if there is none that other
	// containers should stay out of.
	ControlNetwork string
	// Images is nil if the agent must not ask registries for newer images.
	Images *imageupdate.Checker
	// Firewall is nil if the agent may not read or change the firewall.
	Firewall *firewall.Firewall
	// SelfUpgrade is nil if the agent cannot upgrade itself.
	SelfUpgrade *selfupgrade.Upgrader
}

// service implements the AgentService contract. RPCs without a method here
// return CodeUnimplemented.
type service struct {
	nodekeepv1connect.UnimplementedAgentServiceHandler
	Options

	engineDown      atomic.Bool
	secretsFailing  atomic.Bool
	backupsFailing  atomic.Bool
	updatesFailing  atomic.Bool
	baselineFailing atomic.Bool
	firewallFailing atomic.Bool
	// These tell that a file of the configuration repository could not be read.
	firewallFileFailing atomic.Bool
	waiversFailing      atomic.Bool
}

// newServiceHandler returns the route and handler of the AgentService.
func newServiceHandler(opts Options) (string, http.Handler) {
	return nodekeepv1connect.NewAgentServiceHandler(
		&service{Options: opts},
		connect.WithInterceptors(authorizer{}),
		connect.WithReadMaxBytes(maxRequestBytes),
	)
}

func (s *service) GetHealth(context.Context, *connect.Request[nodekeepv1.GetHealthRequest]) (*connect.Response[nodekeepv1.GetHealthResponse], error) {
	health := s.Health.Health()
	return connect.NewResponse(&nodekeepv1.GetHealthResponse{
		Status:    nodekeepv1.HealthStatus(nodekeepv1.HealthStatus_value[string(health.Status)]),
		Version:   health.Version,
		Commit:    health.Commit,
		StartTime: timestamppb.New(health.StartTime),
	}), nil
}

func (s *service) GetHostStatus(ctx context.Context, _ *connect.Request[nodekeepv1.GetHostStatusRequest]) (*connect.Response[nodekeepv1.GetHostStatusResponse], error) {
	status, err := s.Host.Collect(ctx)
	if err != nil {
		slog.Error("cannot read host status", "error", err)
		return nil, connect.NewError(connect.CodeInternal, errors.New("host status is unavailable"))
	}
	swaps := make([]*nodekeepv1.SwapDevice, 0, len(status.Swaps))
	for _, swap := range status.Swaps {
		swaps = append(swaps, &nodekeepv1.SwapDevice{Path: swap.Path, TotalBytes: swap.Total, UsedBytes: swap.Used, Zram: swap.Zram})
	}
	return connect.NewResponse(&nodekeepv1.GetHostStatusResponse{
		Hostname:      status.Hostname,
		OsName:        status.OSName,
		KernelVersion: status.KernelVersion,
		Architecture:  status.Architecture,
		BootTime:      timestamppb.New(status.ObservedAt.Add(-status.Uptime).Truncate(time.Second)),
		LoadAverage:   &nodekeepv1.LoadAverage{OneMinute: status.Load[0], FiveMinutes: status.Load[1], FifteenMinutes: status.Load[2]},
		Memory: &nodekeepv1.MemoryUsage{
			TotalBytes:     status.Memory.Total,
			AvailableBytes: status.Memory.Available,
			SwapTotalBytes: status.Memory.SwapTotal,
			SwapFreeBytes:  status.Memory.SwapFree,
		},
		Filesystems:     []*nodekeepv1.FilesystemUsage{{MountPoint: "/", TotalBytes: status.Root.Total, AvailableBytes: status.Root.Available}},
		ObserveTime:     timestamppb.New(status.ObservedAt),
		Uptime:          durationpb.New(status.Uptime),
		CpuUsagePercent: status.CPUPercent,
		CpuCount:        uint32(status.CPUCount),
		SwapDevices:     swaps,
	}), nil
}

var containerStates = map[string]nodekeepv1.ContainerState{
	"created":    nodekeepv1.ContainerState_CONTAINER_STATE_CREATED,
	"running":    nodekeepv1.ContainerState_CONTAINER_STATE_RUNNING,
	"paused":     nodekeepv1.ContainerState_CONTAINER_STATE_PAUSED,
	"restarting": nodekeepv1.ContainerState_CONTAINER_STATE_RESTARTING,
	"removing":   nodekeepv1.ContainerState_CONTAINER_STATE_REMOVING,
	"exited":     nodekeepv1.ContainerState_CONTAINER_STATE_EXITED,
	"dead":       nodekeepv1.ContainerState_CONTAINER_STATE_DEAD,
}

var containerHealth = map[string]nodekeepv1.ContainerHealth{
	"none":      nodekeepv1.ContainerHealth_CONTAINER_HEALTH_NONE,
	"starting":  nodekeepv1.ContainerHealth_CONTAINER_HEALTH_STARTING,
	"healthy":   nodekeepv1.ContainerHealth_CONTAINER_HEALTH_HEALTHY,
	"unhealthy": nodekeepv1.ContainerHealth_CONTAINER_HEALTH_UNHEALTHY,
}

func (s *service) ListContainers(ctx context.Context, _ *connect.Request[nodekeepv1.ListContainersRequest]) (*connect.Response[nodekeepv1.ListContainersResponse], error) {
	response := &nodekeepv1.ListContainersResponse{ObserveTime: timestamppb.Now()}
	containers, err := s.Engine.Containers(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Log changes only, because this RPC is polled.
	if down := err != nil; s.engineDown.Swap(down) != down {
		slog.Warn("container engine availability changed", "available", !down, "error", err)
	}
	if err != nil {
		return connect.NewResponse(response), nil
	}

	response.DockerAvailable = true
	classes := Classes(s.GitOps)
	for _, container := range containers {
		class := classes.Container(container.Stack, container.Name)
		response.Containers = append(response.Containers, &nodekeepv1.Container{
			Id:               container.ID,
			Name:             container.Name,
			Image:            container.Image,
			Status:           container.Status,
			State:            containerStates[container.State],
			Health:           containerHealth[container.Health],
			MemoryBytes:      container.MemoryBytes,
			MemoryLimitBytes: container.MemoryLimit,
			CpuPercent:       container.CPUPercent,
			CreateTime:       timestamppb.New(container.CreatedAt),
			Stack:            container.Stack,
			Service:          container.Service,
			Scope:            stackScopes[class.Scope],
			Role:             stackRoles[class.Role],
		})
	}
	return connect.NewResponse(response), nil
}

func (s *service) StreamContainerLogs(ctx context.Context, req *connect.Request[nodekeepv1.StreamContainerLogsRequest], stream *connect.ServerStream[nodekeepv1.StreamContainerLogsResponse]) error {
	tail, err := limit(req.Msg.GetTail(), defaultLogLines, maxLogLines)
	if err != nil {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("tail: %w", err))
	}
	err = s.Engine.Logs(ctx, req.Msg.GetContainerId(), tail, func(line docker.LogLine) error {
		message := &nodekeepv1.StreamContainerLogsResponse{Stream: nodekeepv1.LogStream_LOG_STREAM_STDOUT, Message: line.Message, LogTime: timestamp(line.Time)}
		if line.Stderr {
			message.Stream = nodekeepv1.LogStream_LOG_STREAM_STDERR
		}
		return stream.Send(message)
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, docker.ErrInvalidID):
		return connect.NewError(connect.CodeInvalidArgument, docker.ErrInvalidID)
	case errors.Is(err, docker.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, docker.ErrNotFound)
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		slog.Warn("cannot read container logs", "error", err)
		return connect.NewError(connect.CodeUnavailable, errors.New("container logs are unavailable"))
	}
}

func (s *service) ListAuditEvents(_ context.Context, req *connect.Request[nodekeepv1.ListAuditEventsRequest]) (*connect.Response[nodekeepv1.ListAuditEventsResponse], error) {
	count, err := limit(req.Msg.GetLimit(), defaultAuditEvents, maxAuditEvents)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("limit: %w", err))
	}
	list := s.Audit.Recent
	if req.Msg.GetNotableOnly() {
		list = s.Audit.RecentNotable
	}
	response := &nodekeepv1.ListAuditEventsResponse{}
	for _, event := range list(count) {
		response.Events = append(response.Events, audit.ToProto(event))
	}
	return connect.NewResponse(response), nil
}

func limit(requested uint32, fallback, maximum int) (int, error) {
	if requested == 0 {
		return fallback, nil
	}
	if requested > uint32(maximum) {
		return 0, fmt.Errorf("must be at most %d", maximum)
	}
	return int(requested), nil
}
