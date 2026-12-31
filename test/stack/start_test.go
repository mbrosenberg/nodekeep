package stack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func editApp(name, compose string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: name, Compose: compose}}}
}

// connectRegistry gives Nodekeep a token for private images. Compose then gets one more variable
// at the start.
func connectRegistry(s *Stack) {
	s.Vault.Set(vault.Service(apps.GitHub), map[string]string{apps.PackagesToken: "example"})
}

// leftovers returns what the start of an app must not leave behind, because it has secrets.
func leftovers(t *testing.T, s *Stack, app string) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(s.dir, "run", app+".*"))
	if err != nil {
		t.Fatal(err)
	}
	if link := filepath.Join(s.dir, "state", "stacks", app, ".env"); exists(link) {
		left = append(left, link)
	}
	return left
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// TestStartOfWhatWasChecked has files that ask for one thing in the check, and for another one at
// the start, when Compose knows more variables.
func TestStartOfWhatWasChecked(t *testing.T) {
	s, b := admin(t)
	before := s.Engine.Find("recipes-web").ID()
	connectRegistry(s)
	for name, test := range map[string]struct{ service, want string }{
		"the socket of Docker": {"volumes: [{type: bind, source: '${DOCKER_CONFIG:+/run/}./docker.sock', target: /s}]", "control the node"},
		"in a list":            {"volumes: ['./${DOCKER_CONFIG:+" + strings.Repeat("../", 20) + "run/}docker.sock:/s']", "control the node"},
		"the processes":        {"pid: '${DOCKER_CONFIG:+host}'", "something else at the start"},
	} {
		run, lines := b.apply(editApp("recipes", "services:\n  web:\n    image: ghcr.io/example/recipes:1.9.3\n    mem_limit: 256m\n    "+test.service+"\n"))
		if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(strings.Join(lines, "\n"), test.want) {
			t.Errorf("%s: run = %v, want it to fail with %q, log:\n%s", name, run, test.want, strings.Join(lines, "\n"))
		}
		if web := s.Engine.Find("recipes-web"); web.ID() != before || !strings.Contains(web.Image, "recipes:1.9.2") {
			t.Errorf("%s: the container is %+v", name, web)
		}
		if left := leftovers(t, s, "recipes"); len(left) > 0 {
			t.Errorf("%s: the start has left %q", name, left)
		}
	}
}

// TestAccessOpensNothing gives an app access to OpenBao, whose file waits for that.
func TestAccessOpensNothing(t *testing.T) {
	s, b := admin(t)
	access := func(services ...string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "recipes", Services: services}}}
	}
	for name, test := range map[string]struct{ service, want string }{
		"the socket of Docker": {"volumes: [{type: bind, source: '${OPENBAO_ROLE_ID:+/run/}./docker.sock', target: /s}]", "control the node"},
		"the processes":        {"pid: '${OPENBAO_SECRET_ID:+host}'", "something else at the start"},
	} {
		b.must(editApp("recipes", recipesFile+"    "+test.service+"\n"))
		run, lines := b.apply(access("web"))
		if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(strings.Join(lines, "\n"), test.want) {
			t.Errorf("%s: run = %v, want it to fail with %q, log:\n%s", name, run, test.want, strings.Join(lines, "\n"))
		}
		if web := s.Engine.Find("recipes-web"); web.Environment["OPENBAO_ROLE_ID"] != "" || slices.Contains(web.Networks, "recipes-secrets") {
			t.Errorf("%s: the container is %+v", name, web)
		}
	}
}

