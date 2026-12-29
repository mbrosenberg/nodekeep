package gitops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
)

func TestWithTag(t *testing.T) {
	t.Parallel()
	for reference, want := range map[string]string{
		"demo/app:1.8.0":                         "demo/app:2.0.0",
		"demo/app":                               "demo/app:2.0.0",
		"nginx:1.27-alpine":                      "nginx:2.0.0",
		"registry.example.net:5000/team/app:1.8": "registry.example.net:5000/team/app:2.0.0",
		"registry.example.net:5000/team/app":     "registry.example.net:5000/team/app:2.0.0",
		"docker.io/library/nginx:latest":         "docker.io/library/nginx:2.0.0",
	} {
		if got, err := withTag(reference, "2.0.0"); err != nil || got != want {
			t.Errorf("withTag(%q) = %q, %v, want %q", reference, got, err, want)
		}
	}
	for _, reference := range []string{"demo/app@sha256:" + strings.Repeat("a", 64), "demo/app:1.8.0@sha256:" + strings.Repeat("a", 64)} {
		if got, err := withTag(reference, "2.0.0"); err == nil {
			t.Errorf("withTag(%q) = %q, want an error", reference, got)
		}
	}
}

func TestValidTag(t *testing.T) {
	t.Parallel()
	for tag, want := range map[string]bool{
		"1.8.1": true, "v2": true, "latest": true, "17-alpine": true, "_internal": true, strings.Repeat("a", 128): true,
		"": false, strings.Repeat("a", 129): false, ".hidden": false, "-rf": false, "--upload-pack=x": false,
		"1.8.1 ": false, "1.8.1\n": false, "1.8.1;id": false, "$(id)": false, "`id`": false, "a/b": false, "a:b": false, "a@b": false,
		"1.8.1\nimage: evil": false, "é": false,
	} {
		if got := validTag.MatchString(tag); got != want {
			t.Errorf("validTag matches %q = %t, want %t", tag, got, want)
		}
	}
}

func TestRewriteImage(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ content, want string }{
		"plain": {
			"services:\n  web:\n    image: demo/app:1.8.0\n    ports: ['80:80']\n",
			"services:\n  web:\n    image: demo/app:1.9.0\n    ports: ['80:80']\n",
		},
		"comments and other services": {
			"# Docs\nservices:\n  db:\n    image: demo/app:1.8.0 # the same image\n  web:\n    image: demo/app:1.8.0   # pinned by Alex\n",
			"# Docs\nservices:\n  db:\n    image: demo/app:1.8.0 # the same image\n  web:\n    image: demo/app:1.9.0   # pinned by Alex\n",
		},
		"double quotes":       {"services:\n  web:\n    image: \"demo/app:1.8.0\"\n", "services:\n  web:\n    image: \"demo/app:1.9.0\"\n"},
		"single quotes":       {"services:\n  web:\n    image: 'demo/app:1.8.0'\n", "services:\n  web:\n    image: 'demo/app:1.9.0'\n"},
		"no tag":              {"services:\n  web:\n    image: demo/app\n", "services:\n  web:\n    image: demo/app:1.9.0\n"},
		"a registry":          {"services:\n  web:\n    image: registry.example.net:5000/demo/app:1.8.0\n", "services:\n  web:\n    image: registry.example.net:5000/demo/app:1.9.0\n"},
		"a flow mapping":      {"services: {web: {image: demo/app:1.8.0, restart: always}}\n", "services: {web: {image: demo/app:1.9.0, restart: always}}\n"},
		"other characters":    {"services:\n  web: {labels: {title: \"Café ☕\"}, image: demo/app:1.8.0}\n", "services:\n  web: {labels: {title: \"Café ☕\"}, image: demo/app:1.9.0}\n"},
		"line breaks of DOS":  {"services:\r\n  web:\r\n    image: demo/app:1.8.0\r\n", "services:\r\n  web:\r\n    image: demo/app:1.9.0\r\n"},
		"no final line break": {"services:\n  web:\n    image: demo/app:1.8.0", "services:\n  web:\n    image: demo/app:1.9.0"},
		"the tag in the name": {"services:\n  web:\n    image: 1.8.0/1.8.0:1.8.0\n", "services:\n  web:\n    image: 1.8.0/1.8.0:1.9.0\n"},
	} {
		updated, line, current, proposed, err := rewriteImage([]byte(tt.content), "web", "1.9.0")
		if err != nil || string(updated) != tt.want {
			t.Errorf("%s: %q, %v, want %q", name, updated, err, tt.want)
			continue
		}
		if !strings.Contains(strings.Split(tt.want, "\n")[line-1], proposed) || !strings.HasSuffix(proposed, ":1.9.0") || current == proposed {
			t.Errorf("%s: line %d, from %q to %q", name, line, current, proposed)
		}
	}
}

