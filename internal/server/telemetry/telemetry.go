// Package telemetry describes the live state of the host as nodekeep-server
// serves it. JSON names match the schemas in api/openapi.yaml.
package telemetry

import (
	"context"
	"errors"
	"time"
)

// Errors returned by a Source.
var (
	ErrUnavailable = errors.New("host agent is unavailable")
	ErrNotFound    = errors.New("no such container")
	ErrNoStack     = errors.New("no such stack")
)

// ConflictError explains why the state of the host does not permit a request.
// The text is fit for users.
type ConflictError struct{ Reason string }

func (e *ConflictError) Error() string { return e.Reason }

// Usage describes used and free space.
type Usage struct {
	TotalBytes     uint64 `json:"total_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

// SwapUsage describes all swap devices together.
type SwapUsage struct {
	TotalBytes uint64 `json:"total_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
	Zram       bool   `json:"zram"`
}

// Host is a snapshot of host resource usage.
type Host struct {
	Hostname      string     `json:"hostname"`
	OS            string     `json:"os"`
	Kernel        string     `json:"kernel"`
	Arch          string     `json:"arch"`
	UptimeSeconds int64      `json:"uptime_seconds"`
	CPUPercent    float64    `json:"cpu_percent"`
	CPUCount      int        `json:"cpu_count"`
	LoadAverage   [3]float64 `json:"load_average"`
	Memory        Usage      `json:"memory"`
	Swap          SwapUsage  `json:"swap"`
	RootDisk      Usage      `json:"root_disk"`
	ObservedAt    time.Time  `json:"observed_at"`
}

// ContainerList is a snapshot of all containers.
type ContainerList struct {
	DockerAvailable bool        `json:"docker_available"`
	Containers      []Container `json:"containers"`
	ObservedAt      time.Time   `json:"observed_at"`
}

// Container groups.
const (
	GroupApplication = "application"
	GroupPlatform    = "platform"
)

// Container is the observed state of one container.
type Container struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Image            string    `json:"image"`
	Status           string    `json:"status"`
	State            string    `json:"state"`
	Health           string    `json:"health"`
	MemoryBytes      *uint64   `json:"memory_bytes"`
	MemoryLimitBytes *uint64   `json:"memory_limit_bytes"`
	CPUPercent       *float64  `json:"cpu_percent"`
	CreatedAt        time.Time `json:"created_at"`
	Stack            string    `json:"stack"`
	Service          string    `json:"service"`
	// Group tells launcher applications from the platform. The agent does not
	// know the launcher, so the Source of nodekeep-server sets it.
	Group string `json:"group"`
}

// LogLine is one line of container output.
type LogLine struct {
	Timestamp *time.Time `json:"timestamp"`
	Stream    string     `json:"stream"`
	Message   string     `json:"message"`
}

// Source provides live state.
type Source interface {
	Host(ctx context.Context) (Host, error)
	Containers(ctx context.Context) (ContainerList, error)
	// Logs returns the last tail lines of a container, oldest first.
	Logs(ctx context.Context, containerID string, tail int) ([]LogLine, error)
	Git(ctx context.Context) (GitStatus, error)
	Stacks(ctx context.Context) (StackList, error)
	// StackDiff compares one stack. It returns ErrNoStack if there is none with
	// that name.
	StackDiff(ctx context.Context, name string) (StackDiff, error)
}
