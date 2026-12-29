package telemetry

import (
	"context"
	"errors"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

// ErrNoSecret is returned by a SecretStore if there is no secret at a path.
var ErrNoSecret = errors.New("no such secret")

// SecretsStatus is the state of the OpenBao server.
type SecretsStatus struct {
	Configured  bool   `json:"configured"`
	Reachable   bool   `json:"reachable"`
	Initialized bool   `json:"initialized"`
	Sealed      bool   `json:"sealed"`
	Version     string `json:"version"`
	Mount       string `json:"mount"`
	// SecretCount is nil if the secrets cannot be counted.
	SecretCount *int      `json:"secret_count"`
	Message     string    `json:"message"`
	ObservedAt  time.Time `json:"observed_at"`
}

// Secret describes a secret without its values.
type Secret struct {
	Path      string    `json:"path"`
	Scope     string    `json:"scope"`
	Target    string    `json:"target"`
	Topic     string    `json:"topic"`
	Keys      []string  `json:"keys"`
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updated_at"`
	// ReferencedBy names the stacks that mention the secret. It is nil if that is
	// unknown.
	ReferencedBy []string `json:"referenced_by"`
}

// NewSecret returns a Secret with the fields that follow from its path.
func NewSecret(path secrets.Path) Secret {
	return Secret{Path: path.String(), Scope: path.Scope, Target: path.Target, Topic: path.Topic, Keys: []string{}}
}

// How the secrets of a stack reach its containers.
const (
	// RenderNone means that the stack names no file with secrets.
	RenderNone = "none"
	// RenderEnvFile means that it names a file of the host, which somebody
	// maintains by hand.
	RenderEnvFile = "env_file"
	// RenderTmpfs means that the agent writes the file in memory on each apply,
	// from what secrets.yaml of the stack declares.
	RenderTmpfs = "tmpfs"
)

// SecretRenderSource is one secret that a stack reads. A version is nil if it
// is not known: the secret does not exist, or was not written since the host
// started.
type SecretRenderSource struct {
	Path           string `json:"path"`
	SavedVersion   *int   `json:"saved_version"`
	RunningVersion *int   `json:"running_version"`
}

// SecretRender describes how one stack gets its secrets, without any value.
type SecretRender struct {
	Stack      string `json:"stack"`
	RenderMode string `json:"render_mode"`
	// SavedVersion and RunningVersion are those of the secret that differs, or
	// else of the first one.
	SavedVersion   *int `json:"saved_version"`
	RunningVersion *int `json:"running_version"`
	// Drifted tells that the containers run with other values than the store
	// holds. Applying the stack corrects that.
	Drifted bool `json:"drifted"`
	// RenderedAt is nil if no apply has written the secrets since the host
	// started.
	RenderedAt *time.Time           `json:"rendered_at"`
	SecretKeys []string             `json:"secret_keys"`
	Sources    []SecretRenderSource `json:"sources"`
	// Message explains a secrets.yaml that cannot be used.
	Message string `json:"message"`
}

// SecretList is a snapshot of all secrets, sorted by path.
type SecretList struct {
	Secrets []Secret `json:"secrets"`
	// Renders has an entry for each stack of the configuration repository, sorted
	// by stack. It is empty if the repository cannot be read.
	Renders    []SecretRender `json:"renders"`
	ObservedAt time.Time      `json:"observed_at"`
}

// SecretStore manages secrets. It accepts values but never returns any, and its
// errors contain none. A ConflictError explains why the store cannot be used.
type SecretStore interface {
	SecretsStatus(ctx context.Context) (SecretsStatus, error)
	Secrets(ctx context.Context) (SecretList, error)
	// PutSecret stores a new version that consists of values. If expected is not
	// nil, it must be the current version, or 0 if there is no secret yet.
	PutSecret(ctx context.Context, path secrets.Path, values map[string]string, expected *int, actor string) (Secret, error)
	// DeleteSecret deletes all versions. It returns ErrNoSecret if there are none.
	DeleteSecret(ctx context.Context, path secrets.Path, actor string) error
}
