// Package session signs browsers in and out. The browser holds only a random
// token; everything else is in the store.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/store"
)

const (
	// DefaultLifetime limits how long a sign-in lasts, however active it is. The
	// user's groups are read again at the next sign-in.
	DefaultLifetime = 12 * time.Hour
	// idleTimeout ends sessions that are not used.
	idleTimeout = 2 * time.Hour
	// touchInterval limits how often use of a session is written to the store.
	touchInterval = time.Minute
	// maxSessions bounds the table. Demo mode creates a session for every client
	// that keeps no cookies.
	maxSessions = 1000
	// maxSessionsPerUser bounds the sessions of one user, who has a few browsers
	// at most. Without it, a user who signs in often enough would use up the table
	// and end the sessions of everyone else.
	maxSessionsPerUser = 10
	// rotationGrace is how long the previous cookie of a session keeps working
	// after a step-up has replaced it, without the step-up. Requests that the
	// page sent before it received the new cookie would end the session otherwise.
	rotationGrace = 30 * time.Second

	// backgroundHeader marks requests that the web interface sends by itself.
	backgroundHeader = "Nodekeep-Background"
)

// ErrNone means that the request has no valid session.
var ErrNone = errors.New("no valid session")

// Manager issues and checks session cookies.
type Manager struct {
	store    *store.Store
	lifetime time.Duration
	insecure bool
	// perUser is how many sessions one user may have, or zero for any number.
	perUser int
	// protected is the group whose members keep their sessions when the table is
	// full, or empty.
	protected string
	now       func() time.Time
}

// NewManager returns a manager for sessions that last up to lifetime. With
// insecure set, cookies also work over plain HTTP, which is only acceptable for
// local development.
func NewManager(store *store.Store, lifetime time.Duration, insecure bool) *Manager {
	return &Manager{store: store, lifetime: lifetime, insecure: insecure, perUser: maxSessionsPerUser, now: time.Now}
}

// ShareUsers lifts the limit on the sessions of one user. Demo mode needs that:
// all its visitors are the same synthetic users.
func (m *Manager) ShareUsers() { m.perUser = 0 }

// ProtectGroup names the group of the administrators. When the table of the
// sessions is full, a sign-in ends a session of someone outside this group, as
// long as there is one: the other users cannot sign the administrators out, no
// matter how many of them sign in.
func (m *Manager) ProtectGroup(group string) { m.protected = group }

// CookieName returns the name of the session cookie.
func (m *Manager) CookieName() string { return m.FullCookieName("session") }

// FullCookieName returns the full name of a Nodekeep cookie. Browsers accept the
// __Host- prefix only for cookies that are Secure and bound to a single host.
func (m *Manager) FullCookieName(name string) string {
	if m.insecure {
		return "nodekeep_" + name
	}
	return "__Host-nodekeep_" + name
}

// Cookie returns a cookie with the attributes shared by all Nodekeep cookies.
func (m *Manager) Cookie(name, value string, maxAge time.Duration) *http.Cookie {
	cookie := &http.Cookie{
		Name:     m.FullCookieName(name),
		Value:    value,
		Path:     "/",
		MaxAge:   int(maxAge.Seconds()),
		HttpOnly: true,
		Secure:   !m.insecure,
		SameSite: http.SameSiteLaxMode,
	}
	if value == "" {
		cookie.MaxAge = -1 // delete
	}
	return cookie
}

func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Start signs identity in, replacing any session of the request. A user with too
// many sessions loses the one they have not used for the longest time.
func (m *Manager) Start(w http.ResponseWriter, r *http.Request, identity store.Identity) (store.Session, error) {
	now := m.now()
	// A new token at each sign-in prevents session fixation.
	if cookie, err := r.Cookie(m.CookieName()); err == nil {
		if err := m.store.DeleteSession(r.Context(), hash(cookie.Value)); err != nil {
			return store.Session{}, err
		}
	}
	if err := m.store.PruneSessions(r.Context(), now, now.Add(-idleTimeout), identity.Subject, m.perUser, maxSessions, m.protected); err != nil {
		return store.Session{}, err
	}
	token := rand.Text()
	session := store.Session{ID: hash(token), Identity: identity, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(m.lifetime)}
	if err := m.store.CreateSession(r.Context(), session); err != nil {
		return store.Session{}, err
	}
	http.SetCookie(w, m.Cookie("session", token, m.lifetime))
	return session, nil
}

// background reports whether a request says nothing about the user being present:
// an open page refreshes its data, and reconnects its event stream, forever.
func background(r *http.Request) bool {
	return r.Header.Get(backgroundHeader) != "" || r.Header.Get("Accept") == "text/event-stream"
}

