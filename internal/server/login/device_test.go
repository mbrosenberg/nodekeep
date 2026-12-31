package login

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
)

func request(header http.Header) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/auth/callback", nil)
	r.RemoteAddr = "192.168.1.7:4000"
	r.Header = header
	return r
}

func handler(t *testing.T, issuer string) *Handler {
	t.Helper()
	h, err := New(Config{Issuer: issuer, PublicURL: "https://node.home.example.dev"}, agentclient.Client{})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAddressOf(t *testing.T) {
	for _, test := range []struct {
		forwarded []string
		want      string
	}{
		{nil, "192.168.1.7"},
		{[]string{"203.0.113.24"}, "203.0.113.24"},
		// Only the last one is from Traefik. The others are what somebody claims.
		{[]string{"10.0.0.1, 203.0.113.24"}, "203.0.113.24"},
		{[]string{"10.0.0.1", "203.0.113.24"}, "203.0.113.24"},
	} {
		if got := AddressOf(request(http.Header{"X-Forwarded-For": test.forwarded})); got != test.want {
			t.Errorf("AddressOf(%q) = %q, want %q", test.forwarded, got, test.want)
		}
	}
	if got := userAgent(request(http.Header{"User-Agent": {strings.Repeat("ü", maxUserAgent)}})); len(got) != maxUserAgent {
		t.Errorf("userAgent() has %d bytes", len(got))
	}
	if ThroughTunnel(request(http.Header{})) || !ThroughTunnel(request(http.Header{"Cf-Ray": {"1"}})) || !ThroughTunnel(request(http.Header{"Tailscale-Funnel-Request": {"?1"}})) {
		t.Error("ThroughTunnel() is wrong")
	}
}

func TestSplitState(t *testing.T) {
	h := handler(t, "")
	token := newToken()
	sealed, err := h.seal(recognized{token, "mine"})
	if err != nil {
		t.Fatal(err)
	}
	for value, want := range map[string][2]string{
		"mine." + sealed:       {"mine", token},
		"other." + sealed:      {"other", ""}, // from another attempt
		"mine":                 {"mine", ""},
		"mine.AAAA":            {"mine", ""},
		"mine." + sealed + "A": {"mine", ""},
		"":                     {"", ""},
	} {
		if state, got := h.splitState(value); state != want[0] || got != want[1] {
			t.Errorf("splitState(%q) = %q, %q", value, state, got)
		}
	}
}

// TestDeviceCookie checks that nothing but the browser and the attempt gets the token.
func TestDeviceCookie(t *testing.T) {
	mux := http.NewServeMux()
	provider := httptest.NewServer(mux)
	defer provider.Close()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"issuer": "` + provider.URL + `", "authorization_endpoint": "` + provider.URL + `/authorize", "token_endpoint": "` + provider.URL + `/token", "jwks_uri": "` + provider.URL + `/keys"}`))
	})
	h := handler(t, provider.URL)
	ask := func(query, cookie string) (*url.URL, *http.Cookie) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, agentclient.DevicePath+"?client_id="+agentclient.ClientID+"&"+query, nil)
		r.TLS = &tls.ConnectionState{}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "__Host-nodekeep_device", Value: cookie})
		}
		w := httptest.NewRecorder()
		h.device(w, r)
		target, err := w.Result().Location()
		if err != nil {
			t.Fatal(err)
		}
		cookies := w.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("cookies = %v", cookies)
		}
		return target, cookies[0]
	}
	target, cookie := ask("state=mine&redirect_uri=https%3A%2F%2Fphotos.home.example.dev%2Fauth%2Fcallback", "")
	if !strings.HasPrefix(target.String(), provider.URL+"/authorize?") || target.Query().Get("redirect_uri") != "https://photos.home.example.dev/auth/callback" {
		t.Errorf("target = %s", target)
	}
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Domain != "" || cookie.Path != "/" || cookie.MaxAge != int(deviceLifetime.Seconds()) {
		t.Errorf("cookie = %v", cookie)
	}
	if strings.Contains(target.String(), cookie.Value) {
		t.Error("the token is in the address")
	}
	if state, token := h.splitState(target.Query().Get("state")); state != "mine" || token != cookie.Value {
		t.Errorf("state = %q, token = %q", state, token)
	}
	if _, again := ask("state=next", cookie.Value); again.Value != cookie.Value {
		t.Error("the browser gets another token")
	}
	if _, again := ask("state=next", "short"); again.Value == "short" {
		t.Error("the browser can choose its token")
	}
	w := httptest.NewRecorder()
	h.device(w, httptest.NewRequest(http.MethodGet, agentclient.DevicePath+"?client_id=photos&state=mine", nil))
	if w.Code != http.StatusNotFound || len(w.Result().Cookies()) != 0 {
		t.Errorf("an app gets %d", w.Code)
	}
}

func TestOtherCookies(t *testing.T) {
	h := handler(t, "https://id.home.example.dev")
	r := httptest.NewRequest(http.MethodGet, "/auth/visit", nil)
	r.Header["Cookie"] = []string{"__Host-nodekeep_visit=secret; id=a=b;  odd name=\"x, y\" ;__Host-nodekeep_device=secret", "flag; __Host-nodekeep_session=secret; __Host-other=1"}
	if got, want := h.otherCookies(r), `id=a=b; odd name="x, y"; flag; __Host-other=1`; got != want {
		t.Errorf("otherCookies() = %q, want %q", got, want)
	}
	r.Header["Cookie"] = []string{"__Host-nodekeep_visit=secret"}
	if got := h.otherCookies(r); got != "" {
		t.Errorf("otherCookies() = %q without others", got)
	}
}
