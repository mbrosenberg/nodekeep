package stack

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"modernc.org/sqlite"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	opsRelease  = "example/ops/deploy/release.yml"
	deployToken = "apps/recipes/DEPLOY_TOKEN"
)

func (b *browser) repositoryPlaybooks(repository, ref string) (*nodekeepv1.ListRepositoryPlaybooksResponse, error) {
	response, err := b.api.ListRepositoryPlaybooks(b.Context(), connect.NewRequest(&nodekeepv1.ListRepositoryPlaybooksRequest{Source: &nodekeepv1.AppSource{Repository: repository, Ref: ref}}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

func (b *browser) readFile(repository, path string) (*nodekeepv1.ReadPlaybookResponse, error) {
	response, err := b.api.ReadPlaybook(b.Context(), connect.NewRequest(&nodekeepv1.ReadPlaybookRequest{Source: &nodekeepv1.AppSource{Repository: repository}, Path: path}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

// copyOf returns the change that saves a file from GitHub as somebody has seen it.
func (b *browser) copyOf(name, repository, path string) *nodekeepv1.SavePlaybook {
	b.Helper()
	file, err := b.readFile(repository, path)
	if err != nil {
		b.Fatal(err)
	}
	return &nodekeepv1.SavePlaybook{Name: name, New: true, Source: file.GetSource(), Path: path, Commit: file.GetCommit(), Secrets: file.GetSecrets()}
}

func save(request *nodekeepv1.SavePlaybook) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SavePlaybook{SavePlaybook: request}}
}

func updatePlaybook(name, commit string, secrets ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_UpdatePlaybook{UpdatePlaybook: &nodekeepv1.UpdatePlaybook{Name: name, Commit: commit, Secrets: secrets}}}
}

// publish changes a file on GitHub.
func (s *Stack) publish(file, content string, at time.Time) {
	s.Internet.Files[file], s.Internet.Changed[file] = content, at
}

func TestChoosePlaybookOnGitHub(t *testing.T) {
	s, b := admin(t)
	look := func() {
		t.Helper()
		branches, err := b.api.ListRepositoryBranches(t.Context(), connect.NewRequest(&nodekeepv1.ListRepositoryBranchesRequest{Repository: "https://github.com/example/ops.git"}))
		if err != nil || branches.Msg.GetRepository() != "example/ops" || strings.Join(branches.Msg.GetBranches(), " ") != "main next" || branches.Msg.GetMore() {
			t.Errorf("branches = %v, %v", branches, err)
		}
		found, err := b.repositoryPlaybooks("example/ops", "")
		if err != nil {
			t.Fatal(err)
		}
		var list []string
		for _, item := range found.GetPlaybooks() {
			list = append(list, fmt.Sprintf("%s: %s, %d, %s", item.GetPath(), item.GetTitle(), item.GetTaskCount(), item.GetProblem()))
		}
		want := `deploy/release.yml: Release Recipes, 5, 
deploy/restart-in-order.yml: Restart the apps in order, 4, 
deploy/web-server.yml: Set up the web server, 0, Roles is not possible, because a playbook here is one file.
maintenance/empty-import.yml: Empty an import folder, 3, 
maintenance/renew-thumbnails.yml: Renew the thumbnails, 2, `
		if got := strings.Join(list, "\n"); got != want || found.GetSource().GetRef() != "main" || found.GetIncomplete() != "" {
			t.Errorf("playbooks in %v, %q:\n%s", found.GetSource(), found.GetIncomplete(), got)
		}
	}
	look() // A public repository needs no token.
	if _, err := b.repositoryPlaybooks("example/budget", ""); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("a private repository without a token: %v", err)
	}
	b.must(setSecret("platform/github", "TOKEN", fake.Token))
	look()
	if found, err := b.repositoryPlaybooks("example/budget", "main"); err != nil || len(found.GetPlaybooks()) != 0 {
		t.Errorf("a repository without playbooks: %v, %v", found, err)
	}
	for _, ref := range []string{"nothing", "a b", "../../user", "a\u202eb"} {
		if _, err := b.repositoryPlaybooks("example/ops", ref); !isRefusal(err) {
			t.Errorf("the branch %q: %v", ref, err)
		}
	}

	file, err := b.readFile("example/ops", "deploy/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	if file.GetCommit() == "" || file.GetCommitTime().AsTime().Day() != 12 || file.GetUrl() != "https://github.com/example/ops/blob/main/deploy/release.yml" || strings.Join(file.GetSecrets(), " ") != deployToken || file.GetComputesSecrets() {
		t.Errorf("file = %v", file)
	}
	effects := []nodekeepv1.TaskEffect{0, nodekeepv1.TaskEffect_TASK_EFFECT_GOES_BACK, 0, nodekeepv1.TaskEffect_TASK_EFFECT_STAYS, 0}
	for i, task := range file.GetTasks() {
		if task.GetEffect() != effects[i] || (task.GetWaitSeconds() > 0) != (i == 2) {
			t.Errorf("task %d = %v", i, task)
		}
	}
	for path, want := range map[string]string{"deploy/other.yml": "There is no file", "README.md": "Enter the path", "../../../user.yml": "There is no file"} {
		if _, err := b.readFile("example/ops", path); !isRefusal(err) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", path, err)
		}
	}
	// A token that has ended is not in the way of a public repository, and the reason for a private one.
	s.Internet.Revoked = true
	look()
	if _, err := b.readFile("example/ops", "deploy/release.yml"); err != nil {
		t.Errorf("a file with a token that has ended: %v", err)
	}
	if _, err := b.repositoryPlaybooks("example/budget", ""); connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), "does not accept the access") {
		t.Errorf("a private repository with a token that has ended: %v", err)
	}
	s.Internet.Revoked = false

	s.Internet.Limited = true
	if _, err := b.repositoryPlaybooks("example/ops", ""); !isRefusal(err) || !strings.Contains(err.Error(), "no more requests") {
		t.Errorf("without more requests: %v", err)
	}

	sam := signInFrom(t, s, fake.Sam, "192.168.1.8", "Safari")
	if _, err := sam.repositoryPlaybooks("example/ops", ""); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("somebody else sees repositories: %v", err)
	}
	if _, err := sam.api.ListRepositoryBranches(t.Context(), connect.NewRequest(&nodekeepv1.ListRepositoryBranchesRequest{Repository: "example/ops"})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("somebody else sees branches: %v", err)
	}
}

