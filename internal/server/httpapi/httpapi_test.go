package httpapi

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/server/demo"
	"github.com/mbrosenberg/nodekeep/internal/server/maintenance"
	"github.com/mbrosenberg/nodekeep/internal/server/operations"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/session"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

type fixture struct {
	t       *testing.T
	api     *API
	handler http.Handler
}

func newFixture(t *testing.T, demoMode bool) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := demo.Seed(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	text := func(body string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
	}
	source, events := demo.NewSource(), sse.NewBroker()
	service := maintenance.New(source, db)
	manager := operations.NewManager(db, source, events, service.Record)
	t.Cleanup(manager.Close)
	opts := Options{
		Version: "1.2.3", Health: NewHealth(version.Info{}), Store: db,
		Sessions:  session.NewManager(db, session.DefaultLifetime, false),
		Roles:     rbac.Mapper{AdminGroup: rbac.DefaultAdminGroup},
		Telemetry: source, Operations: manager, Secrets: source, Maintenance: service, Events: events, Launcher: demo.Launcher(),
		PublicOrigin: "https://node.home.example.dev", Demo: demoMode, StepUpWindow: DefaultStepUpWindow,
		Login: text("login"), Callback: text("callback"), UI: text("app"),
		StepUp: func(_ http.ResponseWriter, r *http.Request, _ store.Session) (string, error) {
			if r.URL.Query().Get("return_to") == "/unreachable" {
				return "", errors.New("the provider does not answer")
			}
			return "https://id.home.example.dev/authorize?prompt=login", nil
		},
	}
	if demoMode {
		opts.Sessions.ShareUsers()
	}
	handler, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, api: &API{Options: opts}, handler: handler}
}

// signIn returns a session cookie for a user with the given role.
func (f *fixture) signIn(role rbac.Role) *http.Cookie {
	f.t.Helper()
	rec := httptest.NewRecorder()
	if _, err := f.api.Sessions.Start(rec, httptest.NewRequest(http.MethodGet, "/", nil), demo.Identity(role)); err != nil {
		f.t.Fatal(err)
	}
	return rec.Result().Cookies()[0]
}

func (f *fixture) do(method, path, body string, cookie *http.Cookie, headers ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *fixture) decode(rec *httptest.ResponseRecorder, target any) {
	f.t.Helper()
	if rec.Code != http.StatusOK {
		f.t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), target); err != nil {
		f.t.Fatal(err)
	}
}

func TestSecurityHeaders(t *testing.T) {
	f := newFixture(t, false)
	want := map[string]string{
		"X-Frame-Options":        "DENY",
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "no-referrer",
		"Permissions-Policy":     "camera=(), microphone=(), geolocation=()",
		// The public URL of the fixture uses HTTPS.
		"Strict-Transport-Security":    "max-age=31536000",
		"Cross-Origin-Resource-Policy": "same-origin",
	}
	for _, path := range []string{"/", "/healthz", "/admin/host", "/auth/login", "/api/v1/me", "/api/v1/unknown"} {
		rec := f.do(http.MethodGet, path, "", nil)
		for name, value := range want {
			if got := rec.Header().Get(name); got != value {
				t.Errorf("%s: %s = %q, want %q", path, name, got, value)
			}
		}
		policy := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(policy, "default-src 'self'") || !strings.Contains(policy, "frame-ancestors 'none'") || strings.Contains(policy, "unsafe") {
			t.Errorf("%s: Content-Security-Policy = %q", path, policy)
		}
		if api := strings.HasPrefix(path, "/api/"); api && rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", path, rec.Header().Get("Cache-Control"))
		}
	}
}

