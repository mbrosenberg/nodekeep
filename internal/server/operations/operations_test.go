package operations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// fakeAgent performs runs whose progress a test controls.
type fakeAgent struct {
	mu       sync.Mutex
	refusal  error // returned instead of starting a run
	failure  error // returned when a run is polled
	run      runs.Run
	lines    []runs.LogLine
	started  int
	observed func() // called before a run is started
	// upgrade is the record of the upgrade that the run agent-1 has begun, if any.
	upgrade *runs.Run
}

func (a *fakeAgent) start(kind string) (runs.Run, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observed != nil {
		a.observed()
	}
	if a.refusal != nil {
		return runs.Run{}, a.refusal
	}
	a.started++
	a.run = runs.Run{ID: "agent-1", Kind: kind, Status: runs.StatusRunning}
	return a.run, nil
}

func (a *fakeAgent) StartSync(context.Context, string) (runs.Run, error) {
	return a.start(runs.KindGitSync)
}

func (a *fakeAgent) StartApply(context.Context, string, string, string) (runs.Run, error) {
	return a.start(runs.KindStackApply)
}

func (a *fakeAgent) StartRestart(context.Context, string, string) (runs.Run, error) {
	return a.start(runs.KindContainerRestart)
}

func (a *fakeAgent) StartScan(context.Context, telemetry.ScanFilter, string) (runs.Run, error) {
	return a.start(runs.KindSecurityScan)
}

func (a *fakeAgent) StartImageUpdate(context.Context, string, string, string, string, string) (runs.Run, error) {
	return a.start(runs.KindImageUpdate)
}

func (a *fakeAgent) StartFirewallApply(context.Context, string, string) (runs.Run, error) {
	return a.start(runs.KindFirewallApply)
}

func (a *fakeAgent) StartSelfUpgrade(context.Context, string, string) (runs.Run, error) {
	return a.start(runs.KindSelfUpgrade)
}

func (a *fakeAgent) Upgrade(_ context.Context, id string) (runs.Run, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failure != nil && !errors.Is(a.failure, runs.ErrNotFound) {
		return runs.Run{}, a.failure
	}
	if a.upgrade == nil || id != "agent-1" {
		return runs.Run{}, runs.ErrNotFound
	}
	return *a.upgrade, nil
}

// record sets what the agent remembers of the upgrade.
func (a *fakeAgent) record(status, summary string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.upgrade = &runs.Run{ID: "agent-1", Status: status, Summary: summary}
}

// fail makes the agent answer every question about a run with an error.
func (a *fakeAgent) fail(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failure = err
}

func (a *fakeAgent) StartBackup(context.Context, string) (runs.Run, error) {
	return a.start(runs.KindBackup)
}

func (a *fakeAgent) StartRestoreTest(context.Context, string) (runs.Run, error) {
	return a.start(runs.KindRestoreTest)
}

func (a *fakeAgent) StartUpdate(context.Context, string) (runs.Run, error) {
	return a.start(runs.KindHostUpdates)
}

func (a *fakeAgent) StartBaselineCheck(context.Context, string) (runs.Run, error) {
	return a.start(runs.KindBaselineCheck)
}

func (a *fakeAgent) StartBaselineApply(context.Context, string) (runs.Run, error) {
	return a.start(runs.KindBaselineApply)
}

func (a *fakeAgent) Run(_ context.Context, id string) (runs.Run, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failure != nil {
		return runs.Run{}, a.failure
	}
	if id != a.run.ID {
		return runs.Run{}, runs.ErrNotFound
	}
	return a.run, nil
}

func (a *fakeAgent) RunLogs(_ context.Context, _ string, after int) ([]runs.LogLine, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.lines[min(after, len(a.lines)):]), nil
}

func (a *fakeAgent) log(message string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lines = append(a.lines, runs.LogLine{Sequence: len(a.lines) + 1, Timestamp: time.Now(), Level: runs.LevelInfo, Message: message})
}

