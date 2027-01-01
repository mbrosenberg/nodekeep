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
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
)

const (
	// rolePrefix begins the names of the roles and policies that the agent can make.
	rolePrefix = "app-"
	// agentPrefix begins the names of its own roles. The name of an app comes before the dot.
	agentPrefix = rolePrefix + "."
	// agentPolicy lets the agent manage secrets, and the access of apps and of itself. As it
	// writes the policies of others, whoever has its credentials can give themselves any right.
	agentPolicy = `
path "secret/data/*"               { capabilities = ["create", "read", "update"] }
path "secret/metadata/*"           { capabilities = ["list", "read", "delete"] }
path "secret/subkeys/*"            { capabilities = ["read"] }
path "secret/destroy/*"            { capabilities = ["update"] }
path "sys/policies/acl/` + rolePrefix + `*"      { capabilities = ["create", "read", "update", "delete"] }
path "auth/approle/role"           { capabilities = ["list"] }
path "auth/approle/role/` + rolePrefix + `*"     { capabilities = ["create", "read", "update", "delete"] }
path "auth/token/lookup-self"      { capabilities = ["read"] }
`
)

// initTimeout is how long a new server may take to create its key material. It waits for an
// election first, which takes up to ten seconds, and longer on a slow disk.
const initTimeout = 3 * time.Minute

type approle struct {
	RoleID   string `json:"role_id"`
	SecretID string `json:"secret_id"`
}

// Initialize creates the key material of a new server. The recovery key lets an
// administrator of the host create a root token if everything else is lost.
func (c *Client) Initialize(ctx context.Context) (root, recovery string, err error) {
	// The answer comes only once. Without it, nobody could open the server any more.
	patient := &Client{address: c.address, http: &http.Client{Transport: c.http.Transport, Timeout: initTimeout}}
	result, err := patient.send(ctx, http.MethodPost, "sys/init", "", map[string]int{"recovery_shares": 1, "recovery_threshold": 1})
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
	call := c.as(ctx, root)
	if err := c.newAccess(ctx, call); err != nil {
		return err
	}
	if err := c.Ready(ctx); err != nil {
		return err
	}
	return call.fetch(http.MethodPost, "auth/token/revoke-self", nil, nil)
}

// Renew replaces the access of the agent. The old credentials and their tokens end at once.
func (c *Client) Renew(ctx context.Context) error { return c.newAccess(ctx, c.asAgent(ctx)) }

// newAccess makes a role for the agent, uses it once it works, and ends all earlier ones.
func (c *Client) newAccess(ctx context.Context, call caller) error {
	role := agentPrefix + unique()
	access, err := call.register(role, agentPolicy, true)
	if err != nil {
		return err
	}
	if err := c.use(ctx, access); err != nil {
		return err
	}
	roles, err := c.roles(ctx)
	for _, other := range roles {
		if other != role && strings.HasPrefix(other, agentPrefix) {
			err = errors.Join(err, c.asAgent(ctx).end(other))
		}
	}
	return err
}

// updatePolicy gives the agent the rights of today. An earlier version of Nodekeep can have made its
// role with fewer.
func (c *Client) updatePolicy(ctx context.Context) error {
	var own struct{ Policies []string }
	if err := c.fetch(ctx, http.MethodGet, "auth/token/lookup-self", nil, &own); err != nil {
		return err
	}
	for _, policy := range own.Policies {
		if strings.HasPrefix(policy, agentPrefix) {
			return c.fetch(ctx, http.MethodPut, "sys/policies/acl/"+policy, map[string]string{"policy": agentPolicy}, nil)
		}
	}
	return ErrDenied
}

// roles returns the names of all roles.
func (c *Client) roles(ctx context.Context) ([]string, error) {
	var roles struct{ Keys []string }
	err := c.fetch(ctx, http.MethodGet, "auth/approle/role?list=true", nil, &roles)
	return roles.Keys, err
}

// use signs in with other credentials, and stores them if that works.
func (c *Client) use(ctx context.Context, access approle) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.logIn(ctx, access); err != nil {
		return err
	}
	data, err := json.Marshal(access)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.credentials), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(c.credentials, string(data), 0o600)
}