// FromRequest returns the session of a request and records its use, unless the
// request was sent in the background. It returns ErrNone if there is no session
// or if it has expired.
func (m *Manager) FromRequest(r *http.Request) (store.Session, error) {
	cookie, err := r.Cookie(m.CookieName())
	if err != nil || cookie.Value == "" {
		return store.Session{}, ErrNone
	}
	session, err := m.Check(r.Context(), hash(cookie.Value))
	if err != nil {
		return store.Session{}, err
	}
	if now := m.now(); now.Sub(session.LastSeenAt) >= touchInterval && !background(r) {
		if err := m.store.TouchSession(r.Context(), session.ID, now); err != nil {
			return store.Session{}, err
		}
	}
	return session, nil
}

// Check returns the current state of a session without recording a use. It
// returns ErrNone if the session has ended.
func (m *Manager) Check(ctx context.Context, id string) (store.Session, error) {
	session, err := m.store.Session(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, ErrNone
	}
	if err != nil {
		return store.Session{}, err
	}
	now := m.now()
	if !now.Before(session.ExpiresAt) || now.Sub(session.LastSeenAt) >= idleTimeout {
		return store.Session{}, errors.Join(ErrNone, m.store.DeleteSession(ctx, id))
	}
	return session, nil
}

// End signs the session out and clears its cookie. It does so even if the browser
// has already closed the connection.
func (m *Manager) End(w http.ResponseWriter, r *http.Request, session store.Session) error {
	http.SetCookie(w, m.Cookie("session", "", 0))
	return m.store.DeleteSession(context.WithoutCancel(r.Context()), session.ID)
}

// SetIdentity changes the user of a session, which ends a step-up, and returns
// the updated session. Demo mode uses it to switch roles.
func (m *Manager) SetIdentity(ctx context.Context, session store.Session, identity store.Identity) (store.Session, error) {
	if err := m.store.SetSessionIdentity(ctx, session.ID, identity); err != nil {
		return store.Session{}, err
	}
	session.Identity, session.StepUpAt = identity, time.Time{}
	return session, nil
}

// StepUp records that the user of a session has confirmed their identity again,
// and returns the updated session. detail describes how, for the audit log. There
// is no step-up without a record of it, and closing the connection does not leave
// a record without a step-up.
//
// The session keeps its cookie, so whoever holds a copy of it has the step-up
// too. Only demo mode uses this; see RotateForStepUp.
func (m *Manager) StepUp(ctx context.Context, session store.Session, detail string) (store.Session, error) {
	ctx = context.WithoutCancel(ctx)
	if err := m.recordStepUp(ctx, session, detail); err != nil {
		return store.Session{}, err
	}
	session.StepUpAt = m.now()
	if err := m.store.SetSessionStepUp(ctx, session.ID, session.Subject, session.StepUpAt); err != nil {
		return store.Session{}, err
	}
	return session, nil
}

func (m *Manager) recordStepUp(ctx context.Context, session store.Session, detail string) error {
	return m.store.AppendAudit(ctx, store.AuditRecord{Actor: session.Actor(), Action: "session.step_up", Target: "nodekeep", Outcome: store.OutcomeSuccess, Detail: detail})
}

// ErrEnding means that a session ends too soon for a step-up.
var ErrEnding = errors.New("the session is about to end")

// RotateForStepUp is like StepUp, but the step-up belongs to a new cookie, which
// w sends to the browser that has confirmed the identity. A copy of the previous
// cookie, taken before, does not gain the step-up: it stays what it was, and ends
// after rotationGrace.
//
// It returns ErrEnding for a session that ends within rotationGrace. That may be
// the previous cookie of a session that already has a step-up, and whoever holds
// it gets no step-up of their own.
func (m *Manager) RotateForStepUp(w http.ResponseWriter, r *http.Request, session store.Session, detail string) (store.Session, error) {
	ctx := context.WithoutCancel(r.Context())
	now, token := m.now(), rand.Text()
	if session.ExpiresAt.Sub(now) <= rotationGrace {
		return store.Session{}, ErrEnding
	}
	if err := m.recordStepUp(ctx, session, detail); err != nil {
		return store.Session{}, err
	}
	if err := m.store.RotateSession(ctx, session.ID, session.Subject, hash(token), now, now.Add(rotationGrace)); err != nil {
		return store.Session{}, err
	}
	session.ID, session.StepUpAt = hash(token), now
	// The sign-in does not last longer than it would have.
	http.SetCookie(w, m.Cookie("session", token, max(session.ExpiresAt.Sub(now), time.Second)))
	return session, nil
}
