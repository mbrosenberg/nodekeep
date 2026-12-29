package session

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/store"
)

type fixture struct {
	*Manager
	clock time.Time
}

func newFixture(t *testing.T, insecure bool) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{Manager: NewManager(db, DefaultLifetime, insecure), clock: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	f.now = func() time.Time { return f.clock }
	return f
}

// signIn starts a session and returns its cookie.
func (f *fixture) signIn(t *testing.T, previous *http.Cookie) *http.Cookie {
	t.Helper()
	rec := httptest.NewRecorder()
	if _, err := f.Start(rec, request(previous), store.Identity{Subject: "1", DisplayName: "Alex"}); err != nil {
		t.Fatal(err)
	}
	return rec.Result().Cookies()[0]
}

func request(cookie *http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	return r
}

func TestCookieAttributes(t *testing.T) {
	for _, tt := range []struct {
		insecure bool
		name     string
	}{{false, "__Host-nodekeep_session"}, {true, "nodekeep_session"}} {
		cookie := newFixture(t, tt.insecure).signIn(t, nil)
		if cookie.Name != tt.name || cookie.Secure == tt.insecure {
			t.Errorf("insecure %t: cookie %q, Secure %t", tt.insecure, cookie.Name, cookie.Secure)
		}
		if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.Domain != "" {
			t.Errorf("cookie = %v", cookie)
		}
	}
}

func TestSessionLifecycle(t *testing.T) {
	f := newFixture(t, false)
	for name, cookie := range map[string]*http.Cookie{
		"no cookie": nil, "unknown token": {Name: f.CookieName(), Value: "guess"}, "empty token": {Name: f.CookieName()},
	} {
		if _, err := f.FromRequest(request(cookie)); !errors.Is(err, ErrNone) {
			t.Errorf("%s: %v, want ErrNone", name, err)
		}
	}

	cookie := f.signIn(t, nil)
	session, err := f.FromRequest(request(cookie))
	if err != nil || session.DisplayName != "Alex" {
		t.Fatalf("FromRequest() = %+v, %v", session, err)
	}
	if session.ID == cookie.Value {
		t.Error("the store contains the cookie value")
	}

	second := f.signIn(t, cookie)
	if _, err := f.FromRequest(request(cookie)); !errors.Is(err, ErrNone) {
		t.Errorf("signing in again kept the old session: %v", err)
	}
	if session, err = f.FromRequest(request(second)); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	if err := f.End(rec, request(second), session); err != nil {
		t.Fatal(err)
	}
	if cleared := rec.Result().Cookies()[0]; cleared.MaxAge >= 0 || !cleared.Secure {
		t.Errorf("sign-out cookie = %v", cleared)
	}
	if _, err := f.FromRequest(request(second)); !errors.Is(err, ErrNone) {
		t.Errorf("after sign-out: %v, want ErrNone", err)
	}
}

func TestSessionExpiry(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		f := newFixture(t, false)
		cookie := f.signIn(t, nil)
		f.clock = f.clock.Add(idleTimeout)
		if _, err := f.FromRequest(request(cookie)); !errors.Is(err, ErrNone) {
			t.Errorf("idle session: %v, want ErrNone", err)
		}
	})
	t.Run("absolute", func(t *testing.T) {
		f := newFixture(t, false)
		cookie := f.signIn(t, nil)
		for f.clock = f.clock.Add(time.Hour); f.clock.Before(time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)); f.clock = f.clock.Add(time.Hour) {
			if _, err := f.FromRequest(request(cookie)); err != nil {
				t.Fatalf("active session at %s: %v", f.clock, err)
			}
		}
		if _, err := f.FromRequest(request(cookie)); !errors.Is(err, ErrNone) {
			t.Errorf("session past its lifetime: %v, want ErrNone", err)
		}
	})
	t.Run("background requests do not extend", func(t *testing.T) {
		for name, value := range map[string]string{"Nodekeep-Background": "1", "Accept": "text/event-stream"} {
			f := newFixture(t, false)
			r := request(f.signIn(t, nil))
			r.Header.Set(name, value)
			f.clock = f.clock.Add(idleTimeout - time.Minute)
			if _, err := f.FromRequest(r); err != nil {
				t.Fatal(err)
			}
			f.clock = f.clock.Add(time.Minute)
			if _, err := f.FromRequest(r); !errors.Is(err, ErrNone) {
				t.Errorf("%s: %v kept an idle session alive", name, err)
			}
		}
	})
	t.Run("checks do not extend", func(t *testing.T) {
		f := newFixture(t, false)
		cookie := f.signIn(t, nil)
		id := hash(cookie.Value)
		f.clock = f.clock.Add(time.Hour)
		if _, err := f.Check(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		f.clock = f.clock.Add(time.Hour)
		if _, err := f.Check(t.Context(), id); !errors.Is(err, ErrNone) {
			t.Errorf("Check() kept an idle session alive: %v", err)
		}
	})
}

