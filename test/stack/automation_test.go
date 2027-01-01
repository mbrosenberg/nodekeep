package stack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func savePlaybook(name, content string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SavePlaybook{SavePlaybook: &nodekeepv1.SavePlaybook{Name: name, Content: content}}}
}

func checkPlaybook(name string, variables map[string]string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_CheckPlaybook{CheckPlaybook: &nodekeepv1.CheckPlaybook{Name: name, Variables: variables}}}
}

func runPlaybook(name string, variables map[string]string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RunPlaybook{RunPlaybook: &nodekeepv1.RunPlaybook{Name: name, Variables: variables}}}
}

func saveJob(name string, settings *nodekeepv1.JobSettings) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveJob{SaveJob: &nodekeepv1.SaveJob{Name: name, Settings: settings}}}
}

func daily(at string, days ...int32) *nodekeepv1.Schedule {
	return &nodekeepv1.Schedule{When: &nodekeepv1.Schedule_Daily{Daily: &nodekeepv1.TimeOfDay{Time: at, Days: days}}}
}

func (b *browser) job(name string) *nodekeepv1.Job {
	b.Helper()
	response, err := b.api.ListJobs(b.Context(), connect.NewRequest(&nodekeepv1.ListJobsRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, job := range response.Msg.GetJobs() {
		if job.GetName() == name {
			return job
		}
	}
	return nil
}

func (b *browser) playbook(name string) *nodekeepv1.GetPlaybookResponse {
	b.Helper()
	response, err := b.api.GetPlaybook(b.Context(), connect.NewRequest(&nodekeepv1.GetPlaybookRequest{Name: name}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

// tick lets the scheduler look once, and waits for the job that it has started.
func (s *Stack) tick(b *browser, job string) *nodekeepv1.Run {
	b.Helper()
	if err := s.Agent.StartJobs(b.Context()); err != nil {
		b.Fatal(err)
	}
	last := b.job(job).GetLastRun()
	if last == nil {
		return nil
	}
	run, lines := b.follow(last.GetId())
	b.Logf("%s: %s, %q", job, run.GetSummary(), lines)
	return run
}

// overdue makes the scheduler believe that it has looked at a job long ago.
func (s *Stack) overdue(t *testing.T, ago time.Duration, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := s.Store.SaveFact(t.Context(), "job", name, map[string]any{"done": time.Now().Add(-ago)}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJobsOfNodekeep(t *testing.T) {
	s, b, _ := withBackups(t)
	// On a new node, the scan and the check of the hardening start at once, one after the other.
	if run := s.tick(b, "scan"); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetActor() != "Schedule" {
		t.Fatalf("first scan = %v", run)
	}
	if run := s.tick(b, "hardening"); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("first check = %v", run)
	}
	if run := s.tick(b, "backup"); run != nil {
		t.Fatalf("the backup has started at once: %v", run)
	}
	job := b.job("backup")
	if !job.GetBuiltIn() || !job.GetSettings().GetOn() || job.GetNextTime() == nil || len(job.GetStarts()) != 1 {
		t.Errorf("backup = %v", job)
	}
	if got := b.job("versions"); len(got.GetStarts()) < 23 {
		t.Errorf("versions = %v", got)
	}

	// After a night, the backup comes, and one of the backups is restored.
	s.overdue(t, 25*time.Hour, "backup")
	if run := s.tick(b, "backup"); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || len(b.saved("photos")) != 1 {
		t.Fatalf("backup = %v", run)
	}
	tested := false
	for _, name := range []string{"@node", "photos", "recipes"} {
		for _, saved := range b.saved(name) {
			tested = tested || saved.GetTestTime() != nil
		}
	}
	if !tested {
		t.Error("the job has not tested any backup")
	}
	first := b.job("backup").GetLastRun().GetId()
	s.tick(b, "backup")
	if again := b.job("backup").GetLastRun().GetId(); again != first {
		t.Error("the backup has started twice")
	}

	// It can be turned off, and has another time then.
	b.must(saveJob("backup", &nodekeepv1.JobSettings{On: false, Schedule: daily("05:15", 6, 0, 0)}))
	job = b.job("backup")
	if job.GetSettings().GetOn() || len(job.GetStarts()) != 0 || !slices.Equal(job.GetSettings().GetSchedule().GetDaily().GetDays(), []int32{0, 6}) {
		t.Errorf("backup = %v", job)
	}
	s.overdue(t, 200*time.Hour, "backup")
	s.tick(b, "backup")
	if again := b.job("backup").GetLastRun().GetId(); again != first {
		t.Error("the backup has started although it is off")
	}
	b.refused(saveJob("backup", &nodekeepv1.JobSettings{On: true, Schedule: daily("25:00")}))
	b.refused(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveJob{RemoveJob: &nodekeepv1.RemoveJob{Name: "backup"}}})
}

// TestJobThatCannotStart checks that the user learns why.
func TestJobThatCannotStart(t *testing.T) {
	s, b := admin(t)
	s.overdue(t, 25*time.Hour, "backup")
	s.overdue(t, 0, "scan", "hardening", "versions")
	if run := s.tick(b, "backup"); run != nil {
		t.Fatalf("run = %v", run)
	}
	if problem := b.job("backup").GetProblem(); problem == "" {
		t.Error("nobody learns that there are no backups")
	}
}

// TestNewImagesAreScanned checks that a new app does not wait for the night.
func TestNewImagesAreScanned(t *testing.T) {
	s, b := admin(t)
	s.overdue(t, 0, "hardening", "versions", "backup")
	s.tick(b, "scan")
	b.must(addApp(&nodekeepv1.AddApp{Name: "links", Compose: "services:\n  web:\n    image: ghcr.io/example/links:1.0.0\n"}))
	if err := s.Agent.StartJobs(t.Context()); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		scanned := false
		for _, target := range b.security().GetTargets() {
			scanned = scanned || strings.Contains(target.GetId(), "links") && target.GetScanTime() != nil
		}
		if scanned {
			break
		}
		if time.Now().After(end) {
			t.Fatal("nobody has scanned the new image")
		}
	}
}

const greeting = `- name: Say hello
  hosts: localhost
  gather_facts: false
  vars: {text: hello, path: PATH}
  tasks:
    - name: Write the greeting
      ansible.builtin.copy: {content: "{{ text }}\n", dest: "{{ path }}", mode: "0644"}
`

func TestPlaybook(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	file := filepath.Join(t.TempDir(), "greeting.txt")
	content := strings.Replace(greeting, "PATH", file, 1)
	b.refused(savePlaybook("Bad name", content))
	b.refused(savePlaybook("greeting", "- hosts: localhost"))
	b.must(savePlaybook("greeting", content))
	b.refused(runPlaybook("greeting", nil)) // Nobody has checked it.

	// The first check installs Ansible.
	if plan := b.plan(checkPlaybook("greeting", nil)); len(plan.GetSteps()) != 2 {
		t.Errorf("plan = %v", plan)
	}
	b.must(checkPlaybook("greeting", nil))
	if plan := b.plan(checkPlaybook("greeting", nil)); len(plan.GetSteps()) != 1 {
		t.Errorf("plan = %v", plan)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("the check has written the file")
	}
	got := b.playbook("greeting")
	if got.GetPlaybook().GetCheck().GetChangeCount() != 1 || got.GetPlaybook().GetDescription() != "Say hello" || len(got.GetVersions()) != 1 {
		t.Errorf("playbook = %v", got)
	}

	b.refused(runPlaybook("greeting", map[string]string{"other": "x"}))
	b.refused(runPlaybook("greeting", map[string]string{"text": "{{ 1 }}"}))
	run := b.must(runPlaybook("greeting", map[string]string{"text": "good morning"}))
	if text := read(file); text != "good morning\n" || !strings.Contains(run.GetSummary(), "1 task") {
		t.Errorf("file = %q, run = %v", text, run)
	}
	if check := b.playbook("greeting").GetPlaybook().GetCheck(); !check.GetInPlace() {
		t.Errorf("check = %v", check)
	}

	// A job runs it, and only versions that somebody has checked.
	settings := &nodekeepv1.JobSettings{Title: "Every morning", On: true, Playbook: "greeting", Schedule: daily("06:00"), Variables: map[string]string{"text": "from the job"}}
	b.must(saveJob("", settings))
	name := "every-morning"
	b.refused(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePlaybook{RemovePlaybook: &nodekeepv1.RemovePlaybook{Name: "greeting"}}})
	// Those of Nodekeep would take their turn, such as one that is due at a full hour.
	onlyOurs := func() { s.overdue(t, 0, "scan", "hardening", "versions", "backup") }
	onlyOurs()
	settings.Schedule = &nodekeepv1.Schedule{When: &nodekeepv1.Schedule_EveryHours{EveryHours: 1}}
	b.must(saveJob(name, settings))
	s.overdue(t, time.Hour, name)
	if run := s.tick(b, name); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || read(file) != "from the job\n" {
		t.Errorf("run = %v, file = %q", run, read(file))
	}
	if last := b.playbook("greeting").GetPlaybook().GetLastRun(); last.GetTitle() != "Every morning" {
		t.Errorf("the last run of the playbook is %v", last)
	}
	b.must(savePlaybook("greeting", strings.Replace(content, "hello,", "hi,", 1)))
	onlyOurs()
	s.overdue(t, time.Hour, name)
	s.tick(b, name)
	if problem := b.job(name).GetProblem(); !strings.Contains(problem, "Check it first") {
		t.Errorf("problem = %q", problem)
	}

	// What the night has missed does not come in the morning.
	b.must(checkPlaybook("greeting", nil))
	settings.Schedule = daily(time.Now().UTC().Add(-3 * time.Hour).Format("15:04"))
	b.must(saveJob(name, settings))
	before := b.job(name).GetLastRun().GetId()
	onlyOurs()
	s.overdue(t, 20*time.Hour, name)
	s.tick(b, name)
	if job := b.job(name); job.GetLastRun().GetId() != before || !strings.Contains(job.GetProblem(), "did not start") {
		t.Errorf("job = %v", job)
	}

	removed := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveJob{RemoveJob: &nodekeepv1.RemoveJob{Name: name}}})
	b.undo(removed)
	if b.job(name) == nil {
		t.Error("the undo did not bring the job back")
	}
}

const releasePhotos = `- name: Release the photos
  hosts: localhost
  gather_facts: false
  vars: {release: newest, outcome: good}
  tasks:
    - name: Back up the photos
      nodekeep.core.backup: {app: photos}
    - name: Read the password
      ansible.builtin.debug: {msg: "The password is {{ lookup('nodekeep.core.secret', 'apps/photos/DB_PASSWORD') }}"}
    - name: Update the photos
      nodekeep.core.app: {name: photos, service: web, version: "{{ release }}"}
    - name: Stop the recipes
      nodekeep.core.app: {name: recipes, state: stopped}
    - name: Test it
      ansible.builtin.fail: {msg: The test has failed}
      when: outcome != "good" and not ansible_check_mode
`

// TestPlaybookForApps runs the modules of Nodekeep.
func TestPlaybookForApps(t *testing.T) {
	s, b, _ := withBackups(t)
	s.Host.Ansible = true
	b.scan(&nodekeepv1.Scan{})
	b.must(savePlaybook("release", releasePhotos))
	version := b.app("photos").GetVersion()

	run, lines := b.apply(checkPlaybook("release", nil))
	log := strings.Join(lines, "\n")
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || b.app("photos").GetVersion() != version || !s.Engine.Find("recipes-web").Running {
		t.Fatalf("run = %v, log:\n%s", run, log)
	}
	if !strings.Contains(log, "2.4.0 -> 2.4.1") || strings.Contains(log, "fake-password") {
		t.Errorf("log:\n%s", log)
	}

	// If it fails, the apps are as before.
	run, lines = b.apply(runPlaybook("release", map[string]string{"outcome": "bad"}))
	log = strings.Join(lines, "\n")
	if run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(run.GetSummary(), "The test has failed") {
		t.Errorf("run = %v, log:\n%s", run, log)
	}
	if compose := b.app("photos").GetCompose(); !strings.Contains(compose, "photos:2.4.0") || !s.Engine.Find("recipes-web").Running {
		t.Errorf("the playbook has left something behind: %s, log:\n%s", compose, log)
	}
	// The run has a step for each task, and says what works again.
	steps := run.GetSteps()
	if got := statusesOf(run); got != "done done undone undone failed back" {
		t.Errorf("steps = %s", got)
	}
	if result := steps[len(steps)-1].GetResult(); !strings.Contains(result, "2.4.0") {
		t.Errorf("result = %q", result)
	}

	run = b.must(runPlaybook("release", map[string]string{"release": "2.4.1"}))
	if compose := b.app("photos").GetCompose(); !strings.Contains(compose, "photos:2.4.1") || s.Engine.Find("recipes-web").Running {
		t.Errorf("run = %v, compose.yaml = %s", run, compose)
	}
	// Everything is as wanted now, besides the backup.
	if run = b.must(runPlaybook("release", map[string]string{"release": "2.4.1"})); !strings.HasPrefix(run.GetSummary(), "1 task") {
		t.Errorf("run = %v", run)
	}
}

// TestNewestVersion checks that an app or a service gets the newest version alone, and a new
// first number only if there is no other update.
func TestNewestVersion(t *testing.T) {
	_, b := admin(t)
	newest := func(name, service string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetAppVersion{SetAppVersion: &nodekeepv1.SetAppVersion{App: name, Service: service}}}
	}
	b.must(addApp(&nodekeepv1.AddApp{Name: "gallery", Compose: "services:\n  web:\n    image: ghcr.io/example/photos:2.4.0\n  old:\n    image: ghcr.io/example/photos:2.4.1\n"}))
	b.scan(&nodekeepv1.Scan{})
	versions := map[string]string{}
	for _, target := range b.summary().GetTargets() {
		versions[target.GetImage()] = target.GetUpdate().GetTo()
	}
	if versions["ghcr.io/example/photos:2.4.0"] != "2.4.1" || versions["ghcr.io/example/photos:2.4.1"] != "3.0.0" {
		t.Fatalf("newer versions = %v", versions)
	}
	plan := b.plan(newest("photos", "web"))
	if plan.GetTitle() != "Update Photos" {
		t.Errorf("title = %q", plan.GetTitle())
	}
	run, _ := b.follow(b.begin(plan))
	if !strings.Contains(run.GetSummary(), "closed in Photos") {
		t.Errorf("run = %v", run)
	}
	if photos, gallery := b.app("photos").GetCompose(), b.app("gallery").GetCompose(); !strings.Contains(photos, "photos:2.4.1") || !strings.Contains(gallery, "photos:2.4.0") {
		t.Errorf("photos: %s, gallery: %s", photos, gallery)
	}
	b.must(newest("gallery", ""))
	if gallery := b.app("gallery").GetCompose(); strings.Contains(gallery, "3.0.0") || strings.Contains(gallery, "2.4.0") {
		t.Errorf("gallery: %s", gallery)
	}
	if run := b.must(newest(platform.Traefik, "")); !strings.HasPrefix(run.GetTitle(), "Update Traefik") {
		t.Errorf("run = %v", run)
	}
	b.refused(newest(platform.Traefik, ""))
}

