package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/demo"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
)

// TestAuthorizationMatrix calls every registered API route without a session,
// as a member, and as an administrator. New routes are covered automatically.
func TestAuthorizationMatrix(t *testing.T) {
	f := newFixture(t, false)
	list, err := demo.NewSource().Containers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("/containers/{id}", "/containers/"+list.Containers[0].ID, "/runs/{id}", "/runs/1", "{name}", "docs", "{scope}/{target}/{topic}", "apps/budget/db")

	adminRoutes := 0
	for _, route := range f.api.routes() {
		path := fill.Replace(route.path)
		if strings.Contains(path, "{") {
			t.Fatalf("no test value for a parameter of %s", route.path)
		}
		call := func(cookie *http.Cookie) *httptest.ResponseRecorder {
			// Event streams end only with the request.
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			if route.path != "/api/v1/events" {
				ctx = t.Context()
			}
			req := httptest.NewRequestWithContext(ctx, route.method, path, nil)
			if cookie != nil {
				req.AddCookie(cookie)
			}
			rec := httptest.NewRecorder()
			f.handler.ServeHTTP(rec, req)
			return rec
		}

		memberMayCall := route.role == rbac.Member
		if strings.HasPrefix(route.path, "/api/v1/admin/") {
			adminRoutes++
		}
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			stale := &http.Cookie{Name: f.api.Sessions.CookieName(), Value: "not-a-session"}
			for name, cookie := range map[string]*http.Cookie{"no cookie": nil, "stale cookie": stale} {
				if rec := call(cookie); rec.Code != http.StatusUnauthorized {
					t.Errorf("%s: %d, want 401", name, rec.Code)
				}
			}

			member := call(f.signIn(rbac.Member))
			if memberMayCall && member.Code/100 != 2 {
				t.Errorf("member: %d, want success", member.Code)
			}
			if !memberMayCall && member.Code != http.StatusForbidden {
				t.Errorf("member: %d, want 403", member.Code)
			}

			admin := call(f.signIn(rbac.Admin))
			switch {
			case route.path == stepUpPath:
				if admin.Code != http.StatusSeeOther {
					t.Errorf("admin: %d, want 303", admin.Code)
				}
			case route.stepUp:
				if admin.Code != http.StatusForbidden || !strings.Contains(admin.Body.String(), "step_up_required") {
					t.Errorf("admin without step-up: %d %s, want 403 with step_up_required", admin.Code, admin.Body)
				}
			case admin.Code/100 != 2:
				t.Errorf("admin: %d, want success", admin.Code)
			}
			for who, rec := range map[string]*httptest.ResponseRecorder{"member": member, "admin": admin} {
				if got := rec.Header().Get("Cache-Control"); got != "no-store" {
					t.Errorf("%s: Cache-Control = %q, want no-store", who, got)
				}
			}
		})
	}
	if adminRoutes < 17 {
		t.Errorf("found %d administration routes, want at least 17", adminRoutes)
	}
}
