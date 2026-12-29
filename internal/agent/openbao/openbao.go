// Package openbao manages secrets in the KV version 2 engine of an OpenBao
// server. It writes and deletes secrets and reads their metadata. Names of keys
// come from an endpoint that leaves the values out.
//
// Read is the one function that reads values. The agent uses it for a single
// purpose: to write the secrets of a stack that has a secrets.yaml where the
// containers of that stack find them. Without such a stack, the policy of the
// agent does not have to permit reading.
//
// No error of this package contains a value, a credential, or text that OpenBao
// has returned.
package openbao

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

const (
	// requestTimeout bounds a single request.
	requestTimeout = 5 * time.Second
	// maxResponseBytes bounds a single response.
	maxResponseBytes = 1 << 20
	// maxSecrets bounds the list, which costs one request for each secret.
	maxSecrets = 1000
)

// Errors returned by Client. The texts are fit for users.
var (
	ErrUnreachable    = errors.New("OpenBao cannot be reached")
	ErrNoAnswer       = errors.New("OpenBao did not answer properly, so it is not known whether a change took effect")
	ErrCertificate    = errors.New("the certificate of OpenBao is not trusted; check the CA file of the agent")
	ErrNotInitialized = errors.New("OpenBao is not initialized")
	ErrSealed         = errors.New("OpenBao is sealed; unseal it on the host")
	ErrCredentials    = errors.New("the agent cannot sign in to OpenBao; check its credentials file")
	ErrDenied         = errors.New("OpenBao denied access; check the credentials and the policy of the agent")
	ErrRejected       = errors.New("OpenBao rejected the request; check that a KV version 2 engine is mounted at secret/")
	ErrNoEngine       = errors.New("the agent has no access to a KV version 2 engine at secret/; check that it is mounted, and the policy of the agent")
	ErrTooMany        = fmt.Errorf("OpenBao contains more than %d secrets", maxSecrets)
	ErrNotFound       = errors.New("no such secret")
	ErrReadDenied     = errors.New("OpenBao does not let the agent read values; its policy needs the capability \"read\" on secret/data/*")
	ErrConflict       = errors.New("the secret has changed in the meantime; load it again and repeat the change")
)

// Secret describes a secret without its values.
type Secret struct {
	Path secrets.Path
	// Keys are sorted. There are none if the current version was deleted.
	Keys      []string
	Version   int
	UpdatedAt time.Time
}

// Status describes the server.
type Status struct {
	Reachable, Initialized, Sealed bool
	Version                        string
	// Secrets is the number of secrets, or nil if it is unknown.
	Secrets *int
	// Problem is one of the errors of this package, or nil if all is well.
	Problem error
}

// Client is safe for concurrent use.
type Client struct {
	base  string
	http  *http.Client
	login credentials
}

// response is an answer of OpenBao, whatever its status code.
type response struct {
	status int
	body   []byte
}

// decode reads the data field of the response. What is wrong with the response
// is not part of the error, which could quote it.
func (r response) decode(data any) error {
	if json.Unmarshal(r.body, &struct {
		Data any `json:"data"`
	}{data}) != nil {
		return ErrNoAnswer
	}
	return nil
}

// failure returns the error for a status code that the caller does not expect.
func (r response) failure() error {
	switch r.status {
	case http.StatusForbidden:
		return ErrDenied
	case http.StatusServiceUnavailable:
		return ErrSealed
	}
	if r.status >= 500 {
		return ErrNoAnswer
	}
	// Among others redirects, which the client does not follow.
	return ErrRejected
}

// send makes a request. An empty token means that none is sent.
func (c *Client) send(ctx context.Context, method, path, token string, body any) (response, error) {
	var content io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return response{}, ErrRejected
		}
		content = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/v1/"+path, content)
	if err != nil {
		return response{}, ErrRejected
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return response{}, ctx.Err()
		}
		// The cause names the address and the path only.
		slog.Debug("request to OpenBao failed", "error", err)
		var failed *net.OpError
		var untrusted *tls.CertificateVerificationError
		switch {
		case errors.As(err, &failed) && failed.Op == "dial":
			return response{}, ErrUnreachable
		case errors.As(err, &untrusted):
			return response{}, ErrCertificate
		}
		return response{}, ErrNoAnswer
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		if ctx.Err() != nil {
			return response{}, ctx.Err()
		}
		return response{}, ErrNoAnswer
	}
	return response{resp.StatusCode, data}, nil
}

// call makes a request with the credentials of the agent.
func (c *Client) call(ctx context.Context, method, path string, body any) (response, error) {
	token, reused, err := c.token(ctx, "")
	if err != nil {
		return response{}, err
	}
	resp, err := c.send(ctx, method, path, token, body)
	if err != nil || resp.status != http.StatusForbidden || !reused {
		return resp, err
	}
	// The token may have ended early. A denied request had no effect, so it is
	// safe to repeat.
	if token, _, err = c.token(ctx, token); err != nil {
		return response{}, err
	}
	return c.send(ctx, method, path, token, body)
}

