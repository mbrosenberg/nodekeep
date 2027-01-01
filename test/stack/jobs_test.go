package stack

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/playbook"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// statusesOf returns how the steps of a run have ended, such as "done failed back".
func statusesOf(run *nodekeepv1.Run) string {
	var list []string
	for _, step := range run.GetSteps() {
		if step.GetGoesBack() {
			list = append(list, "back")
			continue
		}
		list = append(list, strings.ToLower(strings.TrimPrefix(step.GetStatus().String(), "STEP_STATUS_")))
	}
	return strings.Join(list, " ")
}

func byHand() *nodekeepv1.Schedule {
	return &nodekeepv1.Schedule{When: &nodekeepv1.Schedule_ByHand{ByHand: true}}
}

// fromTemplate returns the change that adds a job with a template.
func fromTemplate(title, template string, values map[string]string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveJob{SaveJob: &nodekeepv1.SaveJob{
		Settings: &nodekeepv1.JobSettings{Title: title, On: true, Schedule: byHand(), Variables: values}, Brings: &nodekeepv1.SaveJob_Template{Template: template},
	}}}
}

func runJob(name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RunJob{RunJob: &nodekeepv1.RunJob{Name: name}}}
}

func (b *browser) playbookNames() string {
	b.Helper()
	response, err := b.api.ListPlaybooks(b.Context(), connect.NewRequest(&nodekeepv1.ListPlaybooksRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	var names []string
	for _, item := range response.Msg.GetPlaybooks() {
		names = append(names, item.GetName())
	}
	return strings.Join(names, " ")
}

// TestJobWithTemplate checks that one change makes a playbook and its job, and takes both back.
func TestJobWithTemplate(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	file := filepath.Join(t.TempDir(), "motto.txt")
	values := map[string]string{"path": file, "content": "Less is more.\nMore or less."}
	b.refused(fromTemplate("Write the motto", "nothing", values))
	if problem := b.refused(fromTemplate("Write the motto", "write-file", map[string]string{"content": "x"})); !strings.Contains(problem, "value for Path") {
		t.Errorf("problem = %q", problem)
	}
	b.refused(fromTemplate("Update it", "update-app", map[string]string{"app": "nothing"}))
	b.refused(fromTemplate("", "write-file", values))
	if names := b.playbookNames(); names != "" {
		t.Fatalf("there is a playbook without its job: %s", names)
	}

	added := b.must(fromTemplate("Write the motto", "write-file", values))
	job, book := b.job("write-the-motto"), b.playbook("write-file").GetPlaybook()
	if job.GetSettings().GetPlaybook() != "write-file" || job.GetScheduleText() != "Only when you run it" || job.GetNextTime() != nil || job.GetProblem() != "" {
		t.Errorf("job = %v", job)
	}
	if book.GetTemplate() != "Write a file on the node" || !book.GetVariables()[0].GetRequired() || book.GetVariables()[1].GetKind() != nodekeepv1.VariableKind_VARIABLE_KIND_LINES {
		t.Errorf("playbook = %v", book)
	}

	// Nobody has checked the playbook, so the first run of the job does that.
	run := b.must(runJob("write-the-motto"))
	if got := statusesOf(run); got != "done done done" || run.GetSteps()[2].GetTitle() != "Write the file" || read(file) != "Less is more.\nMore or less.\n" {
		t.Errorf("steps = %s, file = %q", got, read(file))
	}
	if run = b.must(runJob("write-the-motto")); statusesOf(run) != "done" {
		t.Errorf("the second run has the steps %v", run.GetSteps())
	}
	if starts := b.job("write-the-motto").GetRecent(); len(starts) != 2 || starts[0].GetOutcome() != nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_DONE || starts[1].GetOutcome() != nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_NOTHING_NEW {
		t.Errorf("starts = %v", starts)
	}

	// Another job takes the same playbook, which therefore stays when the first one goes.
	second := b.must(fromTemplate("Write it again", "write-file", values))
	b.undo(added)
	if b.job("write-the-motto") != nil || b.playbookNames() != "write-file" {
		t.Errorf("playbooks = %s", b.playbookNames())
	}
	b.undo(second)
	if b.job("write-it-again") != nil || b.playbookNames() != "write-file" {
		t.Errorf("a job has taken a playbook away that it has not brought: %q", b.playbookNames())
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePlaybook{RemovePlaybook: &nodekeepv1.RemovePlaybook{Name: "write-file"}}})

	// Both go together, and both come back.
	added = b.must(fromTemplate("Write the motto", "write-file", values))
	removed := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: added.GetId()}}})
	if b.job("write-the-motto") != nil || b.playbookNames() != "" {
		t.Errorf("playbooks = %q", b.playbookNames())
	}
	b.undo(removed)
	if b.job("write-the-motto").GetSettings().GetVariables()["path"] != file || b.playbookNames() != "write-file" {
		t.Errorf("playbooks = %q", b.playbookNames())
	}
	change := fromTemplate("Write the motto", "write-file", values)
	change.GetSaveJob().Name = "write-the-motto"
	b.refused(change)
}

