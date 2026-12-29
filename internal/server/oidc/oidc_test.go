package oidc

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/session"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
)

const clientID = "nodekeep"

// fakeProvider is a minimal OpenID Connect provider.
type fakeProvider struct {
	*httptest.Server
	t   *testing.T
	key *rsa.PrivateKey

	// The authorization request that the next code belongs to.
	challenge, nonce string

	idClaims   map[string]any // added to, or replacing, the default claims
	userInfo   map[string]any
	signingKey *rsa.PrivateKey
}

func b64(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

func newProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{t: t, key: key, signingKey: key}
	reply := func(w http.ResponseWriter, body any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Error(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token",
			"jwks_uri": p.URL + "/keys", "userinfo_endpoint": p.URL + "/userinfo", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "1",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		// PKCE: only the browser session that started the login knows the verifier.
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if r.FormValue("code") != "good-code" || b64(sum[:]) != p.challenge {
			w.WriteHeader(http.StatusBadRequest)
			reply(w, map[string]string{"error": "invalid_grant"})
			return
		}
		reply(w, map[string]any{"access_token": "token", "token_type": "Bearer", "expires_in": 60, "id_token": p.idToken()})
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(w, p.userInfo)
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func (p *fakeProvider) idToken() string {
	now := time.Now().Unix()
	claims := map[string]any{"iss": p.URL, "aud": clientID, "sub": "user-1", "iat": now, "exp": now + 60, "nonce": p.nonce}
	for name, value := range p.idClaims {
		claims[name] = value
	}
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "1", "typ": "JWT"})
	payload, err := json.Marshal(claims)
	if err != nil {
		p.t.Error(err)
	}
	signed := b64(header) + "." + b64(payload)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, p.signingKey, crypto.SHA256, digest[:])
	if err != nil {
		p.t.Error(err)
	}
	return signed + "." + b64(signature)
}

type fixture struct {
	*Handler
	t        *testing.T
	provider *fakeProvider
	db       *store.Store
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	provider := newProvider(t)
	handler, err := NewHandler(Config{
		Issuer: provider.URL, ClientID: clientID, PublicURL: "https://node.home.example.dev/",
		Scopes: []string{"openid", "groups"}, GroupsClaim: "groups",
	}, session.NewManager(db, session.DefaultLifetime, false), db)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{Handler: handler, t: t, provider: provider, db: db}
}

func cookieNamed(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name && cookie.Value != "" {
			return cookie
		}
	}
	return nil
}

