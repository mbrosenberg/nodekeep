package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/server/demo"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	budgetSecret = "/api/v1/admin/secrets/apps/budget/db"
	secretValue  = "correct-horse-battery-staple"
	putBody      = `{"values":{"DATABASE_URL":"` + secretValue + `"},"expected_version":5}`
)

// steppedUp signs an administrator in whose step-up happened some time ago.
func (f *fixture) steppedUp(ago time.Duration) *http.Cookie {
	f.t.Helper()
	cookie := f.signIn(rbac.Admin)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookie)
	current, err := f.api.Sessions.FromRequest(req)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.api.Store.SetSessionStepUp(f.t.Context(), current.ID, current.Subject, time.Now().Add(-ago)); err != nil {
		f.t.Fatal(err)
	}
	return cookie
}

func TestStepUpIsRequired(t *testing.T) {
	f := newFixture(t, false)
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		for name, cookie := range map[string]*http.Cookie{
			"none": f.signIn(rbac.Admin), "expired": f.steppedUp(DefaultStepUpWindow), "in the future": f.steppedUp(-time.Minute),
		} {
			rec := f.do(method, budgetSecret, putBody, cookie)
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusForbidden || rec.Header().Get("Content-Type") != "application/problem+json" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s with step-up %s = %d %v", method, name, rec.Code, rec.Header())
			}
			if body["code"] != "step_up_required" || body["step_up_url"] != "/api/v1/auth/step-up" || body["step_up_method"] != "POST" || body["window_seconds"] != 300.0 || body["status"] != 403.0 || body["title"] != "Forbidden" {
				t.Errorf("%s with step-up %s = %v", method, name, body)
			}
		}
		if rec := f.do(method, budgetSecret, putBody, f.signIn(rbac.Member)); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "step_up_required") {
			t.Errorf("%s as a member = %d %s, want 403 without a way to step up", method, rec.Code, rec.Body)
		}
		if rec := f.do(method, budgetSecret, putBody, f.steppedUp(0), "Sec-Fetch-Site", "cross-site"); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "step_up_required") {
			t.Errorf("%s from another site = %d %s, want 403", method, rec.Code, rec.Body)
		}
	}
	var list telemetry.SecretList
	f.decode(f.do(http.MethodGet, "/api/v1/admin/secrets", "", f.signIn(rbac.Admin)), &list)
	if index := slices.IndexFunc(list.Secrets, func(s telemetry.Secret) bool { return s.Path == "secret/apps/budget/db" }); index < 0 || list.Secrets[index].Version != 5 {
		t.Errorf("a rejected request changed a secret: %+v", list.Secrets)
	}
}

func TestStepUpWindow(t *testing.T) {
	calls := 0
	next := func(http.ResponseWriter, *http.Request, user) error { calls++; return nil }
	for _, tt := range []struct {
		window, ago time.Duration
		want        int
	}{{time.Minute, 50 * time.Second, 1}, {time.Minute, 61 * time.Second, 0}, {time.Hour, 59 * time.Minute, 1}, {time.Hour, time.Hour, 0}} {
		calls = 0
		rec := httptest.NewRecorder()
		u := user{Session: store.Session{StepUpAt: time.Now().Add(-tt.ago)}}
		api := &API{Options: Options{StepUpWindow: tt.window}}
		if err := api.requireStepUp(next)(rec, httptest.NewRequest(http.MethodPut, "/", nil), u); err != nil || calls != tt.want {
			t.Errorf("a step-up %v ago in a window of %v: %d calls, %v; want %d", tt.ago, tt.window, calls, err, tt.want)
		}
		if want := fmt.Sprintf(`"window_seconds":%d`, int(tt.window.Seconds())); calls == 0 && !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body = %s, want %s", rec.Body, want)
		}
	}
}