// TestStrangeRepository looks at files that nobody has written for Nodekeep.
func TestStrangeRepository(t *testing.T) {
	s, b := admin(t)
	s.Internet.Files = map[string]string{
		"example/strange/bomb.yml":     "- hosts: localhost\n  tasks: &a [{block: *a}]\n",
		"example/strange/binary.yml":   "- hosts: \xff\xfe\n",
		"example/strange/large.yml":    "- hosts: localhost\n  tasks: [{ping: }]\n" + strings.Repeat("# much\n", 20_000),
		"example/strange/empty.yml":    "",
		"example/strange/markup.yml":   "- name: \"<img src=x>\\e[31m\\nred\"\n  hosts: localhost\n  tasks: [{ping: }]\n",
		"example/strange/a%2f #?.yaml": "- hosts: localhost\n  tasks: [{ping: }]\n",
		"example/strange/x\u202e.yml":  "- hosts: localhost\n  tasks: [{ping: }]\n",
	}
	found, err := b.repositoryPlaybooks("example/strange", "")
	if err != nil {
		t.Fatal(err)
	}
	list := map[string]*nodekeepv1.RepositoryPlaybook{}
	for _, item := range found.GetPlaybooks() {
		list[item.GetPath()] = item
	}
	if len(list) != 3 || !strings.Contains(list["bomb.yml"].GetProblem(), "repeats too much") || list["markup.yml"].GetTitle() != "<img src=x> red" || list["a%2f #?.yaml"].GetTaskCount() != 1 {
		t.Errorf("playbooks = %v", found.GetPlaybooks())
	}
	b.must(save(b.copyOf("odd", "example/strange", "a%2f #?.yaml")))
	for path, want := range map[string]string{"binary.yml": "not a text", "large.yml": "64 KB"} {
		if _, err := b.readFile("example/strange", path); !isRefusal(err) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", path, err)
		}
	}
	for i := range 150 {
		s.Internet.Files[fmt.Sprintf("example/strange/many/%d.yml", i)] = fmt.Sprintf("- hosts: localhost\n  tasks: [{ping: }] # %d\n", i)
	}
	if found, err = b.repositoryPlaybooks("example/strange", ""); err != nil || len(found.GetPlaybooks()) < 90 || len(found.GetPlaybooks()) > 100 || !strings.Contains(found.GetIncomplete(), "has read 100 of the 15") {
		t.Errorf("%d playbooks, %q, %v", len(found.GetPlaybooks()), found.GetIncomplete(), err)
	}
}

