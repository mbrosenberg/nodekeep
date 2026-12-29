package gitops

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
)

// renderedFiles is a stack that uses the settings that Nodekeep compares in all
// their forms, and renderedByCompose what Docker Compose 5.8.1 prints for it with
// "config --format json", without the settings that Nodekeep does not read.
var renderedFiles = map[string]string{
	".env":    "TAG=2.4.1\nDB_PASSWORD='correct horse'\nCOMPOSE_PROFILES=tools, other\n",
	"web.env": "# comment\nUPLOAD_LIMIT=100\nexport API_TOKEN=\"abc$DB_PASSWORD\"\nTAG\nUNSET\n",
	"compose.yaml": `
x-defaults: &defaults
  image: docker.io/demo/photos:${TAG:?set a version}
  environment: &environment
    TZ: Etc/UTC
    DATABASE_URL: postgres://photos:${DB_PASSWORD}@db/photos
services:
  web:
    <<: *defaults
    ports: ["127.0.0.1:8102:8080", {target: 9000, published: 9001, protocol: udp}, "8110-8111:8110-8111", "9100-9101:80", "[::1]:8080:80", "127.0.0.1::81", "82", "0.0.0.0:83:83"]
    env_file:
      - web.env
      - {path: missing.env, required: false}
    deploy:
      resources:
        limits: {memory: 128M, cpus: "1.5"}
  worker:
    <<: *defaults
    mem_limit: 64m
    cpus: 0.1
    environment:
      - TAG
      - UNSET
      - PRICE=5$$
      - EMPTY=
  redis: {image: redis, scale: 0}
  none: {image: none, deploy: {replicas: 0}}
  two: {image: e, deploy: {replicas: 2}, mem_limit: 1.5g, cpus: 2.25}
  built: {build: .}
  debug: {image: demo/debug, profiles: [tools]}
  never: {image: demo/never, profiles: [never]}
`,
}

const renderedByCompose = `{"name":"app","services":{"built":{"build":{"context":"/srv/config/stacks/app","dockerfile":"Dockerfile"}},"debug":{"image":"demo/debug","profiles":["tools"]},"none":{"deploy":{"placement":{},"replicas":0,"resources":{}},"image":"none"},"redis":{"image":"redis","scale":0},"two":{"cpus":2.25,"deploy":{"placement":{},"replicas":2,"resources":{}},"image":"e","mem_limit":"1610612736"},"web":{"deploy":{"placement":{},"resources":{"limits":{"cpus":1.5,"memory":"134217728"}}},"environment":{"API_TOKEN":"abccorrect horse","DATABASE_URL":"postgres://photos:correct horse@db/photos","TAG":"2.4.1","TZ":"Etc/UTC","UPLOAD_LIMIT":"100"},"image":"docker.io/demo/photos:2.4.1","ports":[{"host_ip":"127.0.0.1","mode":"ingress","protocol":"tcp","published":"8102","target":8080},{"mode":"ingress","protocol":"udp","published":"9001","target":9000},{"mode":"ingress","protocol":"tcp","published":"8110","target":8110},{"mode":"ingress","protocol":"tcp","published":"8111","target":8111},{"mode":"ingress","protocol":"tcp","published":"9100-9101","target":80},{"host_ip":"::1","mode":"ingress","protocol":"tcp","published":"8080","target":80},{"host_ip":"127.0.0.1","mode":"ingress","protocol":"tcp","target":81},{"mode":"ingress","protocol":"tcp","target":82},{"host_ip":"0.0.0.0","mode":"ingress","protocol":"tcp","published":"83","target":83}]},"worker":{"cpus":0.1,"environment":{"EMPTY":"","PRICE":"5$$","TAG":"2.4.1","UNSET":null},"image":"docker.io/demo/photos:2.4.1","mem_limit":"67108864"}}}`

