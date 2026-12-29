package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// accepted decodes the run that an operation has started.
func (f *fixture) accepted(rec *httptest.ResponseRecorder) runs.Run {
	f.t.Helper()
	var run runs.Run
	if rec.Code != http.StatusAccepted {
		f.t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
		f.t.Fatal(err)
	}
	return run
}

// actions returns the latest audit events, oldest first.
func (f *fixture) actions(count int) []string {
	f.t.Helper()
	if _, err := f.api.Store.VerifyAudit(f.t.Context()); err != nil {
		f.t.Error(err)
	}
	events, err := f.api.Store.AuditEvents(f.t.Context(), count)
	if err != nil {
		f.t.Fatal(err)
	}
	var actions []string
	for _, event := range slices.Backward(events) {
		actions = append(actions, event.Action+" "+event.Target+" "+event.Outcome)
	}
	return actions
}

// TestReviewAndApply follows the way of an administrator from a drifted stack to
// one that is in sync.
func TestReviewAndApply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, true)
		cookie := f.signIn(rbac.Admin)
		ctx, cancel := context.WithCancel(t.Context())
		stream, streamed := httptest.NewRecorder(), make(chan struct{})
		go func() {
			defer close(streamed)
			_ = f.api.Events.Serve(stream, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil), sse.Stream{Admin: true, Valid: func() bool { return true }})
		}()

		var diff telemetry.StackDiff
		f.decode(f.do(http.MethodGet, "/api/v1/admin/stacks/docs/diff", "", cookie), &diff)
		if *diff.Stack.Drift != telemetry.DriftDrifted || len(diff.Services) != 1 {
			t.Fatalf("diff = %+v", diff)
		}
		body := `{"commit_sha":"` + diff.CommitSHA + `"}`
		run := f.accepted(f.do(http.MethodPost, "/api/v1/admin/stacks/docs/apply", body, cookie))
		if run.Status != runs.StatusRunning || run.Kind != runs.KindStackApply || run.Target != "docs" || run.CommitSHA != diff.CommitSHA {
			t.Errorf("started run = %+v", run)
		}
		if rec := f.do(http.MethodPost, "/api/v1/admin/stacks/docs/apply", body, cookie); rec.Code != http.StatusConflict {
			t.Errorf("second apply = %d, want 409", rec.Code)
		}
		time.Sleep(time.Minute)

		f.decode(f.do(http.MethodGet, "/api/v1/admin/runs/"+run.ID, "", cookie), &run)
		if run.Status != runs.StatusSucceeded || run.FinishedAt == nil {
			t.Errorf("finished run = %+v", run)
		}
		var log struct {
			RunID string `json:"run_id"`
			Lines []runs.LogLine
		}
		f.decode(f.do(http.MethodGet, "/api/v1/admin/runs/"+run.ID+"/logs", "", cookie), &log)
		all := len(log.Lines)
		f.decode(f.do(http.MethodGet, "/api/v1/admin/runs/"+run.ID+"/logs?after=2", "", cookie), &log)
		if log.RunID != run.ID || all < 3 || len(log.Lines) != all-2 || log.Lines[0].Sequence != 3 {
			t.Errorf("the log has %d lines, and %d after the second", all, len(log.Lines))
		}
		var git telemetry.GitStatus
		f.decode(f.do(http.MethodGet, "/api/v1/admin/git", "", cookie), &git)
		if git.DriftCount == nil || *git.DriftCount != 0 {
			t.Errorf("git status after the apply = %+v", git)
		}
		if got, want := f.actions(2), []string{"stack.apply docs success", "run.finish docs success"}; !slices.Equal(got, want) {
			t.Errorf("audit events = %q, want %q", got, want)
		}
		cancel()
		<-streamed
		if events := stream.Body.String(); strings.Count(events, "event: run.updated") < 3 || !strings.Contains(events, `"status":"succeeded"`) {
			t.Errorf("event stream = %s", events)
		}
	})
}

func TestSyncAndRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, true)
		cookie := f.signIn(rbac.Admin)
		var result struct {
			RunID string `json:"run_id"`
			Git   telemetry.GitStatus
		}
		f.decode(f.do(http.MethodPost, "/api/v1/admin/git/sync", "", cookie), &result)
		if result.RunID == "" || result.Git.SyncState != telemetry.SyncSynced || result.Git.SyncedAt == nil || time.Since(*result.Git.SyncedAt) > time.Minute {
			t.Errorf("sync = %+v", result)
		}

		var list telemetry.ContainerList
		f.decode(f.do(http.MethodGet, "/api/v1/admin/containers", "", cookie), &list)
		container := list.Containers[0]
		run := f.accepted(f.do(http.MethodPost, "/api/v1/admin/containers/"+container.ID+"/restart", "", cookie))
		if run.Target != container.Name {
			t.Errorf("run = %+v, want the target %s", run, container.Name)
		}
		time.Sleep(time.Minute)
		want := []string{"git.sync git success", "run.finish git success", "container.restart " + container.Name + " success", "run.finish " + container.Name + " success"}
		if got := f.actions(4); !slices.Equal(got, want) {
			t.Errorf("audit events = %q, want %q", got, want)
		}
	})
}

func TestRunFilters(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.signIn(rbac.Admin)
	var all, some struct{ Runs []runs.Run }
	f.decode(f.do(http.MethodGet, "/api/v1/admin/runs", "", cookie), &all)
	f.decode(f.do(http.MethodGet, "/api/v1/admin/runs?kind=git.sync&status=failed", "", cookie), &some)
	if len(some.Runs) != 1 || some.Runs[0].Kind != runs.KindGitSync || some.Runs[0].Status != runs.StatusFailed || len(all.Runs) <= 1 {
		t.Errorf("%d of %d runs match: %+v", len(some.Runs), len(all.Runs), some.Runs)
	}
}

func TestInvalidOperations(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.signIn(rbac.Admin)
	before := f.actions(100)
	for _, tt := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/api/v1/admin/stacks/Docs/diff", "", 400},
		{http.MethodGet, "/api/v1/admin/stacks/..%2Fdocs/diff", "", 400},
		{http.MethodGet, "/api/v1/admin/stacks/unknown/diff", "", 404},
		{http.MethodPost, "/api/v1/admin/stacks/--file/apply", "", 400},
		{http.MethodPost, "/api/v1/admin/stacks/unknown/apply", "", 404},
		{http.MethodPost, "/api/v1/admin/stacks/docs/apply", `{"commit_sha":"c4e8a17"}`, 400},
		{http.MethodPost, "/api/v1/admin/stacks/docs/apply", `{"force":true}`, 400},
		{http.MethodPost, "/api/v1/admin/stacks/docs/apply", `[`, 400},
		{http.MethodPost, "/api/v1/admin/containers/docs-web/restart", "", 400},
		{http.MethodPost, "/api/v1/admin/containers/ffffffffffff/restart", "", 404},
		{http.MethodGet, "/api/v1/admin/runs?status=done", "", 400},
		{http.MethodGet, "/api/v1/admin/runs/0", "", 400},
		{http.MethodGet, "/api/v1/admin/runs/x/logs", "", 400},
		{http.MethodGet, "/api/v1/admin/runs/999", "", 404},
		{http.MethodGet, "/api/v1/admin/runs/999/logs", "", 404},
		{http.MethodGet, "/api/v1/admin/runs/1/logs?after=-1", "", 400},
	} {
		if rec := f.do(tt.method, tt.path, tt.body, cookie); rec.Code != tt.want {
			t.Errorf("%s %s %s = %d, want %d: %s", tt.method, tt.path, tt.body, rec.Code, tt.want, rec.Body)
		}
	}
	// None of these is worth a run or an audit event.
	if after := f.actions(100); !slices.Equal(before, after) {
		t.Errorf("audit events = %q, want %q", after, before)
	}

	// The reviewed commit is not the current one. This attempt is recorded.
	body := `{"commit_sha":"` + strings.Repeat("a", 40) + `"}`
	if rec := f.do(http.MethodPost, "/api/v1/admin/stacks/docs/apply", body, cookie); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Review the changes again") {
		t.Errorf("apply of another commit = %d %s, want 409", rec.Code, rec.Body)
	}
	if got, want := f.actions(2), []string{"stack.apply docs success", "run.finish docs failure"}; !slices.Equal(got, want) {
		t.Errorf("audit events = %q, want %q", got, want)
	}
}