func TestUnknownPaths(t *testing.T) {
	f := newFixture(t, false)
	for _, tt := range []struct {
		method, path string
		want         int
		body         string
	}{
		{http.MethodGet, "/", 200, "app"},
		{http.MethodGet, "/admin/apps", 200, "app"},
		{http.MethodPost, "/admin/apps", 405, ""},
		{http.MethodPost, "/healthz", 405, ""},
		{http.MethodGet, "/api/v2/me", 404, `"status":404`},
		{http.MethodDelete, "/api/v1/me", 404, `"status":404`},
		{http.MethodPost, "/api/v1/demo/role", 404, `"status":404`},
		{http.MethodPost, "/api/v1/demo/step-up", 404, `"status":404`},
		{http.MethodGet, "/auth/other", 404, `"status":404`},
	} {
		rec := f.do(tt.method, tt.path, "", nil)
		if rec.Code != tt.want || !strings.Contains(rec.Body.String(), tt.body) {
			t.Errorf("%s %s = %d %q, want %d", tt.method, tt.path, rec.Code, rec.Body, tt.want)
		}
		if tt.want == 404 && rec.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s %s: Content-Type = %q", tt.method, tt.path, rec.Header().Get("Content-Type"))
		}
	}
}

func TestCrossOriginRequestsAreRejected(t *testing.T) {
	for _, tt := range []struct {
		name    string
		headers []string
		want    int
	}{
		{"cross-site", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"other subdomain", []string{"Sec-Fetch-Site", "same-site", "Origin", "https://photos.home.example.dev"}, 403},
		{"old browser, other origin", []string{"Origin", "https://example.net"}, 403},
		{"same origin", []string{"Sec-Fetch-Site", "same-origin"}, 204},
		{"old browser, public origin", []string{"Origin", "https://node.home.example.dev"}, 204},
		{"no browser", nil, 204},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, false)
			cookie := f.signIn(rbac.Member)
			if rec := f.do(http.MethodPost, "/api/v1/auth/logout", "", cookie, tt.headers...); rec.Code != tt.want {
				t.Errorf("logout = %d, want %d", rec.Code, tt.want)
			}
			wantSession := http.StatusUnauthorized
			if tt.want == 403 {
				wantSession = http.StatusOK
			}
			if rec := f.do(http.MethodGet, "/api/v1/me", "", cookie); rec.Code != wantSession {
				t.Errorf("session afterwards = %d, want %d", rec.Code, wantSession)
			}
		})
	}
}

type launcherBody struct {
	Groups []struct {
		ID    string
		Tiles []struct{ ID, Status, PlannedMilestone string }
	}
	Instance   map[string]string
	AdminLinks map[string]string
}

func TestLauncherIsFilteredByRole(t *testing.T) {
	f := newFixture(t, false)
	var member, admin launcherBody
	f.decode(f.do(http.MethodGet, "/api/v1/launcher", "", f.signIn(rbac.Member)), &member)
	f.decode(f.do(http.MethodGet, "/api/v1/launcher", "", f.signIn(rbac.Admin)), &admin)

	if len(member.Groups) != 1 || member.Groups[0].ID != "applications" || len(member.Groups[0].Tiles) != 5 {
		t.Errorf("member groups = %+v", member.Groups)
	}
	if member.AdminLinks != nil || admin.AdminLinks["openbao"] != "https://openbao.home.example.dev/" {
		t.Errorf("admin links = %v for a member, and %v for an administrator", member.AdminLinks, admin.AdminLinks)
	}
	for _, name := range []string{"hostname", "os", "adminGroup"} {
		if member.Instance[name] != "" {
			t.Errorf("a member sees %s = %q", name, member.Instance[name])
		}
		if admin.Instance[name] == "" {
			t.Errorf("an administrator does not see %s", name)
		}
	}
	if len(admin.Groups) != 2 || admin.Groups[1].ID != "admin" || len(admin.Groups[1].Tiles) != 5 {
		t.Fatalf("admin groups = %+v", admin.Groups)
	}
	for _, tile := range admin.Groups[1].Tiles {
		if tile.PlannedMilestone != "" || tile.Status != "unknown" {
			t.Errorf("admin tile = %+v", tile)
		}
	}
}