// TestNewerPlaybook follows a copy of a file on GitHub until it has the newer one, and back.
func TestNewerPlaybook(t *testing.T) {
	s, b := admin(t)
	yesterday := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	s.publish(opsRelease, fake.ReleaseRecipesBefore, yesterday.Add(-300*time.Hour))
	request := b.copyOf("release-recipes", "example/ops", "deploy/release.yml")
	request.Secrets = nil
	if got := b.refused(save(request)); !strings.Contains(got, deployToken) {
		t.Errorf("without a yes to the secret: %s", got)
	}
	request.Secrets = []string{deployToken}
	s.publish(opsRelease, fake.ReleaseRecipesBefore+"# another\n", yesterday)
	if got := b.refused(save(request)); !strings.Contains(got, "changed on GitHub since") {
		t.Errorf("another file than the one that was seen: %s", got)
	}
	s.publish(opsRelease, fake.ReleaseRecipesBefore, yesterday.Add(-300*time.Hour))
	b.must(save(request))
	got := b.playbook("release-recipes")
	if origin := got.GetPlaybook().GetOrigin(); origin.GetCommit() != request.GetCommit() || origin.GetLookTime() == nil || origin.GetNewerTime() != nil || len(got.GetTasks()) != 5 || got.GetNewer() != nil {
		t.Errorf("playbook = %v", got)
	}
	if got := b.plan(checkPlaybook("release-recipes", nil)); len(got.GetWarnings()) != 0 {
		t.Errorf("plan = %v", got)
	}
	b.must(checkPlaybook("release-recipes", nil))
	b.must(saveJob("", &nodekeepv1.JobSettings{Title: "Release", On: true, Playbook: "release-recipes", Schedule: daily("06:00"), Variables: map[string]string{"wait": "90"}}))
	b.refused(updatePlaybook("release-recipes", request.GetCommit()))

	// The job that looks every hour finds it, without a run.
	more := strings.Replace(fake.ReleaseRecipes, "title: Recipes runs", "title: \"{{ lookup('nodekeep.core.secret', 'apps/photos/DB_PASSWORD') }}\" # runs", 1)
	s.publish(opsRelease, more, yesterday)
	s.overdue(t, 0, "scan", "hardening", "backup")
	s.overdue(t, 2*time.Hour, "versions")
	s.tick(b, "versions")
	got = b.playbook("release-recipes")
	newer := got.GetNewer()
	if !got.GetPlaybook().GetOrigin().GetNewerTime().AsTime().Equal(yesterday) || !newer.GetCommitTime().AsTime().Equal(yesterday) || strings.Join(newer.GetNewSecrets(), " ") != "apps/photos/DB_PASSWORD" || newer.GetProblem() != "" || newer.GetChangeCount() != 7 {
		t.Errorf("newer = %v", newer)
	}
	if first := newer.GetLines()[3]; first.GetBefore() != 6 || first.GetAfter() != 0 || first.GetText() != "    wait: 60" {
		t.Errorf("lines = %v", newer.GetLines())
	}
	if got.GetPlaybook().GetVersion() != 1 || strings.Contains(got.GetContent(), "180") {
		t.Error("the newer file has come by itself")
	}
	if got := b.refused(updatePlaybook("release-recipes", request.GetCommit())); !strings.Contains(got, "changed again") {
		t.Errorf("another file than the one that was seen: %s", got)
	}
	if got := b.refused(updatePlaybook("release-recipes", newer.GetCommit())); !strings.Contains(got, "apps/photos/DB_PASSWORD") {
		t.Errorf("without a yes to the new secret: %s", got)
	}

	// What is known stays if GitHub does not answer, and the update does not need it.
	s.Internet.Limited = true
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	got = b.playbook("release-recipes")
	if origin := got.GetPlaybook().GetOrigin(); origin.GetNewerTime() == nil || !strings.Contains(origin.GetProblem(), "no more requests") {
		t.Errorf("origin = %v", origin)
	}
	plan := b.plan(updatePlaybook("release-recipes", newer.GetCommit(), "apps/photos/DB_PASSWORD"))
	if plan.GetTitle() != "Update the playbook release-recipes" || !strings.Contains(strings.Join(plan.GetWarnings(), " "), "The job Release runs this version once it is checked.") {
		t.Errorf("plan = %v", plan)
	}
	other := b.plan(updatePlaybook("release-recipes", newer.GetCommit(), "apps/photos/DB_PASSWORD"))
	run := b.finish(plan)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !run.GetCanUndo() {
		t.Fatalf("run = %v", run)
	}
	if run := b.finish(other); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("the same update a second time: %v", run)
	}
	got = b.playbook("release-recipes")
	if got.GetContent() != more || got.GetNewer() != nil || got.GetPlaybook().GetCheck() != nil || got.GetPlaybook().GetOrigin().GetCommit() != newer.GetCommit() {
		t.Errorf("playbook = %v", got)
	}
	s.Internet.Limited = false

	// The undo brings the version back that somebody has checked, and the job can run it.
	// That is so too if somebody has checked the newer one meanwhile.
	b.must(checkPlaybook("release-recipes", nil))
	b.undo(run)
	got = b.playbook("release-recipes")
	if got.GetPlaybook().GetVersion() != 3 || got.GetContent() != fake.ReleaseRecipesBefore || got.GetPlaybook().GetCheck() == nil || got.GetPlaybook().GetOrigin().GetCommit() != request.GetCommit() || got.GetNewer().GetCommit() != newer.GetCommit() {
		t.Errorf("playbook = %v", got)
	}

	b.must(runPlaybook("release-recipes", nil))

	// A hidden end of a line shows in no comparison.
	s.publish(opsRelease, more+"# fix a typo\u2028    - {name: tidy, ansible.builtin.command: reboot}\n", time.Now())
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	if newer := b.playbook("release-recipes").GetNewer(); !strings.Contains(newer.GetProblem(), "begins a new line") {
		t.Errorf("newer = %v", newer)
	}

	// Nodekeep says why there is nothing newer to get.
	s.publish(opsRelease, strings.Replace(more, "wait", "patience", -1), time.Now())
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	if got := b.refused(updatePlaybook("release-recipes", b.playbook("release-recipes").GetNewer().GetCommit(), "apps/photos/DB_PASSWORD")); !strings.Contains(got, "needs a variable that is gone") {
		t.Errorf("without the variable of the job: %s", got)
	}
	s.publish(opsRelease, "services: {}\n", time.Now())
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	if newer := b.playbook("release-recipes").GetNewer(); newer.GetProblem() == "" {
		t.Errorf("newer = %v", newer)
	} else if got := b.refused(updatePlaybook("release-recipes", newer.GetCommit())); !strings.Contains(got, "list of plays") {
		t.Errorf("a file that is no playbook any more: %s", got)
	}
	delete(s.Internet.Files, opsRelease)
	for range 2 { // It is the same as long as nobody changes the repository.
		b.scan(&nodekeepv1.Scan{VersionsOnly: true})
		if origin := b.playbook("release-recipes").GetPlaybook().GetOrigin(); origin.GetProblem() != "There is no file deploy/release.yml in main of example/ops." || origin.GetNewerTime() != nil {
			t.Errorf("origin = %v", origin)
		}
	}
}

