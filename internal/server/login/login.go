// Package login sends browsers to the identity provider, to sign in to Nodekeep or to an
// app. It passes the ID token of the provider on to nodekeep-agent, which alone decides what
// it proves.
package login

import (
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
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// attemptTimeout is how long a user may take at the provider.
	attemptTimeout = 10 * time.Minute
	// requestTimeout bounds each request to the provider.
	requestTimeout = 10 * time.Second
	// maxReturnTo bounds the path to return to, because it has to fit into a cookie.
	maxReturnTo = 512

	sessionCookie = "session"
	attemptCookie = "attempt"
	// visitCookie belongs to the address of an app.
	visitCookie = "visit"
)

// Config describes the client at the provider.
type Config struct {
	Issuer string
	// Address is where this process reaches the provider, if that is not the issuer.
	Address   string
	PublicURL string // where browsers reach nodekeep-server
	// InsecureCookies lets cookies work over plain HTTP, for local development.
	InsecureCookies bool
}

// Handler serves the paths below /auth/.
type Handler struct {
	cfg    Config
	agent  agentclient.Client
	client *http.Client
	sealer cipher.AEAD
	now    func() time.Time

	mu       sync.Mutex
	provider *oidc.Provider
}

// New returns a handler. It contacts the provider when it is first needed, so that the
// server starts even if the provider does not run.
func New(cfg Config, agent agentclient.Client) (*Handler, error) {
	// Attempts do not survive a restart, so the key does not have to either.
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
	client, err := oidcClient(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{cfg: cfg, agent: agent, sealer: sealer, now: time.Now, client: client}, nil
}

// oidcClient talks to the provider. If Address is set, requests for the public issuer go
// there, so that this process needs neither DNS nor a certificate. Discovery still names
// the public issuer, which is what the apps have to reach.
func oidcClient(cfg Config) (*http.Client, error) {
	client := &http.Client{Timeout: requestTimeout}
	if cfg.Address == "" || cfg.Address == cfg.Issuer {
		return client, nil
	}
	issuer, err := url.Parse(cfg.Issuer)
	if err != nil || issuer.Host == "" {
		return nil, fmt.Errorf("the issuer %q is not a URL", cfg.Issuer)
	}
	address, err := url.Parse(cfg.Address)
	if err != nil || address.Host == "" || address.Scheme == "" {
		return nil, fmt.Errorf("the address %q of the identity provider is not a URL", cfg.Address)
	}
	client.Transport = issuerTransport{issuerHost: issuer.Host, address: address, next: http.DefaultTransport}
	return client, nil
}

// issuerTransport sends a request for the public issuer to the address of the provider.
type issuerTransport struct {
	issuerHost string
	address    *url.URL
	next       http.RoundTripper
}

func (t issuerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.EqualFold(req.URL.Host, t.issuerHost) {
		return t.next.RoundTrip(req)
	}
	clone := req.Clone(req.Context())
	target := *req.URL
	target.Scheme, target.Host = t.address.Scheme, t.address.Host
	clone.URL = &target
	clone.Host = t.address.Host
	return t.next.RoundTrip(clone)
}

// Register adds the routes to mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", h.login)
	mux.HandleFunc("GET "+agentclient.CallbackPath, func(w http.ResponseWriter, r *http.Request) { h.callback(w, r, "") })
	mux.HandleFunc("GET /auth/visit", h.visit)
	mux.HandleFunc("GET "+agentclient.DevicePath, h.device)
	mux.HandleFunc("POST /auth/logout", h.logout)
}

// Token returns the session token that the browser has sent, or "".
func (h *Handler) Token(r *http.Request) string { return h.cookie(r, sessionCookie) }

func (h *Handler) cookie(r *http.Request, name string) string {
	cookie, err := r.Cookie(h.cookieName(name))
	if err != nil {
		return ""
	}
	return cookie.Value
}

// cookieName returns the full name of a cookie. Browsers accept the prefix __Host- only
// for cookies that are Secure and belong to a single host.
func (h *Handler) cookieName(name string) string {
	if h.cfg.InsecureCookies {
		return "nodekeep_" + name
	}
	return "__Host-nodekeep_" + name
}

