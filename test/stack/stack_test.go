package stack

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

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
	// from are the headers that Traefik and the browser send with each request.
	from   http.Header
	client *http.Client
	api    nodekeepv1connect.NodekeepServiceClient
}

func open(t *testing.T, s *Stack, person fake.Person) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{T: t, stack: s, person: person, from: http.Header{}}
	b.client = &http.Client{Jar: jar, Transport: headers{b}, CheckRedirect: func(r *http.Request, _ []*http.Request) error {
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

// headers sends those of a browser.
type headers struct{ b *browser }

func (h headers) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	maps.Copy(r.Header, h.b.from)
	return http.DefaultTransport.RoundTrip(r)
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

// apply makes a change, and waits for the end of the run.
func (b *browser) apply(change *nodekeepv1.Change) (*nodekeepv1.Run, []string) {
	b.Helper()
	return b.follow(b.begin(b.plan(change)))
}

// begin applies a plan, and returns the ID of its run.
func (b *browser) begin(plan *nodekeepv1.Plan) string {
	b.Helper()
	response, err := b.api.ApplyPlan(b.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.GetId()}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg.GetRun().GetId()
}

// inTheWay returns for which run a plan has to wait.
func (b *browser) inTheWay(plan *nodekeepv1.Plan) *nodekeepv1.InTheWay {
	b.Helper()
	_, err := b.api.ApplyPlan(b.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.GetId()}))
	var refused *connect.Error
	if !errors.As(err, &refused) || refused.Code() != connect.CodeAborted {
		b.Fatalf("%s does not have to wait: %v", plan.GetTitle(), err)
	}
	for _, detail := range refused.Details() {
		if value, err := detail.Value(); err == nil {
			if run, ok := value.(*nodekeepv1.InTheWay); ok {
				return run
			}
		}
	}
	b.Fatalf("nobody knows for what %s waits: %v", plan.GetTitle(), err)
	return nil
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
	ctx, cancel := context.WithTimeout(b.Context(), 2*time.Minute)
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

// TestSignInOnce checks that nothing but the sign-in asks for a passkey.
func TestSignInOnce(t *testing.T) {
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
	if !s.Engine.Find("photos-web").Running {
		t.Fatalf("plan = %v; nothing may have happened yet", plan)
	}
	id := b.begin(plan)
	run, lines := b.follow(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !run.GetCanUndo() || s.Engine.Find("photos-web").Running {
		t.Errorf("run = %v, log %v", run, lines)
	}

	plan = b.plan(&nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: id}}})
	if photos := b.listed("photos"); photos.GetStopTime() != nil {
		t.Errorf("Photos is stopped since %v, but its database runs", photos.GetStopTime())
	}
	run, lines = b.follow(b.begin(plan))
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
	if want := "Undo: Stop photos-web, Stop photos-web, Signed in"; strings.Join(titles, ", ") != want {
		t.Errorf("history = %q, want %q", titles, want)
	}
}

