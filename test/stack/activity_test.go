package stack

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	inProgress = nodekeepv1.RunStatus_RUN_STATUS_RUNNING
	succeeded  = nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED
	hasFailed  = nodekeepv1.RunStatus_RUN_STATUS_FAILED
)

// activity is a page that shows the runs. It keeps the last state of each of them.
type activity struct {
	*browser
	stream *connect.ServerStreamForClient[nodekeepv1.WatchEventsResponse]
	runs   map[string]*nodekeepv1.Run
	// order has the IDs in the order in which they came, and messages how often each one came.
	order    []string
	messages map[string]int
}

// watchRuns opens the page, and reads what is there at once.
func (b *browser) watchRuns() *activity {
	b.Helper()
	ctx, cancel := context.WithTimeout(b.Context(), time.Minute)
	b.Cleanup(cancel)
	stream, err := b.api.WatchEvents(ctx, connect.NewRequest(&nodekeepv1.WatchEventsRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	a := &activity{browser: b, stream: stream, runs: map[string]*nodekeepv1.Run{}, messages: map[string]int{}}
	a.read()
	return a
}

func (a *activity) read() {
	a.Helper()
	if !a.stream.Receive() {
		a.Fatalf("WatchEvents() ends with %v, runs = %v", a.stream.Err(), a.runs)
	}
	for _, run := range a.stream.Msg().GetRuns() {
		id := run.GetId()
		if a.runs[id] == nil {
			a.order = append(a.order, id)
		}
		a.runs[id] = run
		a.messages[id]++
	}
}

// until reads until a run is as it should be.
func (a *activity) until(id string, is func(*nodekeepv1.Run) bool) *nodekeepv1.Run {
	a.Helper()
	for a.runs[id] == nil || !is(a.runs[id]) {
		a.read()
	}
	return a.runs[id]
}

func (a *activity) ends(id string) *nodekeepv1.Run {
	a.Helper()
	return a.until(id, func(run *nodekeepv1.Run) bool { return run.GetStatus() != inProgress })
}

// aboutOf returns what a run is about, such as "WORKLOAD photos".
func aboutOf(run *nodekeepv1.Run) (list []string) {
	for _, subject := range run.GetSubjects() {
		list = append(list, strings.TrimSpace(strings.TrimPrefix(subject.GetKind().String(), "SUBJECT_KIND_")+" "+subject.GetName()))
	}
	return list
}

// holds lets calls with a word wait until the test lets them go on.
func (s *Stack) holds(word string) (goOn func()) {
	gate := make(chan struct{})
	s.life.onEvent(func(event string) error {
		if strings.Contains(event+" ", word) {
			<-gate
		}
		return nil
	})
	return func() {
		s.life.onEvent(nil)
		close(gate)
	}
}

func restartPhotos() *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "photos"}}}
}

