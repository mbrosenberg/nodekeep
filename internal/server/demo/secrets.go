package demo

import (
	"cmp"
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
	// stacks mention the secret in their secrets.yaml.
	stacks []string
	// running is the version that the containers of the stacks run with, if it
	// is an older one.
	running int
}

const day = 24 * time.Hour

var demoSecrets = []secret{
	{path: secrets.Path{Scope: secrets.ScopePlatform, Target: "traefik", Topic: "cloudflare"}, keys: []string{"CF_DNS_API_TOKEN"}, version: 2, age: 34 * day, stacks: []string{"traefik"}},
	{path: secrets.Path{Scope: secrets.ScopePlatform, Target: "pocket-id", Topic: "encryption"}, keys: []string{"ENCRYPTION_KEY"}, version: 1, age: 96 * day, stacks: []string{"pocket-id"}},
	// Somebody has changed the password of the database, and not applied the stack since.
	{path: secrets.Path{Scope: secrets.ScopeApps, Target: "budget", Topic: "db"}, keys: []string{"DATABASE_URL", "DB_PASSWORD"}, version: 5, age: 2 * time.Hour, stacks: []string{"budget"}, running: 4},
	{path: secrets.Path{Scope: secrets.ScopeApps, Target: "photos", Topic: "db"}, keys: []string{"DATABASE_URL", "DB_PASSWORD"}, version: 3, age: 21 * day, stacks: []string{"photos"}},
	{path: secrets.Path{Scope: secrets.ScopeApps, Target: "recipes", Topic: "oidc"}, keys: []string{"OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET"}, version: 1, age: 58 * day, stacks: []string{"recipes"}},
	{path: secrets.Path{Scope: secrets.ScopeApps, Target: "docs", Topic: "oidc"}, keys: []string{"OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET"}, version: 2, age: 5 * day, stacks: []string{"docs"}},
}

// envFileStack still reads its secret from a file on the host, which nobody has
// moved into OpenBao yet.
const envFileStack = "notes"

// rendered tells with which versions of its secrets a stack runs, by path, and
// since when.
type rendered struct {
	versions map[secrets.Path]int
	at       time.Time
}

// initialRenders returns what the stacks run with in a demo that starts at now:
// the secrets as they were when the containers were started.
func initialRenders(now time.Time) map[string]rendered {
	renders := map[string]rendered{}
	for _, s := range demoSecrets {
		for _, stack := range s.stacks {
			render, ok := renders[stack]
			if !ok {
				render = rendered{versions: map[secrets.Path]int{}, at: now}
				for i := range containers {
					if containers[i].stack == stack {
						render.at = now.AddDate(0, 0, -containers[i].upDays).UTC().Truncate(time.Second)
					}
				}
			}
			render.versions[s.path] = cmp.Or(s.running, s.version)
			renders[stack] = render
		}
	}
	return renders
}

// renders gives a stack the latest versions of its secrets, and reports whether
// it has any.
func (s *Source) renders(stack string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	render, ok := s.rendered[stack]
	if !ok {
		return false
	}
	for path := range render.versions {
		// A secret that was deleted keeps the version that the containers have.
		if saved, ok := s.secrets[path]; ok {
			render.versions[path] = saved.Version
		}
	}
	render.at = time.Now().UTC().Truncate(time.Second)
	s.rendered[stack] = render
	return true
}

// secretRenders tells how each stack gets its secrets. The caller holds s.mu.
func (s *Source) secretRenders() []telemetry.SecretRender {
	renders := make([]telemetry.SecretRender, 0, len(containers))
	for _, stack := range stackNames() {
		render := telemetry.SecretRender{Stack: stack, RenderMode: telemetry.RenderNone, SecretKeys: []string{}, Sources: []telemetry.SecretRenderSource{}}
		state, ok := s.rendered[stack]
		switch {
		case ok:
			render.RenderMode, render.RenderedAt = telemetry.RenderTmpfs, &state.at
		case stack == envFileStack:
			render.RenderMode = telemetry.RenderEnvFile
		}
		var differing *telemetry.SecretRenderSource
		for _, path := range slices.SortedFunc(maps.Keys(state.versions), func(a, b secrets.Path) int { return strings.Compare(a.String(), b.String()) }) {
			source := telemetry.SecretRenderSource{Path: path.String(), RunningVersion: new(state.versions[path])}
			if saved, ok := s.secrets[path]; ok {
				source.SavedVersion = new(saved.Version)
			}
			for _, known := range demoSecrets {
				if known.path == path {
					render.SecretKeys = append(render.SecretKeys, known.keys...)
				}
			}
			render.Sources = append(render.Sources, source)
			// A secret that is missing is a difference too.
			if differs := source.SavedVersion == nil || *source.SavedVersion != *source.RunningVersion; differs && differing == nil {
				differing = &render.Sources[len(render.Sources)-1]
			}
		}
		slices.Sort(render.SecretKeys)
		if len(render.Sources) > 0 {
			shown := cmp.Or(differing, &render.Sources[0])
			render.SavedVersion, render.RunningVersion, render.Drifted = shown.SavedVersion, shown.RunningVersion, differing != nil
		}
		renders = append(renders, render)
	}
	return renders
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
	return telemetry.SecretList{Secrets: append([]telemetry.Secret{}, list...), Renders: s.secretRenders(), ObservedAt: time.Now().UTC()}, nil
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
