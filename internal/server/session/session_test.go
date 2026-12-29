package session

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
