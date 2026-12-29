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
	now      func() time.Time
}

// NewManager returns a manager for sessions that last up to lifetime. With
// insecure set, cookies also work over plain HTTP, which is only acceptable for
// local development.
func NewManager(store *store.Store, lifetime time.Duration, insecure bool) *Manager {
	return &Manager{store: store, lifetime: lifetime, insecure: insecure, now: time.Now}
}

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

// Start signs identity in, replacing any session of the request.
func (m *Manager) Start(w http.ResponseWriter, r *http.Request, identity store.Identity) (store.Session, error) {
	now := m.now()
	if err := m.store.PruneSessions(r.Context(), now, now.Add(-idleTimeout), maxSessions-1); err != nil {
		return store.Session{}, err
	}
	// A new token at each sign-in prevents session fixation.
	if cookie, err := r.Cookie(m.CookieName()); err == nil {
		if err := m.store.DeleteSession(r.Context(), hash(cookie.Value)); err != nil {
			return store.Session{}, err
		}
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
func (m *Manager) StepUp(ctx context.Context, session store.Session, detail string) (store.Session, error) {
	ctx = context.WithoutCancel(ctx)
	record := store.AuditRecord{Actor: session.Actor(), Action: "session.step_up", Target: "nodekeep", Outcome: store.OutcomeSuccess, Detail: detail}
	if err := m.store.AppendAudit(ctx, record); err != nil {
		return store.Session{}, err
	}
	session.StepUpAt = m.now()
	if err := m.store.SetSessionStepUp(ctx, session.ID, session.Subject, session.StepUpAt); err != nil {
		return store.Session{}, err
	}
	return session, nil
}
