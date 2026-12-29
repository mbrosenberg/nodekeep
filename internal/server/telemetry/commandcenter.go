package telemetry

import "time"

// Checks of the confinement of a container, in the order in which a source
// reports them.
var HardeningChecks = []string{
	"non_root", "not_privileged", "read_only_rootfs", "no_docker_sock", "caps_dropped",
	"no_new_privileges", "memory_limit_set", "isolated_from_control_net", "no_public_ports",
}

// HardeningFact is the result of one check for one container.
type HardeningFact struct {
	Check  string `json:"check"`
	Passed bool   `json:"passed"`
	// Expected tells that the check did not pass, and that the role of the stack
	// requires that. Such a fact is not a finding.
	Expected bool `json:"expected"`
	// Reason explains why the check did not pass, or why that is expected.
	Reason string `json:"reason"`
}

// ContainerHardening holds the facts about one container.
type ContainerHardening struct {
	ContainerID   string          `json:"container_id"`
	ContainerName string          `json:"container_name"`
	Stack         string          `json:"stack"`
	Scope         string          `json:"scope"`
	Role          string          `json:"role"`
	Facts         []HardeningFact `json:"facts"`
	// FindingCount is the number of facts that neither passed nor are expected.
	FindingCount int `json:"finding_count"`
}

// HardeningList is a snapshot of the confinement of all containers, sorted by
// name.
type HardeningList struct {
	DockerAvailable bool                 `json:"docker_available"`
	Containers      []ContainerHardening `json:"containers"`
	ObservedAt      time.Time            `json:"observed_at"`
}

// Results of asking a registry about an image.
const (
	// ImageUnknown means that the registry was not asked yet.
	ImageUnknown   = "unknown"
	ImageCurrent   = "current"
	ImageAvailable = "available"
	// ImagePinned means that the reference names a digest.
	ImagePinned = "pinned"
	ImageFailed = "failed"
)

// ImageUpdate tells whether there is a newer image for a service, or for
// containers without one.
type ImageUpdate struct {
	Image          string   `json:"image"`
	Stack          string   `json:"stack"`
	Service        string   `json:"service"`
	ContainerNames []string `json:"container_names"`
	Scope          string   `json:"scope"`
	CurrentTag     string   `json:"current_tag"`
	// AvailableTag is nil if there is no update.
	AvailableTag    *string `json:"available_tag"`
	UpdateAvailable bool    `json:"update_available"`
	Status          string  `json:"status"`
	Message         string  `json:"message"`
	// CheckedAt is nil if the registry was not asked yet.
	CheckedAt *time.Time `json:"checked_at"`
	// Managed tells that the configuration repository defines the image, so that
	// its tag can be changed there.
	Managed bool `json:"managed"`
}

// ImageUpdateList is a snapshot of the updates of all images in use, sorted by
// stack, service, and image.
type ImageUpdateList struct {
	// Enabled is false if the host agent asks no registry.
	Enabled         bool          `json:"enabled"`
	DockerAvailable bool          `json:"docker_available"`
	Updates         []ImageUpdate `json:"updates"`
	ObservedAt      time.Time     `json:"observed_at"`
}

// ImageChange is the change of the tag of the image of one service in the
// configuration repository.
type ImageChange struct {
	Stack   string `json:"stack"`
	Service string `json:"service"`
	// Path is the Compose file within the repository, and Line the line that
	// names the image, starting at 1.
	Path          string `json:"path"`
	Line          int    `json:"line"`
	CurrentImage  string `json:"current_image"`
	ProposedImage string `json:"proposed_image"`
	CommitSHA     string `json:"commit_sha"`
	// HasRemote tells that the repository has a remote, to which the change is
	// published.
	HasRemote bool `json:"has_remote"`
}

// How the firewall of the host relates to firewall.yaml.
const (
	FirewallSynced  = "synced"
	FirewallPending = "pending"
	FirewallDrifted = "drifted"
	// FirewallUnmanaged means that the configuration repository has no
	// firewall.yaml.
	FirewallUnmanaged = "unmanaged"
	// FirewallUnknown means that the two cannot be compared: the firewall or the
	// file cannot be read.
	FirewallUnknown = "unknown"
)