func (a *fakeAgent) finish(status, summary, commit string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.run.Status, a.run.Summary, a.run.CommitSHA = status, summary, commit
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "nodekeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// audited returns the audit events as short texts, oldest first, and checks the
// chain.
func audited(t *testing.T, db *store.Store) []string {
	t.Helper()
	if _, err := db.VerifyAudit(t.Context()); err != nil {
		t.Error(err)
	}
	events, err := db.AuditEvents(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, event := range slices.Backward(events) {
		texts = append(texts, strings.Join([]string{event.Actor, event.Action, event.Target, event.Outcome, event.Detail}, " | "))
	}
	return texts
}

func expectAudit(t *testing.T, db *store.Store, want ...string) {
	t.Helper()
	if got := audited(t, db); !slices.Equal(got, want) {
		t.Errorf("audit log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

const (
	alex   = "alex@example.com"
	commit = "0123456789abcdef0123456789abcdef01234567"
)

func TestApplyIsRecorded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, agent, changes := openStore(t), &fakeAgent{}, 0
		// The audit log knows about an operation before the host does.
		agent.observed = func() {
			expectAudit(t, db, alex+" | stack.apply | docs | success | run 1 requested at commit 0123456789ab")
		}
		m := NewManager(db, agent, sse.NewBroker(), func(_ context.Context, run runs.Run) {
			if run.Status != runs.StatusSucceeded || run.AgentRunID != "agent-1" {
				t.Errorf("changed was called with %+v", run)
			}
			changes++
		})
		defer m.Close()

		run, done, err := m.Apply(t.Context(), "docs", commit, alex)
		if err != nil || run.ID != "1" || run.Status != runs.StatusRunning || run.Title != "Apply docs" || run.CommitSHA != commit {
			t.Fatalf("Apply() = %+v, %v", run, err)
		}
		if _, _, err := m.Apply(t.Context(), "docs", commit, alex); !errors.As(err, new(*telemetry.ConflictError)) {
			t.Errorf("second Apply() = %v, want a conflict", err)
		}

		agent.log("pulling")
		time.Sleep(2 * fastInterval)
		if lines, err := db.Runs.Logs(t.Context(), run.ID, 0); err != nil || len(lines) != 1 {
			t.Errorf("log of a run in progress = %+v, %v", lines, err)
		}
		agent.log("started")
		agent.finish(runs.StatusSucceeded, "In sync", commit)
		<-done

		run, err = db.Runs.Get(t.Context(), run.ID)
		if err != nil || run.Status != runs.StatusSucceeded || run.Summary != "In sync" || run.FinishedAt == nil {
			t.Errorf("finished run = %+v, %v", run, err)
		}
		if lines, err := db.Runs.Logs(t.Context(), run.ID, 0); err != nil || len(lines) != 2 || lines[1].Message != "started" {
			t.Errorf("complete log = %+v, %v", lines, err)
		}
		expectAudit(t, db,
			alex+" | stack.apply | docs | success | run 1 requested at commit 0123456789ab",
			alex+" | run.finish | docs | success | run 1 succeeded: In sync")
		if changes != 1 {
			t.Errorf("changed was called %d times, want once", changes)
		}

		agent.observed = nil
		if _, _, err := m.Apply(t.Context(), "docs", commit, alex); err != nil {
			t.Errorf("Apply() after the first has ended = %v", err)
		}
	})
}

func TestMaintenanceIsRecorded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, agent := openStore(t), &fakeAgent{}
		m := NewManager(db, agent, sse.NewBroker(), nil)
		defer m.Close()
		var want []string
		for i, tt := range []struct {
			start        func(context.Context, string) (runs.Run, <-chan struct{}, error)
			kind, target string
		}{
			{func(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
				return m.Scan(ctx, telemetry.ScanFilter{}, actor)
			}, runs.KindSecurityScan, "images"},
			{func(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
				return m.ApplyFirewall(ctx, "", actor)
			}, runs.KindFirewallApply, "host"},
			{func(ctx context.Context, actor string) (runs.Run, <-chan struct{}, error) {
				return m.SelfUpgrade(ctx, "v1.3.0", actor)
			}, runs.KindSelfUpgrade, "host"},
			{m.Backup, runs.KindBackup, "backups"},
			{m.RestoreTest, runs.KindRestoreTest, "backups"},
			{m.Update, runs.KindHostUpdates, "host"},
			{m.CheckBaseline, runs.KindBaselineCheck, "host"},
			{m.ApplyBaseline, runs.KindBaselineApply, "host"},
		} {
			run, done, err := tt.start(t.Context(), alex)
			if err != nil || run.Kind != tt.kind || run.Target != tt.target || run.Title == "" || agent.run.Kind != tt.kind {
				t.Fatalf("started run = %+v, %v; want %s", run, err, tt.kind)
			}
			if _, _, err := tt.start(t.Context(), alex); !errors.As(err, new(*telemetry.ConflictError)) {
				t.Errorf("second %s = %v, want a conflict", tt.kind, err)
			}
			agent.finish(runs.StatusSucceeded, "Done", "")
			<-done
			want = append(want,
				fmt.Sprintf("%s | %s | %s | success | run %d requested", alex, tt.kind, tt.target, i+1),
				fmt.Sprintf("%s | run.finish | %s | success | run %d succeeded: Done", alex, tt.target, i+1))
		}
		expectAudit(t, db, want...)
	})
}