func (h *Handler) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	cookie := &http.Cookie{
		Name: h.cookieName(name), Value: value, Path: "/", MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: !h.cfg.InsecureCookies, SameSite: http.SameSiteLaxMode,
	}
	if value == "" {
		cookie.MaxAge = -1 // delete
	}
	http.SetCookie(w, cookie)
}

// attempt is a visit to the provider. It is kept in an encrypted cookie, which ties it
// to the browser that started it.
type attempt struct {
	State    string    `json:"state"`
	Nonce    string    `json:"nonce"`
	Verifier string    `json:"verifier"`
	ReturnTo string    `json:"return_to,omitempty"`
	Expires  time.Time `json:"expires"`
	// Host is the address of the app to sign in to. It is empty for Nodekeep itself.
	Host string `json:"host,omitempty"`
}

// seal encrypts something that only this process can read.
func (h *Handler) seal(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(h.sealer.Seal(nil, nil, data, nil)), nil
}

func (h *Handler) open(r *http.Request) (attempt, error) {
	var a attempt
	value := h.cookie(r, attemptCookie)
	if value == "" {
		return a, errors.New("this browser has not started an attempt")
	}
	if err := h.unseal(value, &a); err != nil {
		return attempt{}, fmt.Errorf("the cookie of the attempt: %w", err)
	}
	if !h.now().Before(a.Expires) {
		return attempt{}, errors.New("the attempt has expired")
	}
	return a, nil
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	// Pocket ID may know the user already, but only a passkey opens Nodekeep.
	h.send(w, r, attempt{ReturnTo: localPath(r.URL.Query().Get("return_to"))},
		oauth2.SetAuthURLParam("max_age", "0"), oauth2.SetAuthURLParam("prompt", "login"))
}

// send remembers the attempt, and sends the browser to the provider.
func (h *Handler) send(w http.ResponseWriter, r *http.Request, a attempt, options ...oauth2.AuthCodeOption) {
	provider, err := h.discover(r.Context())
	if err != nil {
		h.fail(w, r, a.Host, err)
		return
	}
	a.State, a.Nonce, a.Verifier, a.Expires = rand.Text(), rand.Text(), oauth2.GenerateVerifier(), h.now().Add(attemptTimeout)
	sealed, err := h.seal(a)
	if err != nil {
		h.fail(w, r, a.Host, err)
		return
	}
	h.setCookie(w, attemptCookie, sealed, attemptTimeout)
	options = append(options, oidc.Nonce(a.Nonce), oauth2.S256ChallengeOption(a.Verifier))
	target, err := h.deviceURL(h.oauth(provider, a.Host).AuthCodeURL(a.State, options...))
	if err != nil {
		h.fail(w, r, a.Host, err)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// discover returns the addresses of the provider, and asks for them on first use.
func (h *Handler) discover(ctx context.Context) (*oidc.Provider, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.provider != nil {
		return h.provider, nil
	}
	// The agent checks the issuer of each token. Requests for it go to Address, if that is set.
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, h.client), h.cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("ask the identity provider for its addresses: %w", err)
	}
	h.provider = provider
	return provider, nil
}

// oauth describes the sign-in to an app, or to Nodekeep itself if host is empty.
func (h *Handler) oauth(provider *oidc.Provider, host string) *oauth2.Config {
	config := &oauth2.Config{
		ClientID: agentclient.ClientID, Endpoint: provider.Endpoint(),
		RedirectURL: strings.TrimRight(h.cfg.PublicURL, "/") + agentclient.CallbackPath,
		Scopes:      []string{oidc.ScopeOpenID, "profile", "email", "groups"},
	}
	if host != "" {
		config.ClientID, config.RedirectURL = agentclient.AppsClientID, agentclient.VisitCallbackURL(host)
	}
	return config
}

