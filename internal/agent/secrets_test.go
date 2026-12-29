package agent

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao/openbaotest"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

func TestSecrets(t *testing.T) {
	const value = "correct-horse-battery-staple"
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	store, tracker := openbaotest.New(t), runs.NewTracker()
	repository := newRepository(t)
	config, err := gitops.New(gitops.Config{Directory: repository, Branch: "main", DockerCommand: "true"}, fakeEngine{}, tracker)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := serveOptions(t, Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: tracker, GitOps: config, Secrets: newStoreClient(t, store)})
	compose := filepath.Join(repository, "stacks", "budget", "compose.yaml")
	if err := os.WriteFile(compose, []byte("# secret/apps/budget/db\nservices:\n  web:\n    image: demo/budget:1.4.2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	put := func(topic string, expected uint32) (*nodekeepv1.Secret, error) {
		resp, err := client.PutSecret(t.Context(), connect.NewRequest(&nodekeepv1.PutSecretRequest{
			Path: budgetSecret(topic), Values: map[string]string{"DB_PASSWORD": value}, ExpectedVersion: &expected, Initiator: "alex@example.com",
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetSecret(), nil
	}
	created, err := put("db", 0)
	if err != nil || created.GetVersion() != 1 || !slices.Equal(created.GetKeys(), []string{"DB_PASSWORD"}) || !slices.Equal(created.GetReferences().GetStacks(), []string{"budget"}) {
		t.Errorf("created = %v, %v", created, err)
	}
	if store.Entries["apps/budget/db"].Values["DB_PASSWORD"] != value {
		t.Error("the value did not arrive")
	}
	if _, err := put("db", 0); connect.CodeOf(err) != connect.CodeAborted {
		t.Errorf("create again = %v, want aborted", err)
	}
	if other, err := put("smtp", 0); err != nil || other.GetReferences() == nil || len(other.GetReferences().GetStacks()) != 0 {
		t.Errorf("a secret without references = %v, %v", other, err)
	}

	list, err := client.ListSecrets(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
	if err != nil || len(list.Msg.GetSecrets()) != 2 || strings.Contains(fmt.Sprint(list.Msg), value) {
		t.Errorf("list = %v, %v", list, err)
	}
	status, err := client.GetSecretsStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretsStatusRequest{}))
	if err != nil || !status.Msg.GetConfigured() || !status.Msg.GetReachable() || status.Msg.GetSecretCount() != 2 || status.Msg.GetMount() != "secret" || status.Msg.GetMessage() != "" {
		t.Errorf("status = %v, %v", status, err)
	}

	remove := func(topic string) error {
		_, err := client.DeleteSecret(t.Context(), connect.NewRequest(&nodekeepv1.DeleteSecretRequest{Path: budgetSecret(topic), Initiator: "alex@example.com"}))
		return err
	}
	if err := remove("smtp"); err != nil {
		t.Error(err)
	}
	if err := remove("smtp"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("second delete = %v, want not found", err)
	}

	// If nobody knows where a secret is used, the response says so.
	if err := os.WriteFile(filepath.Join(repository, "nodekeep.yaml"), []byte("version: 9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if updated, err := put("db", 1); err != nil || updated.GetReferences() != nil {
		t.Errorf("references with a broken repository = %v, %v", updated, err)
	}

	store.Lock()
	store.Sealed = true
	store.Unlock()
	if _, err := put("db", 2); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "sealed") {
		t.Errorf("write to a sealed store = %v", err)
	}
	status, err = client.GetSecretsStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretsStatusRequest{}))
	if err != nil || !status.Msg.GetSealed() || status.Msg.SecretCount != nil || status.Msg.GetMessage() == "" {
		t.Errorf("status of a sealed store = %v, %v", status, err)
	}

	if text := logs.String(); strings.Contains(text, value) || !strings.Contains(text, "secret/apps/budget/db") || !strings.Contains(text, "alex@example.com") {
		t.Errorf("the log contains a value, or lacks the path or the user: %s", text)
	}
}

// TestSlowReferencesPreventWrite checks that a write that cannot answer in time,
// because the repository is busy, does not happen.
func TestSlowReferencesPreventWrite(t *testing.T) {
	store, tracker := openbaotest.New(t), runs.NewTracker()
	config, err := gitops.New(gitops.Config{Directory: newRepository(t), Branch: "main", DockerCommand: "true"}, fakeEngine{}, tracker)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := serveOptions(t, Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: tracker, GitOps: config, Secrets: newStoreClient(t, store)})
	// Git takes longer than the caller waits.
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "git"), []byte("#!/bin/sh\nexec sleep 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := calls(client)["secrets.write"](ctx); connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Errorf("write = %v, want deadline exceeded", err)
	}
	// The handler may still be running.
	time.Sleep(200 * time.Millisecond)
	store.Lock()
	defer store.Unlock()
	if len(store.Entries) != 0 {
		t.Error("the secret was written, although the caller was told that the call failed")
	}
}

func TestInvalidSecretRequests(t *testing.T) {
	store, tracker := openbaotest.New(t), runs.NewTracker()
	client, _ := serveOptions(t, Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: tracker, Secrets: newStoreClient(t, store)})
	good := map[string]string{"KEY": "value"}
	for name, request := range map[string]*nodekeepv1.PutSecretRequest{
		"no path":        {Values: good},
		"no scope":       {Path: &nodekeepv1.SecretPath{Target: "budget", Topic: "db"}, Values: good},
		"unknown scope":  {Path: &nodekeepv1.SecretPath{Scope: 9, Target: "budget", Topic: "db"}, Values: good},
		"traversal":      {Path: &nodekeepv1.SecretPath{Scope: 2, Target: "..", Topic: "db"}, Values: good},
		"nested path":    {Path: budgetSecret("db/more"), Values: good},
		"no values":      {Path: budgetSecret("db")},
		"invalid key":    {Path: budgetSecret("db"), Values: map[string]string{"db-password": "value"}},
		"empty value":    {Path: budgetSecret("db"), Values: map[string]string{"KEY": ""}},
		"long initiator": {Path: budgetSecret("db"), Values: good, Initiator: strings.Repeat("a", maxInitiatorBytes+1)},
	} {
		if _, err := client.PutSecret(t.Context(), connect.NewRequest(request)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s = %v, want invalid argument", name, err)
		}
		if name == "no values" || name == "invalid key" || name == "empty value" {
			continue
		}
		if _, err := client.DeleteSecret(t.Context(), connect.NewRequest(&nodekeepv1.DeleteSecretRequest{Path: request.GetPath(), Initiator: request.GetInitiator()})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("delete with %s = %v, want invalid argument", name, err)
		}
	}
	if len(store.Requests) != 0 {
		t.Errorf("OpenBao received %q", store.Requests)
	}
}

func TestSecretsWithoutStore(t *testing.T) {
	client, _ := serveOptions(t, Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: runs.NewTracker()})
	status, err := client.GetSecretsStatus(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretsStatusRequest{}))
	if err != nil || status.Msg.GetConfigured() || status.Msg.GetReachable() {
		t.Errorf("status = %v, %v", status, err)
	}
	for _, action := range []string{"secrets.list", "secrets.write", "secrets.delete"} {
		if err := calls(client)[action](t.Context()); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("%s = %v, want failed precondition", action, err)
		}
	}
}