// TestActivity follows a run in a browser that has not started it, and in one that comes later.
func TestActivity(t *testing.T) {
	s, b := admin(t)
	tablet := open(t, s, fake.Alex)
	tablet.visit("/auth/login")
	page := tablet.watchRuns()
	if len(page.runs) > 0 {
		t.Fatalf("runs = %v", page.runs)
	}
	goOn := s.holds("/restart")
	id := b.begin(b.plan(restartPhotos()))
	run := page.until(id, func(run *nodekeepv1.Run) bool {
		return run.GetSteps()[0].GetStatus() == nodekeepv1.StepStatus_STEP_STATUS_RUNNING
	})
	if run.GetStatus() != inProgress || run.GetTitle() != "Restart Photos" || run.GetActor() != "Alex Example (user-alex)" || run.GetJob() != "" || run.GetChange() != "restart" || !run.GetCanCancel() || run.GetCanUndo() || run.GetStartTime() == nil {
		t.Errorf("run = %v", run)
	}
	if got := aboutOf(run); !slices.Equal(got, []string{"WORKLOAD photos", "CONTAINER photos-db", "CONTAINER photos-web"}) {
		t.Errorf("subjects = %q", got)
	}
	if first, last := run.GetSteps()[0], run.GetSteps()[len(run.GetSteps())-1]; first.GetStartTime() == nil || first.GetTook() != nil || last.GetStartTime() != nil {
		t.Errorf("steps = %v", run.GetSteps())
	}
	// Another page that opens now has it at once.
	late := tablet.watchRuns()
	if got := late.runs[id]; got.GetStatus() != inProgress || got.GetSteps()[0].GetStatus() != nodekeepv1.StepStatus_STEP_STATUS_RUNNING {
		t.Errorf("run = %v", got)
	}
	goOn()
	for _, page := range []*activity{page, late} {
		if run := page.ends(id); run.GetStatus() != succeeded || run.GetEndTime() == nil || run.GetSummary() == "" || run.GetCanCancel() || run.GetSteps()[0].GetTook() == nil {
			t.Errorf("run = %v", run)
		}
	}

	// What can be undone is offered until somebody has done it.
	stopped := b.must(stop("photos", "photos-web")).GetId()
	if !page.ends(stopped).GetCanUndo() {
		t.Error("the run cannot be undone")
	}
	b.undo(page.runs[stopped])
	undone := page.until(stopped, func(run *nodekeepv1.Run) bool { return run.GetUndoneByRunId() != "" })
	if undone.GetCanUndo() {
		t.Errorf("run = %v", undone)
	}
	undo := page.ends(undone.GetUndoneByRunId())
	if got := aboutOf(undo); undo.GetChange() != "undo_run" || !slices.Equal(got, []string{"WORKLOAD photos", "CONTAINER photos-web"}) {
		t.Errorf("run = %v, subjects = %q", undo, got)
	}

	// After a reload, the page has the same runs, and in the same order.
	again := tablet.watchRuns()
	if !slices.Equal(again.order, []string{id, stopped, undo.GetId()}) {
		t.Errorf("runs = %q", again.order)
	}
}

