package vault

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
)

const (
	agentRole = "nodekeep"
	// rolePrefix begins the names of the roles and policies of apps.
	rolePrefix = "app-"
	// agentPolicy lets the agent manage secrets and the access of apps. It cannot read
	// what OpenBao keeps besides, or give itself more rights: it has no access to its own
	// policy.
	agentPolicy = `
path "secret/data/*"               { capabilities = ["create", "read", "update"] }
path "secret/metadata/*"           { capabilities = ["list", "read", "delete"] }
path "secret/subkeys/*"            { capabilities = ["read"] }
path "sys/policies/acl/` + rolePrefix + `*"      { capabilities = ["create", "read", "update", "delete"] }
path "auth/approle/role/` + rolePrefix + `*"     { capabilities = ["create", "read", "update", "delete"] }
path "auth/approle/role"           { capabilities = ["list"] }
path "auth/approle/role/nodekeep/secret-id"                  { capabilities = ["update", "list"] }
path "auth/approle/role/nodekeep/secret-id-accessor/destroy" { capabilities = ["update"] }
path "auth/token/lookup-self"      { capabilities = ["read"] }
`
)

type approle struct {
	RoleID   string `json:"role_id"`
	SecretID string `json:"secret_id"`
}

// Initialize creates the key material of a new server. The recovery key lets an
// administrator of the host create a root token if everything else is lost.
func (c *Client) Initialize(ctx context.Context) (root, recovery string, err error) {
	result, err := c.send(ctx, http.MethodPost, "sys/init", "", map[string]int{"recovery_shares": 1, "recovery_threshold": 1})
	if err == nil {
		err = result.failure()
	}
	if err != nil {
		return "", "", err
	}
	var keys struct {
		Root     string   `json:"root_token"`
		Recovery []string `json:"recovery_keys_base64"`
	}
	if json.Unmarshal(result.body, &keys) != nil || keys.Root == "" || len(keys.Recovery) != 1 {
		return "", "", ErrAnswer
	}
	return keys.Root, keys.Recovery[0], nil
}

// Configure prepares a new server with its root token: the engine for secrets, and the
// access of the agent. It revokes the root token at its end.
func (c *Client) Configure(ctx context.Context, root string) error {
	steps := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "sys/mounts/" + mount, map[string]any{"type": "kv", "options": map[string]string{"version": "2"}}},
		{http.MethodPost, mount + "/config", map[string]int{"max_versions": maxVersions}},
		{http.MethodPost, "sys/auth/approle", map[string]string{"type": "approle"}},
		{http.MethodPut, "sys/policies/acl/" + agentRole, map[string]string{"policy": agentPolicy}},
		{http.MethodPost, "auth/approle/role/" + agentRole, map[string]any{"token_policies": agentRole, "token_no_default_policy": true, "token_ttl": TokenLifetime.String(), "secret_id_num_uses": 0, "secret_id_ttl": 0}},
	}
	for _, step := range steps {
		result, err := c.send(ctx, step.method, step.path, root, step.body)
		if err != nil {
			return err
		}
		// An earlier attempt may have stopped halfway.
		if err := result.failure(); err != nil && !result.is("path is already in use") {
			return fmt.Errorf("prepare OpenBao: %w", err)
		}
	}
	var role struct {
		ID string `json:"role_id"`
	}
	call := c.as(ctx, root)
	if err := call.fetch(http.MethodGet, "auth/approle/role/"+agentRole+"/role-id", nil, &role); err != nil {
		return err
	}
	if err := c.newAccess(ctx, role.ID, call); err != nil {
		return err
	}
	if err := c.Ready(ctx); err != nil {
		return err
	}
	return call.fetch(http.MethodPost, "auth/token/revoke-self", nil, nil)
}

// newAccess creates credentials for the agent, and stores them once they work.
func (c *Client) newAccess(ctx context.Context, roleID string, call caller) error {
	var secret struct {
		ID string `json:"secret_id"`
	}
	if err := call.fetch(http.MethodPost, "auth/approle/role/"+agentRole+"/secret-id", nil, &secret); err != nil {
		return err
	}
	access := approle{roleID, secret.ID}
	token, expires, err := c.logIn(ctx, access)
	if err != nil {
		return err
	}
	data, err := json.Marshal(access)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.credentials), 0o700); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := atomicfile.Write(c.credentials, string(data), 0o600); err != nil {
		return err
	}
	c.token, c.expires = token, expires
	return nil
}