func TestScopeOfScanIsInTitle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, agent := openStore(t), &fakeAgent{}
		m := NewManager(db, agent, sse.NewBroker(), nil)
		defer m.Close()
		for title, filter := range map[string]telemetry.ScanFilter{
			"Scan images for vulnerabilities":    {},
			"Scan the image demo/photos:2.4.1":   {Image: "demo/photos:2.4.1"},
			"Scan the image of photos-web":       {Container: "photos-web"},
			"Scan the images of photos":          {Stack: "photos"},
			"Scan the image demo/notes:0.108.26": {Image: "demo/notes:0.108.26", Stack: "notes"},
		} {
			run, done, err := m.Scan(t.Context(), filter, alex)
			if err != nil || run.Title != title || run.Target != runs.TargetImages {
				t.Errorf("Scan(%+v) = %+v, %v; want the title %q", filter, run, err, title)
			}
			agent.finish(runs.StatusSucceeded, "Done", "")
			<-done
		}
	})
}

func TestImageUpdateIsRecorded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, agent := openStore(t), &fakeAgent{}
		m := NewManager(db, agent, sse.NewBroker(), nil)
		defer m.Close()
		run, done, err := m.UpdateImage(t.Context(), "photos", "web", "2.5.0", commit, alex)
		if err != nil || run.Kind != runs.KindImageUpdate || run.Title != "Update web of photos to 2.5.0" || run.Target != "photos" || run.CommitSHA != commit {
			t.Fatalf("UpdateImage() = %+v, %v", run, err)
		}
		if _, _, err := m.UpdateImage(t.Context(), "photos", "worker", "2.5.0", commit, alex); !errors.As(err, new(*telemetry.ConflictError)) {
			t.Errorf("second UpdateImage() of the stack = %v, want a conflict", err)
		}
		next := strings.Repeat("b", 40)
		agent.finish(runs.StatusSucceeded, "Updated", next)
		<-done
		if run, err = db.Runs.Get(t.Context(), run.ID); err != nil || run.Status != runs.StatusSucceeded || run.CommitSHA != next {
			t.Errorf("finished run = %+v, %v; want the commit of the change", run, err)
		}
		expectAudit(t, db,
			alex+" | image.update | photos | success | run 1 requested at commit 0123456789ab",
			alex+" | run.finish | photos | success | run 1 succeeded: Updated")

		agent.refusal = telemetry.ErrNoService
		if _, _, err := m.UpdateImage(t.Context(), "photos", "none", "2.5.0", commit, alex); !errors.Is(err, telemetry.ErrNoService) {
			t.Errorf("UpdateImage() of an unknown service = %v, want ErrNoService", err)
		}
		if run, err := db.Runs.Get(t.Context(), "2"); err != nil || run.Status != runs.StatusFailed || run.Summary != "The target does not exist" {
			t.Errorf("refused run = %+v, %v", run, err)
		}
	})
}

