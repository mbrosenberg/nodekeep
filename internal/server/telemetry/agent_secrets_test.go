package telemetry

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao/openbaotest"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

func TestSecretsOfAgent(t *testing.T) {
	server := openbaotest.New(t)
	client, err := openbao.New(openbao.Config{Address: server.URL, TokenFile: openbaotest.WriteFile(t, openbaotest.Token)})
	if err != nil {
		t.Fatal(err)
	}
	source := serve(t, agent.Options{Runs: runs.NewTracker(), Secrets: client})
	path, zero := secrets.Path{Scope: "platform", Target: "traefik", Topic: "cloudflare"}, 0

	created, err := source.PutSecret(t.Context(), path, map[string]string{"CF_DNS_API_TOKEN": "value"}, &zero, "alex")
	want := Secret{
		Path: "secret/platform/traefik/cloudflare", Scope: "platform", Target: "traefik", Topic: "cloudflare",
		Keys: []string{"CF_DNS_API_TOKEN"}, Version: 1, UpdatedAt: created.UpdatedAt,
	}
	if err != nil || !reflect.DeepEqual(created, want) || created.UpdatedAt.IsZero() {
		t.Errorf("PutSecret() = %+v, %v; want %+v", created, err, want)
	}
	list, err := source.Secrets(t.Context())
	if err != nil || !reflect.DeepEqual(list.Secrets, []Secret{want}) {
		t.Errorf("Secrets() = %+v, %v; want %+v", list, err, want)
	}
	status, err := source.SecretsStatus(t.Context())
	if err != nil || !status.Configured || !status.Reachable || !status.Initialized || status.Sealed || status.Mount != "secret" || status.SecretCount == nil || *status.SecretCount != 1 {
		t.Errorf("SecretsStatus() = %+v, %v", status, err)
	}

	var conflict *ConflictError
	if _, err := source.PutSecret(t.Context(), path, map[string]string{"KEY": "value"}, &zero, "alex"); !errors.As(err, &conflict) || !strings.HasPrefix(conflict.Reason, "The secret has changed") {
		t.Errorf("PutSecret() with an old version = %v, want a conflict", err)
	}
	if err := source.DeleteSecret(t.Context(), path, "alex"); err != nil {
		t.Error(err)
	}
	if err := source.DeleteSecret(t.Context(), path, "alex"); !errors.Is(err, ErrNoSecret) {
		t.Errorf("second DeleteSecret() = %v, want ErrNoSecret", err)
	}
}

func TestSecretsWithoutOpenBao(t *testing.T) {
	source := serve(t, agent.Options{Runs: runs.NewTracker()})
	status, err := source.SecretsStatus(t.Context())
	if err != nil || status.Configured || status.SecretCount != nil {
		t.Errorf("SecretsStatus() = %+v, %v", status, err)
	}
	var conflict *ConflictError
	if _, err := source.Secrets(t.Context()); !errors.As(err, &conflict) || !strings.Contains(conflict.Reason, "not set up") {
		t.Errorf("Secrets() = %v, want a conflict", err)
	}
}
