// Package httpapi implements the HTTP interface described by api/openapi.yaml.
package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/demo"
	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/maintenance"
	"github.com/mbrosenberg/nodekeep/internal/server/operations"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/session"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	// maxBodyBytes bounds request bodies.
	maxBodyBytes = 4 << 10
	// maxSecretBodyBytes does so for secrets. It leaves room for the escape
	// sequences that JSON needs, for example for the line breaks of a certificate.
	maxSecretBodyBytes = 128 << 10

	secretPath = "/api/v1/admin/secrets/{scope}/{target}/{topic}"
)

// Options are the dependencies of the API.
type Options struct {
	Version   string
	Health    *Health
	Store     *store.Store
	Sessions  *session.Manager
	Roles     rbac.Mapper
	Telemetry telemetry.Source
	// Operations performs what changes the host.
	Operations *operations.Manager
	// Secrets manages the secrets of the host.
	Secrets telemetry.SecretStore
	// Maintenance describes scans, backups, and updates of the host.
	Maintenance *maintenance.Service
	Events      *sse.Broker
	Launcher    launcher.Config
	// PublicOrigin is the origin browsers use, if it is known.
	PublicOrigin string
	// Demo signs every visitor in as a synthetic user.
	Demo bool
	// Login and Callback implement the OIDC login flow. They are not used in
	// demo mode.
	Login, Callback http.Handler
	// StepUp prepares the confirmation of the identity of the user of a session,
	// and returns the address at the provider where the browser continues. It is
	// not used in demo mode either.
	StepUp func(w http.ResponseWriter, r *http.Request, session store.Session) (string, error)
	// StepUpWindow is how long a step-up stays active.
	StepUpWindow time.Duration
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
	// stepUp tells that the user must have confirmed their identity recently.
	stepUp bool
	// maxBody bounds the request body. Zero means maxBodyBytes.
	maxBody int64
}

