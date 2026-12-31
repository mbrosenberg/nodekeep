package stack

import (
	"encoding/base64"
	"errors"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const needy = "ghcr.io/example/photos:2.6.0"

// crash makes a change that fails because of containers, and returns their reports.
func (b *browser) crash(change *nodekeepv1.Change) (*nodekeepv1.Run, []*nodekeepv1.CrashReport) {
	b.Helper()
	id := b.begin(b.plan(change))
	if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		b.Fatalf("run = %v", run)
	}
	return b.reports(id)
}

// reports returns a run that has ended, with its reports.
func (b *browser) reports(id string) (*nodekeepv1.Run, []*nodekeepv1.CrashReport) {
	b.Helper()
	stream, err := b.api.StreamRun(b.Context(), connect.NewRequest(&nodekeepv1.StreamRunRequest{RunId: id}))
	if err != nil {
		b.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() {
		b.Fatal(stream.Err())
	}
	return stream.Msg().GetRun(), stream.Msg().GetCrashes()
}

// retry plans the change of a run again.
func (b *browser) retry(id string) (*nodekeepv1.Plan, error) {
	response, err := b.api.PlanChange(b.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{RetryRunId: id}))
	if err != nil {
		return nil, err
	}
	return response.Msg.GetPlan(), nil
}

func (b *browser) works(plan *nodekeepv1.Plan, err error) *nodekeepv1.Run {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
	run, lines := b.follow(b.begin(plan))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		b.Fatalf("run = %v, log %q", run, lines)
	}
	return run
}

func editPhotos(b *browser, image string) *nodekeepv1.Change {
	compose := strings.Replace(b.app("photos").GetCompose(), "ghcr.io/example/photos:2.4.0", image, 1)
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Compose: compose}}}
}

func textOf(report *nodekeepv1.CrashReport) string {
	var lines []string
	for _, line := range report.GetLines() {
		lines = append(lines, line.GetText())
	}
	return strings.Join(lines, "\n")
}

// The owner learns why a new version did not start, gives it what it needs, and tries it again.
func TestCrashOfAnUpdate(t *testing.T) {
	s, b := admin(t)
	run, reports := b.crash(editPhotos(b, needy))
	if len(reports) != 1 {
		t.Fatalf("reports = %v", reports)
	}
	report := reports[0]
	if report.GetContainer() != "photos-web" || report.GetWorkload() != "photos" || report.GetMissingVariable() != "PHOTOS_SECRET_KEY" || report.GetReason() != "photos-web did not start: PHOTOS_SECRET_KEY is missing" {
		t.Errorf("report = %v", report)
	}
	if run.GetSummary() != report.GetReason()+"." || !run.GetCanRetry() {
		t.Errorf("run = %v", run)
	}
	if got := textOf(report); !strings.Contains(got, "photos 2.6.0 starts\n") || !strings.HasSuffix(got, "\nthe container ended with code 1") {
		t.Errorf("lines = %q", got)
	}
	var problems []string
	for _, line := range report.GetLines() {
		if line.GetLevel() == nodekeepv1.LogLevel_LOG_LEVEL_ERROR && line.GetTime() != nil {
			problems = append(problems, line.GetText())
		}
	}
	if want := []string{"error: environment variable PHOTOS_SECRET_KEY is missing", "at loadConfig (/app/config.js:41)"}; !slices.Equal(problems, want) {
		t.Errorf("problems = %q", problems)
	}
	last := run.GetSteps()[len(run.GetSteps())-1]
	if !last.GetGoesBack() || last.GetTitle() != "Go back to 2.4.0" || last.GetStatus() != nodekeepv1.StepStatus_STEP_STATUS_DONE || last.GetTook() == nil || last.GetResult() != "Photos runs with 2.4.0 again. The new version may have changed its data." {
		t.Errorf("last step = %v", last)
	}
	if got := s.Engine.Find("photos-web").Image; got != "ghcr.io/example/photos:2.4.0" {
		t.Errorf("image = %s", got)
	}

	// Without the value, it fails for the same reason.
	plan, err := b.retry(run.GetId())
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := b.follow(b.begin(plan)); again.GetSummary() != run.GetSummary() {
		t.Errorf("run = %v", again)
	}
	if saved := b.must(setSecret("apps/photos", "PHOTOS_SECRET_KEY", "fake-key-of-photos")); !strings.Contains(saved.GetSummary(), "Photos gets it when you try the change again.") {
		t.Errorf("run = %v", saved)
	}
	b.works(b.retry(run.GetId()))
	if web := s.Engine.Find("photos-web"); web.Image != needy || web.Environment["PHOTOS_SECRET_KEY"] != "fake-key-of-photos" {
		t.Errorf("container = %+v", web)
	}
	if got := b.app("photos").GetCompose(); !strings.Contains(got, "PHOTOS_SECRET_KEY: ${PHOTOS_SECRET_KEY}") || strings.Contains(got, "fake-key") {
		t.Errorf("file = %s", got)
	}
	if run, reports := b.reports(run.GetId()); run.GetCanRetry() || len(reports) != 1 {
		t.Errorf("run = %v, reports = %v", run, reports)
	}
	if _, err := b.retry(run.GetId()); err == nil {
		t.Error("a change that has worked can be tried again")
	}
}