// Status returns the state of the server. Problems are part of the result.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var status Status
	// By default, the status code depends on the state. This endpoint takes no
	// token.
	resp, err := c.send(ctx, http.MethodGet, "sys/health?standbyok=true&sealedcode=200&uninitcode=200", "", nil)
	if ctx.Err() != nil {
		return Status{}, ctx.Err()
	}
	if err != nil {
		if status.Problem = ErrUnreachable; errors.Is(err, ErrCertificate) {
			status.Problem = err
		}
		return status, nil
	}
	var health struct {
		Initialized *bool  `json:"initialized"`
		Sealed      *bool  `json:"sealed"`
		Version     string `json:"version"`
	}
	if resp.status != http.StatusOK || json.Unmarshal(resp.body, &health) != nil || health.Initialized == nil || health.Sealed == nil {
		// Something else answers at this address.
		status.Problem = ErrUnreachable
		return status, nil
	}
	status.Reachable, status.Initialized, status.Sealed, status.Version = true, *health.Initialized, *health.Sealed, health.Version
	switch {
	case !status.Initialized:
		status.Problem = ErrNotInitialized
		return status, nil
	case status.Sealed:
		status.Problem = ErrSealed
		return status, nil
	}
	paths, err := c.paths(ctx)
	if ctx.Err() != nil {
		return Status{}, ctx.Err()
	}
	if err != nil {
		status.Problem = err
		return status, nil
	}
	count := len(paths)
	status.Secrets = &count
	return status, nil
}

// checkEngine returns an error unless a KV version 2 engine is mounted. A missing
// engine would look like an empty one, and version 1 would store a value at
// another path.
func (c *Client) checkEngine(ctx context.Context) error {
	// Every token that has access to a path of the engine may read this.
	resp, err := c.call(ctx, http.MethodGet, "sys/internal/ui/mounts/"+secrets.Mount, nil)
	switch {
	case err != nil:
		return err
	case resp.status == http.StatusForbidden && bytes.Contains(resp.body, []byte("preflight capability check")):
		return ErrNoEngine // the token is valid
	case resp.status != http.StatusOK:
		return resp.failure()
	}
	var mount struct {
		Type    string `json:"type"`
		Options struct {
			Version string `json:"version"`
		} `json:"options"`
	}
	if err := resp.decode(&mount); err != nil {
		return err
	}
	if mount.Type != "kv" || mount.Options.Version != "2" {
		return ErrNoEngine
	}
	return nil
}

// children lists the names directly below a directory of the engine. Names of
// directories end with a slash.
func (c *Client) children(ctx context.Context, directory string) ([]string, error) {
	resp, err := c.call(ctx, http.MethodGet, secrets.Mount+"/metadata/"+directory+"/?list=true", nil)
	switch {
	case err != nil:
		return nil, err
	case resp.status == http.StatusNotFound:
		return nil, nil // empty
	case resp.status != http.StatusOK:
		return nil, resp.failure()
	}
	var data struct {
		Keys []string `json:"keys"`
	}
	if err := resp.decode(&data); err != nil {
		return nil, err
	}
	return data.Keys, nil
}

// paths returns the paths of all secrets that follow the naming scheme, sorted.
func (c *Client) paths(ctx context.Context) ([]secrets.Path, error) {
	if err := c.checkEngine(ctx); err != nil {
		return nil, err
	}
	var paths []secrets.Path
	for _, scope := range []string{secrets.ScopeApps, secrets.ScopePlatform} {
		targets, err := c.children(ctx, scope)
		if err != nil {
			return nil, err
		}
		for _, name := range targets {
			target, isDirectory := strings.CutSuffix(name, "/")
			if !isDirectory || !secrets.ValidSegment(target) {
				continue
			}
			topics, err := c.children(ctx, scope+"/"+target)
			if err != nil {
				return nil, err
			}
			for _, topic := range topics {
				if path := (secrets.Path{Scope: scope, Target: target, Topic: topic}); path.Check() == nil {
					paths = append(paths, path)
				}
			}
			if len(paths) > maxSecrets {
				return nil, ErrTooMany
			}
		}
	}
	slices.SortFunc(paths, func(a, b secrets.Path) int { return strings.Compare(a.String(), b.String()) })
	return paths, nil
}

// version is what OpenBao tells about a version of a secret.
type version struct {
	Version     int       `json:"version"`
	CreatedTime time.Time `json:"created_time"`
}