// routes lists every endpoint below /api. The authorization tests are generated
// from it.
func (a *API) routes() []route {
	routes := []route{
		{method: http.MethodGet, path: "/api/v1/me", role: rbac.Member, handle: a.getMe},
		{method: http.MethodPost, path: "/api/v1/auth/logout", role: rbac.Member, handle: a.logout},
		{method: http.MethodPost, path: stepUpPath, role: rbac.Admin, handle: a.startStepUp},
		{method: http.MethodGet, path: "/api/v1/launcher", role: rbac.Member, handle: a.getLauncher},
		{method: http.MethodGet, path: "/api/v1/events", role: rbac.Member, handle: a.streamEvents},
		{method: http.MethodGet, path: "/api/v1/admin/host", role: rbac.Admin, handle: a.getHost},
		{method: http.MethodGet, path: "/api/v1/admin/containers", role: rbac.Admin, handle: a.listContainers},
		{method: http.MethodGet, path: "/api/v1/admin/containers/{id}/logs", role: rbac.Admin, handle: a.getContainerLogs},
		{method: http.MethodPost, path: "/api/v1/admin/containers/{id}/restart", role: rbac.Admin, handle: a.restartContainer},
		{method: http.MethodGet, path: "/api/v1/admin/git", role: rbac.Admin, handle: a.getGit},
		{method: http.MethodPost, path: "/api/v1/admin/git/sync", role: rbac.Admin, handle: a.syncGit},
		{method: http.MethodGet, path: "/api/v1/admin/stacks", role: rbac.Admin, handle: a.listStacks},
		{method: http.MethodGet, path: "/api/v1/admin/stacks/{name}/diff", role: rbac.Admin, handle: a.getStackDiff},
		{method: http.MethodPost, path: "/api/v1/admin/stacks/{name}/apply", role: rbac.Admin, handle: a.applyStack},
		{method: http.MethodGet, path: "/api/v1/admin/runs", role: rbac.Admin, handle: a.listRuns},
		{method: http.MethodGet, path: "/api/v1/admin/runs/{id}", role: rbac.Admin, handle: a.getRun},
		{method: http.MethodGet, path: "/api/v1/admin/runs/{id}/logs", role: rbac.Admin, handle: a.getRunLogs},
		{method: http.MethodGet, path: "/api/v1/admin/audit", role: rbac.Admin, handle: a.listAudit},
		{method: http.MethodGet, path: "/api/v1/admin/secrets/status", role: rbac.Admin, handle: a.getSecretsStatus},
		{method: http.MethodGet, path: "/api/v1/admin/secrets", role: rbac.Admin, handle: a.listSecrets},
		{method: http.MethodPut, path: secretPath, role: rbac.Admin, handle: a.putSecret, stepUp: true, maxBody: maxSecretBodyBytes},
		{method: http.MethodDelete, path: secretPath, role: rbac.Admin, handle: a.deleteSecret, stepUp: true},
		{method: http.MethodGet, path: "/api/v1/admin/posture", role: rbac.Admin, handle: read(a.Maintenance.Posture)},
		{method: http.MethodPost, path: "/api/v1/admin/posture/scan", role: rbac.Admin, handle: a.scanPosture},
		{method: http.MethodGet, path: "/api/v1/admin/backups", role: rbac.Admin, handle: read(a.Maintenance.Backups)},
		{method: http.MethodPost, path: "/api/v1/admin/backups/run", role: rbac.Admin, handle: startRun(a.Operations.Backup)},
		{method: http.MethodPost, path: "/api/v1/admin/backups/restore-test", role: rbac.Admin, handle: startRun(a.Operations.RestoreTest)},
		{method: http.MethodGet, path: "/api/v1/admin/updates", role: rbac.Admin, handle: read(a.Maintenance.Updates)},
		{method: http.MethodPost, path: "/api/v1/admin/updates/apply", role: rbac.Admin, handle: startRun(a.Operations.Update), stepUp: true},
		{method: http.MethodGet, path: "/api/v1/admin/baseline", role: rbac.Admin, handle: read(a.Maintenance.Baseline)},
		{method: http.MethodPost, path: "/api/v1/admin/baseline/check", role: rbac.Admin, handle: startRun(a.Operations.CheckBaseline)},
		{method: http.MethodPost, path: "/api/v1/admin/baseline/apply", role: rbac.Admin, handle: startRun(a.Operations.ApplyBaseline), stepUp: true},
		{method: http.MethodGet, path: "/api/v1/admin/hardening", role: rbac.Admin, handle: read(a.Telemetry.Hardening)},
		{method: http.MethodGet, path: "/api/v1/admin/image-updates", role: rbac.Admin, handle: read(a.Telemetry.ImageUpdates)},
		{method: http.MethodGet, path: imageUpdatePath, role: rbac.Admin, handle: a.reviewImageUpdate},
		{method: http.MethodPost, path: imageUpdatePath, role: rbac.Admin, handle: a.applyImageUpdate, stepUp: true},
		{method: http.MethodGet, path: "/api/v1/admin/firewall", role: rbac.Admin, handle: read(a.Telemetry.Firewall)},
		{method: http.MethodPost, path: "/api/v1/admin/firewall/apply", role: rbac.Admin, handle: a.applyFirewall, stepUp: true},
		{method: http.MethodGet, path: "/api/v1/admin/self-upgrade", role: rbac.Admin, handle: read(a.Telemetry.SelfUpgrade)},
		{method: http.MethodPost, path: "/api/v1/admin/self-upgrade/apply", role: rbac.Admin, handle: a.applySelfUpgrade, stepUp: true},
	}
	if a.Demo {
		routes = append(routes,
			route{method: http.MethodPost, path: "/api/v1/demo/role", role: rbac.Member, handle: a.setDemoRole},
			route{method: http.MethodPost, path: "/api/v1/demo/step-up", role: rbac.Admin, handle: a.setDemoStepUp})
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
	// A link on any site can make a browser send a GET request with the session
	// cookie, so none starts a step-up.
	mux.HandleFunc("GET "+stepUpPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", http.MethodPost)
		writeProblem(w, http.StatusMethodNotAllowed, "Start a step-up with a POST request.")
	})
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
	return secureHeaders(crossOrigin, strings.HasPrefix(a.PublicOrigin, "https://")), nil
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

// secureHeaders sets headers that apply to every response. With https set,
// browsers are told to use nothing else for this host from now on: a reverse
// proxy usually says so too, but not every one does.
func secureHeaders(next http.Handler, https bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("X-Frame-Options", "DENY")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// Pages of other sites cannot embed anything of Nodekeep.
		header.Set("Cross-Origin-Resource-Policy", "same-origin")
		if https {
			header.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/") {
			header.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// protect authenticates the user of a request and checks the role, and the
// step-up, that route requires.
func (a *API) protect(route route) http.Handler {
	handle, maxBody := route.handle, cmp.Or(route.maxBody, maxBodyBytes)
	if route.stepUp {
		handle = a.requireStepUp(handle)
	}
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
			// The pattern of the route, and not the path of the request, which the
			// user chooses: it could contain anything.
			a.auditLimited(r, u, store.AuditRecord{Action: "access.denied", Target: route.path, Outcome: store.OutcomeDenied, Detail: "requires the " + string(route.role) + " role"})
			writeProblem(w, http.StatusForbidden, "This requires the "+string(route.role)+" role.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if err := handle(w, r, u); err != nil {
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

// audit records what u did. The request continues if that fails, because what is
// recorded here does not affect the host. Package operations is stricter.
func (a *API) audit(r *http.Request, u user, record store.AuditRecord) {
	record.Actor = u.Actor()
	a.appendAudit(r.Context(), record)
}

func (a *API) appendAudit(ctx context.Context, record store.AuditRecord) {
	if err := a.Store.AppendAudit(ctx, record); err != nil {
		slog.Error("cannot record audit event", "action", record.Action, "error", err)
	}
}

// auditLimited is like audit, for what users can do as often as they like, such
// as signing out or sending requests that are denied. Nothing is ever deleted
// from the audit log, so the store records only some of many such events, and
// then how many there were.
func (a *API) auditLimited(r *http.Request, u user, record store.AuditRecord) {
	record.Actor = u.Actor()
	if err := a.Store.AppendLimitedAudit(r.Context(), u.Subject, record); err != nil {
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
	var conflict *telemetry.ConflictError
	switch {
	case errors.As(err, &known):
		writeProblem(w, known.status, known.detail)
	case errors.As(err, &conflict):
		writeProblem(w, http.StatusConflict, conflict.Reason)
	case r.Context().Err() != nil:
		// The client is gone.
	case errors.Is(err, telemetry.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "No such container.")
	case errors.Is(err, telemetry.ErrNoStack):
		writeProblem(w, http.StatusNotFound, "No such stack.")
	case errors.Is(err, telemetry.ErrNoSecret):
		writeProblem(w, http.StatusNotFound, "No such secret.")
	case errors.Is(err, telemetry.ErrNoService):
		writeProblem(w, http.StatusNotFound, "The stack has no such service.")
	case errors.Is(err, telemetry.ErrNoTarget):
		writeProblem(w, http.StatusNotFound, "No container matches.")
	case errors.Is(err, telemetry.ErrInvalid):
		writeProblem(w, http.StatusBadRequest, "The host agent does not accept the request.")
	case errors.Is(err, runs.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "No such run.")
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

// problemDetails is the body of an error response (RFC 9457).
type problemDetails struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail,omitempty"`
}

func writeProblem(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	writeBody(w, status, problemDetails{"about:blank", http.StatusText(status), status, detail})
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
