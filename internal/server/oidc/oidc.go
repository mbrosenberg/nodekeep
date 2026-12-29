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

	// maxAuthAge is how long ago the user may have signed in at the provider for a
	// step-up to count.
	maxAuthAge = 2 * time.Minute
	// clockSkew is how far the clock of the provider may be ahead.
	clockSkew = time.Minute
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
	// Session is the ID of the session that a step-up is for. It is empty for a
	// login.
	Session string `json:"session,omitempty"`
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
	a := attempt{ReturnTo: localPath(r.URL.Query().Get("returnTo"))}
	location, err := h.start(w, r, a)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	http.Redirect(w, r, location, http.StatusSeeOther)
}

// StepUp prepares a step-up of a session, and returns the address at the
// provider where its user signs in again, even if the provider still remembers
// them. It does not redirect there. The caller hands the address to the page
// that asked for it, which only a request from Nodekeep itself can be: a
// redirect would also follow a link on another site.
func (h *Handler) StepUp(w http.ResponseWriter, r *http.Request, current store.Session) (string, error) {
	return h.start(w, r, attempt{ReturnTo: localPath(r.URL.Query().Get("return_to")), Session: current.ID},
		oauth2.SetAuthURLParam("max_age", "0"), oauth2.SetAuthURLParam("prompt", "login"))
}

// start completes an attempt, remembers it in a cookie, and returns the address
// at the provider where the browser continues.
func (h *Handler) start(w http.ResponseWriter, r *http.Request, a attempt, options ...oauth2.AuthCodeOption) (string, error) {
	provider, err := h.discover(r.Context())
	if err != nil {
		return "", err
	}
	a.State, a.Nonce, a.Verifier = rand.Text(), rand.Text(), oauth2.GenerateVerifier()
	a.Expires = h.now().Add(loginTimeout)
	sealed, err := h.seal(a)
	if err != nil {
		return "", err
	}
	http.SetCookie(w, h.sessions.Cookie(loginCookie, sealed, loginTimeout))
	options = append(options, oidc.Nonce(a.Nonce), oauth2.S256ChallengeOption(a.Verifier))
	return h.oauth(provider).AuthCodeURL(a.State, options...), nil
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

// Callback receives the browser from the provider. It starts a session, or
// completes the step-up of the current one.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	a, err := h.open(r)
	if err != nil {
		h.fail(w, r, attempt{}, err)
		return
	}
	query := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(a.State)) != 1 {
		// Keep the cookie. It may belong to a newer attempt in another tab.
		h.fail(w, r, a, errors.New("state does not match the login attempt"))
		return
	}
	// An attempt can be used once.
	http.SetCookie(w, h.sessions.Cookie(loginCookie, "", 0))
	if code := query.Get("error"); code != "" {
		h.fail(w, r, a, fmt.Errorf("provider answered %q: %q", code, query.Get("error_description")))
		return
	}
	if a.Session != "" {
		err = h.completeStepUp(w, r, query.Get("code"), a)
	} else {
		err = h.completeLogin(w, r, query.Get("code"), a)
	}
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	http.Redirect(w, r, a.ReturnTo, http.StatusSeeOther)
}

// completeLogin starts a session for the user who signed in at the provider.
func (h *Handler) completeLogin(w http.ResponseWriter, r *http.Request, code string, a attempt) error {
	identity, err := h.identify(r.Context(), code, a)
	if err != nil {
		return err
	}
	if _, err := h.sessions.Start(w, r, identity); err != nil {
		return err
	}
	detail := ""
	if identity.Passkey {
		detail = "signed in with a passkey"
	}
	// Every user can sign in as often as they like.
	if err := h.store.AppendLimitedAudit(r.Context(), identity.Subject, store.AuditRecord{
		Actor: identity.Actor(), Action: "session.login", Target: "nodekeep", Outcome: store.OutcomeSuccess, Detail: detail,
	}); err != nil {
		slog.Error("cannot record audit event", "action", "session.login", "error", err)
	}
	return nil
}

// fail logs the cause and shows the sign-in page, or the page that asked for a
// step-up. It does not write to the audit log, because anyone can cause failures.
// completeStepUp records those in which the provider confirmed the wrong thing.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, a attempt, err error) {
	if a.Session == "" {
		slog.Warn("login failed", "error", err)
		http.Redirect(w, r, failedPath, http.StatusSeeOther)
		return
	}
	slog.Warn("step-up failed", "error", err)
	target, err := url.Parse(a.ReturnTo)
	if err != nil { // cannot happen after localPath
		target = &url.URL{Path: "/"}
	}
	query := target.Query()
	query.Set("step_up", "failed")
	target.RawQuery = query.Encode()
	http.Redirect(w, r, target.String(), http.StatusSeeOther)
}