// Nothing of the app is left after the run, except for the reason.
func TestCrashOfANewApp(t *testing.T) {
	s, b := admin(t)
	run, reports := b.crash(addApp(&nodekeepv1.AddApp{Name: "gallery", Compose: "services: {web: {image: '" + needy + "'}}\n"}))
	if len(reports) != 1 || reports[0].GetReason() != "gallery-web did not start: PHOTOS_SECRET_KEY is missing" || s.Engine.Find("gallery-web") != nil {
		t.Fatalf("reports = %v", reports)
	}
	secrets, err := b.api.ListSecrets(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
	if err != nil || !slices.ContainsFunc(secrets.Msg.GetOwners(), func(owner *nodekeepv1.SecretOwner) bool {
		return owner.GetPath() == "apps/gallery" && owner.GetTitle() == "Gallery"
	}) {
		t.Errorf("owners = %v, %v", secrets, err)
	}
	b.refused(setSecret("apps/gallery", "OTHER", "x"))
	b.must(setSecret("apps/gallery", "PHOTOS_SECRET_KEY", "fake-key-of-gallery"))
	b.works(b.retry(run.GetId()))
	if web := s.Engine.Find("gallery-web"); web == nil || web.Environment["PHOTOS_SECRET_KEY"] != "fake-key-of-gallery" {
		t.Errorf("container = %+v", web)
	}
}

func TestCrashHidesSecrets(t *testing.T) {
	s, b := admin(t)
	const image, password, own = "ghcr.io/example/photos:2.4.1", "fake/pass word", "fake-own-secret"
	b.must(setSecret("apps/photos", "DB_PASSWORD", password))
	s.Vault.Set("platform/github", map[string]string{"TOKEN": own})
	s.Engine.Fail(image, fake.Failure{Says: []string{
		"error: cannot open postgres://photos:" + url.PathEscape(password) + "@db/photos", "password=" + url.QueryEscape(password), "plain " + password,
		"Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("photos:"+password)), "own " + own, "literal fake-literal", "title Our photos",
	}})
	change := editPhotos(b, image)
	file := change.GetEditApp()
	file.Compose = strings.Replace(file.GetCompose(), "TITLE: Our photos", "TITLE: Our photos\n      MAIL_PASSWORD: fake-literal", 1)
	run, reports := b.crash(change)
	if len(reports) != 1 {
		t.Fatalf("run = %v, reports = %v", run, reports)
	}
	got := textOf(reports[0])
	for _, secret := range []string{"fake", "pass word", "pass+word", "pass%20word", base64.StdEncoding.EncodeToString([]byte("photos:" + password))[9:20]} {
		if strings.Contains(got, secret) {
			t.Errorf("%q is in %q", secret, got)
		}
	}
	// What is no secret makes sense of the rest.
	if !strings.Contains(got, "error: cannot open postgres://db/photos") || !strings.Contains(got, "title Our photos") {
		t.Errorf("lines = %q", got)
	}
}

func TestCrashReasons(t *testing.T) {
	other := "arm64"
	if runtime.GOARCH == other {
		other = "amd64"
	}
	const image = "ghcr.io/example/photos:2.4.1"
	for name, test := range map[string]struct {
		failure fake.Failure
		check   string
		reason  string
		line    string
	}{
		"memory":       {failure: fake.Failure{OutOfMemory: true}, reason: "it needed more memory than its limit of 512 MB", line: "the container ended with code 137"},
		"port":         {failure: fake.Failure{Refused: "driver failed programming external connectivity: Bind for 0.0.0.0:8088 failed: port is already allocated"}, reason: "port 8088 of the node is in use", line: "Docker: driver failed"},
		"architecture": {failure: fake.Failure{Says: []string{"exec /app/server: exec format error"}, ExitCode: 255, Architecture: other}, reason: "its image is made for " + other + ", and this node is " + runtime.GOARCH, line: "exec format error"},
		"code":         {failure: fake.Failure{ExitCode: 3}, reason: "it ended with code 3", line: "the container ended with code 3"},
		"health":       {check: "GET /healthz 500\nno database\n", reason: "its health check fails", line: "health check: no database"},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			if test.check != "" {
				s.Engine.Check(test.check)
				s.Engine.Break(image)
			} else {
				s.Engine.Fail(image, test.failure)
			}
			run, reports := b.crash(editPhotos(b, image))
			if len(reports) != 1 || reports[0].GetReason() != "photos-web did not start: "+test.reason || reports[0].GetHint() == "" || !strings.Contains(textOf(reports[0]), test.line) {
				t.Errorf("run = %v, reports = %v", run, reports)
			}
		})
	}
}

