package stack

import (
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

// TestLooksOfJobs checks that the search for new versions shows when it has looked, without a run.
func TestLooksOfJobs(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	s.overdue(t, 0, "scan", "hardening", "backup")
	s.overdue(t, 2*time.Hour, "versions")
	s.tick(b, "versions")
	job := b.job("versions")
	if starts := job.GetRecent(); len(starts) != 1 || starts[0].GetRunId() != "" || starts[0].GetOutcome() != nodekeepv1.HistoryOutcome_HISTORY_OUTCOME_NOTHING_NEW {
		t.Errorf("starts = %v", starts)
	}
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
}
