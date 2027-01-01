package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
)

// TestSubjectsOf checks that the page of a thing finds the runs about it.
func TestSubjectsOf(t *testing.T) {
	for name, test := range map[string]struct {
		change *nodekeepv1.Change
		locks  []string
		want   string
	}{
		"only locks": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_MoveData{MoveData: &nodekeepv1.MoveData{}}},
			[]string{workloadLock("photos"), volumeLock("photos_data"), dataLock("/srv/films"), diskLock("archive"), backupLock, "service/ssh", "secret/apps/photos", networkLock},
			"WORKLOAD photos, VOLUME photos_data, DISK archive, SERVICE ssh, SECRETS apps/photos",
		},
		"the node": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_FixHardening{FixHardening: &nodekeepv1.FixHardening{RuleIds: []string{"umask", "ssh"}}}},
			[]string{hardeningLock, packagesLock}, "HARDENING_RULE umask, HARDENING_RULE ssh, NODE",
		},
		"Nodekeep itself": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_UpdateNodekeep{UpdateNodekeep: &nodekeepv1.UpdateNodekeep{}}},
			[]string{workloadLock("traefik")}, "WORKLOAD nodekeep, WORKLOAD traefik",
		},
		"another address": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_SetRoute{SetRoute: &nodekeepv1.SetRoute{Host: "photos.home.example.dev", Route: &nodekeepv1.Route{Host: "pictures.home.example.dev"}}}},
			[]string{networkLock}, "ROUTE photos.home.example.dev, ROUTE pictures.home.example.dev",
		},
		"a service of the node": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_ControlService{ControlService: &nodekeepv1.ControlService{Name: "ssh"}}},
			[]string{nodeLock, "service/ssh"}, "SERVICE ssh, NODE, SERVICE ssh",
		},
		"a new rule": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_SaveFirewallRule{SaveFirewallRule: &nodekeepv1.SaveFirewallRule{Rule: &nodekeepv1.FirewallRule{}}}},
			[]string{networkLock}, "",
		},
		"a rule that the plan has named": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_SaveFirewallRule{SaveFirewallRule: &nodekeepv1.SaveFirewallRule{Rule: &nodekeepv1.FirewallRule{}}}},
			[]string{networkLock}, "FIREWALL_RULE new",
		},
		"some backups": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_BackUp{BackUp: &nodekeepv1.BackUp{Items: []string{"@node", "photos"}}}},
			[]string{backupLock}, "NODE, WORKLOAD photos",
		},
		"a playbook": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_UpdatePlaybook{UpdatePlaybook: &nodekeepv1.UpdatePlaybook{Name: "release"}}}, nil, "PLAYBOOK release",
		},
		"a terminal of the node": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_OpenTerminal{OpenTerminal: &nodekeepv1.OpenTerminal{Node: true}}}, nil, "NODE",
		},
		"a terminal of a container": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_OpenTerminal{OpenTerminal: &nodekeepv1.OpenTerminal{Container: "photos-web"}}}, nil, "CONTAINER photos-web",
		},
	} {
		var got []string
		plan := &change.Plan{Locks: test.locks}
		if name == "a rule that the plan has named" {
			plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveFirewallRule{RemoveFirewallRule: &nodekeepv1.RemoveFirewallRule{Id: "new"}}}
		}
		for _, subject := range subjectsToProto(subjectsOf(test.change, plan)) {
			got = append(got, strings.TrimSpace(strings.TrimPrefix(subject.GetKind().String(), "SUBJECT_KIND_")+" "+subject.GetName()))
		}
		if strings.Join(got, ", ") != test.want {
			t.Errorf("%s: subjects = %q, want %s", name, got, test.want)
		}
	}
}