// listed returns an app as the list of the web interface has it.
func (b *browser) listed(name string) *nodekeepv1.Workload {
	b.Helper()
	response, err := b.api.ListWorkloads(b.Context(), connect.NewRequest(&nodekeepv1.ListWorkloadsRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, app := range response.Msg.GetApps() {
		if app.GetName() == name {
			return app
		}
	}
	return nil
}

func TestWhoHasStoppedAnApp(t *testing.T) {
	s, b := admin(t)
	b.must(stop("photos", ""))
	if photos := b.listed("photos"); photos.GetStopTime() == nil || !strings.HasPrefix(photos.GetStoppedBy(), fake.Alex.Name) || !photos.GetStoppedByUser() {
		t.Errorf("photos = %v, want that Alex has stopped it", photos)
	}
	// It runs again, and somebody stops it in a terminal.
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	for _, name := range []string{"photos-web", "photos-db"} {
		s.Engine.Alter(name, func(c *fake.Container) { c.Running = false })
	}
	if photos := b.listed("photos"); photos.GetStopTime() != nil || photos.GetStoppedBy() != "" || photos.GetStoppedByUser() {
		t.Errorf("photos = %v, want that nobody knows who has stopped it", photos)
	}
}

func TestHistoryOverview(t *testing.T) {
	_, b := admin(t)
	b.must(stop("photos", "photos-web"))
	response, err := b.api.GetHistoryOverview(t.Context(), connect.NewRequest(&nodekeepv1.GetHistoryOverviewRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[nodekeepv1.HistoryKind]int32{}
	for _, mark := range response.Msg.GetMarks() {
		kinds[mark.GetKind()] += mark.GetCount()
		if mark.GetOutcome() != nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_DONE {
			t.Errorf("mark = %v", mark)
		}
	}
	if kinds[nodekeepv1.HistoryKind_HISTORY_KIND_CHANGE] != 1 || kinds[nodekeepv1.HistoryKind_HISTORY_KIND_SIGN_IN] != 1 || len(response.Msg.GetActors()) != 1 {
		t.Errorf("overview = %v", response.Msg)
	}
	titles := func(request *nodekeepv1.ListHistoryRequest) string {
		t.Helper()
		response, err := b.api.ListHistory(t.Context(), connect.NewRequest(request))
		if err != nil {
			t.Fatal(err)
		}
		var list []string
		for _, entry := range response.Msg.GetEntries() {
			list = append(list, entry.GetTitle())
		}
		return strings.Join(list, ", ")
	}
	for want, request := range map[string]*nodekeepv1.ListHistoryRequest{
		"Stop photos-web":            {Kind: nodekeepv1.HistoryKind_HISTORY_KIND_CHANGE},
		"Signed in":                  {Kind: nodekeepv1.HistoryKind_HISTORY_KIND_SIGN_IN},
		"Stop photos-web, Signed in": {Actor: response.Msg.GetActors()[0]},
		"":                           {SinceTime: timestamppb.New(time.Now().Add(time.Hour))},
	} {
		if got := titles(request); got != want {
			t.Errorf("ListHistory(%v) = %q, want %q", request, got, want)
		}
	}
}

// TestSignInNeedsTheRightToken checks that only a token for this sign-in opens a session. The
// session alone lets a user change the node.
func TestSignInNeedsTheRightToken(t *testing.T) {
	for name, change := range map[string]func(claims map[string]any){
		"no passkey":      func(claims map[string]any) { claims["amr"] = []string{"otp"} },
		"another client":  func(claims map[string]any) { claims["aud"] = "photos" },
		"another sign-in": func(claims map[string]any) { claims["nonce"] = "the nonce of another sign-in" },
		"an old passkey":  func(claims map[string]any) { claims["auth_time"] = time.Now().Add(-time.Hour).Unix() },
		"no time":         func(claims map[string]any) { delete(claims, "auth_time") },
		"too old":         func(claims map[string]any) { claims["exp"] = time.Now().Add(-time.Hour).Unix() },
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t)
			s.Identity.Change = change
			b := open(t, s, fake.Alex)
			if got := b.visit("/auth/login"); got.Path != "/sign-in" || got.Query().Get("problem") != "denied" {
				t.Errorf("the sign-in ended at %s", got)
			}
			if _, err := b.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: stop("photos", "photos-web")})); connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Errorf("PlanChange() = %v", err)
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
	if _, err := b.api.GetOverview(t.Context(), connect.NewRequest(&nodekeepv1.GetOverviewRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("GetOverview() = %v, want it denied", err)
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

// TestSessionEndsWithoutUse checks that a page that nobody looks at keeps no session alive.
func TestSessionEndsWithoutUse(t *testing.T) {
	s, b := admin(t)
	target, _ := url.Parse(s.URL)
	id := ""
	for _, cookie := range b.client.Jar.Cookies(target) {
		if session, err := s.Store.Session(t.Context(), fmt.Sprintf("%x", sha256.Sum256([]byte(cookie.Value)))); err == nil {
			id = session.ID
		}
	}
	soon := time.Now().Add(10 * time.Minute).Truncate(time.Second)
	if err := s.Store.TouchSession(t.Context(), id, soon); err != nil {
		t.Fatal(err)
	}
	for _, unattended := range []bool{true, false} {
		request := connect.NewRequest(&nodekeepv1.GetNodeRequest{})
		if unattended {
			request.Header().Set(agentclient.UnattendedHeader, "1")
		}
		if _, err := b.api.GetNode(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		session, err := s.Store.Session(t.Context(), id)
		if err != nil || session.IdleAt.Equal(soon) != unattended {
			t.Errorf("unattended %t: the session ends at %v, %v", unattended, session.IdleAt, err)
		}
	}
}

func TestOtherSitesCannotSendRequests(t *testing.T) {
	s := start(t)
	// The address of an app is below that of Nodekeep, so a browser sends the cookie of Nodekeep
	// along with a request from the page of the app.
	for origin, site := range map[string]string{"https://attacker.example": "cross-site", "https://photos.home.example.dev": "same-site"} {
		for _, path := range []string{"/auth/logout", "/api" + nodekeepv1connect.NodekeepServiceApplyPlanProcedure} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+path, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", origin)
			req.Header.Set("Sec-Fetch-Site", site)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s from %s: status = %d, want 403", path, origin, resp.StatusCode)
			}
		}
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
	b.begin(b.plan(stop("photos", "photos-web")))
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
		if _, err := b.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change})); !isRefusal(err) {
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

	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Paused = true })
	if run, lines := b.apply(begin); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || s.Engine.Find("photos-web").Paused {
		t.Errorf("start of a paused container = %v, log %v", run, lines)
	}
}