// TestActivityIsForAdministrators checks who sees the runs, and that nobody goes on to see them
// once the session has ended.
func TestActivityIsForAdministrators(t *testing.T) {
	s, b := admin(t)
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	stranger := open(t, s, fake.Sam)
	for name, other := range map[string]*browser{"a member": sam, "a stranger": stranger} {
		stream, err := other.api.WatchEvents(t.Context(), connect.NewRequest(&nodekeepv1.WatchEventsRequest{}))
		if err == nil && stream.Receive() {
			t.Errorf("%s sees %v", name, stream.Msg())
		}
	}

	tablet := open(t, s, fake.Alex)
	tablet.visit("/auth/login")
	page := tablet.watchRuns()
	target, _ := url.Parse(s.URL)
	for _, cookie := range tablet.client.Jar.Cookies(target) {
		id := fmt.Sprintf("%x", sha256.Sum256([]byte(cookie.Value)))
		if _, err := s.Store.Session(t.Context(), id); err == nil {
			if err := s.Store.TouchSession(t.Context(), id, time.Now().Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
		}
	}
	id := b.must(restartPhotos()).GetId()
	for page.stream.Receive() {
	}
	if connect.CodeOf(page.stream.Err()) != connect.CodeUnauthenticated || page.runs[id] != nil {
		t.Errorf("the stream ends with %v, runs = %v", page.stream.Err(), page.runs)
	}
}

// TestActivityOfAFailure tries a change again that has failed for a reason that has nothing to do
// with containers.
func TestActivityOfAFailure(t *testing.T) {
	s, b := admin(t)
	page := b.watchRuns()
	s.life.onEvent(func(event string) error {
		if strings.Contains(event, "/restart") {
			return fmt.Errorf("no answer")
		}
		return nil
	})
	id := b.begin(b.plan(restartPhotos()))
	if run := page.ends(id); run.GetStatus() != hasFailed || !run.GetCanRetry() || run.GetCanUndo() || run.GetCanCancel() {
		t.Fatalf("run = %v", run)
	}
	s.life.onEvent(nil)
	next := b.works(b.retry(id))
	page.ends(next.GetId())
	if run := page.until(id, func(run *nodekeepv1.Run) bool { return !run.GetCanRetry() }); run.GetStatus() != hasFailed {
		t.Errorf("run = %v", run)
	}
	if again := b.watchRuns(); !slices.Equal(again.order, []string{id, next.GetId()}) || again.runs[id].GetCanRetry() {
		t.Errorf("runs = %v", again.runs)
	}
}

// TestActivityOfACancel checks that nobody is offered to cancel twice.
func TestActivityOfACancel(t *testing.T) {
	s, b := admin(t)
	page, goOn := b.watchRuns(), s.holds("/restart")
	id := b.begin(b.plan(restartPhotos()))
	page.until(id, func(run *nodekeepv1.Run) bool { return run.GetCanCancel() })
	if _, err := b.api.CancelRun(t.Context(), connect.NewRequest(&nodekeepv1.CancelRunRequest{RunId: id})); err != nil {
		t.Fatal(err)
	}
	page.until(id, func(run *nodekeepv1.Run) bool { return !run.GetCanCancel() })
	goOn()
	if run := page.ends(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_CANCELED || run.GetCanRetry() {
		t.Errorf("run = %v", run)
	}
}

// TestActivityOfATrial shows the question of a run in each browser, until somebody has answered.
func TestActivityOfATrial(t *testing.T) {
	_, b := admin(t)
	page := b.watchRuns()
	id := b.begin(b.plan(b.settings("", func(s *nodekeepv1.Settings) { s.Domain = "home.example.org" })))
	run := page.until(id, func(run *nodekeepv1.Run) bool { return run.GetTrial() != nil })
	if run.GetTrial().GetQuestion() == "" || run.GetTrial().GetEndTime() == nil || run.GetStatus() != inProgress {
		t.Errorf("run = %v", run)
	}
	if got := aboutOf(run); !slices.Contains(got, "WORKLOAD traefik") {
		t.Errorf("subjects = %q", got)
	}
	if _, err := b.api.KeepRun(t.Context(), connect.NewRequest(&nodekeepv1.KeepRunRequest{RunId: id})); err != nil {
		t.Fatal(err)
	}
	page.until(id, func(run *nodekeepv1.Run) bool { return run.GetTrial() == nil })
	if run := page.ends(id); run.GetStatus() != succeeded {
		t.Errorf("run = %v", run)
	}
}

// TestActivityOfAPlaybook has the runs that a playbook starts, but only for as long as they go on.
func TestActivityOfAPlaybook(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	b.must(savePlaybook("release", "- hosts: localhost\n  gather_facts: false\n  tasks:\n    - nodekeep.core.app: {name: photos, service: web, version: 2.4.1}\n"))
	b.must(checkPlaybook("release", nil))
	page, goOn := b.watchRuns(), s.holds(composeUp)
	id := b.begin(b.plan(runPlaybook("release", nil)))
	child := ""
	for child == "" {
		page.read()
		for _, run := range page.runs {
			if run.GetParentRunId() == id {
				child = run.GetId()
			}
		}
	}
	if got := aboutOf(page.runs[child]); !slices.Contains(got, "WORKLOAD photos") {
		t.Errorf("subjects = %q", got)
	}
	goOn()
	if run := page.ends(child); run.GetStatus() != succeeded {
		t.Errorf("run = %v", run)
	}
	if run := page.ends(id); run.GetStatus() != succeeded || !slices.Contains(aboutOf(run), "PLAYBOOK release") {
		t.Errorf("run = %v", run)
	}
	if again := b.watchRuns(); again.runs[id] == nil || again.runs[child] != nil {
		t.Errorf("runs = %v", again.runs)
	}
}

func TestActivityOfAJob(t *testing.T) {
	s, b, _ := withBackups(t)
	page := b.watchRuns()
	s.overdue(t, 25*time.Hour, "backup", "scan", "hardening")
	run := page.ends(s.tick(b, "backup").GetId())
	if run.GetJob() != "backup" || run.GetActor() != "Schedule" || run.GetChange() != "back_up" || !slices.Equal(aboutOf(run), []string{"JOB backup"}) {
		t.Errorf("run = %v", run)
	}
	one := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_BackUp{BackUp: &nodekeepv1.BackUp{Items: []string{"photos"}}}})
	if got := aboutOf(page.ends(one.GetId())); !slices.Equal(got, []string{"WORKLOAD photos"}) {
		t.Errorf("subjects = %q", got)
	}
	tested := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_TestBackup{TestBackup: &nodekeepv1.TestBackup{Id: b.saved("photos")[0].GetId()}}})
	if got := aboutOf(tested); !slices.Equal(got, []string{"WORKLOAD photos"}) {
		t.Errorf("subjects = %q", got)
	}
}