// TestJobWithFile checks that a job can bring a file from GitHub along, or one that somebody has written.
func TestJobWithFile(t *testing.T) {
	_, b := admin(t)
	with := func(title string, file *nodekeepv1.SavePlaybook) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveJob{SaveJob: &nodekeepv1.SaveJob{
			Settings: &nodekeepv1.JobSettings{Title: title, On: true, Schedule: daily("04:30")}, Brings: &nodekeepv1.SaveJob_Playbook{Playbook: file},
		}}}
	}
	file := b.copyOf("", "example/ops", "deploy/release.yml")
	secrets := file.GetSecrets()
	file.Secrets = nil
	if problem := b.refused(with("Release", file)); !strings.Contains(problem, deployToken) {
		t.Errorf("problem = %q", problem)
	}
	file.Secrets = secrets
	b.must(with("Release Recipes at night", file))
	if job, book := b.job("release-recipes-at-night"), b.playbook("release").GetPlaybook(); job.GetSettings().GetPlaybook() != "release" || book.GetOrigin().GetCommit() == "" || book.GetJobs()[0] != "Release Recipes at night" {
		t.Errorf("job = %v, playbook = %v", job, book)
	}
	b.must(with("Release them again", file))
	b.must(with("Say hello", &nodekeepv1.SavePlaybook{Content: strings.Replace(greeting, "PATH", "/nowhere", 1)}))
	if names := b.playbookNames(); names != "release say-hello" {
		t.Errorf("playbooks = %q", names)
	}
	b.refused(with("Bad", &nodekeepv1.SavePlaybook{Content: "- hosts: localhost"}))

	// A newer version is one that nobody has seen, so the job says what is missing.
	b.must(savePlaybook("say-hello", strings.Replace(greeting, "PATH", "/elsewhere", 1)))
	if problem := b.job("say-hello").GetProblem(); !strings.Contains(problem, "Check it first") {
		t.Errorf("problem = %q", problem)
	}
}

func TestUndoOfSavedJob(t *testing.T) {
	_, b := admin(t)
	run := b.must(saveJob("backup", &nodekeepv1.JobSettings{On: false, Schedule: daily("05:15")}))
	b.undo(run)
	if settings := b.job("backup").GetSettings(); !settings.GetOn() || settings.GetSchedule().GetDaily().GetTime() != "03:00" {
		t.Errorf("settings = %v", settings)
	}
	b.refused(saveJob("backup", &nodekeepv1.JobSettings{On: true, Schedule: byHand()}))
}