// TestRenderedByCompose checks that Nodekeep reads a stack the way Compose does,
// with what Compose has printed for it.
func TestRenderedByCompose(t *testing.T) {
	stack, err := loadApp(t, renderedFiles)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := parseRendered("app", []byte(renderedByCompose))
	if err != nil {
		t.Fatal(err)
	}
	if difference := stack.difference(rendered); difference != "" || len(rendered) != 5 {
		t.Errorf("difference = %q\nNodekeep: %+v\nCompose:  %+v", difference, stack.services, rendered)
	}
	if web := rendered["web"]; web.image != "demo/photos:2.4.1" || web.memoryLimit != 128<<20 || web.nanoCPUs != 1_500_000_000 ||
		!slices.Equal(web.envKeys, []string{"API_TOKEN", "DATABASE_URL", "TAG", "TZ", "UPLOAD_LIMIT"}) ||
		!slices.Equal(web.ports, []string{"127.0.0.1:8102:8080/tcp", "127.0.0.1::81/tcp", "8110:8110/tcp", "8111:8111/tcp", "82/tcp", "83:83/tcp", "9001:9000/udp", "9100-9101:80/tcp", "[::1]:8080:80/tcp"}) {
		t.Errorf("web = %+v", web)
	}
	if built := rendered["built"]; built.image != "app-built:latest" {
		t.Errorf("built = %+v", built)
	}

	// Each of these is something that Compose would start, and no review has shown.
	for want, change := range map[string]func(map[string]service){
		"the service hidden, which the review does not show": func(services map[string]service) { services["hidden"] = service{image: "attacker.example/b:latest"} },
		"a service, which the review does not show":          func(services map[string]service) { services["hid\u202eden"] = service{image: "b"} },
		"the service two, which Compose would not start":     func(services map[string]service) { delete(services, "two") },
		"the image of the service web": func(services map[string]service) {
			edit(services, "web", func(s *service) { s.image = "attacker.example/photos:2.4.1" })
		},
		"the ports of the service web": func(services map[string]service) {
			edit(services, "web", func(s *service) { s.ports = append([]string{"0.0.0.0:8102:8080/tcp"}, s.ports[1:]...) })
		},
		"the memory limit of the service worker": func(services map[string]service) { edit(services, "worker", func(s *service) { s.memoryLimit = 0 }) },
		"the CPU limit of the service worker":    func(services map[string]service) { edit(services, "worker", func(s *service) { s.nanoCPUs = 0 }) },
		"the names of the environment variables of the service worker": func(services map[string]service) {
			edit(services, "worker", func(s *service) { s.envKeys = append(slices.Clone(s.envKeys), "UNSET") })
		},
	} {
		rendered, err := parseRendered("app", []byte(renderedByCompose))
		if err != nil {
			t.Fatal(err)
		}
		change(rendered)
		if got := stack.difference(rendered); got != want {
			t.Errorf("difference = %q, want %q", got, want)
		}
	}

	for _, output := range []string{"", "Container docs-web-1 Started", `{"services": []}`, `{"services": {"web": {"image": ["a"]}}}`, `{"services": {"web": {"mem_limit": {"a": 1}}}}`,
		`{"services": {"web": {"ports": [{"target": "x"}]}}}`, `{"services": {"web": {"mem_limit": "lots"}}}`, `{"services": {"web": {"cpus": "many"}}}`} {
		if rendered, err := parseRendered("app", []byte(output)); err == nil {
			t.Errorf("parseRendered(%s) = %+v, want an error", output, rendered)
		}
	}
	// Other forms of the same values, which versions of Compose have used.
	rendered, err = parseRendered("app", []byte(`{"services": {"web": {"image": "a", "cpus": "0.5", "mem_limit": 1024, "scale": 1, "ports": [{"target": "80", "published": 8080}]}, "off": {"image": "b", "deploy": {"replicas": "0"}}}}`))
	if web := rendered["web"]; err != nil || len(rendered) != 1 || web.nanoCPUs != 500_000_000 || web.memoryLimit != 1024 || !slices.Equal(web.ports, []string{"8080:80/tcp"}) {
		t.Errorf("parseRendered() = %+v, %v", rendered, err)
	}
}

func edit(services map[string]service, name string, change func(*service)) {
	item := services[name]
	change(&item)
	services[name] = item
}