// TestCredentialsStayWithAccess gives one of two services access to OpenBao. The other one asks for the
// credentials in the ways that a Compose file has.
func TestCredentialsStayWithAccess(t *testing.T) {
	s, b := admin(t)
	access := &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "recipes", Services: []string{"web"}}}}
	const db = "  db: {image: 'postgres:18.1', mem_limit: 256m, "
	const line = "X: '${OPENBAO_SECRET_ID:-}'"

	b.must(editApp("recipes", recipesFile+"    environment: {"+line+"}\n"+db+"env_file: .env}\n"))
	b.must(access)
	web, with := s.Engine.Find("recipes-web").Environment, s.Engine.Find("recipes-db").Environment
	if web["OPENBAO_ROLE_ID"] == "" || web["X"] != web["OPENBAO_SECRET_ID"] || !slices.Contains(s.Vault.Access(), web["OPENBAO_SECRET_ID"]) {
		t.Errorf("web has %v, and OpenBao accepts %q", web, s.Vault.Access())
	}
	for name, value := range with {
		if strings.HasPrefix(name, "OPENBAO_") || value == web["OPENBAO_SECRET_ID"] || value == web["OPENBAO_ROLE_ID"] {
			t.Errorf("db has %s", name)
		}
	}

	b.must(editApp("recipes", "x-env: &env {ID: '${OPENBAO_ROLE_ID:-}', "+line+"}\n"+recipesFile+"    environment: *env\n"+db+"env_file: .env}\n"))
	if web := s.Engine.Find("recipes-web").Environment; web["ID"] == "" || web["ID"] != web["OPENBAO_ROLE_ID"] || web["X"] != web["OPENBAO_SECRET_ID"] {
		t.Errorf("with a shared block, web has %v", web)
	}

	before := s.Engine.Find("recipes-db").ID()
	for name, file := range map[string]string{
		"a reference": db + "environment: {" + line + "}}\n",
		"in another":  db + "command: 'x ${A:-${OPENBAO_ROLE_ID:-}}'}\n",
		"by its name": db + "environment: [OPENBAO_SECRET_ID]}\n",
		"in a config": db + "configs: [c]}\nconfigs: {c: {content: '${OPENBAO_SECRET_ID:-}'}}\n",
	} {
		run, lines := b.apply(editApp("recipes", recipesFile+file))
		if log := strings.Join(lines, "\n"); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(log, "has no access to the secrets of the app") || strings.Contains(log, web["OPENBAO_SECRET_ID"]) {
			t.Errorf("%s: run = %v, log:\n%s", name, run, log)
		}
		if s.Engine.Find("recipes-db").ID() != before {
			t.Errorf("%s: the container is another one", name)
		}
	}
	if reason := b.refused(editApp("recipes", recipesFile+db+"secrets: [s]}\nsecrets: {s: {environment: OPENBAO_SECRET_ID}}\n")); !strings.Contains(reason, "OPENBAO_SECRET_ID") {
		t.Errorf("a secret with the credentials: %s", reason)
	}
	if left := leftovers(t, s, "recipes"); len(left) > 0 {
		t.Errorf("the start has left %q", left)
	}
}

