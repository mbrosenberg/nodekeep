package stack

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func start(t *testing.T) *Stack {
	t.Helper()
	t.Parallel()
	s, err := Start(t.Context(), t.TempDir(), "", fstest.MapFS{"index.html": {Data: []byte("<title>Nodekeep</title>")}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// browser follows redirects and keeps cookies. person is who uses it.
type browser struct {
	*testing.T
	stack  *Stack
	person fake.Person
	client *http.Client
	api    nodekeepv1connect.NodekeepServiceClient
}

func open(t *testing.T, s *Stack, person fake.Person) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{T: t, stack: s, person: person}
	b.client = &http.Client{Jar: jar, CheckRedirect: func(r *http.Request, _ []*http.Request) error {
		if r.URL.Path == "/authorize" {
			query := r.URL.Query()
			query.Set("person", b.person.Subject)
			r.URL.RawQuery = query.Encode()
		}
		return nil
	}}
	b.api = nodekeepv1connect.NewNodekeepServiceClient(b.client, s.URL+"/api")
	return b
}

// visit opens a page and returns the address where the browser ends.
func (b *browser) visit(path string) *url.URL {
	b.Helper()
	resp, err := b.client.Get(b.stack.URL + path)
	if err != nil {
		b.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Request.URL
}

func (b *browser) plan(change *nodekeepv1.Change) *nodekeepv1.Plan {
	b.Helper()
	response, err := b.api.PlanChange(b.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg.GetPlan()
}

// apply plans a change, confirms it with a passkey, and waits for the end of the run.
func (b *browser) apply(change *nodekeepv1.Change) (*nodekeepv1.Run, []string) {
	b.Helper()
	return b.follow(b.begin(b.plan(change)))
}

// begin confirms a plan with a passkey, and returns the ID of its run.
func (b *browser) begin(plan *nodekeepv1.Plan) string {
	b.Helper()
	target := b.visit("/auth/confirm?plan=" + plan.GetId())
	id, ok := strings.CutPrefix(target.Path, "/runs/")
	if !ok {
		b.Fatalf("the confirmation ended at %s", target)
	}
	return id
}

// asked waits until a run asks whether everything still works.
func (b *browser) asked(id string) {
	b.Helper()
	stream, err := b.api.StreamRun(b.Context(), connect.NewRequest(&nodekeepv1.StreamRunRequest{RunId: id}))
	if err != nil {
		b.Fatal(err)
	}
	defer stream.Close()
	for stream.Receive() {
		if stream.Msg().GetRun().GetTrial() != nil {
			return
		}
	}
	b.Fatalf("the run does not ask the user: %v", stream.Err())
}

// keep agrees to a trial, and waits for the end of the run.
func (b *browser) keep(id string) (*nodekeepv1.Run, []string) {
	b.Helper()
	b.asked(id)
	if _, err := b.api.KeepRun(b.Context(), connect.NewRequest(&nodekeepv1.KeepRunRequest{RunId: id})); err != nil {
		b.Fatal(err)
	}
	return b.follow(id)
}

// follow waits until a run has ended, and returns it with its log.
func (b *browser) follow(id string) (*nodekeepv1.Run, []string) {
	b.Helper()
	ctx, cancel := context.WithTimeout(b.Context(), 30*time.Second)
	defer cancel()
	stream, err := b.api.StreamRun(ctx, connect.NewRequest(&nodekeepv1.StreamRunRequest{RunId: id}))
	if err != nil {
		b.Fatal(err)
	}
	var run *nodekeepv1.Run
	var lines []string
	for stream.Receive() {
		run = stream.Msg().GetRun()
		for _, line := range stream.Msg().GetLines() {
			lines = append(lines, line.GetText())
		}
	}
	if err := stream.Err(); err != nil {
		b.Fatal(err)
	}
	return run, lines
}

func stop(workload, container string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: &nodekeepv1.WorkloadTarget{Workload: workload, Container: container}}}
}

func TestChangeWithPasskey(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Alex)
	if _, err := b.api.GetSession(t.Context(), connect.NewRequest(&nodekeepv1.GetSessionRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("GetSession() before the sign-in = %v", err)
	}
	if got := b.visit("/auth/login?return_to=/apps"); got.Path != "/apps" {
		t.Fatalf("the sign-in ended at %s", got)
	}
	session, err := b.api.GetSession(t.Context(), connect.NewRequest(&nodekeepv1.GetSessionRequest{}))
	if err != nil || !session.Msg.GetUser().GetAdmin() || session.Msg.GetUser().GetEmail() != "alex@example.com" {
		t.Fatalf("GetSession() = %v, %v", session, err)
	}

	plan := b.plan(stop("photos", "photos-web"))
	if !plan.GetNeedsPasskey() || !s.Engine.Find("photos-web").Running {
		t.Fatalf("plan = %v; nothing may have happened yet", plan)
	}
	// Without a passkey, nothing changes.
	if _, err := b.api.ApplyPlan(t.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.GetId()})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("ApplyPlan() without a passkey = %v", err)
	}
	got := b.visit("/auth/confirm?plan=" + plan.GetId())
	id, ok := strings.CutPrefix(got.Path, "/runs/")
	if !ok {
		t.Fatalf("the confirmation ended at %s", got)
	}
	run, lines := b.follow(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !run.GetCanUndo() || s.Engine.Find("photos-web").Running {
		t.Errorf("run = %v, log %v", run, lines)
	}

	plan = b.plan(&nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: id}}})
	run, lines = b.follow(strings.TrimPrefix(b.visit("/auth/confirm?plan="+plan.GetId()).Path, "/runs/"))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !s.Engine.Find("photos-web").Running {
		t.Errorf("undo = %v, log %v", run, lines)
	}
	history, err := b.api.ListHistory(t.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, entry := range history.Msg.GetEntries() {
		titles = append(titles, entry.GetTitle())
	}
	if want := "Undo: Stop photos-web, Stop photos-web, Confirm a change, Signed in"; strings.Join(titles, ", ") != want {
		t.Errorf("history = %q, want %q", titles, want)
	}
}