// TestSelfUpgradeOutlivesRestarts follows an upgrade, which restarts the agent
// and the server.
func TestSelfUpgradeOutlivesRestarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, agent := openStore(t), &fakeAgent{}
		first := NewManager(db, agent, sse.NewBroker(), nil)
		run, _, err := first.SelfUpgrade(t.Context(), "v1.3.0", alex)
		if err != nil || run.Title != "Upgrade Nodekeep to v1.3.0" {
			t.Fatalf("SelfUpgrade() = %+v, %v", run, err)
		}
		agent.log("Upgrading Nodekeep from v1.2.3 to v1.3.0")
		agent.record(runs.StatusRunning, "")
		time.Sleep(2 * fastInterval)

		// The agent stops, which ends its run, but not the upgrade.
		agent.finish(runs.StatusFailed, "The agent was stopped", "")
		time.Sleep(2 * fastInterval)
		if got, err := db.Runs.Get(t.Context(), run.ID); err != nil || got.Status != runs.StatusRunning {
			t.Fatalf("run while the agent stops = %+v, %v; want it in progress", got, err)
		}
		agent.fail(telemetry.ErrUnavailable)
		time.Sleep(5 * time.Second)
		// The server is restarted as well.
		first.Close()
		second := NewManager(db, agent, sse.NewBroker(), nil)
		defer second.Close()
		if err := second.Resume(t.Context()); err != nil {
			t.Fatal(err)
		}
		// The next agent does not know the run, and the upgrade is not over yet.
		agent.fail(runs.ErrNotFound)
		time.Sleep(5 * time.Second)
		if got, err := db.Runs.Get(t.Context(), run.ID); err != nil || got.Status != runs.StatusRunning {
			t.Fatalf("run after the restarts = %+v, %v; want it in progress", got, err)
		}

		agent.record(runs.StatusSucceeded, "Nodekeep v1.3.0 is running.")
		time.Sleep(2 * slowInterval)
		if got, err := db.Runs.Get(t.Context(), run.ID); err != nil || got.Status != runs.StatusSucceeded || got.Summary != "Nodekeep v1.3.0 is running." {
			t.Errorf("finished run = %+v, %v", got, err)
		}
		if lines, err := db.Runs.Logs(t.Context(), run.ID, 0); err != nil || len(lines) != 1 {
			t.Errorf("log = %+v, %v; want the line from before the restart", lines, err)
		}
		expectAudit(t, db,
			alex+" | self.upgrade | host | success | run 1 requested",
			alex+" | run.finish | host | success | run 1 succeeded: Nodekeep v1.3.0 is running.")
	})
}

func TestSelfUpgradeThatFails(t *testing.T) {
	for name, tt := range map[string]struct {
		prepare func(*fakeAgent)
		want    string
	}{
		"rolled back": {func(agent *fakeAgent) {
			agent.record(runs.StatusFailed, "The upgrade to v1.3.0 did not take effect.")
			agent.fail(runs.ErrNotFound)
		}, "The upgrade to v1.3.0 did not take effect."},
		// The run tells why no upgrade has begun.
		"never begun": {func(agent *fakeAgent) {
			agent.finish(runs.StatusFailed, "The upgrade script cannot be copied.", "")
		}, "The upgrade script cannot be copied."},
		"forgotten": {func(agent *fakeAgent) { agent.fail(runs.ErrNotFound) }, "The host agent was restarted during the run. The outcome is unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, agent := openStore(t), &fakeAgent{}
				m := NewManager(db, agent, sse.NewBroker(), nil)
				defer m.Close()
				run, done, err := m.SelfUpgrade(t.Context(), "v1.3.0", alex)
				if err != nil {
					t.Fatal(err)
				}
				tt.prepare(agent)
				<-done
				if run, err = db.Runs.Get(t.Context(), run.ID); err != nil || run.Status != runs.StatusFailed || run.Summary != tt.want {
					t.Errorf("run = %+v, %v; want %q", run, err, tt.want)
				}
			})
		})
	}
}

func TestFailedAndRefusedRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, agent := openStore(t), &fakeAgent{}
		m := NewManager(db, agent, sse.NewBroker(), nil)
		defer m.Close()

		_, done, err := m.Sync(t.Context(), alex)
		if err != nil {
			t.Fatal(err)
		}
		agent.finish(runs.StatusFailed, "no route to host", "")
		<-done

		agent.refusal = &telemetry.ConflictError{Reason: "Local changes."}
		if _, _, err := m.Restart(t.Context(), telemetry.Container{ID: "abc", Name: "docs-web"}, alex); !errors.Is(err, agent.refusal) {
			t.Errorf("Restart() = %v, want the reason of the agent", err)
		}
		if run, err := db.Runs.Get(t.Context(), "2"); err != nil || run.Status != runs.StatusFailed || run.Summary != "Local changes." {
			t.Errorf("refused run = %+v, %v", run, err)
		}
		expectAudit(t, db,
			alex+" | git.sync | git | success | run 1 requested",
			alex+" | run.finish | git | failure | run 1 failed: no route to host",
			alex+" | container.restart | docs-web | success | run 2 requested",
			alex+" | run.finish | docs-web | failure | run 2 failed: Local changes.")
	})
}

// TestNothingHappensWithoutRecord checks that the host stays untouched if the
// history cannot be written.
func TestNothingHappensWithoutRecord(t *testing.T) {
	db, agent := openStore(t), &fakeAgent{}
	m := NewManager(db, agent, sse.NewBroker(), nil)
	defer m.Close()
	_ = db.Close()
	if _, _, err := m.Sync(t.Context(), alex); err == nil || agent.started != 0 {
		t.Errorf("Sync() = %v, and the agent started %d runs; want an error and none", err, agent.started)
	}
}

func TestLostRuns(t *testing.T) {
	for name, tt := range map[string]struct {
		failure error
		want    string
		after   time.Duration
	}{
		"agent restarted":   {runs.ErrNotFound, "The host agent was restarted during the run. The outcome is unknown", time.Second},
		"agent unreachable": {telemetry.ErrUnavailable, "The host agent stopped responding. The outcome is unknown", lostAfter},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, agent := openStore(t), &fakeAgent{failure: tt.failure}
				m := NewManager(db, agent, sse.NewBroker(), nil)
				defer m.Close()
				start := time.Now()
				run, done, err := m.Sync(t.Context(), alex)
				if err != nil {
					t.Fatal(err)
				}
				<-done
				if run, err = db.Runs.Get(t.Context(), run.ID); err != nil || run.Status != runs.StatusFailed || run.Summary != tt.want {
					t.Errorf("run = %+v, %v; want %q", run, err, tt.want)
				}
				if took := time.Since(start); took > tt.after+2*time.Second || took < tt.after-time.Second {
					t.Errorf("gave up after %s, want about %s", took, tt.after)
				}
			})
		})
	}
}

// TestResume restarts the server during a run.
func TestResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, agent := openStore(t), &fakeAgent{}
		first := NewManager(db, agent, sse.NewBroker(), nil)
		run, _, err := first.Apply(t.Context(), "docs", commit, alex)
		if err != nil {
			t.Fatal(err)
		}
		agent.log("pulling")
		time.Sleep(2 * fastInterval)
		first.Close()
		// The server stopped before the agent answered.
		unconfirmed, err := db.Runs.Add(t.Context(), runs.Run{Kind: runs.KindGitSync, Target: "git", Actor: alex, Status: runs.StatusRunning, StartedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		agent.log("started")
		agent.finish(runs.StatusSucceeded, "In sync", commit)

		second := NewManager(db, agent, sse.NewBroker(), nil)
		defer second.Close()
		if err := second.Resume(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * fastInterval)
		if run, err = db.Runs.Get(t.Context(), run.ID); err != nil || run.Status != runs.StatusSucceeded {
			t.Errorf("resumed run = %+v, %v", run, err)
		}
		if lines, err := db.Runs.Logs(t.Context(), run.ID, 0); err != nil || len(lines) != 2 {
			t.Errorf("log of the resumed run = %+v, %v; want two lines", lines, err)
		}
		if unconfirmed, err = db.Runs.Get(t.Context(), unconfirmed.ID); err != nil || unconfirmed.Status != runs.StatusFailed {
			t.Errorf("unconfirmed run = %+v, %v; want a failure", unconfirmed, err)
		}
	})
}

