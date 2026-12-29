package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/demo"
	"github.com/mbrosenberg/nodekeep/internal/server/launcher"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

type stepUp struct {
	Active    bool       `json:"active"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

type authentication struct {
	Method          string    `json:"method"`
	Passkey         bool      `json:"passkey"`
	AuthenticatedAt time.Time `json:"authenticatedAt"`
	StepUp          stepUp    `json:"stepUp"`
}

type currentUser struct {
	ID             string         `json:"id"`
	DisplayName    string         `json:"displayName"`
	Email          string         `json:"email,omitempty"`
	Groups         []string       `json:"groups,omitempty"`
	Roles          []rbac.Role    `json:"roles"`
	Authentication authentication `json:"authentication"`
	// StepUpValidUntil repeats Authentication.StepUp.ExpiresAt.
	StepUpValidUntil *time.Time `json:"step_up_valid_until,omitempty"`
}

func (a *API) describe(u user) currentUser {
	identity, expiry := u.Identity, stepUpExpiry(u.Session, a.StepUpWindow)
	return currentUser{
		ID:          identity.Subject,
		DisplayName: identity.DisplayName,
		Email:       identity.Email,
		Groups:      identity.Groups,
		Roles:       []rbac.Role{u.Role},
		Authentication: authentication{
			Method:          identity.Method,
			Passkey:         identity.Passkey,
			AuthenticatedAt: identity.AuthenticatedAt.UTC(),
			StepUp:          stepUp{Active: expiry != nil, ExpiresAt: expiry},
		},
		StepUpValidUntil: expiry,
	}
}

func (a *API) getMe(w http.ResponseWriter, _ *http.Request, u user) error {
	writeJSON(w, http.StatusOK, a.describe(u))
	return nil
}

func (a *API) logout(w http.ResponseWriter, r *http.Request, u user) error {
	if err := a.Sessions.End(w, r, u.Session); err != nil {
		return err
	}
	a.auditLimited(r, u, store.AuditRecord{Action: "session.logout", Target: "nodekeep", Outcome: store.OutcomeSuccess})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type instanceInfo struct {
	BaseDomain string `json:"baseDomain"`
	Version    string `json:"version"`
	AdminGroup string `json:"adminGroup,omitempty"`
	Hostname   string `json:"hostname,omitempty"`
	OS         string `json:"os,omitempty"`
}

func (a *API) getLauncher(w http.ResponseWriter, r *http.Request, u user) error {
	// Links must work without the agent, so its errors only leave out details.
	ctx, cancel := context.WithTimeout(r.Context(), launcherTimeout)
	defer cancel()

	instance := instanceInfo{BaseDomain: a.Launcher.BaseDomain, Version: a.Version}
	admin := u.Role == rbac.Admin
	var links map[string]string
	if admin {
		links = a.Launcher.AdminLinks
		instance.AdminGroup = a.Roles.AdminGroup
		if host, err := a.Telemetry.Host(ctx); err == nil {
			instance.Hostname, instance.OS = host.Hostname, host.OS
		}
	}
	var statuses map[string]string
	if list, err := a.Telemetry.Containers(ctx); err == nil {
		statuses = a.Launcher.Statuses(list)
	}
	writeJSON(w, http.StatusOK, struct {
		Groups     []launcher.Group  `json:"groups"`
		Instance   instanceInfo      `json:"instance"`
		AdminLinks map[string]string `json:"adminLinks,omitempty"`
	}{a.Launcher.Groups(admin, statuses), instance, links})
	return nil
}

func (a *API) streamEvents(w http.ResponseWriter, r *http.Request, u user) error {
	owner := u.Subject
	if a.Demo {
		owner = u.ID // all visitors share the synthetic users
	}
	err := a.Events.Serve(w, r, sse.Stream{
		User:  owner,
		Admin: u.Role == rbac.Admin,
		Roles: []string{string(u.Role)},
		Valid: func() bool {
			current, err := a.Sessions.Check(r.Context(), u.ID)
			return err == nil && a.Roles.RoleFor(current.Groups) == u.Role
		},
	})
	if err != nil {
		return problem{http.StatusServiceUnavailable, "Too many open event streams."}
	}
	return nil
}

func (a *API) getHost(w http.ResponseWriter, r *http.Request, _ user) error {
	host, err := a.Telemetry.Host(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, host)
	return nil
}

func (a *API) listContainers(w http.ResponseWriter, r *http.Request, _ user) error {
	list, err := a.Telemetry.Containers(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

var containerID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

func containerParameter(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if !containerID.MatchString(id) {
		return "", problem{http.StatusBadRequest, "The container ID must consist of 12 to 64 hexadecimal digits."}
	}
	return id, nil
}

func (a *API) getContainerLogs(w http.ResponseWriter, r *http.Request, _ user) error {
	id, err := containerParameter(r)
	if err != nil {
		return err
	}
	tail, err := intParameter(r, "tail", 200, 1, 1000)
	if err != nil {
		return err
	}
	lines, err := a.Telemetry.Logs(r.Context(), id, tail)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		ContainerID string              `json:"container_id"`
		Lines       []telemetry.LogLine `json:"lines"`
	}{id, lines})
	return nil
}

// maxAuditFilterBytes bounds the texts that select audit events.
const maxAuditFilterBytes = 128

// auditChain is the result of the last check of the whole audit log.
type auditChain struct {
	Verified   bool      `json:"verified"`
	CheckedAt  time.Time `json:"checked_at"`
	EventCount int64     `json:"event_count"`
	Problem    string    `json:"problem,omitempty"`
}

func (a *API) listAudit(w http.ResponseWriter, r *http.Request, _ user) error {
	limit, err := intParameter(r, "limit", 50, 1, 200)
	if err != nil {
		return err
	}
	filter, query := store.AuditFilter{Limit: limit}, r.URL.Query()
	if query.Has("before") {
		if filter.Before, err = strconv.ParseInt(query.Get("before"), 10, 64); err != nil || filter.Before < 1 {
			return problem{http.StatusBadRequest, "before must be the sequence number of an event."}
		}
	}
	for name, value := range map[string]*string{"actor": &filter.Actor, "action": &filter.Action} {
		if !query.Has(name) {
			continue
		}
		if *value = query.Get(name); *value == "" || len(*value) > maxAuditFilterBytes || !utf8.ValidString(*value) {
			return problem{http.StatusBadRequest, fmt.Sprintf("%s must be a text of 1 to %d bytes.", name, maxAuditFilterBytes)}
		}
	}
	events, err := a.Store.FindAuditEvents(r.Context(), filter)
	if err != nil {
		return err
	}
	// Events that a filter has selected do not follow each other.
	verify := store.VerifyAuditEvents
	if filter.Filtered() {
		verify = store.VerifyAuditHashes
	}
	response := struct {
		Events   []store.AuditEvent `json:"events"`
		Verified bool               `json:"verified"`
		// Chain covers the events that are not returned as well.
		Chain *auditChain `json:"chain,omitempty"`
	}{Events: events, Verified: verify(events) == nil}
	if check, ok := a.Store.LastAuditCheck(); ok {
		response.Chain = &auditChain{Verified: check.Err == nil, CheckedAt: check.CheckedAt, EventCount: check.Events}
		if check.Err != nil {
			response.Chain.Problem = runs.Sentence(check.Err.Error())
		}
	}
	writeJSON(w, http.StatusOK, response)
	return nil
}

func intParameter(r *http.Request, name string, fallback, minimum, maximum int) (int, error) {
	text := r.URL.Query().Get(name)
	if text == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(text)
	if err != nil || value < minimum || value > maximum {
		return 0, problem{http.StatusBadRequest, fmt.Sprintf("%s must be between %d and %d.", name, minimum, maximum)}
	}
	return value, nil
}

func (a *API) setDemoRole(w http.ResponseWriter, r *http.Request, u user) error {
	var request struct {
		Role rbac.Role `json:"role"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || (request.Role != rbac.Admin && request.Role != rbac.Member) {
		return problem{http.StatusBadRequest, `The body must be {"role":"admin"} or {"role":"member"}.`}
	}
	// The session keeps its cookie. A new one could be overwritten by the
	// response to a request that is still under way.
	switched, err := a.Sessions.SetIdentity(r.Context(), u.Session, demo.Identity(request.Role))
	if err != nil {
		return err
	}
	a.auditLimited(r, u, store.AuditRecord{Action: "demo.role.switch", Target: string(request.Role), Outcome: store.OutcomeSuccess})
	writeJSON(w, http.StatusOK, a.describe(user{Session: switched, Role: request.Role}))
	return nil
}

// demoLogin replaces the OIDC login flow in demo mode, where authenticate starts
// a session if there is none.
func (a *API) demoLogin(w http.ResponseWriter, r *http.Request) {
	if _, err := a.authenticate(w, r); err != nil {
		internalError(w, r, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