func TestPreviewSchedule(t *testing.T) {
	_, b := admin(t)
	preview := func(schedule *nodekeepv1.Schedule) *nodekeepv1.PreviewScheduleResponse {
		t.Helper()
		response, err := b.api.PreviewSchedule(t.Context(), connect.NewRequest(&nodekeepv1.PreviewScheduleRequest{Schedule: schedule}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	if got := preview(daily("04:30")); got.GetText() != "Every day at 04:30" || len(got.GetStarts()) != 2 || !got.GetNextTime().AsTime().Equal(got.GetStarts()[0].AsTime()) {
		t.Errorf("preview = %v", got)
	}
	if got := preview(&nodekeepv1.Schedule{When: &nodekeepv1.Schedule_NewVersionOf{NewVersionOf: "photos"}}); got.GetText() != "After a new version of Photos" || got.GetNextTime() != nil {
		t.Errorf("preview = %v", got)
	}
	if _, err := b.api.PreviewSchedule(t.Context(), connect.NewRequest(&nodekeepv1.PreviewScheduleRequest{Schedule: daily("25:00")})); err == nil {
		t.Error("there is no such time")
	}
}

// TestLooksOfJobs checks that the search for new versions shows when it has looked, and what has come out
// of it, without a run.
func TestLooksOfJobs(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	s.overdue(t, 0, "scan", "hardening", "backup")
	look := func(outcome nodekeepv1.HistoryOutcome, text string) {
		t.Helper()
		s.overdue(t, 2*time.Hour, "versions")
		s.tick(b, "versions")
		starts := b.job("versions").GetRecent()
		if len(starts) != 1 || starts[0].GetRunId() != "" || starts[0].GetOutcome() != outcome || (starts[0].GetText() == "") != (text == "") || !strings.Contains(starts[0].GetText(), text) {
			t.Errorf("starts = %v, want %v and %q", starts, outcome, text)
		}
	}
	look(nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_NOTHING_NEW, "")
	if err := s.Store.RemoveFact(t.Context(), "upgrades", "@node"); err != nil {
		t.Fatal(err)
	}
	look(nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_DONE, "for the node.")
	look(nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_NOTHING_NEW, "")

	const file = "example/ops/deploy/release.yml"
	b.must(save(b.copyOf("release", "example/ops", "deploy/release.yml")))
	s.publish(file, s.Internet.Files[file]+"\n# newer\n", time.Now().Add(time.Minute))
	look(nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_DONE, "There is something newer: the playbook release.")
	look(nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_NOTHING_NEW, "")
	s.Internet.Troubles["ghcr.io"] = fake.NoAnswer
	look(nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_DONE, "Nodekeep could not check ")
	for _, host := range []string{"registry-1.docker.io", "auth.docker.io", "index.docker.io", "docker.io", "api.github.com"} {
		s.Internet.Troubles[host] = fake.NoAnswer
	}
	look(nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_FAILED, "Nodekeep could not check ")
}

// TestTemplates runs all templates.
func TestTemplates(t *testing.T) {
	s, b, _ := withBackups(t)
	s.Host.Ansible = true
	response, err := b.api.ListPlaybookTemplates(t.Context(), connect.NewRequest(&nodekeepv1.ListPlaybookTemplatesRequest{}))
	if err != nil || len(response.Msg.GetTemplates()) != len(playbook.Templates()) {
		t.Fatalf("templates = %v, %v", response, err)
	}
	for _, template := range response.Msg.GetTemplates() {
		if template.GetTitle() == "" || template.GetAbout() == "" || len(template.GetTasks()) == 0 || len(template.GetVariables()) == 0 {
			t.Errorf("template = %v", template)
		}
	}
	const recipes = "ghcr.io/example/recipes"
	image := s.Internet.Images[recipes]
	image.Tags = append(slices.Clone(image.Tags), "1.9.3")
	s.Internet.Images[recipes] = image
	b.scan(&nodekeepv1.Scan{})

	// The first app that does not work keeps the next ones as they are.
	b.must(savePlaybook("in-order", playbook.FindTemplate("update-apps").Content))
	b.must(checkPlaybook("in-order", map[string]string{"apps": "recipes photos"}))
	if run, _ := b.apply(runPlaybook("in-order", map[string]string{"apps": "nothing photos"})); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || statusesOf(run) != "failed pending" {
		t.Errorf("run = %v", run)
	}
	if compose := b.app("photos").GetCompose(); !strings.Contains(compose, "photos:2.4.0") {
		t.Errorf("compose.yaml = %s", compose)
	}

	b.must(fromTemplate("Update Photos", "update-app", map[string]string{"app": "photos"}))
	run := b.must(runJob("update-photos"))
	if compose := b.app("photos").GetCompose(); !strings.Contains(compose, "photos:2.4.1") {
		t.Errorf("run = %v, compose.yaml = %s", run, compose)
	}

	b.must(fromTemplate("Restart Photos", "restart-app", map[string]string{"app": "photos"}))
	b.must(runJob("restart-photos"))

	b.must(fromTemplate("Update both", "update-apps", map[string]string{"apps": "recipes photos"}))
	b.must(runJob("update-both"))
	if compose := b.app("recipes").GetCompose(); strings.Contains(compose, "recipes:1.9.2") {
		t.Errorf("compose.yaml = %s", compose)
	}

	// A message that cannot arrive is of no use.
	ask := fromTemplate("Ask Photos", "check-address", map[string]string{"address": "http://127.0.0.1:1/health"})
	b.refused(ask)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic}, ""))
	b.must(ask)
	run = b.must(runJob("ask-photos"))
	if sent := fake.Titles(s.Internet.Read()); !slices.Contains(sent, "http://127.0.0.1:1/health does not answer") {
		t.Errorf("run = %v, messages = %q", run, sent)
	}
	if got := run.GetSummary(); got != "http://127.0.0.1:1/health does not answer." {
		t.Errorf("the run says %q", got)
	}
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	b.must(fromTemplate("Ask the doorbell", "check-address", map[string]string{"address": server.URL}))
	if got := b.must(runJob("ask-the-doorbell")).GetSummary(); got != server.URL+" answers." {
		t.Errorf("the run says %q", got)
	}
}