// TestActivityAfterAPowerFailure shows what was interrupted, and what repairs it.
func TestActivityAfterAPowerFailure(t *testing.T) {
	_, b := admin(t)
	id := b.killDuring(editPhotos(b, "ghcr.io/example/photos:2.4.1"), before(composeUp))
	b.restart(nil)
	page := b.watchRuns()
	if run := page.runs[id]; run.GetStatus() != hasFailed || run.GetCanRetry() || !slices.Contains(aboutOf(run), "WORKLOAD photos") {
		t.Errorf("run = %v", run)
	}
	repair := page.until(id, func(run *nodekeepv1.Run) bool { return run.GetUndoneByRunId() != "" }).GetUndoneByRunId()
	if run := page.ends(repair); run.GetStatus() != succeeded || run.GetActor() != "Nodekeep" || !slices.Contains(aboutOf(run), "WORKLOAD photos") {
		t.Errorf("run = %v", run)
	}
}

// TestActivityIsCheap has a run with many steps and lines. A watcher gets each state once at most,
// and nothing about the log.
func TestActivityIsCheap(t *testing.T) {
	_, b := admin(t)
	page := b.watchRuns()
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{}}})
	page.ends(run.GetId())
	if got, most := page.messages[run.GetId()], 2*len(run.GetSteps())+3; got > most {
		t.Errorf("%d messages about a run with %d steps", got, len(run.GetSteps()))
	}
	// Nothing comes twice. This other run is the next that the page hears of.
	before := page.messages[run.GetId()]
	page.ends(b.must(restartPhotos()).GetId())
	if page.messages[run.GetId()] != before || run.GetSubjects() != nil {
		t.Errorf("run = %v, %d messages", run, page.messages[run.GetId()])
	}
	if runs, err := b.stack.Store.EndedRuns(t.Context(), time.Now().Add(-time.Hour), 10); err != nil || len(runs) != 2 || runs[0].Status != store.RunSucceeded {
		t.Errorf("runs = %v, %v", runs, err)
	}
}