func TestOperationsRejectOtherOrigins(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.signIn(rbac.Admin)
	before := f.actions(100)
	for _, route := range f.api.routes() {
		if route.method == http.MethodGet || route.role != rbac.Admin {
			continue
		}
		if rec := f.do(route.method, route.path, "", cookie, "Sec-Fetch-Site", "cross-site"); rec.Code != http.StatusForbidden {
			t.Errorf("%s from another site = %d, want 403", route.path, rec.Code)
		}
	}
	if after := f.actions(100); !slices.Equal(before, after) {
		t.Errorf("audit events = %q, want %q", after, before)
	}
}

// TestDenialFloodKeepsChain sends real requests, whose events must stay in the
// chain. The store has the tests of the limit itself.
func TestDenialFloodKeepsChain(t *testing.T) {
	const recorded = 10 // of each kind, for each user and minute
	f := newFixture(t, false)
	cookie := f.signIn(rbac.Member)
	before := len(f.actions(200))
	for i := range 5 * recorded {
		// The limit does not depend on what the user asks for.
		path := "/api/v1/admin/containers/" + strings.Repeat("ab", 6+i) + "/logs"
		if rec := f.do(http.MethodGet, path, "", cookie); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	}
	if got := len(f.actions(200)) - before; got != recorded {
		t.Errorf("%d denials were recorded, want %d", got, recorded)
	}
	if _, err := f.api.Store.VerifyAudit(t.Context()); err != nil {
		t.Error(err)
	}
}

// TestDenialRecordsRoute checks that the audit log names what was denied the
// way the server does, and not the way the user has written it.
func TestDenialRecordsRoute(t *testing.T) {
	f := newFixture(t, false)
	cookie := f.signIn(rbac.Member)
	for path, want := range map[string]string{
		"/api/v1/admin/host":                              "/api/v1/admin/host",
		"/api/v1/admin/stacks/%1b%5b2J%E2%80%AEdocs/diff": "/api/v1/admin/stacks/{name}/diff",
		"/api/v1/admin/runs/1%0a2/logs?tail=3":            "/api/v1/admin/runs/{id}/logs",
	} {
		if rec := f.do(http.MethodGet, path, "", cookie); rec.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 403", path, rec.Code)
		}
		events, err := f.api.Store.AuditEvents(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if event := events[0]; event.Action != "access.denied" || event.Target != want || event.Outcome != store.OutcomeDenied || event.Detail != "requires the admin role" {
			t.Errorf("%s was recorded as %+v, want the target %s", path, event.AuditRecord, want)
		}
	}
}

// TestSignOutFloodIsLimited checks that a user who signs in and out again and
// again adds few events to the audit log, from which nothing is ever deleted.
func TestSignOutFloodIsLimited(t *testing.T) {
	const recorded = 10
	f := newFixture(t, false)
	before := len(f.actions(200))
	for range 15 * recorded {
		if rec := f.do(http.MethodPost, "/api/v1/auth/logout", "", f.signIn(rbac.Member)); rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
	}
	// Another user is not affected.
	if rec := f.do(http.MethodPost, "/api/v1/auth/logout", "", f.signIn(rbac.Admin)); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	after := f.actions(200)
	if got := len(after) - before; got != recorded+1 {
		t.Errorf("%d events were recorded, want %d", got, recorded+1)
	}
	if _, err := f.api.Store.VerifyAudit(t.Context()); err != nil {
		t.Error(err)
	}
}
