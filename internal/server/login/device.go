package login

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
)

const (
	// deviceCookie is at the address of the identity provider, where everyone signs in. The
	// address of each app would have one of its own, and a browser would be new for each of them.
	deviceCookie = "device"
	// deviceLifetime begins again with each sign-in. Browsers keep no cookie for longer.
	deviceLifetime = 400 * 24 * time.Hour
	// maxUserAgent bounds what the agent hears about a browser.
	maxUserAgent = 512
	// stateEnd is between the state of an attempt and what the device path adds to it.
	stateEnd = "."
)

// recognized is what the device path adds to the state of an attempt.
type recognized struct {
	// Token is by which the agent recognizes the browser.
	Token string `json:"token"`
	// State is that of the attempt.
	State string `json:"state"`
}

// device recognizes a browser on its way to the provider, or gives it a new cookie. The token
// goes with the state, which comes back with the browser. It is encrypted, and is of use for this
// attempt only.
func (h *Handler) device(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	// The token is for Nodekeep alone, and not for an app that signs people in itself.
	if client := query.Get("client_id"); client != agentclient.ClientID && client != agentclient.AppsClientID {
		http.NotFound(w, r)
		return
	}
	fail := func(err error) {
		slog.Warn("cannot recognize a browser", "error", err)
		// The address of the provider has no page of Nodekeep.
		http.Redirect(w, r, strings.TrimRight(h.cfg.PublicURL, "/")+"/sign-in?problem=failed", http.StatusSeeOther)
	}
	provider, err := h.discover(r.Context())
	if err != nil {
		fail(err)
		return
	}
	token, state := h.cookie(r, deviceCookie), query.Get("state")
	if len(token) != len(newToken()) {
		token = newToken()
	}
	sealed, err := h.seal(recognized{token, state})
	if err != nil {
		fail(err)
		return
	}
	h.setCookie(w, deviceCookie, token, deviceLifetime)
	w.Header().Set("Cache-Control", "no-store")
	query.Set("state", state+stateEnd+sealed)
	http.Redirect(w, r, provider.Endpoint().AuthURL+"?"+query.Encode(), http.StatusSeeOther)
}

func newToken() string { return rand.Text() + rand.Text() }

// deviceURL returns the address that recognizes the browser and then leads it to the provider.
func (h *Handler) deviceURL(target string) (string, error) {
	parsed, err := url.Parse(target)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(h.cfg.Issuer, "/") + agentclient.DevicePath + "?" + parsed.RawQuery, nil
}

// splitState returns the state of an attempt, and the token of the browser that has made it. The
// token is empty if the browser has not come through the device path.
func (h *Handler) splitState(value string) (state, token string) {
	state, sealed, _ := strings.Cut(value, stateEnd)
	var at recognized
	if err := h.unseal(sealed, &at); err != nil || at.State != state {
		return state, ""
	}
	return state, at.Token
}

func (h *Handler) unseal(value string, target any) error {
	sealed, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return errors.New("it is malformed")
	}
	data, err := h.sealer.Open(nil, nil, sealed, nil)
	if err != nil {
		return errors.New("it is not from this process")
	}
	return json.Unmarshal(data, target)
}

// addressOf returns from where the browser has come. Traefik replaces what a visitor sends in
// the header, and nobody else reaches this process.
func addressOf(r *http.Request) string {
	forwarded := r.Header.Values("X-Forwarded-For")
	if len(forwarded) > 0 {
		all := strings.Split(forwarded[len(forwarded)-1], ",")
		return strings.TrimSpace(all[len(all)-1])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	return host
}

// throughTunnel reports whether a request says that it has come through a tunnel. A visitor could
// say so too, but only makes a stranger of themselves with it.
func throughTunnel(r *http.Request) bool {
	return r.Header.Get("Cf-Ray") != "" || r.Header.Get("Tailscale-Funnel-Request") != ""
}

func userAgent(r *http.Request) string {
	text := strings.ToValidUTF8(r.UserAgent(), "")
	return strings.ToValidUTF8(text[:min(len(text), maxUserAgent)], "")
}