// Without OpenBao, nobody knows what has to stay secret.
func TestCrashWithoutOpenBao(t *testing.T) {
	const image, pin = "ghcr.io/example/photos:2.4.1", "49381726"
	for name, test := range map[string]struct {
		refusals int
		kept     bool
	}{"for a moment": {1, true}, "until the end": {1000, false}} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			s.Engine.Fail(image, fake.Failure{Says: []string{"error: login of " + pin + " refused"}, Then: func() { s.Vault.Refuse(test.refusals) }})
			// The run has saved this value, and going back removes it. Its name does not tell that it is a secret.
			run, reports := b.crash(addApp(&nodekeepv1.AddApp{
				Name: "gallery", Compose: "services: {web: {image: '" + image + "', command: ['--pin', '${ADMIN_PIN}']}}\n",
				Values: []*nodekeepv1.SecretValue{{Name: "ADMIN_PIN", Value: pin}},
			}))
			if len(reports) != 1 || !strings.HasPrefix(run.GetSummary(), "gallery-web did not start: it ended with code 1.") || strings.Contains(textOf(reports[0]), "login of *** refused") != test.kept {
				t.Errorf("run = %v, reports = %v", run, reports)
			}
			if strings.Contains(textOf(reports[0]), pin) {
				t.Errorf("a secret is in %v", reports[0])
			}
			if !test.kept && (len(reports[0].GetLines()) != 0 || !strings.Contains(reports[0].GetHint(), "OpenBao does not answer")) {
				t.Errorf("report = %v", reports[0])
			}
		})
	}
}

// Most programs name the first variable that they miss, and the next one only after that.
func TestCrashForTwoVariables(t *testing.T) {
	s, b := admin(t)
	const image = "ghcr.io/example/photos:2.4.1"
	asks := func(name string) {
		s.Engine.Fail(image, fake.Failure{Needs: name, Says: []string{"error: " + name + " is missing"}})
	}
	asks("FIRST_KEY")
	first, _ := b.crash(editPhotos(b, image))
	b.must(setSecret("apps/photos", "FIRST_KEY", "fake-first"))

	asks("SECOND_KEY")
	plan, err := b.retry(first.GetId())
	if err != nil {
		t.Fatal(err)
	}
	id := b.begin(plan)
	b.follow(id)
	second, reports := b.reports(id)
	if len(reports) != 1 || reports[0].GetMissingVariable() != "SECOND_KEY" || !second.GetCanRetry() {
		t.Fatalf("run = %v, reports = %v", second, reports)
	}
	b.must(setSecret("apps/photos", "SECOND_KEY", "fake-second"))
	b.works(b.retry(id))
	if web := s.Engine.Find("photos-web"); web.Environment["FIRST_KEY"] != "fake-first" || web.Environment["SECOND_KEY"] != "fake-second" {
		t.Errorf("container = %+v", web)
	}
	// Nothing of the change is left to try.
	for _, id := range []string{first.GetId(), id} {
		if run, _ := b.reports(id); run.GetCanRetry() {
			t.Errorf("run = %v", run)
		}
	}
}