func TestDemoMode(t *testing.T) {
	f := newFixture(t, true)
	first := f.do(http.MethodGet, "/api/v1/me", "", nil)
	var me currentUser
	f.decode(first, &me)
	if me.DisplayName != "Alex" || me.Email != "alex@example.com" || !slices.Equal(me.Roles, []rbac.Role{rbac.Admin}) || me.Authentication.Method != "demo" {
		t.Errorf("first visitor = %+v", me)
	}
	cookie := first.Result().Cookies()[0]

	for _, body := range []string{``, `{}`, `{"role":"viewer"}`, `{"role":"member","extra":1}`, strings.Repeat(" ", maxBodyBytes+1) + `{"role":"member"}`} {
		if rec := f.do(http.MethodPost, "/api/v1/demo/role", body, cookie); rec.Code != http.StatusBadRequest {
			t.Errorf("role body %.40q = %d, want 400", body, rec.Code)
		}
	}
	for _, tt := range []struct {
		role      rbac.Role
		name      string
		adminCode int
	}{{rbac.Member, "Sam", 403}, {rbac.Admin, "Alex", 200}} {
		f.decode(f.do(http.MethodPost, "/api/v1/demo/role", `{"role":"`+string(tt.role)+`"}`, cookie), &me)
		if me.DisplayName != tt.name {
			t.Errorf("switching to %s returned %s", tt.role, me.DisplayName)
		}
		f.decode(f.do(http.MethodGet, "/api/v1/me", "", cookie), &me)
		if me.DisplayName != tt.name {
			t.Errorf("after switching to %s, /me is %s", tt.role, me.DisplayName)
		}
		if rec := f.do(http.MethodGet, "/api/v1/admin/host", "", cookie); rec.Code != tt.adminCode {
			t.Errorf("admin endpoint as %s = %d, want %d", tt.role, rec.Code, tt.adminCode)
		}
	}
}

