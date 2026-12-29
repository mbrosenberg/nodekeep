// Package oidc signs users in through an OpenID Connect provider, using the
// authorization code flow with PKCE.
package oidc

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/mbrosenberg/nodekeep/internal/server/session"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
)

const (
	// loginTimeout is how long a user may take at the provider.
	loginTimeout = 10 * time.Minute
	// providerTimeout bounds each request to the provider.
	providerTimeout = 10 * time.Second
	// loginCookie remembers a login attempt.
	loginCookie = "login"
	// maxReturnTo bounds the path to return to. Browsers drop cookies over 4 KiB,
	// and the login attempt would be lost with it.
	maxReturnTo = 256

	// failedPath shows the sign-in page with an error message.
	failedPath = "/?login=failed"
)

// Config describes the client registration at the provider.
type Config struct {
	Issuer       string
	ClientID     string
	ClientSecret string // empty for a public client
	PublicURL    string // external base URL of nodekeep-server
	Scopes       []string
	GroupsClaim  string
}

// Handler implements the login flow.
type Handler struct {
	cfg      Config
	sessions *session.Manager
	store    *store.Store
	client   *http.Client
	sealer   cipher.AEAD
	now      func() time.Time

	mu        sync.Mutex
	discovery *discovery // the current or successful one, or nil
}

// discovery is a request for the provider metadata. The results may be read once
// done is closed.
type discovery struct {
	done     chan struct{}
	provider *oidc.Provider
	err      error
}

// NewHandler returns a handler. It contacts the provider when it is first
// needed, so that Nodekeep starts even if the provider is down.
func NewHandler(cfg Config, sessions *session.Manager, db *store.Store) (*Handler, error) {
	// Login attempts do not survive a restart, so the key does not have to either.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	sealer, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Handler{
		cfg: cfg, sessions: sessions, store: db, sealer: sealer, now: time.Now,
		client: &http.Client{Timeout: providerTimeout},
	}, nil
}

// discover returns the provider metadata, loading it on first use. Concurrent
// callers share one request, so that they do not queue up behind each other if
// the provider hangs.
func (h *Handler) discover(ctx context.Context) (*oidc.Provider, error) {
	h.mu.Lock()
	current := h.discovery
	if current == nil {
		current = &discovery{done: make(chan struct{})}
		h.discovery = current
		go h.runDiscovery(current, h.cfg.Issuer)
	}
	h.mu.Unlock()

	select {
	case <-current.done:
		return current.provider, current.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h *Handler) runDiscovery(current *discovery, issuer string) {
	defer close(current.done)
	// The provider keeps this context to fetch signing keys later, so it must not
	// end with a request.
	provider, err := oidc.NewProvider(oidc.ClientContext(context.Background(), h.client), issuer)
	if err != nil {
		current.err = fmt.Errorf("discover OIDC provider: %w", err)
		// The next login tries again.
		h.mu.Lock()
		h.discovery = nil
		h.mu.Unlock()
		return
	}
	current.provider = provider
}

func (h *Handler) oauth(provider *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     h.cfg.ClientID,
		ClientSecret: h.cfg.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  strings.TrimRight(h.cfg.PublicURL, "/") + "/auth/callback",
		Scopes:       h.cfg.Scopes,
	}
}

// attempt is the state of one login. It is kept in an encrypted cookie, which
// ties the attempt to the browser that started it.
type attempt struct {
	State    string    `json:"state"`
	Nonce    string    `json:"nonce"`
	Verifier string    `json:"verifier"`
	ReturnTo string    `json:"returnTo"`
	Expires  time.Time `json:"expires"`
}

func (h *Handler) seal(a attempt) (string, error) {
	data, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(h.sealer.Seal(nil, nil, data, nil)), nil
}

func (h *Handler) open(r *http.Request) (attempt, error) {
	cookie, err := r.Cookie(h.sessions.FullCookieName(loginCookie))
	if err != nil {
		return attempt{}, errors.New("no login attempt in this browser")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return attempt{}, errors.New("malformed login cookie")
	}
	data, err := h.sealer.Open(nil, nil, sealed, nil)
	if err != nil {
		return attempt{}, errors.New("login cookie was not issued by this process")
	}
	var a attempt
	if err := json.Unmarshal(data, &a); err != nil {
		return attempt{}, err
	}
	if !h.now().Before(a.Expires) {
		return attempt{}, errors.New("login attempt has expired")
	}
	return a, nil
}

// Login sends the browser to the provider.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	provider, err := h.discover(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	a := attempt{
		State:    rand.Text(),
		Nonce:    rand.Text(),
		Verifier: oauth2.GenerateVerifier(),
		ReturnTo: localPath(r.URL.Query().Get("returnTo")),
		Expires:  h.now().Add(loginTimeout),
	}
	sealed, err := h.seal(a)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	http.SetCookie(w, h.sessions.Cookie(loginCookie, sealed, loginTimeout))
	http.Redirect(w, r, h.oauth(provider).AuthCodeURL(a.State, oidc.Nonce(a.Nonce), oauth2.S256ChallengeOption(a.Verifier)), http.StatusSeeOther)
}

// localPath returns target if it is a path within Nodekeep of reasonable length,
// and "/" otherwise, so that the login flow cannot redirect to another site.
func localPath(target string) string {
	parsed, err := url.Parse(target)
	// Browsers treat a backslash like a slash, so /\example.net is another host.
	if err != nil || len(target) > maxReturnTo || parsed.IsAbs() || parsed.Host != "" || !strings.HasPrefix(parsed.Path, "/") ||
		strings.HasPrefix(target, "//") || strings.ContainsAny(target, "\\\r\n\t") {
		return "/"
	}
	return target
}