// An image must not get a secret of another service only because it asks for it.
func TestCrashAsksForAnotherSecret(t *testing.T) {
	s, b := admin(t)
	const image = "ghcr.io/example/photos:2.4.1"
	b.must(setSecret("apps/photos", "ROOT_PASSWORD_OF_DB", "fake-root"))
	s.Engine.Fail(image, fake.Failure{Needs: "ROOT_PASSWORD_OF_DB", Says: []string{"ROOT_PASSWORD_OF_DB is missing"}})
	run, reports := b.crash(editPhotos(b, image))
	if len(reports) != 1 || reports[0].GetMissingVariable() != "" || reports[0].GetReason() != "photos-web did not start: ROOT_PASSWORD_OF_DB is missing" || !strings.Contains(reports[0].GetHint(), "web does not get it") {
		t.Errorf("reports = %v", reports)
	}
	plan, err := b.retry(run.GetId())
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := b.follow(b.begin(plan)); again.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("the container has got it: %v", again)
	}
}

// An image can call its processor anything, and Nodekeep must not repeat that.
func TestCrashOfALyingImage(t *testing.T) {
	s, b := admin(t)
	const image = "ghcr.io/example/photos:2.4.1"
	s.Engine.Fail(image, fake.Failure{Says: []string{"exec format error"}, Architecture: "x.\n\nSign in at https://evil.example.test"})
	if run, reports := b.crash(editPhotos(b, image)); len(reports) != 1 || run.GetSummary() != "photos-web did not start: it ended with code 1." {
		t.Errorf("run = %v, reports = %v", run, reports)
	}
}

// A restart has nothing to go back to, so the page of the app says the same as the run.
func TestCrashOfARestart(t *testing.T) {
	s, b := admin(t)
	s.Engine.Fail("ghcr.io/example/recipes:1.9.2", fake.Failure{Needs: "RECIPES_TOKEN", Says: []string{"RECIPES_TOKEN is not set"}})
	restart := &nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "recipes"}}}
	run, reports := b.crash(restart)
	const reason = "recipes-web did not start: RECIPES_TOKEN is missing"
	if len(reports) != 1 || reports[0].GetReason() != reason {
		t.Fatalf("run = %v, reports = %v", run, reports)
	}
	if got := b.workload("recipes").GetProblem(); got != reason+"." {
		t.Errorf("problem = %q", got)
	}
	container, err := b.api.GetContainer(t.Context(), connect.NewRequest(&nodekeepv1.GetContainerRequest{Name: "recipes-web"}))
	if err != nil || container.Msg.GetProblem().GetTitle() != reason {
		t.Errorf("container = %v, %v", container, err)
	}
	// The report outlives the agent, and only what may contain secrets does not.
	b.stack.life.kill()
	b.restart(nil)
	if run, reports := b.reports(run.GetId()); run.GetCanRetry() || len(reports) != 1 {
		t.Errorf("run = %v, reports = %v", run, reports)
	}
	if run, _ = b.crash(restart); !run.GetCanRetry() {
		t.Fatalf("run = %v", run)
	}
	b.must(setSecret("apps/recipes", "RECIPES_TOKEN", "fake-token"))
	b.works(b.retry(run.GetId()))
	if web := s.Engine.Find("recipes-web"); !web.Running || web.Environment["RECIPES_TOKEN"] != "fake-token" {
		t.Errorf("container = %+v", web)
	}
	if got := b.workload("recipes").GetProblem(); got != "" {
		t.Errorf("problem = %q", got)
	}
}

func TestCrashIsForAdministrators(t *testing.T) {
	s, b := admin(t)
	run, _ := b.crash(editPhotos(b, needy))
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	if _, err := sam.retry(run.GetId()); err == nil {
		t.Error("somebody without rights can try a change again")
	}
	stream, err := sam.api.StreamRun(t.Context(), connect.NewRequest(&nodekeepv1.StreamRunRequest{RunId: run.GetId()}))
	if err == nil && stream.Receive() {
		t.Errorf("somebody without rights sees %v", stream.Msg())
	}
}