func TestAdminEndpoints(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.signIn(rbac.Admin)

	var host telemetry.Host
	f.decode(f.do(http.MethodGet, "/api/v1/admin/host", "", cookie), &host)
	if host.Hostname != "node.example.net" || host.CPUPercent != 12 || host.Memory.UsedBytes != 1012<<20 {
		t.Errorf("host = %+v", host)
	}

	var list telemetry.ContainerList
	f.decode(f.do(http.MethodGet, "/api/v1/admin/containers", "", cookie), &list)
	groups := map[string]int{}
	for _, container := range list.Containers {
		groups[container.Group]++
	}
	if groups["application"] != 6 || groups["platform"] != 5 {
		t.Errorf("container groups = %v", groups)
	}

	logs := "/api/v1/admin/containers/" + list.Containers[0].ID + "/logs"
	var body struct{ Lines []telemetry.LogLine }
	f.decode(f.do(http.MethodGet, logs+"?tail=3", "", cookie), &body)
	if len(body.Lines) != 3 {
		t.Errorf("got %d log lines, want 3", len(body.Lines))
	}

	var audit struct {
		Events   []store.AuditEvent
		Verified bool
	}
	f.decode(f.do(http.MethodGet, "/api/v1/admin/audit?limit=4", "", cookie), &audit)
	if len(audit.Events) != 4 || !audit.Verified {
		t.Errorf("audit = %+v", audit)
	}

	for path, want := range map[string]int{
		logs + "?tail=0":                                        400,
		logs + "?tail=1001":                                     400,
		logs + "?tail=x":                                        400,
		"/api/v1/admin/containers/photos-web/logs":              400,
		"/api/v1/admin/containers/ffffffffffff/logs":            404,
		"/api/v1/admin/runs?limit=201":                          400,
		"/api/v1/admin/audit?limit=201":                         400,
		"/api/v1/admin/audit?before=0":                          400,
		"/api/v1/admin/audit?before=x":                          400,
		"/api/v1/admin/audit?before=":                           400,
		"/api/v1/admin/audit?actor=":                            400,
		"/api/v1/admin/audit?action=%ff":                        400,
		"/api/v1/admin/audit?actor=" + strings.Repeat("a", 129): 400,
	} {
		if rec := f.do(http.MethodGet, path, "", cookie); rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}

// TestAuditPagesAndFilters checks the parameters of the audit log, and that the
// response tells apart what was verified: the returned events, or the whole log.
func TestAuditPagesAndFilters(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.signIn(rbac.Admin)
	f.do(http.MethodGet, "/api/v1/admin/runs", "", f.signIn(rbac.Member))
	total, err := f.api.Store.VerifyAudit(t.Context())
	if err != nil || total < 6 {
		t.Fatalf("the audit log has %d events, %v; want at least 6", total, err)
	}
	type chain struct {
		Verified   bool
		CheckedAt  time.Time `json:"checked_at"`
		EventCount int64     `json:"event_count"`
		Problem    string
	}
	type response struct {
		Events   []store.AuditEvent
		Verified bool
		Chain    *chain
	}
	get := func(query string) response {
		t.Helper()
		var body response
		f.decode(f.do(http.MethodGet, "/api/v1/admin/audit"+query, "", cookie), &body)
		return body
	}

	// No check of the whole log has run yet.
	first := get("?limit=2")
	if len(first.Events) != 2 || first.Events[0].Sequence != total || !first.Verified || first.Chain != nil {
		t.Errorf("first page = %+v", first)
	}
	second := get(fmt.Sprintf("?limit=2&before=%d", first.Events[1].Sequence))
	if len(second.Events) != 2 || second.Events[0].Sequence != total-2 || !second.Verified {
		t.Errorf("second page = %+v", second)
	}
	if rest := get("?before=1"); len(rest.Events) != 0 || !rest.Verified {
		t.Errorf("page before the first event = %+v", rest)
	}

	// The events of a filter do not follow each other, and are intact all the same.
	denied := get("?action=access.denied&actor=demo-member")
	if len(denied.Events) < 2 || denied.Events[0].Target != "/api/v1/admin/runs" || !denied.Verified {
		t.Errorf("filtered events = %+v", denied)
	}
	for _, event := range denied.Events {
		if event.Action != "access.denied" || !strings.Contains(event.Actor, "demo-member") {
			t.Errorf("the filter returned %+v", event)
		}
	}
	if store.VerifyAuditEvents(denied.Events) == nil {
		t.Error("the filtered events form a chain, so the test does not tell the two checks apart")
	}
	if none := get("?action=access"); len(none.Events) != 0 {
		t.Errorf("events with a part of an action = %+v", none.Events)
	}

	f.api.Store.CheckAudit(t.Context())
	if checked := get("?limit=1"); checked.Chain == nil || !checked.Chain.Verified || checked.Chain.EventCount != total || checked.Chain.Problem != "" || time.Since(checked.Chain.CheckedAt) > time.Minute {
		t.Errorf("chain after a check = %+v", checked.Chain)
	}
}

func TestDeniedAccessIsAudited(t *testing.T) {
	f := newFixture(t, false)
	f.do(http.MethodGet, "/api/v1/admin/runs", "", f.signIn(rbac.Member))
	events, err := f.api.Store.AuditEvents(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if event := events[0]; event.Action != "access.denied" || event.Actor != "sam@example.com (demo-member)" || event.Target != "/api/v1/admin/runs" || event.Outcome != "denied" {
		t.Errorf("latest audit event = %+v", event)
	}
}

func TestEventStreamEndsWithSession(t *testing.T) {
	f := newFixture(t, false)
	srv := httptest.NewServer(f.handler)
	defer srv.Close()
	cookie := f.signIn(rbac.Admin)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	for lines.Scan() && lines.Text() != "event: connected" {
	}

	f.do(http.MethodPost, "/api/v1/auth/logout", "", cookie)
	if err := f.api.Events.Publish("host.status", "host", true, "secret"); err != nil {
		t.Fatal(err)
	}
	for lines.Scan() {
		if strings.Contains(lines.Text(), "secret") {
			t.Error("the stream continued after sign-out")
		}
	}
}

// TestRoutesMatchContract compares the registered routes with the paths in
// api/openapi.yaml.
func TestRoutesMatchContract(t *testing.T) {
	data, err := os.ReadFile("../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	pathLine := regexp.MustCompile(`^  (/\S*):$`)
	methodLine := regexp.MustCompile(`^    (get|post|put|patch|delete):$`)
	var documented []string
	path := ""
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSuffix(line, "\n")
		if match := pathLine.FindStringSubmatch(line); match != nil {
			path = match[1]
		} else if match := methodLine.FindStringSubmatch(line); match != nil && path != "/healthz" {
			documented = append(documented, strings.ToUpper(match[1])+" "+path)
		}
	}
	var registered []string
	for _, route := range newFixture(t, true).api.routes() {
		registered = append(registered, route.method+" "+route.path)
	}
	slices.Sort(documented)
	slices.Sort(registered)
	if !slices.Equal(documented, registered) {
		t.Errorf("contract and server differ:\ndocumented %q\nregistered %q", documented, registered)
	}
}
