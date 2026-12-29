package demo

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// maxSecrets bounds the memory that visitors of a public demo can use.
const maxSecrets = 100

// openbaoVersion is the version of the synthetic OpenBao server.
const openbaoVersion = "2.7.4"

// secret describes a synthetic secret. There are no values, not even made-up
// ones.
type secret struct {
	path    secrets.Path
	keys    []string
	version int
	age     time.Duration
	// stacks mention the secret in their Compose file.
	stacks []string
}

const day = 24 * time.Hour

var demoSecrets = []secret{
	{path: secrets.Path{Scope: secrets.ScopePlatform, Target: "traefik", Topic: "cloudflare"}, keys: []string{"CF_DNS_API_TOKEN"}, version: 2, age: 34 * day, stacks: []string{platformStack}},
	{path: secrets.Path{Scope: secrets.ScopePlatform, Target: "pocket-id", Topic: "encryption"}, keys: []string{"ENCRYPTION_KEY"}, version: 1, age: 96 * day, stacks: []string{platformStack}},
	{path: secrets.Path{Scope: secrets.ScopeApps, Target: "budget", Topic: "db"}, keys: []string{"DATABASE_URL", "DB_PASSWORD"}, version: 4, age: 9 * day, stacks: []string{"budget"}},
	{path: secrets.Path{Scope: secrets.ScopeApps, Target: "photos", Topic: "db"}, keys: []string{"DATABASE_URL", "DB_PASSWORD"}, version: 3, age: 21 * day, stacks: []string{"photos"}},
	{path: secrets.Path{Scope: secrets.ScopeApps, Target: "recipes", Topic: "oidc"}, keys: []string{"OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET"}, version: 1, age: 58 * day, stacks: []string{"recipes"}},
	{path: secrets.Path{Scope: secrets.ScopeApps, Target: "docs", Topic: "oidc"}, keys: []string{"OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET"}, version: 2, age: 5 * day, stacks: []string{"docs"}},
}

// initialSecrets returns the secrets of a demo that starts at now.
func initialSecrets(now time.Time) map[secrets.Path]telemetry.Secret {
	initial := map[secrets.Path]telemetry.Secret{}
	for _, s := range demoSecrets {
		initial[s.path] = describeSecret(s.path, s.keys, s.version, now.Add(-s.age))
	}
	return initial
}

func describeSecret(path secrets.Path, keys []string, version int, updated time.Time) telemetry.Secret {
	description := telemetry.NewSecret(path)
	description.Keys, description.Version, description.UpdatedAt = keys, version, updated.UTC().Truncate(time.Second)
	// The Compose files still mention a secret after it was deleted.
	description.ReferencedBy = []string{}
	for _, s := range demoSecrets {
		if s.path == path {
			description.ReferencedBy = s.stacks
		}
	}
	return description
}

// SecretsStatus implements telemetry.SecretStore.
func (s *Source) SecretsStatus(context.Context) (telemetry.SecretsStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := len(s.secrets)
	return telemetry.SecretsStatus{
		Configured: true, Reachable: true, Initialized: true, Version: openbaoVersion, Mount: secrets.Mount,
		SecretCount: &count, ObservedAt: time.Now().UTC(),
	}, nil
}

// Secrets implements telemetry.SecretStore.
func (s *Source) Secrets(context.Context) (telemetry.SecretList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := slices.SortedFunc(maps.Values(s.secrets), func(a, b telemetry.Secret) int { return strings.Compare(a.Path, b.Path) })
	return telemetry.SecretList{Secrets: append([]telemetry.Secret{}, list...), ObservedAt: time.Now().UTC()}, nil
}

// PutSecret implements telemetry.SecretStore. It keeps the names of the keys and
// forgets the values.
func (s *Source) PutSecret(_ context.Context, path secrets.Path, values map[string]string, expected *int, _ string) (telemetry.Secret, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.secrets[path].Version // 0 if there is none
	if expected != nil && *expected != current {
		return telemetry.Secret{}, &telemetry.ConflictError{Reason: "The secret has changed in the meantime; load it again and repeat the change."}
	}
	if current == 0 && len(s.secrets) >= maxSecrets {
		return telemetry.Secret{}, &telemetry.ConflictError{Reason: "The demo cannot hold more secrets."}
	}
	s.secrets[path] = describeSecret(path, slices.Sorted(maps.Keys(values)), current+1, time.Now())
	return s.secrets[path], nil
}

// DeleteSecret implements telemetry.SecretStore.
func (s *Source) DeleteSecret(_ context.Context, path secrets.Path, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.secrets[path]; !ok {
		return telemetry.ErrNoSecret
	}
	delete(s.secrets, path)
	return nil
}
