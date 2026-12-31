package login

import (
	_ "embed"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"golang.org/x/oauth2"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// changeAccountPath is where somebody signs in to an app as someone else.
const changeAccountPath = "/.nodekeep/sign-in"

//go:embed message.html
var messageHTML string

var messagePage = template.Must(template.New("").Parse(messageHTML))

type message struct{ Title, Text, Action, Href string }

func say(w http.ResponseWriter, status int, m message) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := messagePage.Execute(w, m); err != nil {
		slog.Debug("cannot send a page", "error", err)
	}
}

// visit answers Traefik, which asks about each request to an app that needs a sign-in.
// With a status of 200, the request goes on to the app, with the headers of the answer.
// Traefik gives any other answer to the browser, as if it came from the address of the app. Each
// request to a device at home comes here too, also if nobody has to sign in.
func (h *Handler) visit(w http.ResponseWriter, r *http.Request) {
	host, uri := forwardedHost(r), r.Header.Get("X-Forwarded-Uri")
	switch path, query, _ := strings.Cut(uri, "?"); path {
	case agentclient.VisitCallbackPath:
		r.URL.RawQuery = query
		h.callback(w, r, host)
		return
	case changeAccountPath:
		h.setCookie(w, visitCookie, "", 0)
		h.send(w, r, attempt{Host: host, ReturnTo: "/"}, oauth2.SetAuthURLParam("prompt", "select_account"))
		return
	}
	uri = localPath(uri)
	response, err := h.agent.Visit(r.Context(), connect.NewRequest(&nodekeepv1.VisitRequest{Host: host, SessionToken: h.cookie(r, visitCookie)}))
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated:
		if !navigates(r) {
			http.Error(w, "Sign in first.", http.StatusUnauthorized)
			return
		}
		h.send(w, r, attempt{Host: host, ReturnTo: uri})
		return
	case connect.CodeNotFound:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Warn("cannot decide about a visit", "host", host, "error", err)
		say(w, http.StatusServiceUnavailable, message{Title: "Nodekeep does not answer", Text: "It may be restarting. Try it again in a minute.", Action: "Try again", Href: uri})
		return
	}
	visitor := response.Msg
	if !visitor.GetAdmitted() {
		say(w, http.StatusForbidden, message{
			Title: "You cannot open " + host, Text: "You are signed in as " + visitor.GetName() + ". Ask the administrator of this server for access.",
			Action: "Use another account", Href: changeAccountPath,
		})
		return
	}
	header := w.Header()
	for name, value := range map[string]string{
		agentclient.UserHeader: visitor.GetUsername(), agentclient.NameHeader: visitor.GetName(), agentclient.EmailHeader: visitor.GetEmail(), agentclient.GroupsHeader: strings.Join(visitor.GetGroups(), ","),
	} {
		if value != "" {
			header.Set(name, value)
		}
	}
	// Only a device at home gets this one instead of what the browser has sent. It could use the
	// session of the visitor otherwise.
	if others := h.otherCookies(r); others != "" {
		header.Set("Cookie", others)
	}
}

// otherCookies returns the cookies that the browser has sent, without those of Nodekeep. The others
// stay as they are, also if they do not follow the rules.
func (h *Handler) otherCookies(r *http.Request) string {
	var others []string
	for _, header := range r.Header.Values("Cookie") {
		for cookie := range strings.SplitSeq(header, ";") {
			if cookie = strings.TrimSpace(cookie); cookie != "" && !strings.HasPrefix(cookie, h.cookieName("")) {
				others = append(others, cookie)
			}
		}
	}
	return strings.Join(others, "; ")
}

// forwardedHost returns the address of the app that a request is for, without its port.
func forwardedHost(r *http.Request) string {
	host := r.Header.Get("X-Forwarded-Host")
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	return strings.ToLower(host)
}

// navigates reports whether a browser opens a page. Only then can it go to the identity
// provider and come back.
func navigates(r *http.Request) bool {
	if method := r.Header.Get("X-Forwarded-Method"); method != http.MethodGet && method != http.MethodHead {
		return false
	}
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" {
		return mode == "navigate"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}