// FirewallRule is one rule of the firewall, or of firewall.yaml.
type FirewallRule struct {
	// Port is "443", a range "8000:8100", or a list "80,443". Empty means every
	// port.
	Port string `json:"port"`
	// Proto is "tcp", "udp", or empty for both.
	Proto     string `json:"proto"`
	Direction string `json:"direction"`
	// Source is an address or a network. Empty means every address.
	Source  string `json:"source"`
	Action  string `json:"action"`
	Comment string `json:"comment"`
	// Protected tells that the rule permits incoming connections to a port of
	// the SSH server. Nodekeep never removes such a rule.
	Protected bool   `json:"protected"`
	Interface string `json:"interface"`
	// Spec is the rule as the firewall prints it. Only rules of the host have it.
	Spec string `json:"spec"`
	// Managed is false for a rule of the host in a form that Nodekeep shows and
	// leaves alone.
	Managed bool `json:"managed"`
}

// FirewallChange is one step that an apply would perform.
type FirewallChange struct {
	Kind string `json:"kind"`
	// Rule is the rule to add or remove, and Policy the new default. The one that
	// does not belong to the kind is nil.
	Rule   *FirewallRule `json:"rule"`
	Policy *string       `json:"policy"`
}

// FirewallDesired is the content of firewall.yaml.
type FirewallDesired struct {
	DefaultIncoming string         `json:"default_incoming"`
	DefaultOutgoing string         `json:"default_outgoing"`
	Rules           []FirewallRule `json:"rules"`
}

// Firewall describes the firewall of the host, and how it differs from
// firewall.yaml in the configuration repository.
type Firewall struct {
	ToolStatus
	Enabled bool `json:"enabled"`
	// DefaultIncoming and DefaultOutgoing are nil if they are not known, which is
	// so while the firewall is off.
	DefaultIncoming *string        `json:"default_incoming"`
	DefaultOutgoing *string        `json:"default_outgoing"`
	Rules           []FirewallRule `json:"rules"`
	SSHPorts        []int          `json:"ssh_ports"`
	SyncState       string         `json:"sync_state"`
	// Desired is nil if there is no firewall.yaml that can be used.
	Desired *FirewallDesired `json:"desired"`
	// DesiredMessage explains why firewall.yaml cannot be used, or why an apply
	// would refuse it.
	DesiredMessage string `json:"desired_message"`
	// Changes are what an apply would do, in its order.
	Changes    []FirewallChange `json:"changes"`
	CommitSHA  string           `json:"commit_sha"`
	ObservedAt time.Time        `json:"observed_at"`
}

// UpgradeResult is the last upgrade of Nodekeep that this host has started.
type UpgradeResult struct {
	// AgentRunID is the ID under which nodekeep-agent started the upgrade.
	AgentRunID string `json:"-"`
	// Status is a status of a run: running, succeeded, or failed.
	Status          string    `json:"status"`
	TargetVersion   string    `json:"target_version"`
	PreviousVersion string    `json:"previous_version"`
	Actor           string    `json:"actor"`
	StartedAt       time.Time `json:"started_at"`
	// FinishedAt is nil while the upgrade is in progress.
	FinishedAt *time.Time `json:"finished_at"`
	Message    string     `json:"message"`
}

// SelfUpgrade compares the version of Nodekeep on this host with the latest
// release.
type SelfUpgrade struct {
	// Status tells whether the host can upgrade itself.
	ToolStatus
	CurrentVersion string `json:"current_version"`
	// LatestVersion is nil if the latest release is not known.
	LatestVersion   *string    `json:"latest_version"`
	UpdateAvailable bool       `json:"update_available"`
	ReleaseURL      string     `json:"release_url"`
	ReleaseNotes    string     `json:"release_notes"`
	PublishedAt     *time.Time `json:"published_at"`
	// CheckedAt is nil if the releases were not read yet.
	CheckedAt   *time.Time     `json:"checked_at"`
	LastUpgrade *UpgradeResult `json:"last_upgrade"`
}