// login starts a login and returns its cookie and the authorization request.
func (f *fixture) login(target string) (*http.Cookie, url.Values) {
	f.t.Helper()
	rec := httptest.NewRecorder()
	f.Login(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return cookieNamed(rec.Result().Cookies(), "__Host-nodekeep_login"), f.authorization(rec)
}

// authorization returns the authorization request that a response redirects to,
// and prepares the provider for it.
func (f *fixture) authorization(rec *httptest.ResponseRecorder) url.Values {
	f.t.Helper()
	if rec.Code != http.StatusSeeOther {
		f.t.Fatalf("response = %d to %q; want a redirect to the provider", rec.Code, rec.Header().Get("Location"))
	}
	return f.authorizationAt(rec.Header().Get("Location"))
}

// authorizationAt returns the authorization request at an address of the
// provider, and prepares the provider for it.
func (f *fixture) authorizationAt(address string) url.Values {
	f.t.Helper()
	location, err := url.Parse(address)
	if err != nil || !strings.HasPrefix(address, f.provider.URL+"/authorize?") {
		f.t.Fatalf("address = %q, %v; want the authorization endpoint of the provider", address, err)
	}
	query := location.Query()
	f.provider.challenge, f.provider.nonce = query.Get("code_challenge"), query.Get("nonce")
	return query
}

func (f *fixture) callback(cookie *http.Cookie, query url.Values) *http.Response {
	f.t.Helper()
	return f.callbackWith(map[string]*http.Cookie{"login": cookie}, query)
}

// callbackWith is like callback for a browser with several cookies. Those that
// are nil are not sent.
func (f *fixture) callbackWith(cookies map[string]*http.Cookie, query url.Values) *http.Response {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/auth/callback?"+query.Encode(), nil)
	for _, cookie := range cookies {
		if cookie != nil {
			req.AddCookie(cookie)
		}
	}
	rec := httptest.NewRecorder()
	f.Callback(rec, req)
	return rec.Result()
}

// session returns the session that a response created, or nil.
func (f *fixture) session(resp *http.Response) *store.Session {
	f.t.Helper()
	cookie := cookieNamed(resp.Cookies(), "__Host-nodekeep_session")
	if cookie == nil {
		return nil
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookie)
	current, err := f.sessions.FromRequest(req)
	if err != nil {
		f.t.Fatal(err)
	}
	return &current
}

func TestLogin(t *testing.T) {
	f := newFixture(t)
	authTime := time.Now().Add(-time.Hour).Truncate(time.Second).UTC()
	f.provider.idClaims = map[string]any{
		"name": "Alex", "email": "alex@example.com", "groups": []string{"nodekeep-admins", "family"},
		"amr": []string{"hwk", "user"}, "auth_time": authTime.Unix(),
	}

	cookie, query := f.login("/auth/login?returnTo=" + url.QueryEscape("/admin/apps?x=1"))
	for name, want := range map[string]string{
		"response_type": "code", "client_id": clientID, "code_challenge_method": "S256",
		"redirect_uri": "https://node.home.example.dev/auth/callback", "scope": "openid groups",
	} {
		if got := query.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if len(query.Get("state")) < 20 || len(query.Get("nonce")) < 20 || query.Get("state") == query.Get("nonce") {
		t.Errorf("state %q and nonce %q are not random", query.Get("state"), query.Get("nonce"))
	}
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("login cookie = %v", cookie)
	}
	if strings.Contains(cookie.Value, query.Get("state")) {
		t.Error("login cookie is not encrypted")
	}

	resp := f.callback(cookie, url.Values{"code": {"good-code"}, "state": {query.Get("state")}})
	if got := resp.Header.Get("Location"); got != "/admin/apps?x=1" {
		t.Errorf("redirect after login = %q", got)
	}
	current := f.session(resp)
	if current == nil {
		t.Fatal("no session was created")
	}
	want := store.Identity{
		Subject: "user-1", DisplayName: "Alex", Email: "alex@example.com", Groups: []string{"nodekeep-admins", "family"},
		Method: "oidc", Passkey: true, AuthenticatedAt: authTime,
	}
	if !reflect.DeepEqual(current.Identity, want) {
		t.Errorf("identity = %+v, want %+v", current.Identity, want)
	}
	events, err := f.db.AuditEvents(t.Context(), 1)
	if err != nil || len(events) != 1 || events[0].Action != "session.login" || events[0].Actor != "alex@example.com (user-1)" {
		t.Errorf("audit events = %+v, %v", events, err)
	}
}

func TestClaimsFromUserInfo(t *testing.T) {
	f := newFixture(t)
	f.provider.userInfo = map[string]any{"sub": "user-1", "preferred_username": "sam", "groups": "nodekeep-users"}
	cookie, query := f.login("/auth/login")
	current := f.session(f.callback(cookie, url.Values{"code": {"good-code"}, "state": {query.Get("state")}}))
	if current == nil || current.DisplayName != "sam" || !reflect.DeepEqual(current.Groups, []string{"nodekeep-users"}) || current.Passkey {
		t.Errorf("session = %+v", current)
	}
}

func TestCallbackRejects(t *testing.T) {
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		// change alters a valid callback.
		change func(f *fixture, cookie **http.Cookie, query url.Values)
	}{
		{"missing cookie", func(_ *fixture, cookie **http.Cookie, _ url.Values) { *cookie = nil }},
		{"tampered cookie", func(_ *fixture, cookie **http.Cookie, _ url.Values) { (*cookie).Value = "AAAA" + (*cookie).Value[4:] }},
		{"wrong state", func(_ *fixture, _ **http.Cookie, query url.Values) { query.Set("state", "other") }},
		{"missing state", func(_ *fixture, _ **http.Cookie, query url.Values) { query.Del("state") }},
		{"provider error", func(_ *fixture, _ **http.Cookie, query url.Values) { query.Set("error", "access_denied") }},
		{"wrong code", func(_ *fixture, _ **http.Cookie, query url.Values) { query.Set("code", "bad-code") }},
		{"wrong verifier", func(f *fixture, _ **http.Cookie, _ url.Values) { f.provider.challenge = "other" }},
		{"expired attempt", func(f *fixture, _ **http.Cookie, _ url.Values) {
			f.now = func() time.Time { return time.Now().Add(loginTimeout) }
		}},
		{"wrong nonce", func(f *fixture, _ **http.Cookie, _ url.Values) { f.provider.nonce = "other" }},
		{"other audience", func(f *fixture, _ **http.Cookie, _ url.Values) { f.provider.idClaims["aud"] = "other-client" }},
		{"other issuer", func(f *fixture, _ **http.Cookie, _ url.Values) { f.provider.idClaims["iss"] = "https://example.net" }},
		{"expired token", func(f *fixture, _ **http.Cookie, _ url.Values) {
			f.provider.idClaims["exp"] = time.Now().Add(-time.Hour).Unix()
		}},
		{"other signing key", func(f *fixture, _ **http.Cookie, _ url.Values) { f.provider.signingKey = otherKey }},
		{"malformed groups", func(f *fixture, _ **http.Cookie, _ url.Values) {
			f.provider.idClaims["groups"] = map[string]int{"a": 1}
		}},
		{"user info of another user", func(f *fixture, _ **http.Cookie, _ url.Values) {
			delete(f.provider.idClaims, "groups")
			f.provider.userInfo = map[string]any{"sub": "user-2", "groups": []string{"nodekeep-admins"}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.provider.idClaims = map[string]any{"groups": []string{}}
			cookie, authorization := f.login("/auth/login")
			query := url.Values{"code": {"good-code"}, "state": {authorization.Get("state")}}
			tt.change(f, &cookie, query)
			resp := f.callback(cookie, query)
			if got := resp.Header.Get("Location"); got != failedPath {
				t.Errorf("redirect = %q, want %q", got, failedPath)
			}
			if f.session(resp) != nil {
				t.Error("a session was created")
			}
		})
	}
}

func TestProviderOutage(t *testing.T) {
	f := newFixture(t)
	issuer := f.cfg.Issuer
	f.cfg.Issuer = "http://127.0.0.1:1"
	rec := httptest.NewRecorder()
	f.Login(rec, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
	if got := rec.Header().Get("Location"); got != failedPath {
		t.Errorf("redirect during an outage = %q, want %q", got, failedPath)
	}
	// The next attempt asks the provider again.
	f.cfg.Issuer = issuer
	f.login("/auth/login")
}

func TestLocalPath(t *testing.T) {
	for target, want := range map[string]string{
		"/admin/apps": "/admin/apps", "/?a=1#b": "/?a=1#b", "": "/", "admin": "/", "https://example.net/": "/",
		"//example.net/": "/", `/\example.net/`: "/", "/\t/example.net": "/", "javascript:alert(1)": "/",
		"/" + strings.Repeat("a", maxReturnTo): "/",
	} {
		if got := localPath(target); got != want {
			t.Errorf("localPath(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestLoginsShareDiscovery(t *testing.T) {
	f := newFixture(t)
	var requests atomic.Int64
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		<-release
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer slow.Close()
	f.cfg.Issuer = slow.URL

	login := func(ctx context.Context) {
		f.Login(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/auth/login", nil))
	}
	var waiting sync.WaitGroup
	for range 5 {
		waiting.Go(func() { login(t.Context()) })
	}
	// A browser that gives up does not wait for the provider. This would block
	// forever otherwise, because the provider is not released yet.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	login(gone)

	for requests.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // lets all logins start waiting
	close(release)
	waiting.Wait()
	if got := requests.Load(); got != 1 {
		t.Errorf("5 concurrent logins sent %d discovery requests, want 1", got)
	}
}

func TestOlderTabDoesNotEndNewerAttempt(t *testing.T) {
	f := newFixture(t)
	f.provider.idClaims = map[string]any{"groups": []string{}}
	_, older := f.login("/auth/login")
	cookie, newer := f.login("/auth/login") // replaces the cookie of the first tab
	resp := f.callback(cookie, url.Values{"code": {"good-code"}, "state": {older.Get("state")}})
	if len(resp.Cookies()) != 0 {
		t.Errorf("the older tab changed cookies: %v", resp.Cookies())
	}
	resp = f.callback(cookie, url.Values{"code": {"good-code"}, "state": {newer.Get("state")}})
	if f.session(resp) == nil {
		t.Error("the newer attempt failed")
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "__Host-nodekeep_login" && cookie.MaxAge < 0 {
			return
		}
	}
	t.Error("the login cookie was not cleared after use")
}

// stepUp signs a user in, starts a step-up, and returns the cookies of the
// browser, the session, and the authorization request.
func (f *fixture) stepUp(returnTo string) (map[string]*http.Cookie, *store.Session, url.Values) {
	f.t.Helper()
	f.provider.idClaims = map[string]any{"email": "alex@example.com", "groups": []string{"nodekeep-admins"}}
	cookie, query := f.login("/auth/login")
	resp := f.callback(cookie, url.Values{"code": {"good-code"}, "state": {query.Get("state")}})
	current := f.session(resp)
	if current == nil {
		f.t.Fatal("no session was created")
	}
	rec := httptest.NewRecorder()
	address, err := f.StepUp(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/step-up?return_to="+url.QueryEscape(returnTo), nil), *current)
	if err != nil {
		f.t.Fatal(err)
	}
	// The page that asked opens the address. Nothing sends the browser there.
	if rec.Code != http.StatusOK || rec.Header().Get("Location") != "" || rec.Body.Len() != 0 {
		f.t.Fatalf("StepUp() wrote the response %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	return map[string]*http.Cookie{
		"session": cookieNamed(resp.Cookies(), "__Host-nodekeep_session"),
		"login":   cookieNamed(rec.Result().Cookies(), "__Host-nodekeep_login"),
	}, current, f.authorizationAt(address)
}

func (f *fixture) latestEvent() store.AuditEvent {
	f.t.Helper()
	events, err := f.db.AuditEvents(f.t.Context(), 1)
	if err != nil || len(events) != 1 {
		f.t.Fatalf("audit events = %+v, %v", events, err)
	}
	return events[0]
}

func TestStepUp(t *testing.T) {
	for _, tt := range []struct {
		name     string
		returnTo string
		claims   map[string]any
		want     string
		detail   string
	}{
		{"passkey", "/admin/security?filter=apps", map[string]any{"amr": []string{"hwk"}}, "/admin/security?filter=apps", "confirmed with a passkey"},
		{"no report of the method", "/step-up", nil, "/step-up", "did not report a passkey"},
		{"sign-in took a while", "/step-up", map[string]any{"auth_time": time.Now().Add(-100 * time.Second).Unix()}, "/step-up", ""},
		{"clock of the provider is ahead", "/step-up", map[string]any{"auth_time": time.Now().Add(30 * time.Second).Unix()}, "/step-up", ""},
		{"other site", "https://example.net/", nil, "/", ""},
		{"other host", "//example.net/admin", nil, "/", ""},
		{"backslash", `/\example.net`, nil, "/", ""},
		{"script", "javascript:alert(1)", nil, "/", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			cookies, before, query := f.stepUp(tt.returnTo)
			if query.Get("max_age") != "0" || query.Get("prompt") != "login" || query.Get("code_challenge_method") != "S256" {
				t.Errorf("authorization request = %v", query)
			}
			f.provider.idClaims["auth_time"] = time.Now().Unix()
			for name, value := range tt.claims {
				f.provider.idClaims[name] = value
			}
			// A step-up does not change who the user is.
			f.provider.idClaims["email"], f.provider.idClaims["groups"] = "sam@example.com", []string{}
			resp := f.callbackWith(cookies, url.Values{"code": {"good-code"}, "state": {query.Get("state")}})
			if got := resp.Header.Get("Location"); got != tt.want {
				t.Errorf("redirect = %q, want %q", got, tt.want)
			}
			// The step-up belongs to a new cookie, which only this browser has.
			after := f.session(resp)
			if after == nil {
				t.Fatal("the session has no new cookie")
			}
			if after.ID == before.ID || time.Since(after.StepUpAt) > time.Minute || !reflect.DeepEqual(after.Identity, before.Identity) ||
				!after.ExpiresAt.Equal(before.ExpiresAt) || !after.CreatedAt.Equal(before.CreatedAt) {
				t.Errorf("session = %+v; want a step-up, and the identity and the times of %+v", after, before)
			}
			// A copy of the previous cookie gains nothing, and ends soon.
			copied, err := f.db.Session(t.Context(), before.ID)
			if err != nil || !copied.StepUpAt.IsZero() || time.Until(copied.ExpiresAt) > time.Minute || !reflect.DeepEqual(copied.Identity, before.Identity) {
				t.Errorf("session of the previous cookie = %+v, %v; want none or one without a step-up that ends within a minute", copied, err)
			}
			if event := f.latestEvent(); event.Action != "session.step_up" || event.Outcome != store.OutcomeSuccess || event.Actor != "alex@example.com (user-1)" || !strings.Contains(event.Detail, tt.detail) {
				t.Errorf("latest audit event = %+v", event)
			}
			if _, err := f.db.VerifyAudit(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestStepUpRejects(t *testing.T) {
	type cookies = map[string]*http.Cookie
	for _, tt := range []struct {
		name string
		// change alters a valid callback.
		change func(f *fixture, cookies cookies, query url.Values)
		// denied is part of the recorded reason, if there is a record.
		denied string
		// wantLogin tells that the attempt is not recognized as a step-up.
		wantLogin bool
	}{
		{"stale sign-in", func(f *fixture, _ cookies, _ url.Values) {
			f.provider.idClaims["auth_time"] = time.Now().Add(-maxAuthAge - 5*time.Second).Unix()
		}, "sign in again", false},
		{"sign-in in the future", func(f *fixture, _ cookies, _ url.Values) {
			f.provider.idClaims["auth_time"] = time.Now().Add(clockSkew + 5*time.Second).Unix()
		}, "sign in again", false},
		{"no time of the sign-in", func(f *fixture, _ cookies, _ url.Values) { delete(f.provider.idClaims, "auth_time") }, "did not report when", false},
		{"other user", func(f *fixture, _ cookies, _ url.Values) { f.provider.idClaims["sub"] = "user-2" }, "another user", false},
		{"wrong nonce", func(f *fixture, _ cookies, _ url.Values) { f.provider.nonce = "other" }, "", false},
		{"wrong state", func(_ *fixture, _ cookies, query url.Values) { query.Set("state", "other") }, "", false},
		{"canceled at the provider", func(_ *fixture, _ cookies, query url.Values) { query.Set("error", "access_denied") }, "", false},
		{"no session", func(_ *fixture, cookies cookies, _ url.Values) { delete(cookies, "session") }, "", false},
		{"other session", func(f *fixture, cookies cookies, _ url.Values) {
			rec := httptest.NewRecorder()
			if _, err := f.sessions.Start(rec, httptest.NewRequest(http.MethodGet, "/", nil), store.Identity{Subject: "user-1"}); err != nil {
				f.t.Fatal(err)
			}
			cookies["session"] = cookieNamed(rec.Result().Cookies(), "__Host-nodekeep_session")
		}, "", false},
		{"no attempt", func(_ *fixture, cookies cookies, _ url.Values) { delete(cookies, "login") }, "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			cookies, before, authorization := f.stepUp("/admin/security?filter=apps")
			f.provider.idClaims["auth_time"] = time.Now().Unix()
			query := url.Values{"code": {"good-code"}, "state": {authorization.Get("state")}}
			tt.change(f, cookies, query)
			resp := f.callbackWith(cookies, query)
			want := "/admin/security?filter=apps&step_up=failed"
			if tt.wantLogin {
				want = failedPath
			}
			if got := resp.Header.Get("Location"); got != want {
				t.Errorf("redirect = %q, want %q", got, want)
			}
			if f.session(resp) != nil {
				t.Error("a session was created, or got a new cookie")
			}
			if after, err := f.db.Session(t.Context(), before.ID); err != nil || !reflect.DeepEqual(after, *before) {
				t.Errorf("session = %+v, %v; want it unchanged: %+v", after, err, *before)
			}
			event := f.latestEvent()
			if tt.denied == "" && event.Action != "session.login" {
				t.Errorf("latest audit event = %+v, want none about the step-up", event)
			}
			if tt.denied != "" && (event.Action != "session.step_up" || event.Outcome != store.OutcomeDenied || event.Actor != "alex@example.com (user-1)" || !strings.Contains(event.Detail, tt.denied)) {
				t.Errorf("latest audit event = %+v, want a denial with %q", event, tt.denied)
			}
		})
	}
}

func TestStepUpDuringOutage(t *testing.T) {
	f := newFixture(t)
	f.cfg.Issuer = "http://127.0.0.1:1"
	rec := httptest.NewRecorder()
	address, err := f.StepUp(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/step-up?return_to=/step-up", nil), store.Session{ID: "a"})
	if err == nil || address != "" {
		t.Errorf("StepUp() during an outage = %q, %v; want an error", address, err)
	}
	if rec.Header().Get("Location") != "" || len(rec.Result().Cookies()) != 0 {
		t.Errorf("response during an outage = %v, want no redirect and no cookie", rec.Header())
	}
}

// TestStepUpOfCopiedSession plays the case that the step-up protects against:
// someone holds a copy of the session cookie of an administrator, who then
// confirms their identity. The copy does not get the step-up.
func TestStepUpOfCopiedSession(t *testing.T) {
	f := newFixture(t)
	cookies, before, query := f.stepUp("/step-up")
	stolen := *cookies["session"]
	f.provider.idClaims["auth_time"] = time.Now().Unix()
	resp := f.callbackWith(cookies, url.Values{"code": {"good-code"}, "state": {query.Get("state")}})
	fresh := cookieNamed(resp.Cookies(), "__Host-nodekeep_session")
	if fresh == nil || fresh.Value == stolen.Value {
		t.Fatalf("cookies after the step-up = %v, want a new session cookie", resp.Cookies())
	}

	fromCookie := func(cookie *http.Cookie) (store.Session, error) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		return f.sessions.FromRequest(req)
	}
	if current, err := fromCookie(fresh); err != nil || current.StepUpAt.IsZero() {
		t.Errorf("session of the browser = %+v, %v; want a step-up", current, err)
	}
	if copied, err := fromCookie(&stolen); err != nil || !copied.StepUpAt.IsZero() || copied.ID != before.ID {
		t.Errorf("session of the copy = %+v, %v; want no step-up", copied, err)
	}

	// The attempt cannot be used again, with either cookie. A real provider would
	// not accept the code twice either; the one of this test does.
	for name, session := range map[string]*http.Cookie{"new": fresh, "previous": &stolen} {
		again := f.callbackWith(map[string]*http.Cookie{"session": session, "login": cookies["login"]}, url.Values{"code": {"good-code"}, "state": {query.Get("state")}})
		if got := again.Header.Get("Location"); got != "/step-up?step_up=failed" || cookieNamed(again.Cookies(), "__Host-nodekeep_session") != nil {
			t.Errorf("second callback with the %s cookie = %q with cookies %v", name, got, again.Cookies())
		}
	}
	if copied, err := fromCookie(&stolen); err != nil || !copied.StepUpAt.IsZero() {
		t.Errorf("session of the copy after another callback = %+v, %v; want no step-up", copied, err)
	}
}

// TestSignInFloodIsLimited checks that a user who signs in again and again adds
// few events to the audit log, from which nothing is ever deleted.
func TestSignInFloodIsLimited(t *testing.T) {
	const recorded = 10 // for each user and minute
	f := newFixture(t)
	signIn := func(subject string) {
		t.Helper()
		f.provider.idClaims, f.provider.userInfo = map[string]any{"sub": subject}, map[string]any{"sub": subject}
		cookie, query := f.login("/auth/login")
		if resp := f.callback(cookie, url.Values{"code": {"good-code"}, "state": {query.Get("state")}}); f.session(resp) == nil {
			t.Fatal("no session was created")
		}
	}
	for range 3 * recorded {
		signIn("user-1")
	}
	signIn("user-2")
	count, err := f.db.VerifyAudit(t.Context())
	if err != nil || count != recorded+1 {
		t.Errorf("the audit log has %d events, %v; want %d", count, err, recorded+1)
	}
	if event := f.latestEvent(); event.Action != "session.login" || event.Actor != "user-2" {
		t.Errorf("latest audit event = %+v, want the sign-in of the other user", event)
	}
}
