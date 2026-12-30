// Package vault keeps secrets in OpenBao. Each app and each service of the platform has
// a secret of its own, whose keys are the names of its variables.
//
// No error of this package contains a value or a credential.
package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

// Address is where OpenBao answers in the networks of Docker.
const Address = "http://openbao:8200"

// tokenReserve is how long before its end a token is replaced.
const tokenReserve = 5 * time.Minute

// TokenLifetime is how long a token works that nobody renews.
const TokenLifetime = time.Hour

// Errors that are fit for users.
var (
	ErrUnreachable = fault.Of(connect.CodeUnavailable, "OpenBao does not run")
	ErrSealed      = fault.New("OpenBao is locked, because its key is missing or wrong")
	ErrNotReady    = fault.New("OpenBao is not set up yet")
	ErrCredentials = fault.New("OpenBao does not accept the access of Nodekeep")
	ErrDenied      = fault.New("OpenBao does not let Nodekeep do that")
	ErrAnswer      = fault.New("OpenBao did not answer properly")
	ErrNotFound    = fault.Of(connect.CodeNotFound, "there is no such secret")
	ErrConflict    = fault.New("the secret has changed in the meantime; open it again")
)

// Client talks to OpenBao. It is safe for concurrent use.
type Client struct {
	address     string
	http        *http.Client
	credentials string

	mu      sync.Mutex
	token   string
	expires time.Time
}

// New returns a client for the server at address. The file credentials has the access of
// the agent, which Configure writes.
func New(address, credentials string, dial rest.Dial) *Client {
	return &Client{address: address, credentials: credentials, http: rest.NewClient(dial)}
}

// answer is a response of OpenBao.
type answer struct {
	status int
	body   []byte
}

// is reports whether the errors in the answer contain text.
func (a answer) is(text string) bool { return bytes.Contains(a.body, []byte(text)) }

// data decodes the field "data" of the answer.
func (a answer) data(target any) error {
	if json.Unmarshal(a.body, &struct {
		Data any `json:"data"`
	}{target}) != nil {
		return ErrAnswer
	}
	return nil
}

// failure returns an error unless the request has succeeded.
func (a answer) failure() error {
	switch {
	case a.status >= 200 && a.status < 300:
		return nil
	case a.status == http.StatusForbidden:
		return ErrDenied
	case a.status == http.StatusNotFound:
		return ErrNotFound
	case a.status == http.StatusServiceUnavailable:
		return ErrSealed
	}
	return ErrAnswer
}

func (c *Client) send(ctx context.Context, method, path, token string, body any) (answer, error) {
	header := map[string]string{}
	if token != "" {
		header["X-Vault-Token"] = token
	}
	for deadline := time.Now().Add(preparing); ; {
		status, data, err := rest.Send(ctx, c.http, method, c.address+"/v1/"+path, header, body)
		if errors.Is(err, rest.ErrUnreachable) {
			slog.Debug("request to OpenBao failed", "error", err)
			return answer{}, ErrUnreachable
		}
		result := answer{status, data}
		// The engine for secrets refuses everything for a moment after it was made.
		if err != nil || status != http.StatusBadRequest || !result.is("from non-versioned to versioned data") || time.Now().After(deadline) {
			return result, err
		}
		if err := wait.For(ctx, 200*time.Millisecond); err != nil {
			return answer{}, err
		}
	}
}

// preparing is how long the engine for secrets may take until it works.
const preparing = 30 * time.Second

// call makes a request with the access of the agent.
func (c *Client) call(ctx context.Context, method, path string, body any) (answer, error) {
	for attempt := 0; ; attempt++ {
		token, fresh, err := c.signIn(ctx)
		if err != nil {
			return answer{}, err
		}
		result, err := c.send(ctx, method, path, token, body)
		if err != nil || result.status != http.StatusForbidden || fresh || attempt > 0 {
			return result, err
		}
		// The token may have ended early. A denied request had no effect.
		c.forget()
	}
}