// TestJobWaitsForPlaybook checks that no job begins during a playbook that somebody has started.
func TestJobWaitsForPlaybook(t *testing.T) {
	s, b, _ := withBackups(t)
	s.Host.Ansible = true
	b.must(savePlaybook("slow", "- hosts: localhost\n  gather_facts: false\n  tasks:\n    - ansible.builtin.wait_for: {timeout: 3}\n"))
	b.must(checkPlaybook("slow", nil))
	id := b.begin(b.plan(runPlaybook("slow", nil)))
	s.overdue(t, 0, "scan", "hardening", "versions")
	s.overdue(t, 25*time.Hour, "backup")
	if run := s.tick(b, "backup"); run != nil {
		t.Errorf("the backup has started: %v", run)
	}
	if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("run = %v", run)
	}
	if run := s.tick(b, "backup"); run == nil {
		t.Error("the backup does not start afterwards")
	}
}

// TestPlansThatWait checks what happens if something changes until the user agrees.
func TestPlansThatWait(t *testing.T) {
	_, b := admin(t)
	content := strings.Replace(greeting, "PATH", "/nowhere", 1)
	settings := &nodekeepv1.JobSettings{Title: "Every morning", On: true, Playbook: "greeting", Schedule: daily("06:00")}
	remove := &nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePlaybook{RemovePlaybook: &nodekeepv1.RemovePlaybook{Name: "greeting"}}}
	fails := func(plan *nodekeepv1.Plan) {
		t.Helper()
		if run, _ := b.follow(b.begin(plan)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
			t.Errorf("run = %v", run)
		}
	}
	b.must(savePlaybook("greeting", content))
	first, second, removal := b.plan(saveJob("", settings)), b.plan(saveJob("", settings)), b.plan(remove)
	b.follow(b.begin(first))
	fails(second)
	fails(removal)

	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveJob{RemoveJob: &nodekeepv1.RemoveJob{Name: "every-morning"}}})
	late := b.plan(saveJob("", settings))
	b.must(remove)
	fails(late)
	if job := b.job("every-morning"); job != nil {
		t.Errorf("there is a job without its playbook: %v", job)
	}
}

