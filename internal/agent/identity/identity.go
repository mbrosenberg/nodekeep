// Package identity decides who a user is. It checks the ID tokens of the identity
// provider itself, so that nodekeep-server cannot make up a user, nor their consent
// to a change.
package identity

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
)

const (
	// maxAge is how long ago a user may have used their passkey to confirm a plan.
	maxAge = 2 * time.Minute
	// clockSkew is how far the clock of the provider may be off. It usually runs on
	// the same host.
	clockSkew = 30 * time.Second
	// passkeyMethod is how tokens name a passkey, "phishing-resistant" in RFC 8176.
	passkeyMethod = "phr"
)

// ErrDenied means that a token does not prove what it should. The errors that wrap it
// are fit for users.
var ErrDenied = fault.Of(connect.CodePermissionDenied, "the sign-in was not accepted")

// ErrNoPasskey means that the user has signed in to the provider without a passkey.
var ErrNoPasskey = denied("it was not made with a passkey")

func denied(reason string) error { return fmt.Errorf("%w: %s", ErrDenied, reason) }

// Verifier checks ID tokens.
type Verifier struct {
	issuer func(context.Context) (string, error)
	keys   oidc.KeySet
	now    func() time.Time
}

// NewVerifier returns a verifier for the tokens that a provider signs with one of keys. issuer returns the address of the provider, which changes with
// the domain.
func NewVerifier(issuer func(context.Context) (string, error), keys oidc.KeySet) *Verifier {
	return &Verifier{issuer: issuer, keys: keys, now: time.Now}
}

// User returns the user of a token that clientID has requested with nonce. With
// ErrNoPasskey, it returns the subject of the token too.
func (v *Verifier) User(ctx context.Context, clientID, token, nonce string) (store.User, error) {
	user, _, err := v.verify(ctx, clientID, token, nonce)
	return user, err
}

// Confirm checks that the user has just used their passkey, for the one thing that
// nonce stands for, which exists since the given time.
func (v *Verifier) Confirm(ctx context.Context, token, nonce string, since time.Time) (store.User, error) {
	user, authenticated, err := v.verify(ctx, agentclient.ClientID, token, nonce)
	if err != nil {
		return store.User{}, err
	}
	switch now := v.now(); {
	case authenticated.IsZero():
		return store.User{}, denied("the identity provider did not say when you used your passkey")
	case authenticated.Before(since.Add(-clockSkew)) || authenticated.Before(now.Add(-maxAge)):
		return store.User{}, denied("the identity provider did not ask for your passkey again")
	case authenticated.After(now.Add(clockSkew)):
		return store.User{}, denied("the clock of the identity provider is wrong")
	}
	return user, nil
}

func (v *Verifier) verify(ctx context.Context, clientID, raw, nonce string) (store.User, time.Time, error) {
	issuer, err := v.issuer(ctx)
	if err != nil {
		return store.User{}, time.Time{}, err
	}
	token, err := oidc.NewVerifier(issuer, v.keys, &oidc.Config{ClientID: clientID, Now: v.now}).Verify(ctx, raw)
	if err != nil {
		return store.User{}, time.Time{}, fmt.Errorf("%w: %w", ErrDenied, err)
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(token.Nonce), []byte(nonce)) != 1 {
		return store.User{}, time.Time{}, denied("it was made for something else")
	}
	var claims struct {
		Name          string `json:"name"`
		Username      string `json:"preferred_username"`
		Email         string `json:"email"`
		Groups        groups `json:"groups"`
		Authenticated int64  `json:"auth_time"`
		Methods       groups `json:"amr"`
	}
	if err := token.Claims(&claims); err != nil {
		return store.User{}, time.Time{}, denied("it cannot be read")
	}
	// Pocket ID also signs in with a code that an administrator has made. It is only
	// meant for adding a passkey.
	if !slices.Contains(claims.Methods, passkeyMethod) {
		return store.User{Subject: token.Subject}, time.Time{}, ErrNoPasskey
	}
	var authenticated time.Time
	if claims.Authenticated > 0 {
		authenticated = time.Unix(claims.Authenticated, 0)
	}
	return store.User{
		Subject:  token.Subject,
		Name:     cmp.Or(claims.Name, claims.Username, claims.Email, token.Subject),
		Username: claims.Username,
		Email:    claims.Email,
		Groups:   claims.Groups,
	}, authenticated, nil
}

// groups accepts a list, and a single group without one.
type groups []string

func (g *groups) UnmarshalJSON(data []byte) error {
	var single string
	if json.Unmarshal(data, &single) == nil && single != "" {
		*g = groups{single}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(g))
}