func TestEndIgnoresCancellation(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.signIn(t, nil)
	session, err := f.FromRequest(request(cookie))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.End(httptest.NewRecorder(), request(cookie).WithContext(ctx), session); err != nil {
		t.Errorf("End() for a client that left = %v", err)
	}
	if _, err := f.FromRequest(request(cookie)); !errors.Is(err, ErrNone) {
		t.Errorf("the session survived sign-out: %v", err)
	}
}

func TestStepUp(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.signIn(t, nil)
	before, err := f.FromRequest(request(cookie))
	if err != nil || !before.StepUpAt.IsZero() {
		t.Fatalf("new session = %+v, %v; want no step-up", before, err)
	}
	f.clock = f.clock.Add(time.Minute)
	// The user may close the window at any time.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.StepUp(canceled, before, "confirmed with a passkey"); err != nil {
		t.Fatal(err)
	}
	after, err := f.FromRequest(request(cookie))
	if err != nil || !after.StepUpAt.Equal(f.clock) || after.ID != before.ID || after.Subject != before.Subject || !after.ExpiresAt.Equal(before.ExpiresAt) {
		t.Errorf("session after the step-up = %+v, %v", after, err)
	}
	events, err := f.store.AuditEvents(t.Context(), 1)
	if err != nil || len(events) != 1 || events[0].Action != "session.step_up" || events[0].Outcome != store.OutcomeSuccess || events[0].Detail != "confirmed with a passkey" {
		t.Errorf("audit events = %+v, %v", events, err)
	}

	// Another sign-in starts without a step-up.
	if next, err := f.FromRequest(request(f.signIn(t, cookie))); err != nil || !next.StepUpAt.IsZero() {
		t.Errorf("next session = %+v, %v; want no step-up", next, err)
	}
	if _, err := f.StepUp(t.Context(), before, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("step-up of an ended session = %v, want ErrNotFound", err)
	}
	// What cannot be recorded does not happen.
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.StepUp(t.Context(), after, ""); err == nil {
		t.Error("StepUp() succeeded without an audit log")
	}
}

// start signs identity in with a browser that has no cookie yet, and returns the
// cookie of the session.
func (f *fixture) start(t *testing.T, identity store.Identity) *http.Cookie {
	t.Helper()
	rec := httptest.NewRecorder()
	if _, err := f.Start(rec, request(nil), identity); err != nil {
		t.Fatal(err)
	}
	return rec.Result().Cookies()[0]
}

// TestSignInsDoNotEndOtherSessions checks that a user who signs in again and
// again, without the cookie of the sign-in before, replaces their own sessions.
func TestSignInsDoNotEndOtherSessions(t *testing.T) {
	f := newFixture(t, false)
	admin := f.start(t, store.Identity{Subject: "admin", Groups: []string{"admins"}})
	other := f.start(t, store.Identity{Subject: "other"})
	var cookies []*http.Cookie
	for range maxSessions {
		// The others do nothing meanwhile, so their sessions are the least recently used.
		f.clock = f.clock.Add(time.Second)
		cookies = append(cookies, f.start(t, store.Identity{Subject: "member"}))
	}
	for name, cookie := range map[string]*http.Cookie{"administrator": admin, "other user": other} {
		if _, err := f.FromRequest(request(cookie)); err != nil {
			t.Errorf("the session of the %s has ended: %v", name, err)
		}
	}
	for i, cookie := range cookies {
		_, err := f.FromRequest(request(cookie))
		if want := i >= len(cookies)-maxSessionsPerUser; (err == nil) != want {
			t.Errorf("sign-in %d of %d: session kept = %t (%v), want %t", i+1, len(cookies), err == nil, err, want)
		}
	}
}

// TestFullTableSparesAdministrators lets more users sign in than the table has
// room for. An administrator who was idle all the while stays signed in.
func TestFullTableSparesAdministrators(t *testing.T) {
	f := newFixture(t, false)
	f.ProtectGroup("admins")
	admin := f.start(t, store.Identity{Subject: "admin", Groups: []string{"users", "admins"}})
	first := f.start(t, store.Identity{Subject: "user-0"})
	var last *http.Cookie
	for i := 1; i <= maxSessions; i++ {
		f.clock = f.clock.Add(time.Second)
		last = f.start(t, store.Identity{Subject: "user-" + strconv.Itoa(i), Groups: []string{"users"}})
	}
	if _, err := f.FromRequest(request(admin)); err != nil {
		t.Errorf("the session of the administrator has ended: %v", err)
	}
	if _, err := f.FromRequest(request(last)); err != nil {
		t.Errorf("the latest session has ended: %v", err)
	}
	if _, err := f.FromRequest(request(first)); !errors.Is(err, ErrNone) {
		t.Errorf("the session that was idle for the longest time: %v, want ErrNone", err)
	}
}