// TestRemovedCopyComesBack checks that the undo of a removal knows the commit, and that a playbook
// that is written here has nothing to do with GitHub.
func TestRemovedCopyComesBack(t *testing.T) {
	_, b := admin(t)
	b.must(save(b.copyOf("restart", "example/ops", "deploy/restart-in-order.yml")))
	before := b.playbook("restart").GetPlaybook().GetOrigin().GetCommit()
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePlaybook{RemovePlaybook: &nodekeepv1.RemovePlaybook{Name: "restart"}}})
	b.undo(run)
	if got := b.playbook("restart").GetPlaybook().GetOrigin().GetCommit(); got == "" || got != before {
		t.Errorf("commit = %q, want %q", got, before)
	}
	b.refused(save(&nodekeepv1.SavePlaybook{Name: "restart", Version: 9}))
	b.refused(updatePlaybook("nothing", "x"))
	first := b.must(savePlaybook("mine", "- hosts: localhost\n  tasks: [{ping: }]\n"))
	b.refused(updatePlaybook("mine", "x"))
	if origin := b.playbook("mine").GetPlaybook().GetOrigin(); origin != nil {
		t.Errorf("origin = %v", origin)
	}
	b.undo(first)
	if _, err := b.api.GetPlaybook(t.Context(), connect.NewRequest(&nodekeepv1.GetPlaybookRequest{Name: "mine"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("the undo leaves a new playbook: %v", err)
	}

}

// storedBefore saves a copy as an earlier version of Nodekeep did, which did not store the commit.
func (s *Stack) storedBefore(t *testing.T, name, file, content string) {
	t.Helper()
	parts := strings.SplitN(file, "/", 3)
	if err := store.Save(t.Context(), s.Store, "Alex Example", "playbook", name, map[string]any{
		"content": content, "source": map[string]string{"repository": parts[0] + "/" + parts[1], "ref": "main"}, "path": parts[2],
	}); err != nil {
		t.Fatal(err)
	}
}

// TestCopyWithoutCommit finds newer files for copies of an earlier version of Nodekeep, whatever
// the dates of the commits are.
func TestCopyWithoutCommit(t *testing.T) {
	const file = "example/ops/maintenance/empty-import.yml"
	s, b := admin(t)
	look := func() *nodekeepv1.GetPlaybookResponse {
		t.Helper()
		b.scan(&nodekeepv1.Scan{VersionsOnly: true})
		return b.playbook("import")
	}
	content := s.Internet.Files[file]
	s.storedBefore(t, "import", file, content)
	if got := look(); got.GetNewer() != nil || got.GetPlaybook().GetOrigin().GetProblem() != "" || got.GetPlaybook().GetOrigin().GetLookTime() == nil {
		t.Errorf("playbook = %v", got.GetPlaybook())
	}
	// It was made before the copy, and has come to the branch only now.
	s.publish(file, content+"# newer\n", time.Now().Add(-time.Hour))
	newer := look().GetNewer()
	if newer.GetChangeCount() != 1 {
		t.Fatalf("newer = %v", newer)
	}
	run := b.must(updatePlaybook("import", newer.GetCommit()))
	if got := b.playbook("import"); got.GetPlaybook().GetOrigin().GetCommit() != newer.GetCommit() || got.GetNewer() != nil {
		t.Errorf("playbook = %v", got.GetPlaybook())
	}
	b.undo(run)
	if got := b.playbook("import"); got.GetContent() != content || got.GetNewer().GetCommit() != newer.GetCommit() {
		t.Errorf("the undo forgets the newer file: %v", got.GetNewer())
	}
	if got := look(); got.GetNewer().GetCommit() != newer.GetCommit() {
		t.Errorf("newer = %v", got.GetNewer())
	}

	// Somebody has changed this copy before Nodekeep has looked for the first time.
	s.storedBefore(t, "mine", file, content+"# mine\n")
	look()
	if got := b.playbook("mine"); got.GetNewer() != nil {
		t.Errorf("newer = %v", got.GetNewer())
	}
	s.publish(file, content+"# newest\n", time.Now().Add(-time.Minute))
	look()
	if got := b.playbook("mine"); got.GetNewer() == nil {
		t.Error("the change after the first look is not there")
	}
}

// TestChangedCopy follows a copy that somebody has changed here.
func TestChangedCopy(t *testing.T) {
	const file = "example/ops/deploy/restart-in-order.yml"
	s, b := admin(t)
	content := s.Internet.Files[file]
	request := b.copyOf("restart", "example/ops", "deploy/restart-in-order.yml")
	b.must(save(request))
	edit := &nodekeepv1.SavePlaybook{Name: "restart", Source: request.GetSource(), Path: request.GetPath(), Content: content + "# mine\n"}
	b.must(save(edit))
	look := func(name string) *nodekeepv1.GetPlaybookResponse {
		t.Helper()
		b.scan(&nodekeepv1.Scan{VersionsOnly: true})
		return b.playbook(name)
	}
	if got := look("restart"); got.GetNewer() != nil || got.GetPlaybook().GetOrigin().GetCommit() != "" {
		t.Errorf("playbook = %v", got)
	}
	// This one is changed before it is saved for the first time.
	fresh := &nodekeepv1.SavePlaybook{Name: "fresh", New: true, Source: request.GetSource(), Path: request.GetPath(), Commit: request.GetCommit(), Content: content + "# mine\n"}
	s.publish(file, content+"# newer\n", time.Now().Add(-100*time.Hour))
	b.must(save(fresh))
	for _, name := range []string{"restart", "fresh"} {
		got := look(name)
		if got.GetContent() != content+"# mine\n" || got.GetPlaybook().GetOrigin().GetCommit() != "" || got.GetNewer().GetChangeCount() != 2 {
			t.Errorf("%s = %v", name, got)
		}
	}
}

// TestLooksAreFew checks that several playbooks of a branch take one request as long as nobody has
// changed it, because GitHub answers only some in an hour.
func TestLooksAreFew(t *testing.T) {
	s, b := admin(t)
	b.must(save(b.copyOf("release", "example/ops", "deploy/release.yml")))
	b.must(save(b.copyOf("restart", "example/ops", "deploy/restart-in-order.yml")))
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	before := s.Internet.Looks("example/ops")
	for range 3 {
		b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	}
	if looks := s.Internet.Looks("example/ops") - before; looks != 3 {
		t.Errorf("3 searches took %d requests", looks)
	}
}

// TestPlaybookThatCannotRunAnyMore keeps the page about the playbooks, also with one that an
// earlier version of Nodekeep has accepted.
func TestPlaybookThatCannotRunAnyMore(t *testing.T) {
	s, b := admin(t)
	s.storedBefore(t, "odd", "example/ops/odd.yml", "- name: Odd\n  hosts: localhost\n  tasks:\n    - \"<<\": {command: ls}\n")
	list, err := b.api.ListPlaybooks(t.Context(), connect.NewRequest(&nodekeepv1.ListPlaybooksRequest{}))
	if err != nil || len(list.Msg.GetPlaybooks()) != 1 || list.Msg.GetPlaybooks()[0].GetDescription() != "Odd" {
		t.Errorf("playbooks = %v, %v", list, err)
	}
	if got := b.playbook("odd"); !strings.Contains(got.GetContent(), "command: ls") {
		t.Errorf("playbook = %v", got)
	}
	if got := b.refused(checkPlaybook("odd", nil)); !strings.Contains(got, "not the name of a module") {
		t.Errorf("a check: %s", got)
	}
}

// stops has who ends an agent whose database calls stop_here, by the folder of its files.
var stops sync.Map

// Only connections that open later know the function.
func init() {
	sqlite.MustRegisterScalarFunction("stop_here", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if stop, ok := stops.Load(args[0]); ok {
			stop.(func())()
		}
		return nil, errKilled
	})
}