// TestActivitySaysWhatChanges has the versions of an update for a page that has not seen its plan,
// and in the history of the app, which has nothing about others.
func TestActivitySaysWhatChanges(t *testing.T) {
	_, b := admin(t)
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	page := b.watchRuns()
	id := b.must(updateAll("photos")).GetId()
	isUpdate := func(run *nodekeepv1.Run) bool {
		return slices.ContainsFunc(run.GetDifferences(), func(item *nodekeepv1.Difference) bool {
			return item.GetBefore() == "2.4.0" && item.GetAfter() == "2.4.1"
		})
	}
	if run := page.ends(id); !isUpdate(run) {
		t.Errorf("differences = %v", run.GetDifferences())
	}
	b.must(setName("", "nas.home.example.dev", "192.0.2.10"))
	history := func(kind nodekeepv1.SubjectKind, name string) []*nodekeepv1.HistoryEntry {
		t.Helper()
		response, err := b.api.ListHistory(t.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{Subject: &nodekeepv1.RunSubject{Kind: kind, Name: name}}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetEntries()
	}
	entries := history(nodekeepv1.SubjectKind_SUBJECT_KIND_WORKLOAD, "photos")
	if i := slices.IndexFunc(entries, func(entry *nodekeepv1.HistoryEntry) bool { return entry.GetRun().GetId() == id }); i < 0 || !isUpdate(entries[i].GetRun()) {
		t.Errorf("history of Photos = %v", entries)
	}
	for _, entry := range entries {
		if !slices.Contains(aboutOf(entry.GetRun()), "WORKLOAD photos") {
			t.Errorf("the history of Photos has %v", entry)
		}
	}
	if entries := history(nodekeepv1.SubjectKind_SUBJECT_KIND_NAME, "nas.home.example.dev"); len(entries) != 1 {
		t.Errorf("history of the name = %v", entries)
	}
}

// TestActivityOfAnAddress finds all changes of an address on the page of its app, and those of a group
// and a service at their own places.
func TestActivityOfAnAddress(t *testing.T) {
	_, b := admin(t)
	remove := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveRoute{RemoveRoute: &nodekeepv1.RemoveRoute{Host: "photos.home.example.dev"}}})
	if got := aboutOf(remove); !slices.Equal(got, []string{"ROUTE photos.home.example.dev", "WORKLOAD photos"}) {
		t.Errorf("subjects = %q", got)
	}
	page := b.watchRuns()
	b.undo(remove)
	undone := page.until(remove.GetId(), func(run *nodekeepv1.Run) bool { return run.GetUndoneByRunId() != "" }).GetUndoneByRunId()
	if got := aboutOf(page.ends(undone)); !slices.Equal(got, []string{"ROUTE photos.home.example.dev", "WORKLOAD photos"}) {
		t.Errorf("subjects = %q", got)
	}
	group := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_AddGroup{AddGroup: &nodekeepv1.AddGroup{Title: "Good friends"}}})
	if got := aboutOf(group); !slices.Equal(got, []string{"GROUP good-friends"}) {
		t.Errorf("subjects = %q", got)
	}
	service := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ControlService{ControlService: &nodekeepv1.ControlService{Name: "smbd", Action: nodekeepv1.ServiceAction_SERVICE_ACTION_RESTART}}})
	if got := aboutOf(service); !slices.Equal(got, []string{"SERVICE smbd", "NODE"}) {
		t.Errorf("subjects = %q", got)
	}
}

// TestActivityHasNoSecrets looks for a value in everything that a page hears about the runs, from the
// change that stores it to one that shows it.
func TestActivityHasNoSecrets(t *testing.T) {
	_, b := admin(t)
	page := b.watchRuns()
	const value = "correct-horse-battery-staple"
	var heard strings.Builder
	for _, change := range []*nodekeepv1.Change{
		setSecret("apps/photos", "API_KEY", value), setSecret("apps/photos", "API_KEY", value+"-2"),
		{Change: &nodekeepv1.Change_ShowSecret{ShowSecret: &nodekeepv1.ShowSecret{Path: "apps/photos", Name: "API_KEY"}}},
	} {
		id := b.must(change).GetId()
		for page.runs[id] == nil || page.runs[id].GetStatus() == inProgress {
			page.read()
			text, err := protojson.Marshal(page.stream.Msg())
			if err != nil {
				t.Fatal(err)
			}
			heard.Write(text)
		}
	}
	if strings.Contains(heard.String(), value) || !strings.Contains(heard.String(), "API_KEY") {
		t.Errorf("the page hears %s", heard.String())
	}
}