func removeJob(name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveJob{RemoveJob: &nodekeepv1.RemoveJob{Name: name}}}
}

// TestUndoLeavesOtherPlaybooks checks that the undo of a new job takes only the playbook away that the
// job has brought along.
func TestUndoLeavesOtherPlaybooks(t *testing.T) {
	_, b := admin(t)
	added := b.must(fromTemplate("Write it", "write-file", map[string]string{"path": "/nowhere/file"}))
	b.must(savePlaybook("mine", strings.Replace(greeting, "PATH", "/nowhere", 1)))
	b.must(saveJob("write-it", &nodekeepv1.JobSettings{Title: "Write it", Schedule: byHand(), Playbook: "mine"}))
	b.undo(added)
	if b.job("write-it") != nil || b.playbookNames() != "mine write-file" {
		t.Errorf("playbooks = %q", b.playbookNames())
	}
}

// TestUndoneJobNeedsCheck checks that no way back lets a job run a version that nobody has looked at.
func TestUndoneJobNeedsCheck(t *testing.T) {
	_, b := admin(t)
	version := func(text string) string {
		return strings.NewReplacer("PATH", "/nowhere", "hello,", text+",").Replace(greeting)
	}
	needsCheck := func(name string) {
		t.Helper()
		if job := b.job(name); !job.GetUnchecked() || !strings.Contains(job.GetProblem(), "Check it first") {
			t.Errorf("job = %v", job)
		}
		if problem := b.refused(runJob(name)); !strings.Contains(problem, "Check it first") {
			t.Errorf("problem = %q", problem)
		}
	}
	settings := &nodekeepv1.JobSettings{Title: "Greet", Schedule: byHand(), Playbook: "greeting"}
	b.must(savePlaybook("greeting", version("hello")))
	seen := saveJob("", settings)
	seen.GetSaveJob().PlaybookVersion = 1
	b.must(seen)
	if job, book := b.job("greet"), b.playbook("greeting").GetPlaybook(); job.GetProblem() != "" || job.GetUnchecked() || book.GetFirstRunOf() != "Greet" {
		t.Errorf("job = %v, playbook = %v", job, book)
	}
	b.undo(b.must(removeJob("greet")))
	if job := b.job("greet"); job.GetProblem() != "" {
		t.Errorf("job = %v", job)
	}

	// Somebody saves another version, and takes the job away and back again.
	b.must(savePlaybook("greeting", version("hi")))
	needsCheck("greet")
	b.undo(b.must(removeJob("greet")))
	needsCheck("greet")
	if book := b.playbook("greeting").GetPlaybook(); book.GetFirstRunOf() != "" {
		t.Errorf("playbook = %v", book)
	}

	// The same goes for a job that had another playbook meanwhile.
	b.must(savePlaybook("other", version("good evening")))
	changed := b.must(saveJob("greet", &nodekeepv1.JobSettings{Title: "Greet", Schedule: byHand(), Playbook: "other"}))
	needsCheck("greet")
	b.undo(changed)
	needsCheck("greet")
	// The form may have shown a version that is not the newest any more.
	late := saveJob("", &nodekeepv1.JobSettings{Title: "Late", Schedule: byHand(), Playbook: "greeting"})
	late.GetSaveJob().PlaybookVersion = 1
	b.must(late)
	needsCheck("late")
	b.must(removeJob("late"))
	b.must(checkPlaybook("greeting", nil))
	if job := b.job("greet"); job.GetProblem() != "" || job.GetUnchecked() {
		t.Errorf("job = %v", job)
	}

	// A playbook that goes and comes with its job is no exception.
	added := b.must(fromTemplate("Write it", "write-file", map[string]string{"path": "/nowhere/file"}))
	b.must(savePlaybook("write-file", version("good night")+"\n# PATH\n"))
	b.must(saveJob("write-it", &nodekeepv1.JobSettings{Title: "Write it", Schedule: byHand(), Playbook: "write-file"}))
	needsCheck("write-it")
	removed := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: added.GetId()}}})
	if b.playbookNames() != "greeting other" {
		t.Errorf("playbooks = %q", b.playbookNames())
	}
	b.undo(removed)
	needsCheck("write-it")
}