// TestSecretChanges follows an administrator who confirms their identity and
// then creates, updates, and deletes secrets. No value may appear anywhere.
func TestSecretChanges(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	f := newFixture(t, true)
	cookie := f.signIn(rbac.Admin)
	var responses strings.Builder
	do := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := f.do(method, path, body, cookie)
		responses.WriteString(rec.Body.String())
		if rec.Code != want {
			t.Errorf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, want)
		}
		return rec
	}
	count := func() int {
		var status telemetry.SecretsStatus
		f.decode(do(http.MethodGet, "/api/v1/admin/secrets/status", "", 200), &status)
		return *status.SecretCount
	}

	do(http.MethodPut, budgetSecret, putBody, 403)
	var me currentUser
	f.decode(do(http.MethodGet, "/api/v1/me", "", 200), &me)
	if me.StepUpValidUntil != nil || me.Authentication.StepUp.Active || me.Authentication.StepUp.ExpiresAt != nil {
		t.Errorf("user before the step-up = %+v", me)
	}
	f.decode(do(http.MethodPost, "/api/v1/demo/step-up", "", 200), &me)
	f.decode(do(http.MethodGet, "/api/v1/me", "", 200), &me)
	if me.StepUpValidUntil == nil || !me.Authentication.StepUp.Active || !me.Authentication.StepUp.ExpiresAt.Equal(*me.StepUpValidUntil) || time.Until(*me.StepUpValidUntil) > DefaultStepUpWindow || time.Until(*me.StepUpValidUntil) < DefaultStepUpWindow-time.Minute {
		t.Errorf("user after the step-up = %+v", me)
	}

	var secret telemetry.Secret
	f.decode(do(http.MethodPut, budgetSecret, putBody, 200), &secret)
	if secret.Path != "secret/apps/budget/db" || secret.Version != 6 || !slices.Equal(secret.Keys, []string{"DATABASE_URL"}) || !slices.Equal(secret.ReferencedBy, []string{"budget"}) {
		t.Errorf("updated secret = %+v", secret)
	}
	do(http.MethodPut, budgetSecret, putBody, 409)
	do(http.MethodPut, "/api/v1/admin/secrets/apps/notes/smtp", `{"values":{"SMTP_PASSWORD":"`+secretValue+`"},"expected_version":0}`, 200)
	if got := count(); got != 7 {
		t.Errorf("%d secrets after adding one, want 7", got)
	}
	do(http.MethodDelete, "/api/v1/admin/secrets/apps/notes/smtp", "", 204)
	do(http.MethodDelete, "/api/v1/admin/secrets/apps/notes/smtp", "", 404)
	if got := count(); got != 6 {
		t.Errorf("%d secrets after deleting one, want 6", got)
	}
	want := []string{
		"session.step_up nodekeep success", "secret.write secret/apps/budget/db success", "secret.write secret/apps/budget/db failure",
		"secret.write secret/apps/notes/smtp success", "secret.delete secret/apps/notes/smtp success", "secret.delete secret/apps/notes/smtp failure",
	}
	if got := f.actions(6); !slices.Equal(got, want) {
		t.Errorf("audit events = %q, want %q", got, want)
	}

	events := do(http.MethodGet, "/api/v1/admin/audit?limit=200", "", 200).Body.String()
	if !strings.Contains(events, "version 6, keys DATABASE_URL") || !strings.Contains(events, `"verified":true`) {
		t.Errorf("audit log = %s", events)
	}
	do(http.MethodGet, "/api/v1/admin/secrets", "", 200)
	if strings.Contains(responses.String(), secretValue) || strings.Contains(logs.String(), secretValue) {
		t.Error("a response or the log contains a value")
	}

	// The step-up belongs to the user, not to the browser.
	do(http.MethodPost, "/api/v1/demo/role", `{"role":"member"}`, 200)
	do(http.MethodPost, "/api/v1/demo/step-up", "", 403)
	do(http.MethodPost, "/api/v1/demo/role", `{"role":"admin"}`, 200)
	do(http.MethodPut, budgetSecret, putBody, 403)
	// The demo has no identity provider.
	do(http.MethodPost, "/api/v1/auth/step-up", "", 404)
	do(http.MethodGet, "/api/v1/auth/step-up", "", 405)
}