// killedWhen ends the agent during a change, at the moment when its database has done something
// such as "AFTER INSERT ON documents", and starts it again.
func (b *browser) killedWhen(change *nodekeepv1.Change, moment string) store.Run {
	b.Helper()
	s := b.stack
	trigger := func(statement string) {
		b.Helper()
		database, err := sql.Open("sqlite", filepath.Join(s.dir, "nodekeep.db")+"?_pragma=busy_timeout(5000)")
		if err != nil {
			b.Fatal(err)
		}
		defer database.Close()
		if _, err := database.Exec(statement); err != nil {
			b.Fatal(err)
		}
	}
	plan, life, begun := b.plan(change), s.life, make(chan struct{})
	stops.Store(s.dir, func() {
		<-begun
		life.kill()
	})
	defer stops.Delete(s.dir)
	trigger("CREATE TRIGGER stop_here " + moment + " BEGIN SELECT stop_here('" + s.dir + "'); END")
	id := b.begin(plan)
	close(begun)
	select {
	case <-life.killed:
	case <-time.After(time.Minute):
		b.Fatal("the moment does not come")
	}
	trigger("DROP TRIGGER stop_here")
	b.restart(nil)
	return b.repaired(id)
}

// TestSavePlaybookIsInterrupted ends the agent at each write of a change. There is either the whole
// new version or the one from before, and nothing older is offered as newer.
func TestSavePlaybookIsInterrupted(t *testing.T) {
	const newest = fake.ReleaseRecipesBefore + "# newest\n"
	day := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	for name, test := range map[string]struct {
		moment string
		saved  bool
	}{
		"Before the version": {"BEFORE INSERT ON documents", false},
		"After the version":  {"AFTER INSERT ON documents", false},
		"With what is known": {"BEFORE UPDATE ON facts", false},
		"After the step":     {"BEFORE UPDATE ON runs WHEN EXISTS (SELECT 1 FROM documents WHERE kind = 'playbook' AND version = WANTED)", true},
	} {
		for _, kind := range []string{"Save", "Update", "Undo"} {
			if kind != "Save" && test.moment == "BEFORE UPDATE ON facts" {
				continue // Only Save looks at GitHub, and an undo has a fact of its own.
			}
			t.Run(kind+"/"+name, func(t *testing.T) {
				s, b := admin(t)
				s.publish(opsRelease, fake.ReleaseRecipesBefore, day)
				first := b.copyOf("release", "example/ops", "deploy/release.yml")
				b.must(save(first))
				b.must(checkPlaybook("release", nil))
				// Nodekeep knows of a second file when the third one comes.
				s.publish(opsRelease, fake.ReleaseRecipes, day.Add(time.Hour))
				b.scan(&nodekeepv1.Scan{VersionsOnly: true})
				second := b.playbook("release").GetNewer().GetCommit()
				before, after, version := fake.ReleaseRecipesBefore, fake.ReleaseRecipes, 2
				var change *nodekeepv1.Change
				switch kind {
				case "Save":
					s.publish(opsRelease, newest, day.Add(2*time.Hour))
					request := b.copyOf("release", "example/ops", "deploy/release.yml")
					request.New = false
					change, after = save(request), newest
				case "Update":
					change = updatePlaybook("release", second)
				case "Undo":
					run := b.must(updatePlaybook("release", second))
					b.must(checkPlaybook("release", nil))
					change = &nodekeepv1.Change{Change: &nodekeepv1.Change_UndoRun{UndoRun: &nodekeepv1.UndoRun{RunId: run.GetId()}}}
					before, after, version = after, before, 3
				}
				run := b.killedWhen(change, strings.Replace(test.moment, "WANTED", strconv.Itoa(version), 1))
				got, want := b.playbook("release"), before
				if test.saved {
					want = after
				}
				if got.GetContent() != want || run.Status != store.RunFailed {
					t.Errorf("run = %+v, playbook = %v", run, got)
				}
				newer := want == fake.ReleaseRecipesBefore
				if (got.GetNewer() != nil) != newer || newer && got.GetNewer().GetCommit() != second {
					t.Errorf("newer = %v", got.GetNewer())
				}
				if checked := got.GetPlaybook().GetCheck() != nil; checked != (kind == "Undo" || !test.saved) {
					t.Errorf("check = %v", got.GetPlaybook().GetCheck())
				}
				if !test.saved {
					b.must(change) // It works a second time.
				}
			})
		}
	}
}

