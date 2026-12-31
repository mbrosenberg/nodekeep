// Package fake contains stand-ins for the services around Nodekeep, for tests and for
// development. Nothing in the product uses it.
package fake

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
)

const (
	keyID = "fake"
	// clientID is Nodekeep itself.
	clientID = "nodekeep"
)

// Person can sign in at the fake identity provider.
type Person struct {
	Subject, Username, Name, Email string
	Groups                         []string
}

// Alex is an administrator, and Sam is not.
var (
	Alex = Person{"user-alex", "alex", "Alex Example", "alex@example.com", []string{"nodekeep-admins", "family"}}
	Sam  = Person{"user-sam", "sam", "Sam Example", "sam@example.com", []string{"family"}}
)

// Identity is the OpenID Connect provider of a fake Pocket ID. It signs in whoever a
// browser chooses. Set URL to its address before its first use.
type Identity struct {
	URL string
	// People has the accounts, and the apps that may ask for a sign-in.
	People *People
	// Change may alter the claims of a token before it is signed.
	Change func(claims map[string]any)
	// Nodekeep answers at the paths of nodekeep-server, which Traefik leads there.
	Nodekeep http.Handler

	key   *rsa.PrivateKey
	mu    sync.Mutex
	codes map[string]code
}

type code struct {
	client    string
	person    Person
	nonce     string
	challenge string
	redirect  string
}

// identityKey signs for all providers. To make one for each test takes a tenth of the time of all.
var identityKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// NewIdentity returns a provider for some accounts.
func NewIdentity(people *People) *Identity {
	return &Identity{People: people, key: identityKey(), codes: map[string]code{}}
}

var choose = template.Must(template.New("").Parse(`<!doctype html>
<html lang="en"><meta name="viewport" content="width=device-width"><title>Identity provider</title>
<body style="background:#0A0A0A;color:#F4F4F4;font:16px system-ui;display:grid;place-content:center;min-height:90vh;gap:12px">
<h1 style="font-size:20px">Sign in with your passkey</h1>
{{range .}}<a style="color:#63E6B8" href="{{.URL}}">{{.Name}}</a>{{end}}</body></html>`))

func (i *Identity) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	if strings.HasPrefix(r.URL.Path, "/.nodekeep/") {
		i.Nodekeep.ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		reply(map[string]any{
			"issuer": i.URL, "authorization_endpoint": i.URL + "/authorize", "token_endpoint": i.URL + "/token",
			"jwks_uri": i.URL + "/.well-known/jwks.json", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	case "/.well-known/jwks.json":
		(&oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: i.key.Public(), KeyID: keyID, Algorithm: oidc.RS256}}}).ServeHTTP(w, &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/keys"}})
	case "/authorize":
		i.authorize(w, r)
	case "/token":
		_ = r.ParseForm()
		token, ok := i.redeem(r.PostForm)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			reply(map[string]string{"error": "invalid_grant"})
			return
		}
		reply(map[string]any{"access_token": "unused", "token_type": "Bearer", "expires_in": 60, "id_token": token})
	default:
		http.NotFound(w, r)
	}
}

func (i *Identity) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	redirect, err := url.Parse(query.Get("redirect_uri"))
	client := query.Get("client_id")
	if err != nil || !i.People.accepts(client, redirect.String()) || query.Get("code_challenge_method") != "S256" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	people := i.People.signingIn()
	selected := slices.IndexFunc(people, func(p Person) bool { return p.Subject == query.Get("person") })
	if selected < 0 {
		type link struct{ Name, URL string }
		var links []link
		for _, person := range people {
			query.Set("person", person.Subject)
			links = append(links, link{person.Name, "/authorize?" + query.Encode()})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = choose.Execute(w, links)
		return
	}
	id := rand.Text()
	i.mu.Lock()
	i.codes[id] = code{client, people[selected], query.Get("nonce"), query.Get("code_challenge"), redirect.String()}
	i.mu.Unlock()
	redirect.RawQuery = url.Values{"code": {id}, "state": {query.Get("state")}}.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusSeeOther)
}

func (i *Identity) redeem(form url.Values) (string, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	entry, ok := i.codes[form.Get("code")]
	delete(i.codes, form.Get("code"))
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	if !ok || entry.challenge != encode(sum[:]) || entry.redirect != form.Get("redirect_uri") {
		return "", false
	}
	return i.token(entry.client, entry.person, entry.nonce), true
}

// Token returns an ID token of Nodekeep for a person who has just used their passkey.
func (i *Identity) Token(person Person, nonce string) string {
	return i.token(clientID, person, nonce)
}

func (i *Identity) token(client string, person Person, nonce string) string {
	now := time.Now().Unix()
	claims := map[string]any{
		"iss": i.URL, "aud": client, "sub": person.Subject, "iat": now, "exp": now + 300, "auth_time": now, "nonce": nonce, "sid": i.People.signIn(person.Subject), "amr": []string{"phr"},
		"name": person.Name, "preferred_username": person.Username, "email": person.Email, "groups": person.Groups,
	}
	if i.Change != nil {
		i.Change(claims)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	return oidctest.SignIDToken(i.key, keyID, oidc.RS256, string(payload))
}

func encode(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }
