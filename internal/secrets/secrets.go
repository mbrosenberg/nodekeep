// Package secrets defines how secrets are named and what they may contain. The
// agent and the server check the same rules, which api/openapi.yaml and
// proto/nodekeep/v1/agent.proto document.
package secrets

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Mount is the path of the secrets engine, and the first part of every path.
const Mount = "secret"

// Scopes of secrets.
const (
	ScopePlatform = "platform"
	ScopeApps     = "apps"
)

// Limits of a secret.
const (
	MaxKeys       = 64
	MaxValueBytes = 16 << 10
	MaxTotalBytes = 48 << 10
)

// Errors that explain why a secret is not acceptable. None of them quotes the
// input: a value could have ended up in the wrong field.
var (
	ErrInvalidPath = errors.New("a secret is named secret/platform/<service>/<topic> or secret/apps/<app>/<topic>, with up to 64 lowercase letters, digits, hyphens, and underscores in each part")
	ErrInvalidKey  = errors.New("a key consists of up to 128 uppercase letters, digits, and underscores, and starts with a letter")
	ErrKeyCount    = fmt.Errorf("a secret has 1 to %d keys", MaxKeys)
	ErrValueSize   = fmt.Errorf("a value has 1 to %d bytes, and all values together have at most %d bytes", MaxValueBytes, MaxTotalBytes)
)

var (
	validSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	validKey     = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,127}$`)
)

// Path names a secret.
type Path struct {
	Scope string
	// Target is the service or application that the secret belongs to.
	Target string
	// Topic tells what the secret is for.
	Topic string
}

// String returns the complete path, such as secret/apps/budget/db.
func (p Path) String() string { return Mount + "/" + p.Relative() }

// Relative returns the path within the secrets engine.
func (p Path) Relative() string { return strings.Join([]string{p.Scope, p.Target, p.Topic}, "/") }

// Check returns ErrInvalidPath unless the path is one that Nodekeep manages.
func (p Path) Check() error {
	if (p.Scope != ScopePlatform && p.Scope != ScopeApps) || !ValidSegment(p.Target) || !ValidSegment(p.Topic) {
		return ErrInvalidPath
	}
	return nil
}

// ValidSegment reports whether text can be the target or topic of a path.
func ValidSegment(text string) bool { return validSegment.MatchString(text) }

// ValidKey reports whether text can be a key of a secret.
func ValidKey(text string) bool { return validKey.MatchString(text) }

// ParsePath reads a complete path, such as secret/apps/budget/db. It returns
// ErrInvalidPath for everything else, including the path of the HTTP API with
// data/ in it.
func ParsePath(text string) (Path, error) {
	parts := strings.Split(text, "/")
	if len(parts) != 4 || parts[0] != Mount {
		return Path{}, ErrInvalidPath
	}
	path := Path{Scope: parts[1], Target: parts[2], Topic: parts[3]}
	return path, path.Check()
}

// CheckValues returns an error unless values can be the content of a secret.
func CheckValues(values map[string]string) error {
	if len(values) == 0 || len(values) > MaxKeys {
		return ErrKeyCount
	}
	total := 0
	for key, value := range values {
		if !validKey.MatchString(key) {
			return ErrInvalidKey
		}
		if total += len(value); value == "" || len(value) > MaxValueBytes || total > MaxTotalBytes {
			return ErrValueSize
		}
	}
	return nil
}