// Renew replaces the access of the agent. Nobody can sign in with the old one any more, but
// OpenBao accepts a token that somebody already has for up to TokenLifetime.
func (c *Client) Renew(ctx context.Context) error {
	var old struct{ Keys []string }
	if err := c.fetch(ctx, http.MethodGet, "auth/approle/role/"+agentRole+"/secret-id?list=true", nil, &old); err != nil {
		return err
	}
	data, err := os.ReadFile(c.credentials)
	if err != nil {
		return err
	}
	var access approle
	if json.Unmarshal(data, &access) != nil {
		return ErrCredentials
	}
	if err := c.newAccess(ctx, access.RoleID, c.asAgent(ctx)); err != nil {
		return err
	}
	for _, accessor := range old.Keys {
		if err := c.fetch(ctx, http.MethodPost, "auth/approle/role/"+agentRole+"/secret-id-accessor/destroy", map[string]string{"secret_id_accessor": accessor}, nil); err != nil {
			return err
		}
	}
	return nil
}

// Grant lets an app read its own secret from OpenBao, and nothing else. If write is set,
// the app can change it too. Grant ends the access that the app had before, together with
// its tokens, and stores the credentials at Access.
func (c *Client) Grant(ctx context.Context, app string, write bool) error {
	if !plain(app) {
		return fmt.Errorf("%q is not the name of an app", app)
	}
	role := "auth/approle/role/" + rolePrefix + app
	rights := `"read"`
	if write {
		rights = `"create", "read", "update"`
	}
	policy := fmt.Sprintf("path \"%[1]s/data/%[2]s\" { capabilities = [%[3]s] }\npath \"%[1]s/metadata/%[2]s\" { capabilities = [\"read\"] }\n", mount, App(app), rights)
	if err := c.Revoke(ctx, app); err != nil {
		return err
	}
	// Tokens outlive their role, and have the rights of their policy. With a name that is new
	// each time, an old token gets none of the new rights.
	name := rolePrefix + app + "." + strings.ToLower(rand.Text())
	if err := c.fetch(ctx, http.MethodPut, "sys/policies/acl/"+name, map[string]string{"policy": policy}, nil); err != nil {
		return err
	}
	if err := c.fetch(ctx, http.MethodPost, role, map[string]any{"token_policies": name, "token_ttl": TokenLifetime.String(), "token_max_ttl": "24h", "secret_id_num_uses": 0, "secret_id_ttl": 0}, nil); err != nil {
		return err
	}
	var id struct {
		ID string `json:"role_id"`
	}
	var secret struct {
		ID string `json:"secret_id"`
	}
	if err := c.fetch(ctx, http.MethodGet, role+"/role-id", nil, &id); err != nil {
		return err
	}
	if err := c.fetch(ctx, http.MethodPost, role+"/secret-id", nil, &secret); err != nil {
		return err
	}
	_, err := c.Write(ctx, Access(app), map[string]string{"OPENBAO_ROLE_ID": id.ID, "OPENBAO_SECRET_ID": secret.ID}, 0)
	return err
}

// Revoke ends the access of an app to OpenBao, and takes the rights of its tokens.
func (c *Client) Revoke(ctx context.Context, app string) error {
	if !plain(app) {
		return fmt.Errorf("%q is not the name of an app", app)
	}
	role := "auth/approle/role/" + rolePrefix + app
	var current struct {
		Policies []string `json:"token_policies"`
	}
	if err := c.fetch(ctx, http.MethodGet, role, nil, &current); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	// The role goes last, because only it knows the policies.
	for _, policy := range current.Policies {
		if err := c.fetch(ctx, http.MethodDelete, "sys/policies/acl/"+policy, nil, nil); err != nil {
			return err
		}
	}
	return errors.Join(c.fetch(ctx, http.MethodDelete, role, nil, nil), c.Delete(ctx, Access(app)))
}