func TestRewriteImageRefuses(t *testing.T) {
	t.Parallel()
	digest := "sha256:" + strings.Repeat("a", 64)
	for name, tt := range map[string]struct{ content, want string }{
		"no such service":     {"services:\n  db:\n    image: demo/app:1.8.0\n", "no such service"},
		"no services":         {"volumes: {}\n", "no such service"},
		"a built image":       {"services:\n  web:\n    build: .\n", "does not name its image in its own entry"},
		"a variable":          {"services:\n  web:\n    image: demo/app:${VERSION}\n", "contains a variable"},
		"a digest":            {"services:\n  web:\n    image: demo/app@" + digest + "\n", "pinned to a digest"},
		"the same tag":        {"services:\n  web:\n    image: demo/app:1.9.0\n", "has this tag already"},
		"an alias":            {"x-image: &image demo/app:1.8.0\nservices:\n  web:\n    image: *image\n", "does not name its image in its own entry"},
		"a merged entry":      {"x-base: &base {image: demo/app:1.8.0}\nservices:\n  web:\n    <<: *base\n", "does not name its image in its own entry"},
		"an alias of entries": {"x-web: &web {image: demo/app:1.8.0}\nservices:\n  web: *web\n", "does not name its image in its own entry"},
		"the service twice":   {"services:\n  web:\n    image: demo/app:1.8.0\n  web:\n    image: demo/app:1.7.0\n", "no such service"},
		"a folded value":      {"services:\n  web:\n    image: >-\n      demo/app:1.8.0\n", "a form that Nodekeep cannot change"},
		"an escape":           {"services:\n  web:\n    image: \"demo/app\\x3a1.8.0\"\n", "a form that Nodekeep cannot change"},
		"not an image":        {"services:\n  web:\n    image: demo app\n", "not a reference to an image"},
		"not YAML":            {"services: [", "not valid YAML"},
		"several documents":   {"services:\n  web:\n    image: demo/app:1.8.0\n---\nservices: {}\n", ""},
	} {
		updated, _, _, _, err := rewriteImage([]byte(tt.content), "web", "1.9.0")
		if name == "several documents" {
			// The first document is the one that counts for the parser; the reader of
			// stacks refuses such a file before anything is written.
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %q, %v, want an error with %q", name, updated, err, tt.want)
		}
	}
}