// Grant lets an app read its own secret from OpenBao, and nothing else. If write is set,
// the app can change it too. Grant stores the credentials at Access. Those that the app had
// before work until EndOld.
func (c *Client) Grant(ctx context.Context, app string, write bool) error {
	if !plain(app) {
		return fmt.Errorf("%q is not the name of an app", app)
	}
	rights := `"read"`
	if write {
		rights = `"create", "read", "update"`
	}
	policy := fmt.Sprintf("path \"%[1]s/data/%[2]s\" { capabilities = [%[3]s] }\npath \"%[1]s/metadata/%[2]s\" { capabilities = [\"read\"] }\n", mount, App(app), rights)
	access, err := c.asAgent(ctx).register(rolePrefix+app+"."+unique(), policy, false)
	if err != nil {
		return err
	}
	_, version, err := c.current(ctx, Access(app))
	if err != nil {
		return err
	}
	_, err = c.Write(ctx, Access(app), map[string]string{RoleID: access.RoleID, SecretID: access.SecretID}, version)
	return err
}

// RoleID and SecretID are the variables in which an app finds its credentials.
const (
	RoleID   = "OPENBAO_ROLE_ID"
	SecretID = "OPENBAO_SECRET_ID"
)

// EndOld ends all credentials of an app but those at Access, and takes the rights of the
// tokens that somebody has made with them.
func (c *Client) EndOld(ctx context.Context, app string) error {
	current, err := c.Values(ctx, Access(app))
	if err != nil {
		return err
	}
	roles, err := c.roles(ctx)
	for _, role := range roles {
		if !strings.HasPrefix(role, rolePrefix+app+".") {
			continue
		}
		var id approle
		if failed := c.fetch(ctx, http.MethodGet, "auth/approle/role/"+role+"/role-id", nil, &id); failed != nil {
			err = errors.Join(err, failed)
		} else if id.RoleID != current[RoleID] {
			err = errors.Join(err, c.asAgent(ctx).end(role))
		}
	}
	return err
}

// Revoke ends the access of an app to OpenBao.
func (c *Client) Revoke(ctx context.Context, app string) error {
	if err := c.Delete(ctx, Access(app)); err != nil {
		return err
	}
	return c.EndOld(ctx, app)
}

// unique returns a part of a name that nobody has used before.
func unique() string { return strings.ToLower(rand.Text()) }

// register makes a role with the rights of a policy, and returns credentials for it. The name
// must be new: tokens outlive their role, and would get the rights of the next one with that
// name. With strict, tokens have no other rights at all, not even to renew themselves.
func (call caller) register(role, policy string, strict bool) (approle, error) {
	path := "auth/approle/role/" + role
	// The role comes first, because end finds the policy through it.
	if err := call.fetch(http.MethodPost, path, map[string]any{
		"token_policies": role, "token_no_default_policy": strict, "token_ttl": "1h", "token_max_ttl": "24h", "secret_id_num_uses": 0, "secret_id_ttl": 0,
	}, nil); err != nil {
		return approle{}, err
	}
	if err := call.fetch(http.MethodPut, "sys/policies/acl/"+role, map[string]string{"policy": policy}, nil); err != nil {
		return approle{}, err
	}
	var access approle
	if err := call.fetch(http.MethodGet, path+"/role-id", nil, &access); err != nil {
		return approle{}, err
	}
	return access, call.fetch(http.MethodPost, path+"/secret-id", nil, &access)
}

// end removes a role, and takes the rights of its tokens.
func (call caller) end(role string) error {
	path := "auth/approle/role/" + role
	var current struct {
		Policies []string `json:"token_policies"`
	}
	if err := call.fetch(http.MethodGet, path, nil, &current); errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	// The role goes last, because only it knows the policies.
	for _, policy := range current.Policies {
		if !strings.HasPrefix(policy, rolePrefix) {
			continue // It is not from the agent.
		}
		if err := call.fetch(http.MethodDelete, "sys/policies/acl/"+policy, nil, nil); err != nil {
			return err
		}
	}
	return call.fetch(http.MethodDelete, path, nil, nil)
}
