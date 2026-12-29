package telemetry

import "time"

// States of the configuration repository.
const (
	SyncNotConfigured = "not_configured"
	SyncNotSynced     = "not_synced"
	SyncSyncing       = "syncing"
	SyncSynced        = "synced"
	SyncDirty         = "dirty"
	SyncFailed        = "failed"
)

// GitCommit describes the commit that defines the desired state.
type GitCommit struct {
	SHA       string    `json:"sha"`
	Message   string    `json:"message"`
	Author    string    `json:"author"`
	Timestamp time.Time `json:"timestamp"`
}

// GitStatus describes the configuration repository.
type GitStatus struct {
	Repository string     `json:"repository"`
	Branch     string     `json:"branch"`
	Commit     *GitCommit `json:"commit"`
	SyncState  string     `json:"sync_state"`
	// Message explains the state if it needs attention.
	Message    string     `json:"message"`
	SyncedAt   *time.Time `json:"synced_at"`
	StackCount int        `json:"stack_count"`
	// DriftCount is nil if the container engine cannot be reached.
	DriftCount *int      `json:"drift_count"`
	ObservedAt time.Time `json:"observed_at"`
}

// Results of comparing a stack with its containers.
const (
	DriftInSync  = "in_sync"
	DriftDrifted = "drifted"
	DriftMissing = "missing"
	DriftFailed  = "failed"
)

// Stack is one Compose project in the configuration repository.
type Stack struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Drift is nil if the container engine cannot be reached.
	Drift             *string  `json:"drift"`
	Message           string   `json:"message"`
	Services          []string `json:"services"`
	Images            []string `json:"images"`
	ChangeCount       int      `json:"change_count"`
	RunningContainers int      `json:"running_containers"`
	TotalContainers   int      `json:"total_containers"`
	// Scope and Role tell what the stack is for.
	Scope string `json:"scope"`
	Role  string `json:"role"`
}

// StackList is a snapshot of all stacks.
type StackList struct {
	DockerAvailable bool      `json:"docker_available"`
	CommitSHA       string    `json:"commit_sha"`
	Stacks          []Stack   `json:"stacks"`
	ObservedAt      time.Time `json:"observed_at"`
}

// States of a service in a comparison.
const (
	ServiceInSync     = "in_sync"
	ServiceDrifted    = "drifted"
	ServiceMissing    = "missing"
	ServiceUnexpected = "unexpected"
)

// Compared settings.
const (
	FieldImage       = "image"
	FieldPorts       = "ports"
	FieldMemoryLimit = "memory_limit"
	FieldCPULimit    = "cpu_limit"
	FieldEnvKeys     = "env_keys"
)

// FieldDiff holds both sides of a compared setting.
type FieldDiff struct {
	Field   string   `json:"field"`
	Changed bool     `json:"changed"`
	Desired []string `json:"desired"`
	Live    []string `json:"live"`
}

// ServiceDiff compares one service of a stack.
type ServiceDiff struct {
	Service string      `json:"service"`
	State   string      `json:"state"`
	Fields  []FieldDiff `json:"fields"`
}

// StackDiff is the detailed comparison of one stack.
type StackDiff struct {
	Stack      Stack         `json:"stack"`
	CommitSHA  string        `json:"commit_sha"`
	Services   []ServiceDiff `json:"services"`
	ObservedAt time.Time     `json:"observed_at"`
}