// caller makes requests with some token.
type caller func(method, path string, body any) (answer, error)

// fetch makes a request that must succeed, and decodes the answer into target unless
// that is nil.
func (call caller) fetch(method, path string, body, target any) error {
	result, err := call(method, path, body)
	if err != nil {
		return err
	}
	if err := result.failure(); err != nil || target == nil {
		return err
	}
	return result.data(target)
}

// as returns a caller with a token of its own.
func (c *Client) as(ctx context.Context, token string) caller {
	return func(method, path string, body any) (answer, error) { return c.send(ctx, method, path, token, body) }
}

// fetch makes a request with the access of the agent.
func (c *Client) fetch(ctx context.Context, method, path string, body, target any) error {
	return c.asAgent(ctx).fetch(method, path, body, target)
}

func (c *Client) asAgent(ctx context.Context) caller {
	return func(method, path string, body any) (answer, error) { return c.call(ctx, method, path, body) }
}

func (c *Client) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
}

// signIn returns a token, and whether it is new.
func (c *Client) signIn(ctx context.Context) (token string, fresh bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Until(c.expires) > tokenReserve {
		return c.token, false, nil
	}
	data, err := os.ReadFile(c.credentials)
	if err != nil {
		return "", false, ErrNotReady
	}
	var access approle
	if json.Unmarshal(data, &access) != nil {
		return "", false, ErrCredentials
	}
	token, expires, err := c.logIn(ctx, access)
	if err != nil {
		return "", false, err
	}
	c.token, c.expires = token, expires
	return token, true, nil
}

// logIn returns a new token.
func (c *Client) logIn(ctx context.Context, access approle) (token string, expires time.Time, err error) {
	result, err := c.send(ctx, http.MethodPost, "auth/approle/login", "", access)
	if err != nil {
		return "", time.Time{}, err
	}
	var login struct {
		Auth struct {
			Token string `json:"client_token"`
			Lease int    `json:"lease_duration"`
		} `json:"auth"`
	}
	switch {
	case result.status == http.StatusServiceUnavailable:
		return "", time.Time{}, ErrSealed
	case result.status != http.StatusOK || json.Unmarshal(result.body, &login) != nil || login.Auth.Token == "":
		return "", time.Time{}, ErrCredentials
	}
	return login.Auth.Token, time.Now().Add(time.Duration(login.Auth.Lease) * time.Second), nil
}

// Status describes the server.
type Status struct {
	Initialized, Sealed bool
	// Standby is true until the server can change something.
	Standby bool
	Version string
}

// Status asks for the state of the server.
func (c *Client) Status(ctx context.Context) (Status, error) {
	// By default, the status code depends on the state.
	result, err := c.send(ctx, http.MethodGet, "sys/health?standbyok=true&sealedcode=200&uninitcode=200", "", nil)
	if err != nil {
		return Status{}, err
	}
	var status Status
	if result.status != http.StatusOK || json.Unmarshal(result.body, &status) != nil {
		return Status{}, ErrAnswer
	}
	return status, nil
}

// Ready returns nil if the agent can use the server, and what is missing otherwise.
func (c *Client) Ready(ctx context.Context) error {
	status, err := c.Status(ctx)
	switch {
	case err != nil:
		return err
	case !status.Initialized:
		return ErrNotReady
	case status.Sealed:
		return ErrSealed
	}
	return c.fetch(ctx, http.MethodGet, "auth/token/lookup-self", nil, nil)
}

func ref(scope, name string) string { return scope + "/" + name }

// plain reports whether a name can be a part of a path. The caller has checked names of
// apps already. This keeps a mistake there from reaching another secret.
func plain(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	})
}

func checkPath(path string) error {
	parts := strings.Split(path, "/")
	if len(parts) != 2 || (parts[0] != ScopeApps && parts[0] != ScopePlatform) || !plain(parts[1]) {
		return fault.Newf("%q is not the path of a secret", path)
	}
	return nil
}