// completeStepUp checks that the user of the current session has just signed in
// at the provider, and records it. The session gets a new cookie, so that the
// step-up belongs to this browser alone, and does not change otherwise.
func (h *Handler) completeStepUp(w http.ResponseWriter, r *http.Request, code string, a attempt) error {
	current, err := h.sessions.FromRequest(r)
	if err != nil {
		return err
	}
	if current.ID != a.Session {
		return errors.New("the browser has another session now")
	}
	answer, err := h.exchange(r.Context(), code, a)
	if err != nil {
		return err
	}
	reject := func(reason string) error {
		record := store.AuditRecord{Actor: current.Actor(), Action: "session.step_up", Target: "nodekeep", Outcome: store.OutcomeDenied, Detail: reason}
		return errors.Join(errors.New(reason), h.store.AppendLimitedAudit(r.Context(), current.Subject, record))
	}
	if subtle.ConstantTimeCompare([]byte(answer.idToken.Subject), []byte(current.Subject)) != 1 {
		return reject("the provider confirmed another user")
	}
	at, ok := answer.authTime()
	if !ok {
		return reject("the provider did not report when the user signed in")
	}
	if age := h.now().Sub(at); age > maxAuthAge || age < -clockSkew {
		return reject("the provider did not ask the user to sign in again")
	}
	detail := "confirmed at the provider, which did not report a passkey"
	if answer.passkey() {
		detail = "confirmed with a passkey"
	}
	_, err = h.sessions.RotateForStepUp(w, r, current, detail)
	return err
}

// answer is what the provider returned for an authorization code.
type answer struct {
	provider *oidc.Provider
	token    *oauth2.Token
	idToken  *oidc.IDToken
	claims   map[string]json.RawMessage
}

// text returns a claim that is a string. Other types count as absent.
func (a answer) text(name string) string {
	var value string
	_ = json.Unmarshal(a.claims[name], &value)
	return value
}

// authTime returns when the user signed in at the provider, if it is known.
func (a answer) authTime() (time.Time, bool) {
	var seconds int64
	if json.Unmarshal(a.claims["auth_time"], &seconds) != nil || seconds <= 0 {
		return time.Time{}, false
	}
	return time.Unix(seconds, 0), true
}

// passkey reports whether the provider says that the user signed in with one.
func (a answer) passkey() bool {
	methods, _ := stringList(a.claims["amr"]) // nil if it is malformed
	return usedPasskey(methods, a.text("acr"))
}

// exchange redeems the authorization code and validates the ID token.
func (h *Handler) exchange(ctx context.Context, code string, a attempt) (answer, error) {
	provider, err := h.discover(ctx)
	if err != nil {
		return answer{}, err
	}
	ctx = oidc.ClientContext(ctx, h.client)
	token, err := h.oauth(provider).Exchange(ctx, code, oauth2.VerifierOption(a.Verifier))
	if err != nil {
		return answer{}, fmt.Errorf("exchange authorization code: %w", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return answer{}, errors.New("provider returned no ID token")
	}
	idToken, err := provider.Verifier(&oidc.Config{ClientID: h.cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return answer{}, fmt.Errorf("verify ID token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(a.Nonce)) != 1 {
		return answer{}, errors.New("nonce does not match the login attempt")
	}
	claims := map[string]json.RawMessage{}
	if err := idToken.Claims(&claims); err != nil {
		return answer{}, fmt.Errorf("read ID token: %w", err)
	}
	return answer{provider: provider, token: token, idToken: idToken, claims: claims}, nil
}

// identify returns the user who signed in.
func (h *Handler) identify(ctx context.Context, code string, a attempt) (store.Identity, error) {
	answer, err := h.exchange(ctx, code, a)
	if err != nil {
		return store.Identity{}, err
	}
	if err := h.addUserInfo(oidc.ClientContext(ctx, h.client), answer); err != nil {
		return store.Identity{}, err
	}
	return h.identity(answer)
}

// addUserInfo adds claims that are missing from the ID token. Some providers
// report profile and groups only through the user info endpoint.
func (h *Handler) addUserInfo(ctx context.Context, answer answer) error {
	if _, ok := answer.claims[h.cfg.GroupsClaim]; ok || answer.provider.UserInfoEndpoint() == "" {
		return nil
	}
	info, err := answer.provider.UserInfo(ctx, oauth2.StaticTokenSource(answer.token))
	if err != nil {
		return fmt.Errorf("read user info: %w", err)
	}
	if info.Subject != answer.idToken.Subject {
		return errors.New("user info describes another user")
	}
	extra := map[string]json.RawMessage{}
	if err := info.Claims(&extra); err != nil {
		return fmt.Errorf("read user info: %w", err)
	}
	for _, name := range []string{"name", "preferred_username", "email", h.cfg.GroupsClaim} {
		if _, ok := answer.claims[name]; !ok && extra[name] != nil {
			answer.claims[name] = extra[name]
		}
	}
	return nil
}

func (h *Handler) identity(answer answer) (store.Identity, error) {
	groups, err := stringList(answer.claims[h.cfg.GroupsClaim])
	if err != nil {
		return store.Identity{}, fmt.Errorf("claim %q: %w", h.cfg.GroupsClaim, err)
	}
	identity := store.Identity{
		Subject:         answer.idToken.Subject,
		Email:           answer.text("email"),
		Groups:          groups,
		Method:          "oidc",
		Passkey:         answer.passkey(),
		AuthenticatedAt: answer.idToken.IssuedAt,
	}
	if at, ok := answer.authTime(); ok {
		identity.AuthenticatedAt = at
	}
	identity.DisplayName = cmp.Or(answer.text("name"), answer.text("preferred_username"), identity.Email, identity.Subject)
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