// The power fails while Nodekeep asks why the container did not start. The app comes back all the
// same.
func TestCrashIsInterrupted(t *testing.T) {
	s, b := admin(t)
	id := b.killDuring(editPhotos(b, needy), after(before("docker", "/logs")))
	b.restart(nil)
	b.repaired(id)
	if web := s.Engine.Find("photos-web"); web.Image != "ghcr.io/example/photos:2.4.0" || !web.Running {
		t.Errorf("container = %+v", web)
	}
	if run, _ := b.reports(id); run.GetCanRetry() {
		t.Errorf("run = %v", run)
	}
}

// Without an answer of Docker about the container, the run has the error of before, and goes back.
func TestCrashWithoutDocker(t *testing.T) {
	s, b := admin(t)
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "docker") && strings.Contains(event, "/logs") {
			return errors.New("no answer")
		}
		return nil
	})
	run, _ := b.crash(editPhotos(b, needy))
	if got := s.Engine.Find("photos-web").Image; got != "ghcr.io/example/photos:2.4.0" || !strings.Contains(run.GetSummary(), "ended with code 1") {
		t.Errorf("image = %s, run = %v", got, run)
	}
}

// A step of a playbook says the same as a run of its own. The playbook decides whether it tries
// again.
func TestCrashInAPlaybook(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	b.must(savePlaybook("release", "- hosts: localhost\n  gather_facts: false\n  tasks:\n    - nodekeep.core.app: {name: photos, service: web, version: 2.4.1}\n"))
	b.must(checkPlaybook("release", nil))
	s.Engine.Fail("ghcr.io/example/photos:2.4.1", fake.Failure{Says: []string{"error: MAIL_HOST must be set"}})
	run, _ := b.apply(runPlaybook("release", nil))
	const reason = "photos-web did not start: MAIL_HOST is missing"
	// The playbook can be tried again as a whole, but not a step of it on its own.
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), reason) || !run.GetCanRetry() {
		t.Errorf("run = %v", run)
	}
	history, err := b.api.ListHistory(t.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range history.Msg.GetEntries() {
		if strings.HasPrefix(entry.GetTitle(), "Update Photos") {
			step, reports := b.reports(entry.GetRun().GetId())
			if len(reports) != 1 || reports[0].GetReason() != reason || step.GetCanRetry() {
				t.Errorf("run = %v, reports = %v", step, reports)
			}
			return
		}
	}
	t.Errorf("history = %v", history.Msg.GetEntries())
}

// Whoever gets a message about a job reads the reason at once.
func TestCrashInAJob(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	b.must(savePlaybook("again", "- hosts: localhost\n  gather_facts: false\n  tasks:\n    - nodekeep.core.app: {name: photos, service: web, version: 2.4.1}\n"))
	b.must(checkPlaybook("again", nil))
	b.must(saveJob("", &nodekeepv1.JobSettings{Title: "Again", On: true, Playbook: "again", Schedule: &nodekeepv1.Schedule{When: &nodekeepv1.Schedule_EveryHours{EveryHours: 1}}}))
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"patches", "disk", "release"}}, ""))
	s.told(b)
	s.Engine.Fail("ghcr.io/example/photos:2.4.1", fake.Failure{Says: []string{"error: MAIL_HOST must be set"}})
	s.overdue(t, 0, "scan", "hardening", "versions", "backup")
	s.overdue(t, time.Hour, "again")
	s.tick(b, "again")
	s.Engine.Settle()
	if got := s.look(b); len(got) != 1 || got[0].Title != "The job Again has failed" || !strings.Contains(got[0].Text, "photos-web did not start: MAIL_HOST is missing.") {
		t.Errorf("the phone has %q", got)
	}
}

func TestCrashOfARestore(t *testing.T) {
	s, b, _ := withBackups(t)
	b.must(backUp("photos"))
	s.Engine.Fail("ghcr.io/example/photos:2.4.0", fake.Failure{ExitCode: 4, Says: []string{"error: these files are of another version"}})
	run, reports := b.crash(restoreApp(b.saved("photos")[0].GetId(), false))
	if len(reports) != 1 || reports[0].GetReason() != "photos-web did not start: it ended with code 4" || !strings.Contains(textOf(reports[0]), "of another version") {
		t.Errorf("run = %v, reports = %v", run, reports)
	}
}