// TestPasskeyBelongsToOnePlan checks what an attacker with the web server could try.
func TestPasskeyBelongsToOnePlan(t *testing.T) {
	for name, token := range map[string]func(s *Stack, plan *nodekeepv1.Plan) string{
		"sign-in": func(s *Stack, _ *nodekeepv1.Plan) string {
			return s.Identity.Token(fake.Alex, "the nonce of a sign-in")
		},
		"someone else": func(s *Stack, plan *nodekeepv1.Plan) string { return s.Identity.Token(fake.Sam, plan.GetNonce()) },
		"no passkey now": func(s *Stack, plan *nodekeepv1.Plan) string {
			s.Identity.Change = func(claims map[string]any) { claims["auth_time"] = time.Now().Add(-time.Hour).Unix() }
			return s.Identity.Token(fake.Alex, plan.GetNonce())
		},
		"no time": func(s *Stack, plan *nodekeepv1.Plan) string {
			s.Identity.Change = func(claims map[string]any) { delete(claims, "auth_time") }
			return s.Identity.Token(fake.Alex, plan.GetNonce())
		},
		"no longer an administrator": func(s *Stack, plan *nodekeepv1.Plan) string {
			s.Identity.Change = func(claims map[string]any) { claims["groups"] = []string{"family"} }
			return s.Identity.Token(fake.Alex, plan.GetNonce())
		},
		"another client": func(s *Stack, plan *nodekeepv1.Plan) string {
			s.Identity.Change = func(claims map[string]any) { claims["aud"] = "photos" }
			return s.Identity.Token(fake.Alex, plan.GetNonce())
		},
		"another key": func(s *Stack, plan *nodekeepv1.Plan) string {
			other := fake.NewIdentity(s.People)
			other.URL = s.Identity.URL
			return other.Token(fake.Alex, plan.GetNonce())
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t)
			b := open(t, s, fake.Alex)
			b.visit("/auth/login")
			plan := b.plan(stop("photos", "photos-web"))
			_, err := b.api.ApplyPlan(t.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.GetId(), IdToken: token(s, plan)}))
			if connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Errorf("ApplyPlan() = %v, want it denied", err)
			}
			if !s.Engine.Find("photos-web").Running {
				t.Error("the container was stopped")
			}
		})
	}
}

func TestOnlyAdministratorsManage(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Sam)
	b.visit("/auth/login")
	if _, err := b.api.ListWorkloads(t.Context(), connect.NewRequest(&nodekeepv1.ListWorkloadsRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("ListWorkloads() = %v, want it denied", err)
	}
	session, err := b.api.GetSession(t.Context(), connect.NewRequest(&nodekeepv1.GetSessionRequest{}))
	if err != nil || session.Msg.GetUser().GetAdmin() || session.Msg.GetNode() != nil {
		t.Errorf("GetSession() = %v, %v", session, err)
	}
}

// TestBrowserCannotActAsRoot checks that the gateway passes on nothing that could make
// the agent take a browser for root on the host.
func TestBrowserCannotActAsRoot(t *testing.T) {
	s := start(t)
	for _, header := range []string{agentclient.LocalHeader, strings.ToLower(agentclient.LocalHeader)} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/api"+nodekeepv1connect.NodekeepServiceListWorkloadsProcedure, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = http.Header{"Content-Type": {"application/json"}, header: {"1"}}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", header, resp.StatusCode)
		}
	}
	api := nodekeepv1connect.NewGatewayServiceClient(http.DefaultClient, s.URL+"/api")
	if _, err := api.SignIn(t.Context(), connect.NewRequest(&nodekeepv1.SignInRequest{IdToken: s.Identity.Token(fake.Alex, "n"), Nonce: "n"})); err == nil {
		t.Error("a browser can sign in without the server")
	}
}