func TestInvalidSecretRequests(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.steppedUp(0)
	before := f.actions(1)
	for path, body := range map[string]string{
		"/api/v1/admin/secrets/other/budget/db":     putBody,
		"/api/v1/admin/secrets/apps/Budget/db":      putBody,
		"/api/v1/admin/secrets/apps/budget/..%2fdb": putBody,
		budgetSecret + "?a":                         ``,
		budgetSecret + "?b":                         `{"values":{}}`,
		budgetSecret + "?c":                         `{"values":{"db-password":"` + secretValue + `"}}`,
		budgetSecret + "?d":                         `{"values":{"DB_PASSWORD":""}}`,
		budgetSecret + "?e":                         `{"values":{"DB_PASSWORD":"` + secretValue + `"},"expected_version":-1}`,
		budgetSecret + "?f":                         `{"values":{"DB_PASSWORD":"x"},"` + secretValue + `":1}`,
		budgetSecret + "?g":                         `{"values":"` + secretValue + `"}`,
		budgetSecret + "?h":                         `{"values":{"DB_PASSWORD":"` + strings.Repeat("x", secrets.MaxValueBytes+1) + `"}}`,
		budgetSecret + "?i":                         `{"values":{"DB_PASSWORD":"` + strings.Repeat("x", maxSecretBodyBytes) + `"}}`,
	} {
		rec := f.do(http.MethodPut, path, body, cookie)
		if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), secretValue) {
			t.Errorf("PUT %s = %d %s, want 400 that does not quote the body", path, rec.Code, rec.Body)
		}
	}
	if rec := f.do(http.MethodDelete, "/api/v1/admin/secrets/apps/budget/a.b", "", cookie); rec.Code != http.StatusBadRequest {
		t.Errorf("DELETE of an invalid path = %d, want 400", rec.Code)
	}
	if after := f.actions(1); !slices.Equal(after, before) {
		t.Errorf("an invalid request was recorded: %q", after)
	}
	// Values may be larger than the body of any other request.
	large := `{"values":{"TLS_KEY":"` + strings.Repeat(`x\n`, secrets.MaxValueBytes/2) + `"}}`
	if rec := f.do(http.MethodPut, budgetSecret, large, cookie); rec.Code != http.StatusOK {
		t.Errorf("PUT of a large value = %d %s", rec.Code, rec.Body)
	}
}

// failingStore answers every change with an error.
type failingStore struct {
	telemetry.SecretStore
	err error
}

func (s failingStore) PutSecret(context.Context, secrets.Path, map[string]string, *int, string) (telemetry.Secret, error) {
	return telemetry.Secret{}, s.err
}

func (s failingStore) DeleteSecret(context.Context, secrets.Path, string) error { return s.err }

// TestAuditNamesAllKeys checks that the longest list of keys is recorded in full.
func TestAuditNamesAllKeys(t *testing.T) {
	f := newFixture(t, false)
	values := map[string]string{}
	for i := range secrets.MaxKeys {
		values[fmt.Sprintf("K%s_%02d", strings.Repeat("A", 124), i)] = "x"
	}
	body, err := json.Marshal(map[string]any{"values": values})
	if err != nil {
		t.Fatal(err)
	}
	if rec := f.do(http.MethodPut, budgetSecret, string(body), f.steppedUp(0)); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body)
	}
	events, err := f.api.Store.AuditEvents(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for key := range values {
		if !strings.Contains(events[0].Detail, key) {
			t.Errorf("the audit event lacks the key %s", key)
		}
	}
}

// closingStore makes a change, after which the audit log cannot be written.
type closingStore struct {
	telemetry.SecretStore
	db *store.Store
}

func (s closingStore) DeleteSecret(context.Context, secrets.Path, string) error { return s.db.Close() }

func TestUnrecordedSecretChange(t *testing.T) {
	f := newFixture(t, false)
	f.api.Secrets = closingStore{demo.NewSource(), f.api.Store}
	handler, err := New(f.api.Options)
	if err != nil {
		t.Fatal(err)
	}
	f.handler = handler
	if rec := f.do(http.MethodDelete, budgetSecret, "", f.steppedUp(0)); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "could not be recorded") {
		t.Errorf("DELETE = %d %s, want 500 that explains what happened", rec.Code, rec.Body)
	}
}