// TestJobWithoutItsApp checks that nobody removes an app that a template needs, and that a job whose
// needs are gone can still be turned off.
func TestJobWithoutItsApp(t *testing.T) {
	_, b := admin(t)
	b.must(fromTemplate("Update both", "update-apps", map[string]string{"apps": "recipes photos"}))
	if problem := b.refused(removeApp("photos", false)); !strings.Contains(problem, "Update both") {
		t.Errorf("problem = %q", problem)
	}
	b.must(removeJob("update-both"))

	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic}, ""))
	ask := fromTemplate("Ask Photos", "check-address", map[string]string{"address": "https://photos.home.example.dev"})
	ask.GetSaveJob().Settings.Schedule = daily("04:30")
	b.must(ask)
	b.must(setMessages(&nodekeepv1.MessageSettings{}, ""))
	settings := b.job("ask-photos").GetSettings()
	settings.Title, settings.Schedule = "Ask for Photos", daily("05:30")
	b.must(saveJob("ask-photos", settings))
	settings.On = false
	b.must(saveJob("ask-photos", settings))
	settings.On = true
	b.refused(saveJob("ask-photos", settings))

	// One that was off has no time that could be off any more.
	settings.On, settings.Schedule = false, byHand()
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic}, ""))
	b.must(saveJob("ask-photos", settings))
	if job := b.job("ask-photos"); !job.GetSettings().GetOn() {
		t.Errorf("job = %v", job)
	}
}

// TestPlaybookWithoutValues checks that a template does not start as long as a value is missing.
func TestPlaybookWithoutValues(t *testing.T) {
	_, b := admin(t)
	b.must(fromTemplate("Update Photos", "update-app", map[string]string{"app": "photos"}))
	for _, values := range []map[string]string{nil, {"app": " "}} {
		if problem := b.refused(checkPlaybook("update-app", values)); !strings.Contains(problem, "Enter a value for App.") {
			t.Errorf("problem = %q", problem)
		}
	}
	b.must(checkPlaybook("update-app", map[string]string{"app": "photos"}))
	b.refused(runPlaybook("update-app", nil))
}

// TestProblemOfJobEnds checks that the reason why a job did not start goes with its cause.
func TestProblemOfJobEnds(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	file := filepath.Join(t.TempDir(), "greeting.txt")
	b.must(savePlaybook("greeting", strings.Replace(greeting, "PATH", file, 1)))
	b.must(saveJob("", &nodekeepv1.JobSettings{Title: "Greet", On: true, Playbook: "greeting", Schedule: &nodekeepv1.Schedule{When: &nodekeepv1.Schedule_EveryHours{EveryHours: 1}}}))
	miss := func(ago time.Duration) string {
		s.overdue(t, 0, "scan", "hardening", "versions", "backup")
		s.overdue(t, ago, "greet")
		s.tick(b, "greet")
		return b.job("greet").GetProblem()
	}
	if problem := miss(time.Hour); !strings.Contains(problem, "Check it first") {
		t.Fatalf("problem = %q", problem)
	}
	b.must(checkPlaybook("greeting", nil))
	if problem := b.job("greet").GetProblem(); problem != "" {
		t.Errorf("after the check, the problem is %q", problem)
	}
	b.must(saveJob("greet", &nodekeepv1.JobSettings{Title: "Greet", On: true, Playbook: "greeting", Schedule: daily(time.Now().UTC().Add(-3 * time.Hour).Format("15:04"))}))
	if problem := miss(20 * time.Hour); !strings.Contains(problem, "did not start") {
		t.Fatalf("problem = %q", problem)
	}
	b.must(runJob("greet"))
	if problem := b.job("greet").GetProblem(); problem != "" {
		t.Errorf("after a run, the problem is %q", problem)
	}
}

// TestFailedJobNeedsCheck checks that nobody offers to try a job again whose playbook is another one now.
func TestFailedJobNeedsCheck(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	const fails = "- hosts: localhost\n  gather_facts: false\n  tasks:\n    - ansible.builtin.fail: {msg: The disk is full}\n      when: not ansible_check_mode\n"
	b.must(savePlaybook("release", fails))
	b.must(checkPlaybook("release", nil))
	b.must(saveJob("", &nodekeepv1.JobSettings{Title: "Release", Playbook: "release", Schedule: byHand()}))
	if run, _ := b.apply(runJob("release")); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !b.job("release").GetLastRun().GetCanRetry() {
		t.Fatalf("run = %v, job = %v", run, b.job("release"))
	}
	b.must(savePlaybook("release", fails+"\n# mended\n"))
	if job := b.job("release"); !job.GetUnchecked() || job.GetLastRun().GetCanRetry() {
		t.Errorf("job = %v", job)
	}
	failed := b.overview().GetAutomation().GetFailed()
	if len(failed) != 1 || failed[0].GetCanRetry() {
		t.Errorf("failed = %v", failed)
	}
}