// updateFixture is a repository and an engine whose Compose answers for the
// stack "docs" at the given version.
func updateFixture(t *testing.T) (*repository, *Engine, *runs.Tracker, *fakeDocker, string) {
	t.Helper()
	r := newRepository(t)
	engine := &fakeDocker{}
	engine.set("docs", docker.Detail{Image: "demo/app:1.8.1", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"})
	command, record := dockerScript(t, "")
	writeFiles(t, filepath.Dir(record), map[string]string{"docs.json": rendered("1.8.1")})
	e, tracker := r.engine(engine, command)
	return r, e, tracker, engine, record
}

func TestUpdateImage(t *testing.T) {
	r, e, tracker, _, record := updateFixture(t)
	before := git(t, r.local, "rev-parse", "HEAD")

	change, err := e.ReviewImage(t.Context(), "docs", "web", "1.8.1")
	want := ImageChange{Stack: "docs", Service: "web", Path: "stacks/docs/compose.yaml", Line: 3, Current: "demo/app:1.8.0", Proposed: "demo/app:1.8.1", Revision: before, HasRemote: true}
	if err != nil || change != want {
		t.Fatalf("ReviewImage = %+v, %v, want %+v", change, err, want)
	}
	// A review changes nothing.
	if head := git(t, r.local, "rev-parse", "HEAD"); head != before || git(t, r.local, "status", "--porcelain") != "" {
		t.Errorf("the review changed the repository: %s", head)
	}

	run, err := e.UpdateImage(t.Context(), "docs", "web", "1.8.1", before, "alex@example.com")
	run, log := runstest.Finished(t, tracker, run, err)
	if run.Status != runs.StatusSucceeded || run.Kind != runs.KindImageUpdate || run.Target != "docs" || !strings.Contains(run.Summary, "1 of 1 containers running") {
		t.Fatalf("update = %+v\n%s", run, log)
	}
	head := git(t, r.local, "rev-parse", "HEAD")
	if head == before || run.CommitSHA != head || git(t, r.local, "rev-parse", "HEAD^") != before {
		t.Errorf("commit of the run = %s, head = %s, before = %s", run.CommitSHA, head, before)
	}
	// The commit changes the one word, names who asked for it, and is published.
	if got := readFile(t, filepath.Join(r.local, "stacks/docs/compose.yaml")); got != strings.TrimSpace(compose("1.8.1")) {
		t.Errorf("Compose file = %q", got)
	}
	if stat := git(t, r.local, "show", "--stat", "--format=%an <%ae>%n%s%n%b", "HEAD"); !strings.Contains(stat, "Nodekeep <nodekeep@localhost>\nUpdate docs/web to 1.8.1\nRequested by alex@example.com through Nodekeep.") ||
		!strings.Contains(stat, "1 file changed, 1 insertion(+), 1 deletion(-)") {
		t.Errorf("commit = %s", stat)
	}
	if git(t, r.local, "status", "--porcelain") != "" {
		t.Error("the local copy has changes that are not committed")
	}
	if remote := git(t, r.other, "ls-remote", "origin", "refs/heads/main"); !strings.HasPrefix(remote, head) {
		t.Errorf("remote = %s, want %s", remote, head)
	}
	// The stack was applied at the new commit.
	if arguments := readFile(t, record); !strings.Contains(arguments, "up\n--detach") {
		t.Errorf("arguments of Compose = %q", arguments)
	}
	if !strings.Contains(log, "Changing the image of web from demo/app:1.8.0 to demo/app:1.8.1") || !strings.Contains(log, "Applying docs at commit "+head[:7]) {
		t.Errorf("log = %s", log)
	}

	// The next sync has nothing to do, and nothing stands in its way.
	sync, err := e.Sync("")
	if sync, _ = runstest.Finished(t, tracker, sync, err); sync.Status != runs.StatusSucceeded || !strings.HasPrefix(sync.Summary, "Already up to date") {
		t.Errorf("sync after the update = %+v", sync)
	}
}

func TestUpdateImageWithoutRemote(t *testing.T) {
	r, e, tracker, _, _ := updateFixture(t)
	git(t, r.local, "remote", "remove", "origin")
	change, err := e.ReviewImage(t.Context(), "docs", "web", "1.8.1")
	if err != nil || change.HasRemote {
		t.Fatalf("ReviewImage = %+v, %v", change, err)
	}
	run, err := e.UpdateImage(t.Context(), "docs", "web", "1.8.1", "", "")
	run, log := runstest.Finished(t, tracker, run, err)
	if run.Status != runs.StatusSucceeded || !strings.Contains(log, "has no remote") || !strings.Contains(log, "Requested by") == strings.Contains(log, "alex") {
		t.Errorf("update = %+v\n%s", run, log)
	}
	if body := git(t, r.local, "log", "-1", "--format=%b"); body != "Requested by an administrator through Nodekeep." {
		t.Errorf("message = %q", body)
	}
}

// A remote that takes no commit from this host leaves no trace of the attempt.
func TestUpdateImageIsTakenBack(t *testing.T) {
	r, e, tracker, _, record := updateFixture(t)
	before := git(t, r.local, "rev-parse", "HEAD")
	git(t, r.local, "remote", "set-url", "--push", "origin", "https://alex:hunter2@127.0.0.1:1/config.git")

	run, err := e.UpdateImage(t.Context(), "docs", "web", "1.8.1", before, "alex@example.com")
	run, log := runstest.Finished(t, tracker, run, err)
	if run.Status != runs.StatusFailed || !strings.Contains(run.Summary, "the remote did not accept the commit, so the change was taken back") {
		t.Fatalf("update = %+v\n%s", run, log)
	}
	if strings.Contains(run.Summary+log, "hunter2") {
		t.Errorf("the password is visible: %s\n%s", run.Summary, log)
	}
	if head := git(t, r.local, "rev-parse", "HEAD"); head != before {
		t.Errorf("head = %s, want %s", head, before)
	}
	if status := git(t, r.local, "status", "--porcelain"); status != "" {
		t.Errorf("status = %q", status)
	}
	if got := readFile(t, filepath.Join(r.local, "stacks/docs/compose.yaml")); got != strings.TrimSpace(compose("1.8.0")) {
		t.Errorf("Compose file = %q", got)
	}
	if _, err := os.Stat(record); err == nil {
		t.Error("the stack was applied")
	}
	// The repository works as before.
	sync, err := e.Sync("")
	if sync, _ = runstest.Finished(t, tracker, sync, err); sync.Status != runs.StatusSucceeded {
		t.Errorf("sync after the attempt = %+v", sync)
	}
}

// An agent that is stopped while it publishes the commit takes the commit back
// too. Otherwise the local copy would be ahead of the remote for good.
func TestUpdateImageIsTakenBackWhenStopped(t *testing.T) {
	r := newRepository(t)
	engine := &fakeDocker{}
	engine.set("docs", docker.Detail{Image: "demo/app:1.8.0", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"})
	// A Git whose push never ends by itself, as with a remote that stops answering.
	directory := t.TempDir()
	pushing := filepath.Join(directory, "pushing")
	slow := filepath.Join(directory, "git")
	script := "#!/bin/sh\nfor argument; do\n\tif [ \"$argument\" = push ]; then\n\t\t: > " + pushing + "\n\t\texec sleep 60\n\tfi\ndone\nexec git \"$@\"\n"
	if err := os.WriteFile(slow, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	command, record := dockerScript(t, "")
	tracker := runs.NewTracker()
	e, err := New(Config{Directory: r.local, Branch: "main", DockerSocket: "/run/fake.sock", DockerCommand: command, GitCommand: slow}, engine, tracker)
	if err != nil {
		t.Fatal(err)
	}
	before := git(t, r.local, "rev-parse", "HEAD")

	run, err := e.UpdateImage(t.Context(), "docs", "web", "1.8.1", before, "alex@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(pushing); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the commit was never published")
		}
	}
	if head := git(t, r.local, "rev-parse", "HEAD"); head == before {
		t.Fatal("there is no commit to take back")
	}
	// The agent stops, and waits for its runs.
	tracker.Close(context.Background())

	if stopped, err := tracker.Get(run.ID); err != nil || stopped.Status != runs.StatusCanceled {
		t.Errorf("run = %+v, %v", stopped, err)
	}
	if head := git(t, r.local, "rev-parse", "HEAD"); head != before {
		t.Errorf("head = %s, want %s", head, before)
	}
	if status := git(t, r.local, "status", "--porcelain"); status != "" {
		t.Errorf("status = %q", status)
	}
	if got := readFile(t, filepath.Join(r.local, "stacks/docs/compose.yaml")); got != strings.TrimSpace(compose("1.8.0")) {
		t.Errorf("Compose file = %q", got)
	}
	if _, err := os.Stat(record); err == nil {
		t.Error("the stack was applied")
	}
}

func TestUpdateImageIsRefused(t *testing.T) {
	r, e, tracker, _, record := updateFixture(t)
	head := git(t, r.local, "rev-parse", "HEAD")
	// errBlocked stands for a BlockedError, whatever its reason.
	errBlocked := errors.New("blocked")
	var blocked *BlockedError
	for name, tt := range map[string]struct {
		stack, service, tag, expected string
		want                          error
	}{
		"invalid stack":          {"../docs", "web", "1.8.1", "", ErrInvalidName},
		"unknown stack":          {"budget", "web", "1.8.1", "", ErrNotFound},
		"invalid service":        {"docs", "web;id", "1.8.1", "", ErrInvalidService},
		"unknown service":        {"docs", "db", "1.8.1", "", ErrNoService},
		"an option as the tag":   {"docs", "web", "--upload-pack=x", "", ErrInvalidTag},
		"a command as the tag":   {"docs", "web", "1.8.1;id", "", ErrInvalidTag},
		"a line as the tag":      {"docs", "web", "1.8.1\n    privileged: true", "", ErrInvalidTag},
		"another image":          {"docs", "web", "1.8.1@sha256:" + strings.Repeat("a", 64), "", ErrInvalidTag},
		"another repository":     {"docs", "web", "../evil:1", "", ErrInvalidTag},
		"the tag it has":         {"docs", "web", "1.8.0", "", errBlocked},
		"another commit":         {"docs", "web", "1.8.1", strings.Repeat("0", 40), errBlocked},
		"an empty tag":           {"docs", "web", "", "", ErrInvalidTag},
		"an empty service":       {"docs", "", "1.8.1", "", ErrInvalidService},
		"a tag that is too long": {"docs", "web", strings.Repeat("1", 129), "", ErrInvalidTag},
	} {
		run, err := e.UpdateImage(t.Context(), tt.stack, tt.service, tt.tag, tt.expected, "alex@example.com")
		if tt.want == errBlocked {
			if !errors.As(err, &blocked) {
				t.Errorf("%s: %+v, %v, want a BlockedError", name, run, err)
			}
		} else if !errors.Is(err, tt.want) {
			t.Errorf("%s: %+v, %v, want %v", name, run, err, tt.want)
		}
		if _, reviewErr := e.ReviewImage(t.Context(), tt.stack, tt.service, tt.tag); tt.expected == "" && reviewErr == nil {
			t.Errorf("%s: the review succeeded", name)
		}
	}
	// Local changes block the update like every apply.
	writeFiles(t, r.local, map[string]string{"stacks/notes/compose.yaml": compose("9")})
	if run, err := e.UpdateImage(t.Context(), "docs", "web", "1.8.1", "", ""); !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "not committed") {
		t.Errorf("with local changes: %+v, %v", run, err)
	}
	if len(tracker.List(10)) != 0 {
		t.Errorf("runs were started: %+v", tracker.List(10))
	}
	if git(t, r.local, "rev-parse", "HEAD") != head {
		t.Error("a refused update has committed something")
	}
	if _, err := os.Stat(record); err == nil {
		t.Error("a refused update has applied the stack")
	}
}

// A stack whose image depends on a variable cannot be updated in its Compose
// file, and says so before anything is written.
func TestUpdateImageNeedsALiteralImage(t *testing.T) {
	r, e, _, _, _ := updateFixture(t)
	r.push("Set the version in .env", map[string]string{"stacks/docs/compose.yaml": "services:\n  web:\n    image: demo/app:${VERSION}\n", "stacks/docs/.env": "VERSION=1.8.0\n"})
	git(t, r.local, "pull", "--quiet")
	var blocked *BlockedError
	if _, err := e.ReviewImage(t.Context(), "docs", "web", "1.8.1"); !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "contains a variable") {
		t.Errorf("ReviewImage = %v", err)
	}
}