func TestFailedSecretChanges(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		detail string
	}{
		{&telemetry.ConflictError{Reason: "OpenBao is sealed."}, 409, "OpenBao is sealed."},
		{fmt.Errorf("%w: %w", telemetry.ErrUnavailable, errors.New("deadline exceeded")), 503, "no answer from the host agent; the change may have been made"},
	} {
		f := newFixture(t, false)
		f.api.Secrets = failingStore{demo.NewSource(), tt.err}
		handler, err := New(f.api.Options)
		if err != nil {
			t.Fatal(err)
		}
		f.handler = handler
		for method, action := range map[string]string{http.MethodPut: "secret.write", http.MethodDelete: "secret.delete"} {
			rec := f.do(method, budgetSecret, putBody, f.steppedUp(0))
			events, err := f.api.Store.AuditEvents(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			if rec.Code != tt.status || events[0].Action != action || events[0].Outcome != store.OutcomeFailure || events[0].Detail != tt.detail {
				t.Errorf("%s = %d, recorded as %+v; want %d and %q", method, rec.Code, events[0], tt.status, tt.detail)
			}
		}
	}
}

// TestStartStepUp checks that only a request of Nodekeep's own pages starts a
// step-up. A link on another site makes the browser send a GET request with the
// session cookie, and would otherwise show the user a passkey prompt for a
// step-up that serves someone else.
func TestStartStepUp(t *testing.T) {
	f := newFixture(t, false)
	started := 0
	start := f.api.StepUp
	opts := f.api.Options
	opts.StepUp = func(w http.ResponseWriter, r *http.Request, current store.Session) (string, error) {
		started++
		return start(w, r, current)
	}
	handler, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	f.handler = handler
	admin, member := f.signIn(rbac.Admin), f.signIn(rbac.Member)

	rec := f.do(http.MethodPost, stepUpPath+"?return_to=/step-up", "", admin, "Sec-Fetch-Site", "same-origin")
	var body map[string]any
	f.decode(rec, &body)
	if len(body) != 1 || body["redirect_url"] != "https://id.home.example.dev/authorize?prompt=login" || started != 1 {
		t.Errorf("POST = %v after %d starts", body, started)
	}
	if rec.Header().Get("Location") != "" || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("POST headers = %v, want no redirect", rec.Header())
	}

	for _, tt := range []struct {
		name, method, path string
		cookie             *http.Cookie
		headers            []string
		want               int
	}{
		{"a link on another site", http.MethodGet, stepUpPath, admin, []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate"}, 405},
		{"a link within Nodekeep", http.MethodGet, stepUpPath + "?return_to=/step-up", admin, []string{"Sec-Fetch-Site", "same-origin"}, 405},
		{"a GET request without a session", http.MethodGet, stepUpPath, nil, nil, 405},
		{"a HEAD request", http.MethodHead, stepUpPath, admin, nil, 405},
		{"a form on another site", http.MethodPost, stepUpPath, admin, []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"a form on a site of the same domain", http.MethodPost, stepUpPath, admin, []string{"Sec-Fetch-Site", "same-site"}, 403},
		{"another origin", http.MethodPost, stepUpPath, admin, []string{"Origin", "https://photos.home.example.dev"}, 403},
		{"a member", http.MethodPost, stepUpPath, member, nil, 403},
		{"no session", http.MethodPost, stepUpPath, nil, nil, 401},
	} {
		rec := f.do(tt.method, tt.path, "", tt.cookie, tt.headers...)
		if rec.Code != tt.want || started != 1 {
			t.Errorf("%s: %d after %d starts, want %d and no start", tt.name, rec.Code, started-1, tt.want)
		}
		if rec.Header().Get("Location") != "" || len(rec.Result().Cookies()) != 0 {
			t.Errorf("%s: headers %v, want no redirect and no cookie", tt.name, rec.Header())
		}
		if tt.want == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != http.MethodPost {
			t.Errorf("%s: Allow = %q, want POST", tt.name, rec.Header().Get("Allow"))
		}
	}

	// The page that asked shows the problem. Nothing redirects the browser.
	rec = f.do(http.MethodPost, stepUpPath+"?return_to=/unreachable", "", admin)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Content-Type") != "application/problem+json" || !strings.Contains(rec.Body.String(), "identity provider cannot be reached") || strings.Contains(rec.Body.String(), "does not answer") {
		t.Errorf("without the provider = %d %s", rec.Code, rec.Body)
	}
}
