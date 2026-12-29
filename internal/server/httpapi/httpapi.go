// Package httpapi implements the HTTP interface described by api/openapi.yaml.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/demo"
	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/session"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// maxBodyBytes bounds request bodies.
const maxBodyBytes = 4 << 10

// Options are the dependencies of the API.
type Options struct {
	Version   string
	Health    *Health
	Store     *store.Store
	Sessions  *session.Manager
	Roles     rbac.Mapper
	Telemetry telemetry.Source
	Events    *sse.Broker
	Launcher  launcher.Config
	// PublicOrigin is the origin browsers use, if it is known.
	PublicOrigin string
	// Demo signs every visitor in as a synthetic user.
	Demo bool
	// Login and Callback implement the OIDC login flow. They are not used in
	// demo mode.
	Login, Callback http.Handler
	// UI serves everything outside the API.
	UI http.Handler
}

// API serves the endpoints.
type API struct {
	Options
}

// user is the authenticated user of a request.
type user struct {
	store.Session
	Role rbac.Role
}

type handler func(w http.ResponseWriter, r *http.Request, u user) error

// route is an endpoint that requires a session.
type route struct {
	method, path string
	role         rbac.Role
	handle       handler
}

// routes lists every endpoint below /api. The authorization tests are generated
// from it.
func (a *API) routes() []route {
	routes := []route{
		{http.MethodGet, "/api/v1/me", rbac.Member, a.getMe},
		{http.MethodPost, "/api/v1/auth/logout", rbac.Member, a.logout},
		{http.MethodGet, "/api/v1/launcher", rbac.Member, a.getLauncher},
		{http.MethodGet, "/api/v1/events", rbac.Member, a.streamEvents},
		{http.MethodGet, "/api/v1/admin/host", rbac.Admin, a.getHost},
		{http.MethodGet, "/api/v1/admin/containers", rbac.Admin, a.listContainers},
		{http.MethodGet, "/api/v1/admin/containers/{id}/logs", rbac.Admin, a.getContainerLogs},
		{http.MethodGet, "/api/v1/admin/runs", rbac.Admin, a.listRuns},
		{http.MethodGet, "/api/v1/admin/audit", rbac.Admin, a.listAudit},
	}
	if a.Demo {
		routes = append(routes, route{http.MethodPost, "/api/v1/demo/role", rbac.Member, a.setDemoRole})
	}
	return routes
}

// New returns the handler for all requests to nodekeep-server.
func New(opts Options) (http.Handler, error) {
	a := &API{Options: opts}
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", a.Health)
	for _, route := range a.routes() {
		if strings.HasPrefix(route.path, "/api/v1/admin/") && route.role != rbac.Admin {
			return nil, fmt.Errorf("route %s must require the admin role", route.path)
		}
		mux.Handle(route.method+" "+route.path, a.protect(route))
	}
	if a.Demo {
		mux.HandleFunc("GET /auth/login", a.demoLogin)
	} else {
		mux.Handle("GET /auth/login", a.Login)
		mux.Handle("GET /auth/callback", a.Callback)
	}
	notFound := func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusNotFound, "No such endpoint.")
	}
	mux.HandleFunc("/api/", notFound)
	mux.HandleFunc("/auth/", notFound)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		a.UI.ServeHTTP(w, r)
	})

	crossOrigin, err := a.rejectCrossOrigin(mux)
	if err != nil {
		return nil, err
	}
	return secureHeaders(crossOrigin), nil
}

// rejectCrossOrigin protects against cross-site request forgery. It rejects
// requests that change state if the browser reports another origin. Clients
// that are not browsers send no such report, and carry no cookies on behalf of
// a user either.
func (a *API) rejectCrossOrigin(next http.Handler) (http.Handler, error) {
	protection := http.NewCrossOriginProtection()
	if a.PublicOrigin != "" {
		// A reverse proxy may change the Host header, which old browsers without
		// fetch metadata are checked against.
		if err := protection.AddTrustedOrigin(a.PublicOrigin); err != nil {
			return nil, fmt.Errorf("public URL: %w", err)
		}
	}
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusForbidden, "Requests from other origins are not permitted.")
	}))
	return protection.Handler(next), nil
}

// contentSecurityPolicy permits only the application's own files.
var contentSecurityPolicy = strings.Join([]string{
	"default-src 'self'",
	"img-src 'self' data:",
	"object-src 'none'",
	"base-uri 'none'",
	"form-action 'self'",
	"frame-ancestors 'none'",
}, "; ")

// secureHeaders sets headers that apply to every response.
func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("X-Frame-Options", "DENY")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/") {
			header.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// protect authenticates the user of a request and checks the role that route
// requires.
func (a *API) protect(route route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current, err := a.authenticate(w, r)
		if errors.Is(err, session.ErrNone) {
			writeProblem(w, http.StatusUnauthorized, "Sign in to continue.")
			return
		}
		if err != nil {
			internalError(w, r, err)
			return
		}
		u := user{Session: current, Role: a.Roles.RoleFor(current.Groups)}
		if !u.Role.Permits(route.role) {
			a.audit(r, u, store.AuditRecord{Action: "access.denied", Target: r.URL.Path, Outcome: store.OutcomeDenied, Detail: "requires the " + string(route.role) + " role"})
			writeProblem(w, http.StatusForbidden, "This requires the "+string(route.role)+" role.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := route.handle(w, r, u); err != nil {
			a.writeError(w, r, err)
		}
	})
}

func (a *API) authenticate(w http.ResponseWriter, r *http.Request) (store.Session, error) {
	current, err := a.Sessions.FromRequest(r)
	if a.Demo && errors.Is(err, session.ErrNone) {
		return a.Sessions.Start(w, r, demo.Identity(rbac.Admin))
	}
	return current, err
}

// audit records what u did. The request continues if that fails, because no
// audited action of the server affects the host; the agent keeps its own log.
func (a *API) audit(r *http.Request, u user, record store.AuditRecord) {
	record.Actor = u.Actor()
	if err := a.Store.AppendAudit(r.Context(), record); err != nil {
		slog.Error("cannot record audit event", "action", record.Action, "error", err)
	}
}

// problem is an error with a status code that is safe to show to the user.
type problem struct {
	status int
	detail string
}

func (p problem) Error() string { return p.detail }

func (a *API) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var known problem
	switch {
	case errors.As(err, &known):
		writeProblem(w, known.status, known.detail)
	case r.Context().Err() != nil:
		// The client is gone.
	case errors.Is(err, telemetry.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "No such container.")
	case errors.Is(err, telemetry.ErrUnavailable):
		slog.Warn("host agent call failed", "path", r.URL.Path, "error", err)
		writeProblem(w, http.StatusServiceUnavailable, "The host agent is unavailable.")
	default:
		internalError(w, r, err)
	}
}

func internalError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	writeProblem(w, http.StatusInternalServerError, "")
}

func writeProblem(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	writeBody(w, status, struct {
		Type   string `json:"type"`
		Title  string `json:"title"`
		Status int    `json:"status"`
		Detail string `json:"detail,omitempty"`
	}{"about:blank", http.StatusText(status), status, detail})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	writeBody(w, status, body)
}

func writeBody(w http.ResponseWriter, status int, body any) {
	w.WriteHeader(status)
	// The status line is already sent, so a write error only means the client left.
	_ = json.NewEncoder(w).Encode(body)
}

// launcherTimeout is how long the launcher waits for live state before it is
// shown without.
const launcherTimeout = 2 * time.Second