// TestTakeBackPartOfAnApp stops an app of which one container has done its job already.
func TestTakeBackPartOfAnApp(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	b.must(addApp(&nodekeepv1.AddApp{Name: "shop", Compose: "services:\n  db: {image: 'postgres:18.1'}\n  migrate: {image: 'ghcr.io/example/links:1.0.0'}\n  web: {image: 'ghcr.io/example/links:1.0.0'}\n"}))
	b.must(stop("shop", "shop-migrate"))
	b.must(savePlaybook("rest", "- hosts: localhost\n  gather_facts: false\n  tasks:\n    - nodekeep.core.app: {name: shop, state: stopped}\n    - name: Test it\n      ansible.builtin.fail: {msg: no}\n      when: not ansible_check_mode\n"))
	b.must(checkPlaybook("rest", nil))
	run, lines := b.apply(runPlaybook("rest", nil))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Fatalf("run = %v, log %q", run, lines)
	}
	if web, db, migrate := s.Engine.Find("shop-web").Running, s.Engine.Find("shop-db").Running, s.Engine.Find("shop-migrate").Running; !web || !db || migrate {
		t.Errorf("web runs: %t, db runs: %t, migrate runs: %t, log %q", web, db, migrate, lines)
	}
}

// TestJobAfterNewVersion checks that a job follows what the search for new versions finds.
func TestJobAfterNewVersion(t *testing.T) {
	s, b := admin(t)
	b.must(savePlaybook("release", releasePhotos))
	b.must(checkPlaybook("release", nil))
	b.must(saveJob("", &nodekeepv1.JobSettings{Title: "Release", On: true, Playbook: "release", Schedule: &nodekeepv1.Schedule{When: &nodekeepv1.Schedule_NewVersionOf{NewVersionOf: "photos"}}}))
	s.overdue(t, 0, "scan", "hardening", "versions", "backup")
	if run := s.tick(b, "release"); run != nil {
		t.Fatalf("run = %v", run)
	}
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	run := s.tick(b, "release")
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v", run)
	}
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	if again := s.tick(b, "release"); again.GetId() != run.GetId() {
		t.Error("the same version has started the job twice")
	}
	// Somebody may go back to an older image that nobody has seen here.
	if err := s.Store.ForgetFacts(t.Context(), "newer", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	if again := s.tick(b, "release"); again.GetId() != run.GetId() {
		t.Error("the same version has started the job again")
	}
}