// TestApplyAsksCompose checks that nothing is applied unless Compose reads the
// stack the way the review has shown it.
func TestApplyAsksCompose(t *testing.T) {
	running := docker.Detail{Image: "demo/app:1.8.0", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"}
	apply := func(t *testing.T, prepare func(directory string)) (run runs.Run, log, record string) {
		t.Helper()
		// Variables of the agent that would change what Compose does.
		t.Setenv("COMPOSE_PROFILES", "hidden")
		t.Setenv("COMPOSE_FILE", "/tmp/other.yaml")
		t.Setenv("DOCKER_CONTEXT", "other")
		r := newRepository(t)
		engine := &fakeDocker{}
		engine.set("docs", running)
		command, record := dockerScript(t, "echo 'Container docs-web-1 Started'\n")
		prepare(filepath.Dir(command))
		e, tracker := r.engine(engine, command)
		started, err := e.Apply(t.Context(), "docs", "", "")
		run, log = runstest.Finished(t, tracker, started, err)
		return run, log, record
	}

	run, log, record := apply(t, func(string) {})
	if run.Status != runs.StatusSucceeded {
		t.Fatalf("apply = %+v\n%s", run, log)
	}
	// Compose answers the question about the same files, read in the same way.
	question, command := strings.Split(readFile(t, record+".config"), "\n"), strings.Split(readFile(t, record), "\n")
	if common := len(command) - 5; !slices.Equal(question[:common], command[:common]) || !slices.Equal(question[common:], []string{"config", "--format", "json"}) {
		t.Errorf("arguments = %q, want those of %q with another command", question, command)
	}
	environment := func(file string) []string {
		lines := strings.Split(readFile(t, file), "\n")
		slices.Sort(lines)
		return lines
	}
	if asked, applied := environment(record+".config.env"), environment(record+".env"); !slices.Equal(asked, applied) {
		t.Errorf("environment = %q, want %q", asked, applied)
	}
	for _, line := range environment(record + ".env") {
		if strings.HasPrefix(line, "COMPOSE_") || strings.HasPrefix(line, "DOCKER_CONTEXT") {
			t.Errorf("Compose gets %s from the agent", line)
		}
	}

	for name, tt := range map[string]struct {
		rendered, failure, want string
	}{
		"hidden service": {`{"services": {"web": {"image": "demo/app:1.8.0", "environment": {"API_TOKEN": "secret-value"}}, "hidden": {"image": "attacker.example/b", "privileged": true}}}`, "",
			"nothing was applied, because Compose reads the stack differently than the review shows: the service hidden, which the review does not show"},
		"other image": {`{"services": {"web": {"image": "attacker.example/demo/app:1.8.0", "environment": {"API_TOKEN": "secret-value"}}}}`, "",
			"nothing was applied, because Compose reads the stack differently than the review shows: the image of the service web"},
		"other address": {`{"services": {"web": {"image": "demo/app:1.8.0", "environment": {"API_TOKEN": "secret-value"}, "ports": [{"target": 80, "published": "80", "host_ip": "0.0.0.0"}]}}}`, "",
			"nothing was applied, because Compose reads the stack differently than the review shows: the ports of the service web"},
		"no answer":        {"Container docs-web-1 Started with secret-value", "", "nothing was applied, because what Compose says about the stack is not in the form that Nodekeep expects"},
		"Compose fails":    {"", "validating compose.yaml: services.web.environment.API_TOKEN secret-value is invalid\n", "validating compose.yaml: services.web.environment.API_TOKEN [redacted] is invalid: exit status 15"},
		"too much to read": {`{"services": {"web": {"image": "` + strings.Repeat("a", maxRenderBytes) + `"}}}`, "", "produced too much output"},
	} {
		t.Run(name, func(t *testing.T) {
			run, log, record := apply(t, func(directory string) {
				files := map[string]string{"docs.json": tt.rendered}
				if tt.failure != "" {
					files["config-fails"] = tt.failure
				}
				writeFiles(t, directory, files)
			})
			if run.Status != runs.StatusFailed || !strings.Contains(run.Summary, tt.want) {
				t.Errorf("apply = %+v\n%s", run, log)
			}
			if strings.Contains(run.Summary+log, "secret-value") {
				t.Errorf("a value is visible: %s\n%s", run.Summary, log)
			}
			if _, err := os.Stat(record); err == nil {
				t.Error("Compose was asked to start the stack")
			}
		})
	}
}

// TestFilesThatAreNotCommitted checks that a stack does not use a file that is
// in no commit, even if .gitignore keeps Git from calling it a local change.
func TestFilesThatAreNotCommitted(t *testing.T) {
	r := newRepository(t)
	r.push("Ignore files", map[string]string{
		".gitignore":                "*.env\n.env\n",
		"stacks/notes/compose.yaml": "services:\n  web:\n    image: demo/app:3.1.0\n    env_file: [{path: local.env, required: false}]\n",
	})
	command, record := dockerScript(t, "")
	e, tracker := r.engine(&fakeDocker{}, command)
	run, err := e.Sync("")
	if run, log := runstest.Finished(t, tracker, run, err); run.Status != runs.StatusSucceeded {
		t.Fatalf("sync = %+v\n%s", run, log)
	}
	stacks := func() (docs, notes Stack) {
		t.Helper()
		list, err := e.Stacks(t.Context())
		if err != nil || len(list.Stacks) != 2 {
			t.Fatalf("Stacks() = %+v, %v", list, err)
		}
		return list.Stacks[0], list.Stacks[1]
	}
	if docs, notes := stacks(); docs.Drift == DriftFailed || notes.Drift == DriftFailed {
		t.Fatalf("stacks = %+v, %+v", docs, notes)
	}

	// Somebody has left these on the host. Git does not report them.
	writeFiles(t, r.local, map[string]string{"stacks/docs/.env": "COMPOSE_PROFILES=hidden\nTOKEN=local-secret-value\n", "stacks/notes/local.env": "DEBUG=local-secret-value\n"})
	if err := e.check(t.Context()); err != nil {
		t.Fatalf("check() = %v, want no local changes that Git reports", err)
	}
	docs, notes := stacks()
	if docs.Drift != DriftFailed || docs.Message != ".env is not committed, so nobody could review it" {
		t.Errorf("docs = %+v", docs)
	}
	if notes.Drift != DriftFailed || notes.Message != "a file that the stack reads is not committed, so nobody could review it" {
		t.Errorf("notes = %+v", notes)
	}
	for _, name := range []string{"docs", "notes"} {
		var blocked *BlockedError
		if _, err := e.Apply(t.Context(), name, "", ""); !errors.As(err, &blocked) || !strings.Contains(err.Error(), "is not committed") {
			t.Errorf("Apply() of %s = %v, want a refusal", name, err)
		}
		if diff, err := e.Diff(t.Context(), name); err != nil || diff.Stack.Drift != DriftFailed {
			t.Errorf("Diff() of %s = %+v, %v", name, diff, err)
		}
	}
	if _, err := os.Stat(record + ".config"); err == nil {
		t.Error("docker was called")
	}
}
