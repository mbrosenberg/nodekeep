package login

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
)

// TestInternalAddress checks that Nodekeep still reaches Pocket ID in the network of
// Docker when discovery names the public issuer, which this process cannot resolve.
func TestInternalAddress(t *testing.T) {
	const issuer = "https://id.home.example.dev"
	var tokenHost, discoveryHost string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			discoveryHost = r.Host
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
				"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
			})
		case "/token":
			tokenHost = r.Host
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"unused","token_type":"Bearer","id_token":"a-token"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	h, err := New(Config{Issuer: issuer, Address: provider.URL, PublicURL: "https://node.home.example.dev"}, agentclient.Client{})
	if err != nil {
		t.Fatal(err)
	}
	found, err := h.discover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if found.Endpoint().TokenURL != issuer+"/token" {
		t.Errorf("token endpoint = %q", found.Endpoint().TokenURL)
	}
	raw, err := h.exchange(t.Context(), "a-code", attempt{Verifier: "a-verifier"})
	if err != nil {
		t.Fatal(err)
	}
	if raw != "a-token" {
		t.Errorf("token = %q", raw)
	}
	internal, err := url.Parse(provider.URL)
	if err != nil {
		t.Fatal(err)
	}
	if discoveryHost != internal.Host || tokenHost != internal.Host {
		t.Errorf("discovery reached %q and the token endpoint %q, want %q", discoveryHost, tokenHost, internal.Host)
	}

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == internal.Host {
			t.Error("a request for another host reached Pocket ID")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer other.Close()
	resp, err := h.client.Get(other.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("another host answered %s", resp.Status)
	}
}

func TestOIDCClientWithoutAddress(t *testing.T) {
	client, err := oidcClient(Config{Issuer: "https://id.home.example.dev"})
	if err != nil || client.Transport != nil {
		t.Errorf("oidcClient() = %v, %v", client.Transport, err)
	}
	if _, err := oidcClient(Config{Issuer: "https://id.home.example.dev", Address: "not a url"}); err == nil || !strings.Contains(err.Error(), "not a URL") {
		t.Errorf("oidcClient() with a broken address = %v", err)
	}
}