// callback receives the browser from the provider, at the address of an app or, if host is
// empty, at the one of Nodekeep.
func (h *Handler) callback(w http.ResponseWriter, r *http.Request, host string) {
	a, err := h.open(r)
	if err == nil && a.Host != host {
		err = errors.New("the attempt is for another address")
	}
	if err != nil {
		h.fail(w, r, host, err)
		return
	}
	query := r.URL.Query()
	state, device := h.splitState(query.Get("state"))
	if subtle.ConstantTimeCompare([]byte(state), []byte(a.State)) != 1 {
		// Keep the cookie. It may belong to a newer attempt in another tab.
		h.fail(w, r, host, errors.New("the state does not match the attempt"))
		return
	}
	// An attempt can be used once.
	h.setCookie(w, attemptCookie, "", 0)
	if code := query.Get("error"); code != "" {
		h.fail(w, r, host, fmt.Errorf("the identity provider answered %q: %q", code, query.Get("error_description")))
		return
	}
	token, err := h.exchange(r.Context(), query.Get("code"), a)
	if err != nil {
		h.fail(w, r, host, err)
		return
	}
	name, target := sessionCookie, a.ReturnTo
	if host != "" {
		// Traefik reads a path alone as one of this server, which no browser can reach.
		name, target = visitCookie, "https://"+host+a.ReturnTo
	}
	response, err := h.agent.SignIn(r.Context(), connect.NewRequest(&nodekeepv1.SignInRequest{
		IdToken: token, Nonce: a.Nonce, Host: host, Address: AddressOf(r), Tunnel: ThroughTunnel(r), UserAgent: userAgent(r), DeviceToken: device, ReplacedToken: h.cookie(r, name),
	}))
	if err != nil {
		h.fail(w, r, host, err)
		return
	}
	h.setCookie(w, name, response.Msg.GetSessionToken(), response.Msg.GetExpireTime().AsTime().Sub(h.now()))
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// exchange redeems the authorization code for an ID token.
func (h *Handler) exchange(ctx context.Context, code string, a attempt) (string, error) {
	provider, err := h.discover(ctx)
	if err != nil {
		return "", err
	}
	token, err := h.oauth(provider, a.Host).Exchange(oidc.ClientContext(ctx, h.client), code, oauth2.VerifierOption(a.Verifier))
	if err != nil {
		return "", fmt.Errorf("redeem the authorization code: %w", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return "", errors.New("the identity provider returned no ID token")
	}
	return raw, nil
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	req := connect.NewRequest(&nodekeepv1.SignOutRequest{})
	req.Header().Set(agentclient.SessionHeader, h.Token(r))
	if _, err := h.agent.SignOut(r.Context(), req); err != nil && connect.CodeOf(err) != connect.CodeUnauthenticated {
		slog.Warn("cannot end a session", "error", err)
		http.Error(w, "The session could not be ended.", http.StatusBadGateway)
		return
	}
	h.setCookie(w, sessionCookie, "", 0)
	w.WriteHeader(http.StatusNoContent)
}

// fail logs the cause, and returns to the page for the sign-in. The address contains a code
// only, because anyone can make a link with a text of their own.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, host string, err error) {
	slog.Warn("an attempt at the identity provider has failed", "host", host, "error", err)
	if host != "" {
		say(w, http.StatusForbidden, message{Title: "The sign-in did not work", Text: "Try it again.", Action: "Sign in with passkey", Href: "/"})
		return
	}
	reason := "failed"
	if connect.CodeOf(err) == connect.CodePermissionDenied {
		reason = "denied"
	}
	http.Redirect(w, r, "/sign-in?problem="+reason, http.StatusSeeOther)
}

// localPath returns target if it is a path within Nodekeep of reasonable length, and "/"
// otherwise, so that the sign-in cannot lead to another site.
func localPath(target string) string {
	parsed, err := url.Parse(target)
	// Browsers treat a backslash like a slash, so /\example.net is another host.
	if err != nil || len(target) > maxReturnTo || parsed.IsAbs() || parsed.Host != "" || !strings.HasPrefix(parsed.Path, "/") ||
		strings.HasPrefix(target, "//") || strings.ContainsAny(target, "\\\r\n\t") {
		return "/"
	}
	return target
}