// TestQuietSearch checks that the search for new versions leaves a run only for an image that
// nobody knows yet, and that somebody can look for that of one app at once.
func TestQuietSearch(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	s.overdue(t, 0, "scan", "hardening", "backup")
	last := func() *nodekeepv1.Run {
		t.Helper()
		s.overdue(t, 2*time.Hour, "versions")
		return s.tick(b, "versions")
	}
	const recipes = "ghcr.io/example/recipes"
	image := s.Internet.Images[recipes]
	publish := func(tags ...string) {
		changed := image
		changed.Tags = append(slices.Clone(image.Tags), tags...)
		s.Internet.Images[recipes] = changed
	}
	check := func(want string) {
		t.Helper()
		if got := b.scan(&nodekeepv1.Scan{Targets: []string{recipes + ":1.9.2"}, VersionsOnly: true}).GetSummary(); got != want {
			t.Errorf("the search says %q, want %q", got, want)
		}
	}
	if run := last(); run != nil {
		t.Fatalf("run without anything new: %v", run)
	}
	publish("1.9.3")
	first := last()
	if !strings.Contains(first.GetSummary(), "Recipes 1.9.3") {
		t.Fatalf("run = %v", first)
	}
	if again := last(); again.GetId() != first.GetId() {
		t.Error("the same version has left another run")
	}
	publish()
	if again := last(); again.GetId() != first.GetId() {
		t.Error("a version that is gone has left a run")
	}
	check("There is nothing newer.")
	publish("1.9.4")
	check("There is something newer: Recipes 1.9.4.")
	delete(s.Internet.Images, recipes)
	check("There is something newer: Recipes 1.9.4. Nodekeep could not check Recipes. The log says why.")
}

func TestPlaybookFromGitHub(t *testing.T) {
	_, b := admin(t)
	response, err := b.api.ReadPlaybook(t.Context(), connect.NewRequest(&nodekeepv1.ReadPlaybookRequest{Source: &nodekeepv1.AppSource{Repository: "https://github.com/example/notes"}, Path: "/deploy/release.yml"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := response.Msg; got.GetSource().GetRef() != "main" || len(got.GetTasks()) == 0 || got.GetProblem() != "" {
		t.Errorf("ReadPlaybook() = %v", got)
	}
	response, err = b.api.ReadPlaybook(t.Context(), connect.NewRequest(&nodekeepv1.ReadPlaybookRequest{Content: "- hosts: localhost\n  tasks:\n    - nodekeep.core.app: {name: nothing, state: stopped}\n"}))
	if err != nil || len(response.Msg.GetWarnings()) != 1 {
		t.Errorf("ReadPlaybook() = %v, %v", response, err)
	}
}
