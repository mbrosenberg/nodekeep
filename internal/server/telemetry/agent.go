package telemetry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// agentTimeout bounds each call to the agent.
const agentTimeout = 10 * time.Second

// AgentSource reads live state from nodekeep-agent.
type AgentSource struct {
	client  nodekeepv1connect.AgentServiceClient
	groupOf func(stack string) string
}

// NewAgentSource returns a source that calls client. groupOf returns the group
// of the containers in a Compose project.
func NewAgentSource(client nodekeepv1connect.AgentServiceClient, groupOf func(stack string) string) *AgentSource {
	return &AgentSource{client: client, groupOf: groupOf}
}

// translate maps an RPC error to an error of this package.
func translate(err error) error {
	switch connect.CodeOf(err) {
	case connect.CodeNotFound:
		return ErrNotFound
	case connect.CodeInvalidArgument:
		return ErrInvalid
	case connect.CodeAborted, connect.CodeFailedPrecondition:
		var known *connect.Error
		if errors.As(err, &known) {
			return &ConflictError{runs.Sentence(known.Message())}
		}
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

// translateAs is like translate, but returns notFound instead of ErrNotFound.
func translateAs(err, notFound error) error {
	if err = translate(err); errors.Is(err, ErrNotFound) {
		return notFound
	}
	return err
}

// Host implements Source.
func (s *AgentSource) Host(ctx context.Context) (Host, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetHostStatus(ctx, connect.NewRequest(&nodekeepv1.GetHostStatusRequest{}))
	if err != nil {
		return Host{}, translate(err)
	}
	status := resp.Msg
	memory, load := status.GetMemory(), status.GetLoadAverage()
	host := Host{
		Hostname:      status.GetHostname(),
		OS:            status.GetOsName(),
		Kernel:        status.GetKernelVersion(),
		Arch:          status.GetArchitecture(),
		UptimeSeconds: status.GetUptime().GetSeconds(),
		CPUPercent:    status.GetCpuUsagePercent(),
		CPUCount:      int(status.GetCpuCount()),
		LoadAverage:   [3]float64{load.GetOneMinute(), load.GetFiveMinutes(), load.GetFifteenMinutes()},
		Memory:        usage(memory.GetTotalBytes(), memory.GetAvailableBytes()),
		ObservedAt:    status.GetObserveTime().AsTime(),
	}
	for _, disk := range status.GetFilesystems() {
		if disk.GetMountPoint() == "/" {
			host.RootDisk = usage(disk.GetTotalBytes(), disk.GetAvailableBytes())
		}
	}
	devices := status.GetSwapDevices()
	host.Swap.Zram = len(devices) > 0
	for _, device := range devices {
		host.Swap.TotalBytes += device.GetTotalBytes()
		host.Swap.UsedBytes += device.GetUsedBytes()
		host.Swap.Zram = host.Swap.Zram && device.GetZram()
	}
	return host, nil
}

func usage(total, available uint64) Usage {
	return Usage{TotalBytes: total, AvailableBytes: available, UsedBytes: total - min(available, total)}
}

// Containers implements Source.
func (s *AgentSource) Containers(ctx context.Context) (ContainerList, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.ListContainers(ctx, connect.NewRequest(&nodekeepv1.ListContainersRequest{}))
	if err != nil {
		return ContainerList{}, translate(err)
	}
	list := ContainerList{
		DockerAvailable: resp.Msg.GetDockerAvailable(),
		Containers:      make([]Container, 0, len(resp.Msg.GetContainers())),
		ObservedAt:      resp.Msg.GetObserveTime().AsTime(),
	}
	for _, item := range resp.Msg.GetContainers() {
		scope, role := classFrom(item.GetScope(), item.GetRole(), item.GetStack(), item.GetName())
		list.Containers = append(list.Containers, Container{
			ID:               item.GetId(),
			Name:             item.GetName(),
			Image:            item.GetImage(),
			Status:           item.GetStatus(),
			State:            enumName(item.GetState(), "CONTAINER_STATE_"),
			Health:           enumName(item.GetHealth(), "CONTAINER_HEALTH_"),
			MemoryBytes:      item.MemoryBytes,
			MemoryLimitBytes: item.MemoryLimitBytes,
			CPUPercent:       item.CpuPercent,
			CreatedAt:        item.GetCreateTime().AsTime(),
			Stack:            item.GetStack(),
			Service:          item.GetService(),
			Group:            s.groupOf(item.GetStack()),
			Scope:            scope,
			Role:             role,
		})
	}
	return list, nil
}

// enumName turns CONTAINER_STATE_RUNNING into "running", and the unspecified
// value and values of newer agents into "unknown".
func enumName(value fmt.Stringer, prefix string) string { return enumNameOr(value, prefix, "unknown") }

// enumNameOr is like enumName, but returns fallback instead of "unknown".
func enumNameOr(value fmt.Stringer, prefix, fallback string) string {
	name, ok := strings.CutPrefix(value.String(), prefix)
	if !ok || name == "UNSPECIFIED" {
		return fallback
	}
	return strings.ToLower(name)
}

// classFrom returns the scope and the role that the agent reports for a stack,
// or for a container of it. An older agent reports neither, and then the names
// decide, as they do for the agent.
func classFrom(scope nodekeepv1.StackScope, role nodekeepv1.StackRole, stack, container string) (string, string) {
	fallbackScope, fallbackRole := Class(stack, container)
	// The names of the roles have hyphens: "secret-store".
	return enumNameOr(scope, "STACK_SCOPE_", fallbackScope), strings.ReplaceAll(enumNameOr(role, "STACK_ROLE_", fallbackRole), "_", "-")
}

// optionalTime returns nil if the time is not known.
func optionalTime(at *timestamppb.Timestamp) *time.Time {
	if at == nil {
		return nil
	}
	result := at.AsTime()
	return &result
}

// Logs implements Source.
func (s *AgentSource) Logs(ctx context.Context, containerID string, tail int) ([]LogLine, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	stream, err := s.client.StreamContainerLogs(ctx, connect.NewRequest(&nodekeepv1.StreamContainerLogsRequest{ContainerId: containerID, Tail: uint32(tail)}))
	if err != nil {
		return nil, translate(err)
	}
	defer stream.Close()
	lines := []LogLine{}
	for stream.Receive() {
		message := stream.Msg()
		line := LogLine{Stream: "stdout", Message: message.GetMessage(), Timestamp: optionalTime(message.GetLogTime())}
		if message.GetStream() == nodekeepv1.LogStream_LOG_STREAM_STDERR {
			line.Stream = "stderr"
		}
		lines = append(lines, line)
	}
	if err := stream.Err(); err != nil {
		return nil, translate(err)
	}
	return lines, nil
}