// TestSharedUsers checks demo mode, in which all visitors are the same users.
func TestSharedUsers(t *testing.T) {
	f := newFixture(t, false)
	f.ShareUsers()
	var cookies []*http.Cookie
	for range 3 * maxSessionsPerUser {
		cookies = append(cookies, f.signIn(t, nil))
	}
	for i, cookie := range cookies {
		if _, err := f.FromRequest(request(cookie)); err != nil {
			t.Errorf("visitor %d was signed out: %v", i+1, err)
		}
	}
}

func TestRotateForStepUp(t *testing.T) {
	f := newFixture(t, false)
	old := f.signIn(t, nil)
	before, err := f.FromRequest(request(old))
	if err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(time.Minute)
	// The user may close the window at any time.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	rec := httptest.NewRecorder()
	rotated, err := f.RotateForStepUp(rec, request(old).WithContext(canceled), before, "confirmed with a passkey")
	if err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != f.CookieName() || cookies[0].Value == old.Value || cookies[0].Value == "" ||
		!cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookies = %v, want a new session cookie", cookies)
	}
	// The sign-in does not last longer than before.
	if want := int((DefaultLifetime - time.Minute).Seconds()); cookies[0].MaxAge != want {
		t.Errorf("cookie lasts %d seconds, want %d", cookies[0].MaxAge, want)
	}

	after, err := f.FromRequest(request(cookies[0]))
	if err != nil || !after.StepUpAt.Equal(f.clock) || after.ID == before.ID || after.ID != rotated.ID || after.Subject != before.Subject ||
		!after.ExpiresAt.Equal(before.ExpiresAt) || !after.CreatedAt.Equal(before.CreatedAt) {
		t.Errorf("session of the new cookie = %+v, %v", after, err)
	}
	events, err := f.store.AuditEvents(t.Context(), 1)
	if err != nil || len(events) != 1 || events[0].Action != "session.step_up" || events[0].Outcome != store.OutcomeSuccess || events[0].Detail != "confirmed with a passkey" {
		t.Errorf("audit events = %+v, %v", events, err)
	}

	// Whoever holds a copy of the previous cookie has no step-up, and not for long a session.
	f.clock = f.clock.Add(rotationGrace - time.Second)
	copied, err := f.FromRequest(request(old))
	if err != nil || !copied.StepUpAt.IsZero() {
		t.Errorf("session of the previous cookie = %+v, %v; want one without a step-up", copied, err)
	}
	// Nor can they get a step-up of their own, and a new cookie with it.
	rec = httptest.NewRecorder()
	if _, err := f.RotateForStepUp(rec, request(old), copied, "confirmed with a passkey"); !errors.Is(err, ErrEnding) || len(rec.Result().Cookies()) != 0 {
		t.Errorf("rotation of the previous cookie = %v with cookies %v, want ErrEnding", err, rec.Result().Cookies())
	}
	if count, err := f.store.VerifyAudit(t.Context()); err != nil || count != 1 {
		t.Errorf("the audit log has %d events, %v; want the one of the step-up", count, err)
	}
	f.clock = f.clock.Add(time.Second)
	if _, err := f.FromRequest(request(old)); !errors.Is(err, ErrNone) {
		t.Errorf("previous cookie after %s: %v, want ErrNone", rotationGrace, err)
	}
	if _, err := f.FromRequest(request(cookies[0])); err != nil {
		t.Errorf("new cookie after %s: %v", rotationGrace, err)
	}

	// A session that has ended gets no new cookie, and what cannot be recorded does not happen.
	rec = httptest.NewRecorder()
	if _, err := f.RotateForStepUp(rec, request(old), before, ""); !errors.Is(err, store.ErrNotFound) || len(rec.Result().Cookies()) != 0 {
		t.Errorf("rotation of an ended session = %v with cookies %v, want ErrNotFound", err, rec.Result().Cookies())
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	if _, err := f.RotateForStepUp(rec, request(cookies[0]), after, ""); err == nil || len(rec.Result().Cookies()) != 0 {
		t.Errorf("RotateForStepUp() without an audit log = %v with cookies %v", err, rec.Result().Cookies())
	}
}