func TestSignOut(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	target, _ := url.Parse(s.URL)
	cookies := b.client.Jar.Cookies(target)
	resp, err := b.client.Post(s.URL+"/auth/logout", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// Someone may have copied the cookie.
	b.client.Jar.SetCookies(target, cookies)
	if _, err := b.api.GetSession(t.Context(), connect.NewRequest(&nodekeepv1.GetSessionRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("GetSession() after the sign-out = %v", err)
	}
}

func TestOtherSitesCannotSendRequests(t *testing.T) {
	s := start(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/auth/logout", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://attacker.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", resp.StatusCode)
	}
}

func TestEventsReachTheBrowser(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	stream, err := b.api.WatchEvents(ctx, connect.NewRequest(&nodekeepv1.WatchEventsRequest{}))
	if err != nil || !stream.Receive() {
		t.Fatalf("WatchEvents() = %v, %v", err, stream.Err())
	}
	b.visit("/auth/confirm?plan=" + b.plan(stop("photos", "photos-web")).GetId())
	for stream.Receive() {
		for _, topic := range stream.Msg().GetTopics() {
			if topic == nodekeepv1.Topic_TOPIC_WORKLOADS {
				return
			}
		}
	}
	t.Errorf("no event for the workloads: %v", stream.Err())
}

func TestWorkloads(t *testing.T) {
	s := start(t)
	s.Engine.Containers = append(s.Engine.Containers, &fake.Container{Name: "stray", Image: "busybox", Running: true})
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	response, err := b.api.ListWorkloads(t.Context(), connect.NewRequest(&nodekeepv1.ListWorkloadsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	names := func(list []*nodekeepv1.Workload) string {
		var names []string
		for _, w := range list {
			names = append(names, w.GetTitle())
		}
		return strings.Join(names, ", ")
	}
	if got := names(response.Msg.GetApps()); got != "Photos, Recipes" {
		t.Errorf("apps = %s", got)
	}
	if got := names(response.Msg.GetPlatform()); got != "OpenBao, CoreDNS, Pocket ID, Traefik, Nodekeep" {
		t.Errorf("platform = %s", got)
	}
	if got := response.Msg.GetUnmanaged(); len(got) != 2 || got[0].GetName() != "stray" || got[1].GetName() != "wiki" {
		t.Errorf("unmanaged = %v", got)
	}

	// All containers of an app together, and none twice.
	run, lines := b.apply(stop("photos", ""))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || s.Engine.Find("photos-web").Running || s.Engine.Find("photos-db").Running {
		t.Errorf("run = %v, log %v", run, lines)
	}
	for name, change := range map[string]*nodekeepv1.Change{
		"a stopped app": stop("photos", ""), "the way in": stop("pocket-id", ""), "an unknown app": stop("music", ""),
		"a container of another app": stop("recipes", "photos-web"), "a managed container without its app": stop("", "photos-web"), "nothing": stop("", ""),
	} {
		if _, err := b.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("stopping %s: %v, want it refused", name, err)
		}
	}
	run, _ = b.apply(&nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("restart = %v", run)
	}
}

// TestWorkloadsTogether checks an app whose containers need each other, and of which one
// was stopped on purpose.
func TestWorkloadsTogether(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	target := &nodekeepv1.WorkloadTarget{Workload: "photos"}
	restart, begin := &nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: target}}, &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: target}}

	b.apply(stop("photos", "photos-db"))
	if got := strings.Join(b.plan(restart).GetSteps(), ", "); got != "Restart photos-web, Test photos-web" {
		t.Errorf("restart = %s", got)
	}
	b.apply(stop("photos", "photos-web"))
	if got := strings.Join(b.plan(begin).GetSteps(), ", "); got != "Start photos-db, Start photos-web, Test photos-db, Test photos-web" {
		t.Errorf("start = %s", got)
	}

	// What takes a start back leaves alone what ran before.
	b.apply(begin)
	b.apply(stop("photos", "photos-web"))
	run, _ := b.apply(begin)
	back := b.plan(undo(run))
	if got := strings.Join(back.GetSteps(), ", "); got != "Stop photos-web" {
		t.Errorf("undo = %s", got)
	}

	s.Engine.Find("photos-web").Paused = true
	if run, lines := b.apply(begin); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || s.Engine.Find("photos-web").Paused {
		t.Errorf("start of a paused container = %v, log %v", run, lines)
	}
}