// describe returns the metadata of a secret.
func (c *Client) describe(ctx context.Context, path secrets.Path) (Secret, error) {
	resp, err := c.call(ctx, http.MethodGet, secrets.Mount+"/subkeys/"+path.Relative()+"?depth=1", nil)
	if err != nil {
		return Secret{}, err
	}
	// If the current version was deleted, the code is 404, but there is metadata.
	if resp.status != http.StatusOK && resp.status != http.StatusNotFound {
		return Secret{}, resp.failure()
	}
	var data struct {
		// The values are null. They would not be kept if they were not.
		Subkeys  map[string]json.RawMessage `json:"subkeys"`
		Metadata version                    `json:"metadata"`
	}
	if err := resp.decode(&data); err != nil {
		return Secret{}, err
	}
	if data.Metadata.Version == 0 {
		return Secret{}, ErrNotFound
	}
	return Secret{Path: path, Keys: slices.Sorted(maps.Keys(data.Subkeys)), Version: data.Metadata.Version, UpdatedAt: data.Metadata.CreatedTime}, nil
}

// List describes all secrets that follow the naming scheme, sorted by path.
func (c *Client) List(ctx context.Context) ([]Secret, error) {
	paths, err := c.paths(ctx)
	if err != nil {
		return nil, err
	}
	list := make([]Secret, 0, len(paths))
	for _, path := range paths {
		secret, err := c.describe(ctx, path)
		if errors.Is(err, ErrNotFound) {
			continue // deleted since it was listed
		}
		if err != nil {
			return nil, err
		}
		list = append(list, secret)
	}
	return list, nil
}

// Put stores a new version that consists of exactly the given values. If expected
// is set and not the current version, it returns ErrConflict. Zero stands for a
// secret that does not exist.
func (c *Client) Put(ctx context.Context, path secrets.Path, values map[string]string, expected *int) (Secret, error) {
	if err := errors.Join(path.Check(), secrets.CheckValues(values)); err != nil {
		return Secret{}, err
	}
	if err := c.checkEngine(ctx); err != nil {
		return Secret{}, err
	}
	body := map[string]any{"data": values}
	if expected != nil {
		body["options"] = map[string]int{"cas": *expected}
	}
	resp, err := c.call(ctx, http.MethodPost, secrets.Mount+"/data/"+path.Relative(), body)
	switch {
	case err != nil:
		return Secret{}, err
	case resp.status == http.StatusBadRequest && bytes.Contains(resp.body, []byte("check-and-set parameter did not match")):
		return Secret{}, ErrConflict
	case resp.status != http.StatusOK:
		return Secret{}, resp.failure()
	}
	var stored version
	if err := resp.decode(&stored); err != nil {
		return Secret{}, err
	}
	return Secret{Path: path, Keys: slices.Sorted(maps.Keys(values)), Version: stored.Version, UpdatedAt: stored.CreatedTime}, nil
}

// Read returns the values of the current version of a secret, and the number of
// that version. Values that are not texts are left out: Nodekeep stores none,
// and an environment variable cannot hold them.
//
// The result is for the containers of the stack that the secret belongs to, and
// must not reach a log, a message, or the server.
func (c *Client) Read(ctx context.Context, path secrets.Path) (map[string]string, uint32, error) {
	if err := path.Check(); err != nil {
		return nil, 0, err
	}
	resp, err := c.call(ctx, http.MethodGet, secrets.Mount+"/data/"+path.Relative(), nil)
	if err != nil {
		return nil, 0, err
	}
	switch resp.status {
	case http.StatusOK:
	case http.StatusNotFound:
		// Also if the current version was deleted.
		return nil, 0, ErrNotFound
	case http.StatusForbidden:
		return nil, 0, ErrReadDenied
	default:
		return nil, 0, resp.failure()
	}
	var data struct {
		Data     map[string]any `json:"data"`
		Metadata version        `json:"metadata"`
	}
	if err := resp.decode(&data); err != nil {
		return nil, 0, err
	}
	if data.Metadata.Version <= 0 || data.Metadata.Version > math.MaxUint32 {
		return nil, 0, ErrNoAnswer
	}
	values := make(map[string]string, len(data.Data))
	for key, value := range data.Data {
		if text, ok := value.(string); ok {
			values[key] = text
		}
	}
	return values, uint32(data.Metadata.Version), nil
}

// Delete removes a secret with all its versions.
func (c *Client) Delete(ctx context.Context, path secrets.Path) error {
	if err := path.Check(); err != nil {
		return err
	}
	// OpenBao reports success for secrets that do not exist.
	if _, err := c.describe(ctx, path); err != nil {
		return err
	}
	resp, err := c.call(ctx, http.MethodDelete, secrets.Mount+"/metadata/"+path.Relative(), nil)
	if err != nil {
		return err
	}
	if resp.status != http.StatusNoContent && resp.status != http.StatusOK {
		return resp.failure()
	}
	return nil
}