// TestLookDuringSave checks that a look at GitHub that takes long does not bring back what was known
// before somebody has saved a newer file.
func TestLookDuringSave(t *testing.T) {
	s, b := admin(t)
	b.must(save(b.copyOf("release", "example/ops", "deploy/release.yml")))
	documents, err := s.Store.Documents(t.Context(), "playbook")
	if err != nil {
		t.Fatal(err)
	}
	old, err := store.Fact[map[string]any](t.Context(), s.Store, "playbook_news", "release")
	if err != nil {
		t.Fatal(err)
	}
	s.publish(opsRelease, fake.ReleaseRecipes+"# newer\n", time.Now())
	request := b.copyOf("release", "example/ops", "deploy/release.yml")
	request.New = false
	b.must(save(request))
	if err := s.Store.SaveFactOf(t.Context(), documents[0], "playbook_news", old); err != nil {
		t.Fatal(err)
	}
	if got := b.playbook("release"); got.GetNewer() != nil {
		t.Errorf("an older file is there as a newer one: %v", got.GetNewer())
	}
}

// TestPlaybookReadsOnlyItsSecrets runs playbooks that read a secret, with the real Ansible.
func TestPlaybookReadsOnlyItsSecrets(t *testing.T) {
	s, b := admin(t)
	s.Host.Ansible = true
	read := func(term string) string {
		return "- hosts: localhost\n  gather_facts: false\n  vars: {app: photos}\n  tasks:\n    - name: Read it\n      ansible.builtin.debug: {msg: \"{{ lookup('nodekeep.core.secret', " + term + ") | length }} letters\"}\n"
	}
	s.publish("example/ops/named.yml", read("'apps/photos/DB_PASSWORD'"), time.Now())
	s.publish("example/ops/computed.yml", read("'apps/' ~ app ~ '/DB_PASSWORD'"), time.Now())
	b.must(save(b.copyOf("named", "example/ops", "named.yml")))
	computed := b.copyOf("computed", "example/ops", "computed.yml")
	if plan := b.plan(save(computed)); !strings.Contains(strings.Join(plan.GetWarnings(), " "), "works out the name of a secret") {
		t.Errorf("plan = %v", plan)
	}
	b.must(save(computed))
	b.must(checkPlaybook("named", nil))
	run, lines := b.apply(checkPlaybook("computed", nil))
	if log := strings.Join(lines, "\n"); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(log, "only the secrets that its file names") {
		t.Errorf("run = %v, log:\n%s", run, log)
	}
	history, err := b.api.ListHistory(t.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{Query: "does not name this secret"}))
	if err != nil || len(history.Msg.GetEntries()) == 0 || !history.Msg.GetEntries()[0].GetDenied() {
		t.Errorf("history = %v, %v", history, err)
	}
	// The secret itself says who reads it.
	secret, err := b.api.GetSecret(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretRequest{Path: "apps/photos", Name: "DB_PASSWORD"}))
	if err != nil || !slices.Equal(secret.Msg.GetSecret().GetPlaybooks(), []string{"named"}) {
		t.Errorf("secret = %v, %v", secret, err)
	}
	// What somebody has written here has no limit.
	b.must(savePlaybook("own", read("'apps/' ~ app ~ '/DB_PASSWORD'")))
	b.must(checkPlaybook("own", nil))
}