// Callback receives the browser from the provider and starts a session.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	a, err := h.open(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	query := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(a.State)) != 1 {
		// Keep the cookie. It may belong to a newer attempt in another tab.
		h.fail(w, r, errors.New("state does not match the login attempt"))
		return
	}
	// An attempt can be used once.
	http.SetCookie(w, h.sessions.Cookie(loginCookie, "", 0))
	if code := query.Get("error"); code != "" {
		h.fail(w, r, fmt.Errorf("provider answered %q: %q", code, query.Get("error_description")))
		return
	}
	identity, err := h.identify(r.Context(), query.Get("code"), a)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if _, err := h.sessions.Start(w, r, identity); err != nil {
		h.fail(w, r, err)
		return
	}
	detail := ""
	if identity.Passkey {
		detail = "signed in with a passkey"
	}
	if err := h.store.AppendAudit(r.Context(), store.AuditRecord{
		Actor: identity.Actor(), Action: "session.login", Target: "nodekeep", Outcome: store.OutcomeSuccess, Detail: detail,
	}); err != nil {
		slog.Error("cannot record audit event", "action", "session.login", "error", err)
	}
	http.Redirect(w, r, a.ReturnTo, http.StatusSeeOther)
}

// fail logs the cause and shows the sign-in page. Failures are not written to
// the audit log, because anyone can cause them.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.Warn("login failed", "error", err)
	http.Redirect(w, r, failedPath, http.StatusSeeOther)
}

// identify exchanges the authorization code and validates the ID token.
func (h *Handler) identify(ctx context.Context, code string, a attempt) (store.Identity, error) {
	provider, err := h.discover(ctx)
	if err != nil {
		return store.Identity{}, err
	}
	ctx = oidc.ClientContext(ctx, h.client)
	token, err := h.oauth(provider).Exchange(ctx, code, oauth2.VerifierOption(a.Verifier))
	if err != nil {
		return store.Identity{}, fmt.Errorf("exchange authorization code: %w", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return store.Identity{}, errors.New("provider returned no ID token")
	}
	idToken, err := provider.Verifier(&oidc.Config{ClientID: h.cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return store.Identity{}, fmt.Errorf("verify ID token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(a.Nonce)) != 1 {
		return store.Identity{}, errors.New("nonce does not match the login attempt")
	}

	claims := map[string]json.RawMessage{}
	if err := idToken.Claims(&claims); err != nil {
		return store.Identity{}, fmt.Errorf("read ID token: %w", err)
	}
	if err := h.addUserInfo(ctx, provider, token, idToken.Subject, claims); err != nil {
		return store.Identity{}, err
	}
	return h.identity(idToken, claims)
}

// addUserInfo adds claims that are missing from the ID token. Some providers
// report profile and groups only through the user info endpoint.
func (h *Handler) addUserInfo(ctx context.Context, provider *oidc.Provider, token *oauth2.Token, subject string, claims map[string]json.RawMessage) error {
	if _, ok := claims[h.cfg.GroupsClaim]; ok || provider.UserInfoEndpoint() == "" {
		return nil
	}
	info, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		return fmt.Errorf("read user info: %w", err)
	}
	if info.Subject != subject {
		return errors.New("user info describes another user")
	}
	extra := map[string]json.RawMessage{}
	if err := info.Claims(&extra); err != nil {
		return fmt.Errorf("read user info: %w", err)
	}
	for _, name := range []string{"name", "preferred_username", "email", h.cfg.GroupsClaim} {
		if _, ok := claims[name]; !ok && extra[name] != nil {
			claims[name] = extra[name]
		}
	}
	return nil
}

func (h *Handler) identity(idToken *oidc.IDToken, claims map[string]json.RawMessage) (store.Identity, error) {
	text := func(name string) string {
		var value string
		_ = json.Unmarshal(claims[name], &value) // other types count as absent
		return value
	}
	groups, err := stringList(claims[h.cfg.GroupsClaim])
	if err != nil {
		return store.Identity{}, fmt.Errorf("claim %q: %w", h.cfg.GroupsClaim, err)
	}
	methods, err := stringList(claims["amr"])
	if err != nil {
		methods = nil
	}
	identity := store.Identity{
		Subject:         idToken.Subject,
		Email:           text("email"),
		Groups:          groups,
		Method:          "oidc",
		Passkey:         usedPasskey(methods, text("acr")),
		AuthenticatedAt: idToken.IssuedAt,
	}
	var authTime int64
	if json.Unmarshal(claims["auth_time"], &authTime) == nil && authTime > 0 {
		identity.AuthenticatedAt = time.Unix(authTime, 0)
	}
	identity.DisplayName = cmp.Or(text("name"), text("preferred_username"), identity.Email, identity.Subject)
	return identity, nil
}

// stringList decodes a claim that is a list of strings, or a single string.
func stringList(data json.RawMessage) ([]string, error) {
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return []string{}, nil
	}
	var single string
	if json.Unmarshal(data, &single) == nil {
		return []string{single}, nil
	}
	list := []string{}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, errors.New("must be a list of strings")
	}
	return list, nil
}

// usedPasskey interprets the authentication methods reported by the provider:
// "hwk" and "swk" are proofs of possession of a key (RFC 8176), and "phr" and
// "phrh" mean phishing-resistant authentication. Anything else counts as no
// passkey. The result is shown to the user and grants nothing.
func usedPasskey(methods []string, acr string) bool {
	return acr == "phr" || acr == "phrh" || slices.Contains(methods, "hwk") || slices.Contains(methods, "swk")
}