// TestActivityOfAnOpenPage has a page that is open for long, and hears of what it has seen also once
// nobody else would: runs of a playbook, old ones, and an end that could not be stored.
func TestActivityOfAnOpenPage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodekeep.db")
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	engine, err := change.NewEngine(t.Context(), db, &events.Bus{}, "first")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close(context.Background())
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()

	alex := store.User{Subject: "alex", Name: "Alex"}
	until, problem := make(chan struct{}), error(nil)
	restart := func(name string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Container: name}}}
	}
	engine.Handle("restart", func(_ context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		name, err := c.GetRestart().GetContainer(), problem
		return &change.Plan{Title: name, Undo: restart("undo"), Steps: []change.Step{{Title: "Do", Do: func(context.Context, *change.Run) error {
			if name == "parent" || name == "child" {
				<-until
			}
			return err
		}}}}, nil
	})
	begin := func(c *nodekeepv1.Change, parent *change.Run) string {
		t.Helper()
		plan, err := engine.Plan(t.Context(), alex, c)
		if err != nil {
			t.Fatal(err)
		}
		run, err := engine.Apply(t.Context(), alex, plan.GetId(), parent)
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	ends := func(id string) string {
		t.Helper()
		if _, err := engine.Wait(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// news returns what the page hears, by the ID of the run.
	news := func(page *activity) map[string]*nodekeepv1.Run {
		t.Helper()
		runs, err := page.next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		byID := map[string]*nodekeepv1.Run{}
		for _, run := range runs {
			byID[run.GetId()] = run
		}
		return byID
	}
	open := func() *activity { return &activity{service: &service{Options: Options{Store: db, Changes: engine}}} }

	page := open()
	parent := begin(restart("parent"), nil)
	child := begin(restart("child"), engine.Running(parent))
	if got := news(page)[child]; got.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_RUNNING {
		t.Fatalf("child = %v", got)
	}
	if _, err := raw.ExecContext(t.Context(), "CREATE TRIGGER full BEFORE UPDATE OF status ON runs WHEN NEW.status <> 'running' BEGIN SELECT RAISE(ABORT, 'disk full'); END"); err != nil {
		t.Fatal(err)
	}
	close(until)
	ends(child)
	ends(parent)
	if got := news(page); got[child].GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || got[parent].GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("runs = %v", got)
	}
	if got := news(open()); got[parent] == nil || got[child] != nil {
		t.Errorf("another page has %v", got)
	}
	if _, err := raw.ExecContext(t.Context(), "DROP TRIGGER full"); err != nil {
		t.Fatal(err)
	}

	old := ends(begin(restart("old"), nil))
	problem = errors.New("no answer")
	failed := ends(begin(restart("failed"), nil))
	problem = nil
	if got := news(page); !got[old].GetCanUndo() || !got[failed].GetCanRetry() {
		t.Fatalf("runs = %v", got)
	}
	for i := range 20 {
		ends(begin(restart(fmt.Sprint(i)), nil))
	}
	if got := news(page); len(got) != 20 || got[old] != nil || got[failed] != nil {
		t.Errorf("runs = %v", got)
	}
	undo := ends(begin(&nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: old}}}, nil))
	if got := news(page); got[old].GetUndoneByRunId() != undo || got[old].GetCanUndo() || got[undo] == nil {
		t.Errorf("runs = %v", got)
	}
	plan, err := engine.PlanAgain(t.Context(), alex, failed)
	if err != nil {
		t.Fatal(err)
	}
	again, err := engine.Apply(t.Context(), alex, plan.GetId(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ends(again.ID)
	if got := news(page); got[failed] == nil || got[failed].GetCanRetry() || got[failed].GetTitle() != "failed" {
		t.Errorf("runs = %v", got)
	}
	if got := news(page); len(got) > 0 {
		t.Errorf("the page hears twice of %v", got)
	}
	if got := news(open()); got[old] != nil || got[failed] != nil {
		t.Errorf("another page has %v", got)
	}

	// It has slept for so long that nobody knows any more what has become of a run.
	page.known["lost"] = &nodekeepv1.Run{Id: "lost", Status: nodekeepv1.RunStatus_RUN_STATUS_RUNNING}
	if runs, err := page.next(t.Context()); !errors.Is(err, errBehind) {
		t.Errorf("next() = %v, %v", runs, err)
	}
}

// TestStreamEndsOnceNothingIsHeld checks that a page which follows a run hears of its end only once
// the run keeps nobody from the same thing any more, so that a change that waits for it can begin.
func TestStreamEndsOnceNothingIsHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodekeep.db")
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	engine, err := change.NewEngine(t.Context(), db, &events.Bus{}, "first")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close(context.Background())
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	// It takes a while to record the end of the run.
	for _, statement := range []string{
		"CREATE VIEW slow AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000000) SELECT i FROM n",
		"CREATE TRIGGER slow_end BEFORE INSERT ON audit_events WHEN NEW.action = '" + store.ActionRunEnd + "' BEGIN SELECT count(*) FROM slow; END",
	} {
		if _, err := raw.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	engine.Handle("restart", func(context.Context, store.User, *nodekeepv1.Change) (*change.Plan, error) {
		return &change.Plan{Title: "Restart", ReadOnly: true, Steps: []change.Step{{Title: "Do", Do: func(context.Context, *change.Run) error { return nil }}}}, nil
	})
	_, handler := nodekeepv1connect.NewNodekeepServiceHandler(&service{Options: Options{Store: db, Changes: engine}})
	server := httptest.NewServer(handler)
	defer server.Close()

	run, err := engine.Perform(t.Context(), "alex", &nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{}}})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := nodekeepv1connect.NewNodekeepServiceClient(server.Client(), server.URL).StreamRun(t.Context(), connect.NewRequest(&nodekeepv1.StreamRunRequest{RunId: run.ID}))
	if err != nil {
		t.Fatal(err)
	}
	ended := false
	for stream.Receive() {
		if stream.Msg().GetRun().GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_RUNNING {
			continue
		}
		ended = true
		if engine.Running(run.ID) != nil {
			t.Error("the page hears of the end while the run still holds something")
		}
	}
	if err := stream.Err(); err != nil || !ended {
		t.Errorf("StreamRun() ends with %v, and the run has ended: %t", err, ended)
	}
}