// TestStartWithSecrets checks that an app gets its secrets in each way that a Compose file has, and
// that its containers stay if nothing about them changes.
func TestStartWithSecrets(t *testing.T) {
	s, b := admin(t)
	connectRegistry(s)
	s.Vault.Set(vault.App("recipes"), map[string]string{"KEY": "a$b $$c \"d\" 'e' \\f"})
	const file = `services:
  web:
    image: ghcr.io/example/recipes:1.9.2
    mem_limit: 256m
    env_file: .env
    environment: {COPY: "${KEY}", "A$B": "$$HOME"}
    labels: {"a$b": "$$c"}
    secrets: [key]
    volumes: ['./data:/data', '~/recipes:/r']
  worker: {extends: {service: web}, depends_on: [web], networks: [default, back]}
networks: {back: {internal: true}}
secrets: {key: {environment: KEY}}
`
	b.must(editApp("recipes", file))
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "recipes", Services: []string{"web"}}}})
	web, worker := s.Engine.Find("recipes-web"), s.Engine.Find("recipes-worker")
	want := s.Vault.Get(vault.App("recipes"))["KEY"]
	if web.Environment["KEY"] != want || web.Environment["COPY"] != want || web.Environment["A$B"] != "$HOME" || web.Labels["a$b"] != "$c" || worker.Environment["KEY"] != want {
		t.Errorf("the containers are %+v and %+v", web, worker)
	}
	if web.Environment["OPENBAO_ROLE_ID"] == "" || !slices.Contains(web.Networks, "recipes-web") || !slices.Contains(web.Networks, "recipes-secrets") || slices.Contains(worker.Networks, "recipes-web") || !slices.Contains(worker.Networks, "recipes_back") {
		t.Errorf("the containers are %+v and %+v", web, worker)
	}
	if left := leftovers(t, s, "recipes"); len(left) > 0 {
		t.Errorf("the start has left %q", left)
	}
	if worker.Environment["OPENBAO_ROLE_ID"] != "" || worker.Environment["OPENBAO_SECRET_ID"] != "" {
		t.Errorf("the worker has the credentials too: %v", worker.Environment)
	}
	_, lines := b.apply(editApp("recipes", file+"# mine\n"))
	if log := strings.Join(lines, "\n"); !strings.Contains(log, "recipes-web Running") || !strings.Contains(log, "recipes-worker Running") || strings.Contains(log, "Recreated") {
		t.Errorf("the containers did not stay:\n%s", log)
	}
}

// TestStartWithProfile has an app with a database that it can do without. Nodekeep does not start it,
// but somebody has.
func TestStartWithProfile(t *testing.T) {
	s, b := admin(t)
	const file = `services:
  web:
    image: ghcr.io/example/recipes:1.9.2
    mem_limit: 256m
    depends_on: {db: {condition: service_started, required: false}}
    blkio_config: {device_read_bps: [{path: /dev/sda, rate: 12mb}]}
  db: {image: 'postgres:18.1', profiles: [db]}
`
	b.must(editApp("recipes", file))
	if web := s.Engine.Find("recipes-web"); web == nil || !web.Running || s.Engine.Find("recipes-db") != nil {
		t.Fatalf("the container is %+v", web)
	}
	s.Engine.Containers = append(s.Engine.Containers, &fake.Container{Name: "recipes-db", Image: "postgres:18.1", Project: "recipes", Service: "db", Running: true})
	b.must(editApp("recipes", file+"# mine\n"))
	if !s.Engine.Runs("recipes-db") {
		t.Error("the update stops the database")
	}

	// The container of the app needs new settings then, but Compose cannot start the other one.
	b.must(stop("recipes", ""))
	b.must(setOutgoing("recipes", only, &nodekeepv1.Destination{To: "api.example.com"}))
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "recipes"}}})
	if !s.Engine.Runs("recipes-web") || !s.Engine.Runs("recipes-db") || s.dns(t, "recipes") == "" {
		t.Error("the start leaves something out")
	}
}

// TestStartOfAllTemplates adds all software that Nodekeep knows.
func TestStartOfAllTemplates(t *testing.T) {
	s, b := admin(t)
	connectRegistry(s)
	list, err := b.api.ListAppTemplates(t.Context(), connect.NewRequest(&nodekeepv1.ListAppTemplatesRequest{}))
	if err != nil || len(list.Msg.GetTemplates()) == 0 {
		t.Fatalf("templates = %v, %v", list, err)
	}
	for _, template := range list.Msg.GetTemplates() {
		app := draftOfTemplate(t, b, template.GetName()).GetApp()
		b.must(addApp(&nodekeepv1.AddApp{Name: app.GetName(), Title: app.GetTitle(), Compose: app.GetCompose(), Template: template.GetName(), Callbacks: app.GetSignOn().GetCallbacks(), Route: app.GetRoutes()[0]}))
		if container := s.Engine.Find(app.GetRoutes()[0].GetContainer()); container == nil || !container.Running {
			t.Errorf("%s: container = %+v", template.GetName(), container)
		}
	}
}