// TestTargetIsFreeAfterFailure checks that a run that could not be recorded does
// not block the next one.
func TestTargetIsFreeAfterFailure(t *testing.T) {
	db := openStore(t)
	manager := NewManager(db, &fakeAgent{}, sse.NewBroker(), nil)
	defer manager.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, _, err := manager.Sync(t.Context(), "alex@example.com")
		var conflict *telemetry.ConflictError
		if err == nil || errors.As(err, &conflict) {
			t.Errorf("Sync() without a database = %v, want the error of the database", err)
		}
	}
}

// TestEndIsRecordedLater checks that a run does not stay in progress forever if
// the database fails at the moment it ends.
func TestEndIsRecordedLater(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodekeep.db")
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	exec := func(statement string) {
		t.Helper()
		if _, err := raw.ExecContext(t.Context(), "PRAGMA busy_timeout = 5000; "+statement); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER broken BEFORE UPDATE OF status ON runs BEGIN SELECT RAISE(ABORT, 'disk full'); END`)

	agent := &fakeAgent{}
	m := NewManager(db, agent, sse.NewBroker(), nil)
	defer m.Close()
	run, done, err := m.Sync(t.Context(), alex)
	if err != nil {
		t.Fatal(err)
	}
	agent.finish(runs.StatusSucceeded, "Updated", commit)
	select {
	case <-done:
		t.Error("the run was given up although its end is not recorded")
	case <-time.After(3 * fastInterval):
	}
	exec(`DROP TRIGGER broken`)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the end was not recorded")
	}
	if run, err = db.Runs.Get(t.Context(), run.ID); err != nil || run.Status != runs.StatusSucceeded || run.CommitSHA != commit {
		t.Errorf("run = %+v, %v", run, err)
	}
	expectAudit(t, db,
		alex+" | git.sync | git | success | run 1 requested",
		alex+" | run.finish | git | success | run 1 succeeded: Updated")
}

func TestUnknownStatusEndsRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, agent := openStore(t), &fakeAgent{}
		m := NewManager(db, agent, sse.NewBroker(), nil)
		defer m.Close()
		run, done, err := m.Sync(t.Context(), alex)
		if err != nil {
			t.Fatal(err)
		}
		agent.finish("unknown", "Skipped", "")
		<-done
		if run, err = db.Runs.Get(t.Context(), run.ID); err != nil || run.Status != runs.StatusFailed || run.Summary != "Skipped" {
			t.Errorf("run = %+v, %v", run, err)
		}
	})
}

// TestMissingAnswer checks that the history does not claim that nothing happened.
func TestMissingAnswer(t *testing.T) {
	db := openStore(t)
	agent := &fakeAgent{refusal: fmt.Errorf("%w: %w", telemetry.ErrUnavailable, context.DeadlineExceeded)}
	m := NewManager(db, agent, sse.NewBroker(), nil)
	defer m.Close()
	if _, _, err := m.Sync(t.Context(), alex); !errors.Is(err, telemetry.ErrUnavailable) {
		t.Errorf("Sync() = %v", err)
	}
	if run, err := db.Runs.Get(t.Context(), "1"); err != nil || !strings.Contains(run.Summary, "The outcome is unknown") {
		t.Errorf("run = %+v, %v", run, err)
	}
}

// TestStop checks that a shutdown does not wait for a run.
func TestStop(t *testing.T) {
	db := openStore(t)
	m := NewManager(db, &fakeAgent{}, sse.NewBroker(), nil)
	defer m.Close()
	run, done, err := m.Sync(t.Context(), alex)
	if err != nil {
		t.Fatal(err)
	}
	m.Stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run is still followed")
	}
	if run, err = db.Runs.Get(t.Context(), run.ID); err != nil || run.Status != runs.StatusRunning {
		t.Errorf("run = %+v, %v; want it in progress", run, err)
	}
}
