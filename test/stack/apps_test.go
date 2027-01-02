package stack

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func admin(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s := start(t)
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	return s, b
}

// must applies a change, and fails if that does not succeed.
func (b *browser) must(change *nodekeepv1.Change) *nodekeepv1.Run {
	b.Helper()
	run, lines := b.apply(change)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		b.Fatalf("run = %v, log:\n%s", run, strings.Join(lines, "\n"))
	}
	return run
}

// isRefusal reports whether the agent has understood a change, but does not make it.
func isRefusal(err error) bool {
	code := connect.CodeOf(err)
	return code == connect.CodeFailedPrecondition || code == connect.CodeNotFound || code == connect.CodeAlreadyExists
}

// refused plans a change, and returns why the agent refuses it.
func (b *browser) refused(change *nodekeepv1.Change) string {
	b.Helper()
	_, err := b.api.PlanChange(b.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change}))
	if !isRefusal(err) {
		b.Errorf("PlanChange() = %v, want it refused", err)
		return ""
	}
	return err.Error()
}

func (b *browser) app(name string) *nodekeepv1.App {
	b.Helper()
	response, err := b.api.GetApp(b.Context(), connect.NewRequest(&nodekeepv1.GetAppRequest{Name: name}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg.GetApp()
}

func (b *browser) undo(run *nodekeepv1.Run) {
	b.Helper()
	b.must(undo(run))
}

// editApp changes the compose.yaml of an app.
func editApp(app *nodekeepv1.App, compose string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: app.GetName(), Version: app.GetVersion(), Compose: compose}}}
}

func addApp(app *nodekeepv1.AddApp) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_AddApp{AddApp: app}}
}

func removeApp(name string, data bool) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: name, DeleteData: data}}}
}

// TestAddAppFromGitHub adds an app with a database from a private repository, and removes
// it again.
func TestAddAppFromGitHub(t *testing.T) {
	s, b := admin(t)
	ask := func(request *nodekeepv1.ListRepositoriesRequest) *nodekeepv1.ListRepositoriesResponse {
		response, err := b.api.ListRepositories(t.Context(), connect.NewRequest(request))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	list := func() *nodekeepv1.ListRepositoriesResponse { return ask(&nodekeepv1.ListRepositoriesRequest{}) }
	account := func() *nodekeepv1.ListRepositoriesResponse {
		return ask(&nodekeepv1.ListRepositoriesRequest{Account: true})
	}
	if got := list(); got.GetConnected() || got.GetImagesConnected() {
		t.Errorf("GitHub is connected without a token: %v", got)
	}
	for _, source := range []*nodekeepv1.DraftAppRequest{
		{Source: &nodekeepv1.DraftAppRequest_Repository{Repository: "example/budget"}},
		{Source: &nodekeepv1.DraftAppRequest_Image{Image: "ghcr.io/example/hidden:1"}},
	} {
		if _, err := b.api.DraftApp(t.Context(), connect.NewRequest(source)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("DraftApp(%v) without a token: %v", source, err)
		}
	}
	connectGitHub := func(token string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecrets{SetSecrets: &nodekeepv1.SetSecrets{Path: "platform/github", Values: []*nodekeepv1.SecretValue{{Name: "TOKEN", Value: token}}}}}
	}
	if got := b.refused(connectGitHub("wrong")); !strings.Contains(got, "does not accept") {
		t.Errorf("a wrong token: %s", got)
	}
	b.must(connectGitHub(fake.Token))
	if got := list(); !got.GetConnected() || got.GetImagesConnected() || len(got.GetRepositories()) != 3 {
		t.Errorf("repositories = %v", got)
	}
	if got := account(); !got.GetConnected() || len(got.GetRepositories()) != 0 || got.GetLogin() != "example" {
		t.Errorf("account = %v", got)
	}
	s.Internet.Revoked = true
	for _, got := range []*nodekeepv1.ListRepositoriesResponse{list(), account()} {
		if !got.GetConnected() || !got.GetRefused() || got.GetProblem() != "GitHub does not accept the access of Nodekeep." {
			t.Errorf("with a revoked token: %v", got)
		}
	}
	s.Internet.Revoked = false

	draft, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Repository{Repository: "https://github.com/example/budget"}}))
	if err != nil {
		t.Fatal(err)
	}
	app := draft.Msg.GetApp()
	route := app.GetRoutes()[0]
	if app.GetName() != "budget" || app.GetSource().GetRef() != "v1.2.0" || draft.Msg.GetWorkflow() != "" || !strings.Contains(app.GetCompose(), "ghcr.io/example/budget:1.2.0") || strings.Contains(app.GetCompose(), "build:") {
		t.Errorf("draft = %v", draft.Msg)
	}
	if route.GetHost() != "budget.home.example.dev" || route.GetContainer() != "budget-web" || route.GetPort() != 8080 {
		t.Errorf("route = %v", route)
	}
	if got := app.GetComposition().GetVariables(); len(got) != 1 || got[0].GetName() != "DB_PASSWORD" || got[0].GetHasValue() {
		t.Errorf("variables = %v", got)
	}

	route.Access, route.Groups = nodekeepv1.Access_ACCESS_GROUPS, []string{"family"}
	request := &nodekeepv1.AddApp{Name: "budget", Title: "Budget", Source: app.GetSource(), Compose: app.GetCompose(), Route: route}
	if got := b.refused(addApp(request)); !strings.Contains(got, "DB_PASSWORD") {
		t.Errorf("without a value: %s", got)
	}
	request.Values = []*nodekeepv1.SecretValue{{Name: "DB_PASSWORD"}}
	b.must(addApp(request))
	web := s.Engine.Find("budget-web")
	password := s.Vault.Get(vault.App("budget"))["DB_PASSWORD"]
	if web == nil || len(password) < 32 || web.Environment["DATABASE_URL"] != "postgres://budget:"+password+"@db/budget" {
		t.Fatalf("container = %+v", web)
	}
	if len(web.Ports) != 0 {
		t.Errorf("the port is open past Traefik: %v", web.Ports)
	}
	if !slices.Contains(web.Networks, "budget-web") || !slices.Contains(web.Networks, "budget_default") || slices.Contains(s.Engine.Find("budget-db").Networks, "budget-web") {
		t.Errorf("networks = %v", web.Networks)
	}
	if !slices.Contains(s.Engine.Find("openbao").Networks, "nodekeep-secrets") {
		t.Error("OpenBao has lost its network")
	}
	if !slices.Contains(s.Engine.Find("traefik").Networks, "budget-web") {
		t.Error("Traefik cannot reach the app")
	}
	if got := b.app("budget"); got.GetVersion() != 1 || len(got.GetRoutes()) != 1 {
		t.Errorf("app = %v", got)
	}
	if got := b.refused(addApp(request)); !strings.Contains(got, "already") {
		t.Errorf("the same name again: %s", got)
	}

	b.must(removeApp("budget", true))
	if s.Engine.Find("budget-web") != nil || s.Vault.Get(vault.App("budget")) != nil || slices.Contains(s.Engine.Find("traefik").Networks, "budget-web") {
		t.Error("something of the app is left")
	}
}

func draftOfTemplate(t *testing.T, b *browser, name string) *nodekeepv1.DraftAppResponse {
	t.Helper()
	draft, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Template{Template: name}}))
	if err != nil {
		t.Fatal(err)
	}
	return draft.Msg
}

// TestAddTemplate adds software that Nodekeep knows, which works without a question.
func TestAddTemplate(t *testing.T) {
	s, b := admin(t)
	list, err := b.api.ListAppTemplates(t.Context(), connect.NewRequest(&nodekeepv1.ListAppTemplatesRequest{}))
	if err != nil || !slices.ContainsFunc(list.Msg.GetTemplates(), func(template *nodekeepv1.AppTemplate) bool {
		return template.GetName() == "homebox" && template.GetTitle() == "Homebox" && template.GetText() != ""
	}) {
		t.Fatalf("templates = %v, %v", list, err)
	}
	if _, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Template{Template: "../homebox"}})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown template: %v", err)
	}

	draft := draftOfTemplate(t, b, "homebox")
	app := draft.GetApp()
	route := app.GetRoutes()[0]
	if !strings.Contains(app.GetCompose(), "homebox:0.99.0-rootless\n") || draft.GetLimits() == "" || len(app.GetSignOn().GetCallbacks()) != 1 {
		t.Errorf("draft = %v", draft)
	}
	if route.GetHost() != "homebox.home.example.dev" || route.GetContainer() != "homebox" || route.GetPort() != 7745 || route.GetAccess() != nodekeepv1.Access_ACCESS_EVERYONE || route.GetAppSignsIn() {
		t.Errorf("route = %v", route)
	}
	for _, variable := range app.GetComposition().GetVariables() {
		if variable.GetHasValue() == variable.GetSignOn() {
			t.Errorf("variable = %v", variable)
		}
	}

	request := &nodekeepv1.AddApp{Name: "homebox", Title: "Homebox", Compose: app.GetCompose(), Template: "homebox", Callbacks: app.GetSignOn().GetCallbacks()}
	if got := b.refused(addApp(&nodekeepv1.AddApp{Name: "homebox", Compose: app.GetCompose(), Template: "homebox"})); !strings.Contains(got, "needs an address") {
		t.Errorf("without an address: %s", got)
	}
	route.Host, route.AppSignsIn = "things.home.example.dev", true
	request.Route = route
	route.Internet = true
	if got := b.plan(addApp(request)).GetWarnings(); !slices.ContainsFunc(got, func(warning string) bool { return strings.HasPrefix(warning, "Everyone on the internet can open it.") }) {
		t.Errorf("warnings on the internet: %v", got)
	}
	route.Internet = false
	if got := b.plan(addApp(request)).GetWarnings(); !slices.ContainsFunc(got, func(warning string) bool {
		return strings.HasPrefix(warning, "Nodekeep does not ask for a sign-in there.")
	}) {
		t.Errorf("warnings at home: %v", got)
	}
	b.must(addApp(request))
	container, values := s.Engine.Find("homebox"), s.Vault.Get(vault.App("homebox"))
	if container == nil || container.Environment["HBOX_OPTIONS_HOSTNAME"] != "things.home.example.dev" || len(values["API_KEY_SECRET"]) < 32 || container.Environment["HBOX_AUTH_API_KEY_PEPPER"] != values["API_KEY_SECRET"] {
		t.Fatalf("container = %+v", container)
	}
	if got := b.app("homebox"); strings.Contains(got.GetCompose(), "NODEKEEP_HOST") || !got.GetRoutes()[0].GetAppSignsIn() || !got.GetSignOn().GetUsed() {
		t.Errorf("app = %v", got)
	}

	// Its address is an ordinary setting afterwards.
	move := &nodekeepv1.Change{Change: &nodekeepv1.Change_SetRoute{SetRoute: &nodekeepv1.SetRoute{Host: "things.home.example.dev", Route: &nodekeepv1.Route{
		Host: "homebox.home.example.dev", Container: "homebox", Port: 7745, Access: nodekeepv1.Access_ACCESS_EVERYONE,
	}}}}
	if got := strings.Join(b.plan(move).GetWarnings(), " "); !strings.Contains(got, "still has the address things.home.example.dev") {
		t.Errorf("warnings for another address: %s", got)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{
		Name: "homebox", Version: 1, Compose: strings.ReplaceAll(b.app("homebox").GetCompose(), "things.home.example.dev", "${NODEKEEP_HOST}") + "# mine\n",
	}}})
	if got := b.app("homebox").GetCompose(); !strings.Contains(got, "HBOX_OPTIONS_HOSTNAME: things.home.example.dev") {
		t.Errorf("the edited file is\n%s", got)
	}

	// An older file has the address from before.
	b.must(move)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{
		Name: "homebox", Version: 2, Compose: strings.ReplaceAll(b.app("homebox").GetCompose(), "things.home.example.dev", "homebox.home.example.dev"),
	}}})
	if got := strings.Join(b.plan(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreAppVersion{RestoreAppVersion: &nodekeepv1.RestoreAppVersion{Name: "homebox", Version: 1}}}).GetWarnings(), " "); !strings.Contains(got, "does not have the address homebox.home.example.dev any more") {
		t.Errorf("warnings for an older version: %s", got)
	}
}

// TestTemplateWithItsOwnSignOn checks software that takes the values of its single sign-on in its
// own settings only.
func TestTemplateWithItsOwnSignOn(t *testing.T) {
	_, b := admin(t)
	draft := draftOfTemplate(t, b, "audiobookshelf")
	app := draft.GetApp()
	if app.GetRoutes()[0].GetAppSignsIn() {
		t.Errorf("nobody has set up its own sign-in yet: %v", app.GetRoutes()[0])
	}
	plan := b.must(addApp(&nodekeepv1.AddApp{Name: app.GetName(), Title: app.GetTitle(), Compose: app.GetCompose(), Template: "audiobookshelf", Callbacks: app.GetSignOn().GetCallbacks(), Route: app.GetRoutes()[0]}))
	if !strings.Contains(plan.GetSummary(), "account of the administrator") {
		t.Errorf("summary = %s", plan.GetSummary())
	}
	if signOn := b.app("audiobookshelf").GetSignOn(); signOn.GetUsed() || !strings.Contains(signOn.GetWhere(), "Authentication") {
		t.Errorf("single sign-on = %v", signOn)
	}
}

// TestDraftWithSeveralImages checks that only a service without an image that a registry has
// gets the one that is named like the repository.
func TestDraftWithSeveralImages(t *testing.T) {
	s, b := admin(t)
	s.Internet.Files["example/budget/compose.yaml"] = `services:
  web: {image: "ghcr.io/example/photos:${VERSION:-2.4.0}", build: web, ports: ["8080:8080"]}
  worker: {image: ghcr.io/example/photos-worker, build: worker}
  jobs: {image: budget-jobs, build: jobs}
  main: {build: .}
`
	b.must(setSecret("platform/github", "TOKEN", fake.Token))
	draft, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Repository{Repository: "example/budget"}}))
	if err != nil {
		t.Fatal(err)
	}
	compose := draft.Msg.GetApp().GetCompose()
	if strings.Contains(compose, "build:") || !strings.Contains(compose, "ghcr.io/example/photos:${VERSION:-2.4.0}") || strings.Count(compose, "ghcr.io/example/budget:1.2.0") != 3 {
		t.Errorf("compose.yaml = %s", compose)
	}
}

// TestAddAppFails checks that a failure leaves nothing behind.
func TestAddAppFails(t *testing.T) {
	s, b := admin(t)
	request := &nodekeepv1.AddApp{
		Name: "links", Compose: "services:\n  web:\n    image: example/broken:1\n    environment: {KEY: \"${KEY}\"}\n", Values: []*nodekeepv1.SecretValue{{Name: "KEY", Value: "x"}},
		Route: &nodekeepv1.Route{Host: "links", Container: "links-web", Port: 80, Access: nodekeepv1.Access_ACCESS_PUBLIC},
	}
	run, _ := b.apply(addApp(request))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || run.GetCanUndo() || !strings.Contains(run.GetSummary(), "links-web") {
		t.Errorf("run = %v", run)
	}
	if s.Engine.Find("links-web") != nil || s.Vault.Get(vault.App("links")) != nil {
		t.Error("something of the app is left")
	}
	s.Vault.Set(vault.App("links"), map[string]string{"KEY": "old"})
	b.apply(addApp(request))
	if got := s.Vault.Get(vault.App("links"))["KEY"]; got != "old" {
		t.Errorf("the secret that was there before = %q", got)
	}
	request.Compose = strings.Replace(request.GetCompose(), "broken", "links", 1)
	b.must(addApp(request))
}

// TestAddAppFailsWithData checks that a failure deletes no data that was there before, and
// that a database which stays gets the same random password in the next try.
func TestAddAppFailsWithData(t *testing.T) {
	s, b := admin(t)
	request := &nodekeepv1.AddApp{
		Name:    "board",
		Compose: "services:\n  db:\n    image: postgres:18.1\n    environment: {POSTGRES_PASSWORD: \"${PASSWORD}\"}\n    volumes: [data:/var/lib/postgresql]\n  web:\n    image: example/broken:1\nvolumes: {data: {}}\n",
		Values:  []*nodekeepv1.SecretValue{{Name: "PASSWORD"}, {Name: "TOKEN", Value: "typed"}},
	}
	folder, volume := filepath.Join(filepath.Dir(s.Socket), "state", "stacks", "board"), filepath.Dir(s.Engine.Folder("board_data"))
	left := func() (left []string) {
		t.Helper()
		if run, _ := b.apply(addApp(request)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "board-web") {
			t.Fatalf("run = %v", run)
		}
		for _, path := range []string{folder, volume} {
			if _, err := os.Stat(path); err == nil {
				left = append(left, path)
			}
		}
		return left
	}
	if got := left(); len(got) > 0 {
		t.Errorf("a new app has left %v", got)
	}
	secrets := func() map[string]string { return s.Vault.Get(vault.App("board")) }
	if got := secrets(); got != nil {
		t.Errorf("secrets = %v", got)
	}
	if err := os.MkdirAll(volume, 0o750); err != nil {
		t.Fatal(err)
	}
	if got := left(); !slices.Contains(got, volume) {
		t.Errorf("the volume that was there before is gone")
	}
	if got := secrets(); got["PASSWORD"] == "" || len(got) != 1 {
		t.Errorf("secrets = %v, want only the random one", got)
	}
	password := secrets()["PASSWORD"]
	if left(); secrets()["PASSWORD"] != password {
		t.Error("the next try has another password")
	}
	if err := errors.Join(os.RemoveAll(volume), os.MkdirAll(filepath.Join(folder, "data"), 0o750)); err != nil {
		t.Fatal(err)
	}
	if got := left(); !slices.Contains(got, folder) {
		t.Errorf("the folder that was there before is gone")
	}
	s.Vault.Set(vault.App("board"), nil)
	request.Compose = strings.Replace(request.GetCompose(), "data:/var", "/srv/board:/var", 1)
	if err := errors.Join(os.RemoveAll(folder), os.RemoveAll(volume)); err != nil {
		t.Fatal(err)
	}
	if got := left(); len(got) > 0 || secrets()["PASSWORD"] == "" {
		t.Errorf("with a folder of the node, the run has left %v and the secrets %v", got, secrets())
	}
}

func TestRefusedComposeFiles(t *testing.T) {
	_, b := admin(t)
	for name, test := range map[string]struct{ file, want string }{
		"no YAML":         {"services: [", ""},
		"Docker":          {"services: {web: {image: a, volumes: ['/var/run/docker.sock:/s']}}", "control the node"},
		"control network": {"services: {web: {image: a, networks: [n]}}\nnetworks: {n: {external: true, name: nodekeep}}", "belongs to Nodekeep"},
		"reserved name":   {"services: {web: {image: a, container_name: traefik}}", "belongs to Nodekeep"},
		"build":           {"services: {web: {build: .}}", "builds none"},
		"another file":    {"include: [other.yaml]\nservices: {web: {image: a}}", "one file"},
	} {
		response, err := b.api.CheckCompose(t.Context(), connect.NewRequest(&nodekeepv1.CheckComposeRequest{Name: "links", Compose: test.file}))
		if err != nil {
			t.Fatal(err)
		}
		if got := response.Msg.GetComposition().GetError(); got == "" || !strings.Contains(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
		b.refused(addApp(&nodekeepv1.AddApp{Name: "links", Compose: test.file}))
	}
	// Nodekeep closes the ports of a new app, or does not add it.
	hidden := "x-all: &all\n  web: {image: a, ports: ['8080:80']}\nservices:\n  <<: *all\n"
	if got := b.refused(addApp(&nodekeepv1.AddApp{Name: "links", Compose: hidden})); !strings.Contains(got, "cannot close the ports of web") {
		t.Errorf("a port that Nodekeep does not find: %q", got)
	}
	// Docker chooses a port of the node for one without a number.
	b.must(addApp(&nodekeepv1.AddApp{Name: "random", Compose: "services: {web: {image: 'ghcr.io/example/links:1.0.0', ports: ['8080']}}\n"}))
	if got := b.app("random").GetCompose(); strings.Contains(got, "ports:") {
		t.Errorf("the port is still open: %s", got)
	}
	for _, name := range []string{"traefik", "nodekeep", "Links", "photos", ""} {
		b.refused(addApp(&nodekeepv1.AddApp{Name: name, Compose: "services: {web: {image: 'a:1'}}"}))
	}
}

func TestChangeAnApp(t *testing.T) {
	s, b := admin(t)
	app := b.app("photos")
	edit := func(compose string, version int32) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Compose: compose, Version: version}}}
	}
	newer := strings.Replace(app.GetCompose(), "photos:2.4.0", "photos:2.4.1", 1)
	b.refused(edit(app.GetCompose(), app.GetVersion()))
	run := b.must(edit(newer, app.GetVersion()))
	if got := s.Engine.Find("photos-web").Image; got != "ghcr.io/example/photos:2.4.1" {
		t.Errorf("image = %s", got)
	}
	if got := b.refused(edit(app.GetCompose(), app.GetVersion())); !strings.Contains(got, "in the meantime") {
		t.Errorf("an edit of an old version: %s", got)
	}
	versions, err := b.api.ListAppVersions(t.Context(), connect.NewRequest(&nodekeepv1.ListAppVersionsRequest{Name: "photos"}))
	if err != nil || len(versions.Msg.GetVersions()) != 2 || len(versions.Msg.GetVersions()[0].GetChanges()) != 2 {
		t.Errorf("versions = %v, %v", versions, err)
	}

	// A version that does not work never becomes the current one.
	failed, _ := b.apply(edit(strings.Replace(newer, "photos:2.4.1", "photos-broken:1", 1), 0))
	if got := s.Engine.Find("photos-web").Image; failed.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || got != "ghcr.io/example/photos:2.4.1" || b.app("photos").GetCompose() != newer {
		t.Errorf("run = %v, image %s", failed, got)
	}
	b.undo(run)
	if got := s.Engine.Find("photos-web").Image; got != "ghcr.io/example/photos:2.4.0" || b.app("photos").GetVersion() != 3 {
		t.Errorf("image after the undo = %s", got)
	}

	limit := uint64(1 << 30)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ConfigureApp{ConfigureApp: &nodekeepv1.ConfigureApp{Name: "photos", Services: []*nodekeepv1.ServiceSettings{
		{Service: "web", MemoryLimitBytes: &limit, Settings: []*nodekeepv1.Setting{{Name: "TITLE", Value: "Family: photos"}}},
	}}}})
	if web := s.Engine.Find("photos-web"); web.Limit != limit || web.Environment["TITLE"] != "Family: photos" {
		t.Errorf("container = %+v", web)
	}
}

// TestNewVersionBehindAnAnchor changes an image that the services only refer to. The plan has the
// same steps as for one that they name.
func TestNewVersionBehindAnAnchor(t *testing.T) {
	_, b := admin(t)
	edit := func(image string) *nodekeepv1.Change {
		file := "x-image: &img ghcr.io/example/recipes:" + image + "\nservices: {web: {image: *img, mem_limit: 256m}}\n"
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "recipes", Compose: file}}}
	}
	b.must(edit("1.9.2"))
	if plan := b.plan(edit("1.9.3")); !slices.Contains(plan.GetSteps(), "Download the images") {
		t.Errorf("the plan has the steps %q", plan.GetSteps())
	}
}

func setSecret(path, name, value string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecrets{SetSecrets: &nodekeepv1.SetSecrets{Path: path, Values: []*nodekeepv1.SecretValue{{Name: name, Value: value}}}}}
}

func TestSecrets(t *testing.T) {
	s, b := admin(t)
	run := b.must(setSecret("apps/photos", "DB_PASSWORD", "it's new"))
	if got := s.Engine.Find("photos-web").Environment["DATABASE_URL"]; got != "postgres://photos:it's new@db/photos" {
		t.Errorf("environment = %s", got)
	}
	// The variable alone would not change the password of a database that has data.
	if got := s.Host.Inputs("photos-db"); len(got) != 1 || !strings.Contains(got[0], `ALTER USER "photos" PASSWORD 'it''s new';`) {
		t.Errorf("the database has got %q", got)
	}
	stored, err := s.Store.Lines(t.Context(), run.GetId(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range stored {
		if strings.Contains(line.Text, "it's new") {
			t.Errorf("the log has the password: %s", line.Text)
		}
	}

	response, err := b.api.ListSecrets(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range response.Msg.GetSecrets() {
		switch secret.GetPath() {
		case "apps/photos":
			if strings.Join(secret.GetContainers(), ",") != "photos-db,photos-web" || len(secret.GetOutdatedContainers()) != 0 || !secret.GetEditable() {
				t.Errorf("secret = %v", secret)
			}
		case "platform/pocket-id":
			if secret.GetEditable() || secret.GetDescription() == "" {
				t.Errorf("secret = %v", secret)
			}
		}
	}
	b.refused(setSecret("platform/pocket-id", "ENCRYPTION_KEY", "x"))
	b.refused(setSecret("apps/photos", "COMPOSE_FILE", "other.yaml"))
	b.refused(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSecret{RemoveSecret: &nodekeepv1.RemoveSecret{Path: "apps/photos", Name: "DB_PASSWORD"}}})

	// The undo also takes back what somebody has saved since then, and tells so.
	b.must(setSecret("apps/photos", "OTHER", "x"))
	var names []string
	for _, item := range b.plan(undo(run)).GetDifferences() {
		names = append(names, item.GetLabel()+": "+item.GetAfter())
	}
	if !slices.Equal(names, []string{"DB_PASSWORD: The older value", "OTHER: Removed"}) {
		t.Errorf("the undo changes %q", names)
	}
	b.undo(run)
	if got := s.Vault.Get("apps/photos")["DB_PASSWORD"]; got != "fake-password" {
		t.Errorf("the password after the undo = %q", got)
	}

	// The value reaches only the user who has asked for it, and neither the log nor the history.
	shown := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ShowSecret{ShowSecret: &nodekeepv1.ShowSecret{Path: "apps/photos", Name: "DB_PASSWORD"}}})
	result, err := b.api.GetRunResult(t.Context(), connect.NewRequest(&nodekeepv1.GetRunResultRequest{RunId: shown.GetId()}))
	if err != nil || result.Msg.GetValue() != "fake-password" {
		t.Errorf("result = %v, %v", result, err)
	}
	reads, err := b.api.ListSecretReads(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretReadsRequest{}))
	if err != nil || len(reads.Msg.GetReads()) != 1 || reads.Msg.GetReads()[0].GetTarget() != "DB_PASSWORD of Photos" {
		t.Errorf("reads = %v, %v", reads, err)
	}
	key := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ShowRecoveryKey{ShowRecoveryKey: &nodekeepv1.ShowRecoveryKey{}}})
	result, err = b.api.GetRunResult(t.Context(), connect.NewRequest(&nodekeepv1.GetRunResultRequest{RunId: key.GetId()}))
	if err != nil || result.Msg.GetValue() != "fake-recovery-key" {
		t.Errorf("recovery key = %v, %v", result, err)
	}
	// It opens all backups, so it counts as a secret that somebody has read.
	reads, err = b.api.ListSecretReads(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretReadsRequest{}))
	if err != nil || len(reads.Msg.GetReads()) != 2 || reads.Msg.GetReads()[0].GetTarget() != "The recovery key" || !strings.HasPrefix(reads.Msg.GetReads()[0].GetActor(), fake.Alex.Name) {
		t.Errorf("reads = %v, %v", reads, err)
	}
}

// TestChangeSecretLater checks that the containers of an app can keep an old value until somebody starts them again.
func TestChangeSecretLater(t *testing.T) {
	s, b := admin(t)
	later := func(name, value string) *nodekeepv1.Change {
		change := setSecret("apps/photos", name, value)
		change.GetSetSecrets().Later = true
		return change
	}
	get := func(name string) *nodekeepv1.GetSecretResponse {
		response, err := b.api.GetSecret(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretRequest{Path: "apps/photos", Name: name}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	// The database would have another password than what signs in to it.
	if got := b.refused(later("DB_PASSWORD", "new")); !strings.Contains(got, "start again now") {
		t.Errorf("the refusal = %q", got)
	}
	if !slices.ContainsFunc(get("DB_PASSWORD").GetUses(), func(use *nodekeepv1.SecretUse) bool {
		return use.GetContainer() == "photos-db" && use.GetSetsPassword()
	}) {
		t.Errorf("uses = %v", get("DB_PASSWORD").GetUses())
	}

	b.must(setSecret("apps/photos", "API_KEY", "first"))
	app := b.app("photos")
	b.must(editApp(app, strings.Replace(app.GetCompose(), "DATABASE_URL:", "API_KEY: ${API_KEY}\n      DATABASE_URL:", 1)))
	key := func() string { return s.Engine.Find("photos-web").Environment["API_KEY"] }
	run := b.must(later("API_KEY", "second"))
	if secret := get("API_KEY").GetSecret(); key() != "first" || !slices.Equal(secret.GetOutdatedContainers(), []string{"photos-web"}) {
		t.Errorf("the container has %q, and the secret is %v", key(), secret)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	if secret := get("API_KEY").GetSecret(); key() != "second" || len(secret.GetOutdatedContainers()) != 0 {
		t.Errorf("after the restart, the container has %q, and the secret is %v", key(), secret)
	}
	// What has not restarted the app does not do so when it goes back either.
	b.undo(run)
	if got := s.Vault.Get("apps/photos")["API_KEY"]; got != "first" || key() != "second" {
		t.Errorf("after the undo, OpenBao has %q and the container %q", got, key())
	}

	// Another password of the database needs the restart, and an undo cannot ask for it.
	run = b.must(later("API_KEY", "third"))
	password := s.Vault.Get("apps/photos")["DB_PASSWORD"]
	b.must(setSecret("apps/photos", "DB_PASSWORD", "another"))
	b.undo(run)
	if values := s.Vault.Get("apps/photos"); values["API_KEY"] != "first" || values["DB_PASSWORD"] != password || key() != "first" || s.Engine.Find("photos-db").Environment["POSTGRES_PASSWORD"] != password {
		t.Errorf("after the undo of both, OpenBao has %v, and the container %q", values, key())
	}
}

func TestDirectAccess(t *testing.T) {
	s, b := admin(t)
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "photos", Services: []string{"web"}}}})
	web := s.Engine.Find("photos-web")
	if web.Environment["OPENBAO_ROLE_ID"] == "" || web.Environment["OPENBAO_SECRET_ID"] == "" || !slices.Contains(web.Networks, "photos-secrets") || !slices.Contains(s.Engine.Find("openbao").Networks, "photos-secrets") {
		t.Errorf("container = %+v", web)
	}
	if got := s.Engine.Find("photos-db"); got.Environment["OPENBAO_ROLE_ID"] != "" || slices.Contains(got.Networks, "photos-secrets") {
		t.Errorf("the database can ask OpenBao too: %+v", got)
	}
	vaultState, err := b.api.GetVault(t.Context(), connect.NewRequest(&nodekeepv1.GetVaultRequest{}))
	if err != nil || !vaultState.Msg.GetOpen() || strings.Join(vaultState.Msg.GetReachableBy(), ",") != "Photos" {
		t.Errorf("vault = %v, %v", vaultState, err)
	}
	b.undo(run)
	if web := s.Engine.Find("photos-web"); web.Environment["OPENBAO_ROLE_ID"] != "" || slices.Contains(web.Networks, "photos-secrets") || len(s.Vault.Roles("app-photos")) != 0 {
		t.Errorf("after the undo: %+v, roles %q", web, s.Vault.Roles("app-photos"))
	}
}

// TestSwitchAccess turns the access of services on and off one by one, as two people could do at the
// same time. No change brings back what another one has ended.
func TestSwitchAccess(t *testing.T) {
	s, b := admin(t)
	service := func(name string, on bool) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "photos", Only: &nodekeepv1.SetSecretAccess_Service{Service: &nodekeepv1.ServiceAccess{Name: name, On: on}}}}}
	}
	write := func(on bool) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "photos", Only: &nodekeepv1.SetSecretAccess_Write{Write: on}}}}
	}
	want := func(canWrite bool, services ...string) {
		t.Helper()
		response, err := b.api.GetSecretAccess(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretAccessRequest{App: "photos"}))
		if err != nil {
			t.Fatal(err)
		}
		if got := response.Msg.GetAccess(); !slices.Equal(got.GetServices(), services) || got.GetCanWrite() != canWrite {
			t.Errorf("access = %v, want %v of %q", got, canWrite, services)
		}
	}
	b.refused(write(true)) // Nobody has access.
	b.refused(service("cache", true))
	b.must(service("web", true))
	b.must(service("db", true))
	b.must(write(true))
	want(true, "db", "web")

	first := b.must(service("web", false))
	second := b.must(service("db", false))
	want(false)
	if roles := s.Vault.Roles("app-photos"); len(roles) != 0 {
		t.Errorf("roles = %q", roles)
	}
	b.undo(first)
	want(false, "web")
	b.undo(second)
	want(true, "db", "web")

	// A service leaves the file, and its access can still end.
	app := b.app("photos")
	b.must(service("db", false))
	compose := strings.ReplaceAll(app.GetCompose(), "  web:\n", "  site:\n    container_name: photos-web\n")
	if compose == app.GetCompose() {
		t.Fatalf("the file is\n%s", compose)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose}}})
	want(true, "web")
	b.must(service("site", true))
	want(true, "site", "web")
	b.must(write(false))
	b.must(service("web", false))
	want(false, "site")
	b.refused(service("web", true))
}

func TestRenewAccess(t *testing.T) {
	s, b := admin(t)
	renew := func(app string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RenewAccess{RenewAccess: &nodekeepv1.RenewAccess{App: app}}}
	}
	before := s.Vault.Access()
	for range 2 { // The new access can be renewed too.
		b.must(renew(""))
		access := s.Vault.Access()
		if len(access) != 1 || slices.Equal(access, before) {
			t.Errorf("OpenBao accepts %q, and before %q", access, before)
		}
		before = access
	}

	b.refused(renew("photos"))
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "photos", Services: []string{"web"}}}})
	credentials := func() (secret string, roles []string) {
		return s.Engine.Find("photos-web").Environment["OPENBAO_SECRET_ID"], s.Vault.Roles("app-photos")
	}
	secret, roles := credentials()
	b.must(renew("photos"))
	now, after := credentials()
	if now == "" || now == secret || len(after) != 1 || slices.Equal(after, roles) || !slices.Contains(s.Vault.Access(), now) {
		t.Errorf("the credentials are %q of %q, and before %q of %q", now, after, secret, roles)
	}

	// The app has removed a value that it needs, so it cannot start again.
	values := s.Vault.Get("apps/photos")
	s.Vault.Set("apps/photos", map[string]string{})
	if run := b.finish(b.plan(renew("photos"))); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if running, _ := credentials(); running != now || !slices.Contains(s.Vault.Access(), now) {
		t.Errorf("the running app has %q, and OpenBao accepts %q", running, s.Vault.Access())
	}
	s.Vault.Set("apps/photos", values)
	b.must(renew("photos"))
	if now, roles := credentials(); len(roles) != 1 || !slices.Contains(s.Vault.Access(), now) {
		t.Errorf("the app has %q of %q", now, roles)
	}
}

func TestContainer(t *testing.T) {
	s, b := admin(t)
	get := func(name string) *nodekeepv1.GetContainerResponse {
		response, err := b.api.GetContainer(t.Context(), connect.NewRequest(&nodekeepv1.GetContainerRequest{Name: name}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	if got := get("photos-web"); got.GetWorkloadTitle() != "Photos" || got.GetProblem() != nil || got.GetStartTime() == nil || len(got.GetIsolation()) != 13 || !strings.HasPrefix(got.GetImageDigest(), "sha256:") {
		t.Errorf("container = %v", got)
	}
	web := s.Engine.Find("photos-web")
	web.Running, web.OutOfMemory = false, true
	if got := get("photos-web").GetProblem(); got.GetSolution() != nodekeepv1.ProblemSolution_PROBLEM_SOLUTION_CONFIGURATION {
		t.Errorf("problem = %v", got)
	}
	if got := get("traefik"); !got.GetPlatform() || got.GetCanStop() {
		t.Errorf("container = %v", got)
	}

	stream, err := b.api.StreamLogs(t.Context(), connect.NewRequest(&nodekeepv1.StreamLogsRequest{Containers: []string{"photos-web", "photos-db"}, Tail: 10}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	problems, lines := 0, 0
	for lines < 4 && stream.Receive() {
		for _, entry := range stream.Msg().GetEntries() {
			lines++
			if entry.GetProblem() {
				problems++
			}
		}
	}
	if problems != 1 || lines != 4 {
		t.Errorf("%d lines, %d problems, %v", lines, problems, stream.Err())
	}
	// The page then asks again, and finds the container that takes the place of the old one.
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: &nodekeepv1.WorkloadTarget{Workload: "photos", Container: "photos-db"}}})
	for stream.Receive() {
	}
	if stream.Err() != nil {
		t.Errorf("the stream ended with %v", stream.Err())
	}
}

func TestTerminal(t *testing.T) {
	s, b := admin(t)
	id := b.begin(b.plan(&nodekeepv1.Change{Change: &nodekeepv1.Change_OpenTerminal{OpenTerminal: &nodekeepv1.OpenTerminal{Container: "photos-web"}}}))
	write := func(from *browser, input string) error {
		_, err := from.api.WriteTerminal(t.Context(), connect.NewRequest(&nodekeepv1.WriteTerminalRequest{RunId: id, Input: []byte(input), Columns: 80, Rows: 24}))
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	for write(b, "") != nil {
		if time.Now().After(deadline) {
			t.Fatal("the terminal does not open")
		}
		time.Sleep(20 * time.Millisecond)
	}
	stranger := open(t, s, fake.Sam)
	stranger.visit("/auth/login")
	if err := write(stranger, "echo\r"); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("someone else can write: %v", err)
	}
	stream, err := b.api.StreamTerminal(t.Context(), connect.NewRequest(&nodekeepv1.StreamTerminalRequest{RunId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if err := write(b, "echo hello\rexit\r"); err != nil {
		t.Fatal(err)
	}
	output := ""
	for stream.Receive() {
		output += string(stream.Msg().GetOutput())
	}
	if !strings.Contains(output, "\nhello\r\n") {
		t.Errorf("output = %q", output)
	}
	run, lines := b.follow(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetTerminal() || !slices.Contains(lines, "hello") {
		t.Errorf("run = %v, log %q", run, lines)
	}
	if err := write(b, "x"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("a closed terminal takes input: %v", err)
	}
}

// An app that may write to OpenBao changes a value without Nodekeep.
func TestRestartHandsOverNewSecrets(t *testing.T) {
	s, b := admin(t)
	before := s.Engine.Find("photos-web").Labels[docker.SecretsLabel]
	s.Vault.Set("apps/photos", map[string]string{"DB_PASSWORD": "changed by the app"})
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	if after := s.Engine.Find("photos-web").Labels[docker.SecretsLabel]; after == before || !strings.Contains(after, apps.Hash("changed by the app")) {
		t.Errorf("the container has the values %s, and had %s before", after, before)
	}

	// One that uses the network of another one is created again together with it.
	b.must(addApp(&nodekeepv1.AddApp{
		Name: "links", Values: []*nodekeepv1.SecretValue{{Name: "KEY", Value: "old"}},
		Compose: "services:\n  vpn: {image: 'ghcr.io/example/links:1.0.0', environment: {KEY: '${KEY}'}}\n  web: {image: 'ghcr.io/example/links:1.0.0', network_mode: 'service:vpn'}\n",
	}))
	s.Vault.Set("apps/links", map[string]string{"KEY": "changed by the app"})
	id := s.Engine.Find("links-web").ID()
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "links"}}})
	if s.Engine.Find("links-web").ID() == id {
		t.Error("links-web is still the container from before")
	}
}

func TestStartHandsOverNewSecrets(t *testing.T) {
	s, b := admin(t)
	web := func() *fake.Container { return s.Engine.Find("photos-web") }
	b.must(stop("photos", ""))
	s.Vault.Set("apps/photos", map[string]string{"DB_PASSWORD": "changed by the app"})
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos", Container: "photos-web"}}})
	if !web().Running || !strings.Contains(web().Labels[docker.SecretsLabel], apps.Hash("changed by the app")) {
		t.Errorf("photos-web = %v", web())
	}
	if s.Engine.Find("photos-db").Running {
		t.Error("photos-db runs too")
	}
	b.undo(run)
	if web().Running {
		t.Error("photos-web still runs after the undo")
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	if db := s.Engine.Find("photos-db"); !web().Running || !db.Running || !strings.Contains(db.Labels[docker.SecretsLabel], apps.Hash("changed by the app")) {
		t.Errorf("photos-web = %v, photos-db = %v", web(), db)
	}
}

func TestWhoReadWhat(t *testing.T) {
	s, b := admin(t)
	log := filepath.Join(filepath.Dir(s.Socket), "state", "data", "openbao", "audit", "audit.log")
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		t.Fatal(err)
	}
	line := func(second, operation, path, problem string) string {
		return `{"time":"2026-01-02T03:04:` + second + `Z","type":"response","auth":{"metadata":{"role_name":"app-photos"}},"request":{"operation":"` + operation + `","path":"` + path + `","remote_address":"172.20.0.3"},"error":"` + problem + `"}` + "\n"
	}
	if err := errors.Join(
		os.WriteFile(log+".1", []byte(strings.Replace(line("01", "read", "secret/data/apps/photos", ""), "app-photos", "app-photos.x", 1)), 0o600),
		os.WriteFile(log, []byte(line("02", "update", "auth/approle/login", "")+line("03", "read", "secret/data/apps/recipes", "permission denied")+
			strings.Replace(line("04", "read", "secret/data/apps/recipes", ""), "app-photos", "app-.x", 1)), 0o600), // Nodekeep itself
	); err != nil {
		t.Fatal(err)
	}
	response, err := b.api.ListSecretReads(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretReadsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, read := range response.Msg.GetReads() {
		got = append(got, fmt.Sprintf("%s %s %s refused=%t", read.GetActor(), read.GetAction(), read.GetTarget(), read.GetRefused()))
	}
	want := []string{"Photos read Secrets of Recipes refused=true", "Photos read Secrets of Photos refused=false"}
	if !slices.Equal(got, want) {
		t.Errorf("reads = %q, want %q", got, want)
	}

	secret, err := b.api.GetSecret(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretRequest{Path: "apps/photos", Name: "DB_PASSWORD"}))
	if err != nil {
		t.Fatal(err)
	}
	// The request of the log is from long ago, so that the creation of the containers is the last read.
	if got := secret.Msg; got.GetAsks() || got.GetReads() != 0 || got.GetReadStartTime() == nil || got.GetSecret().GetReadBy() != "Photos" {
		t.Errorf("secret = %v", got)
	}
	var uses []string
	for _, use := range secret.Msg.GetUses() {
		uses = append(uses, use.GetContainer()+" "+strings.Join(use.GetVariables(), ","))
	}
	if want := []string{"photos-db POSTGRES_PASSWORD", "photos-web DATABASE_URL"}; !slices.Equal(uses, want) {
		t.Errorf("uses = %q, want %q", uses, want)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ShowSecret{ShowSecret: &nodekeepv1.ShowSecret{Path: "apps/photos", Name: "DB_PASSWORD"}}})
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecrets{SetSecrets: &nodekeepv1.SetSecrets{Path: "apps/recipes", Values: []*nodekeepv1.SecretValue{{Name: "TOKEN", Value: "new"}}}}})
	if secret, err = b.api.GetSecret(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretRequest{Path: "apps/recipes", Name: "TOKEN"})); err != nil || !strings.HasPrefix(secret.Msg.GetVersions()[0].GetActor(), fake.Alex.Name) {
		t.Errorf("versions = %v, %v; want that Alex has saved it", secret, err)
	}
	// An app can write its own secrets, also while a run about them goes on. That is not by Alex.
	s.Vault.Set("apps/recipes", map[string]string{"TOKEN": "by the app"})
	if secret, err = b.api.GetSecret(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretRequest{Path: "apps/recipes", Name: "TOKEN"})); err != nil || secret.Msg.GetVersions()[0].GetActor() != "" || !strings.HasPrefix(secret.Msg.GetVersions()[1].GetActor(), fake.Alex.Name) {
		t.Errorf("versions = %v, %v; want that only the older one is by Alex", secret, err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	file, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{line("05", "read", "secret/data/apps/photos", "permission denied"), line("05", "update", "secret/data/apps/photos", ""), line("05", "update", "secret/data/apps/recipes", "")} {
		if _, err := file.WriteString(strings.Replace(entry, "2026-01-02T03:04:05Z", now, 1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	// What an app writes is no read.
	if secret, err = b.api.GetSecret(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretRequest{Path: "apps/photos", Name: "DB_PASSWORD"})); err != nil || secret.Msg.GetReads() != 1 || secret.Msg.GetRefusedReads() != 1 {
		t.Errorf("secret = %v, %v; want one read, which was refused", secret, err)
	}
	list, err := b.api.ListSecrets(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
	if err != nil || list.Msg.GetRefusedReads() != 1 {
		t.Errorf("refused reads = %d, %v; want one", list.Msg.GetRefusedReads(), err)
	}
	for _, secret := range list.Msg.GetSecrets() {
		if secret.GetName() == platform.PocketIDEncryption && (secret.GetReadTime() == nil || secret.GetReadBy() != "Pocket ID") {
			t.Errorf("secret = %v, want that its container has read it", secret)
		}
	}
	// Without the log, the secrets are still there, and nobody says that no read was refused.
	if err := errors.Join(os.Remove(log), os.Mkdir(log, 0o700)); err != nil {
		t.Fatal(err)
	}
	if list, err = b.api.ListSecrets(t.Context(), connect.NewRequest(&nodekeepv1.ListSecretsRequest{})); err != nil || len(list.Msg.GetSecrets()) == 0 || list.Msg.RefusedReads != nil {
		t.Errorf("ListSecrets() without the log = %v, %v", list, err)
	}
	if secret, err = b.api.GetSecret(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretRequest{Path: "apps/photos", Name: "DB_PASSWORD"})); err != nil || secret.Msg.GetReadStartTime() != nil {
		t.Errorf("GetSecret() without the log = %v, %v", secret, err)
	}
	if _, err := b.api.GetHistoryOverview(t.Context(), connect.NewRequest(&nodekeepv1.GetHistoryOverviewRequest{})); err != nil {
		t.Errorf("GetHistoryOverview() without the log = %v", err)
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}

	accessOf := func(app string) *nodekeepv1.SecretAccess {
		t.Helper()
		response, err := b.api.GetSecretAccess(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretAccessRequest{App: app}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetAccess()
	}
	if got := accessOf("photos"); got.GetTitle() != "Photos" || got.GetSecrets() == 0 || len(got.GetServices()) != 0 || !slices.Equal(got.GetAvailableServices(), []string{"web", "db"}) || got.GetLastReadTime() != nil {
		t.Errorf("access = %v", got)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "photos", Services: []string{"web"}}}})
	// A read that was refused is none.
	if got := accessOf("photos"); !slices.Equal(got.GetServices(), []string{"web"}) || got.GetLastReadTime().AsTime().Second() != 1 {
		t.Errorf("access = %v", got)
	}
	if _, err := b.api.GetSecretAccess(t.Context(), connect.NewRequest(&nodekeepv1.GetSecretAccessRequest{App: "nothing"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("the access of an app that does not exist = %v", err)
	}
}

// finish applies a plan that was made before, and waits for the end of the run.
func (b *browser) finish(plan *nodekeepv1.Plan) *nodekeepv1.Run {
	b.Helper()
	run, _ := b.follow(b.begin(plan))
	return run
}

func TestPlansThatAreTooOld(t *testing.T) {
	s, b := admin(t)
	edit := func(line string) *nodekeepv1.Change {
		app := b.app("photos")
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: app.GetCompose() + line}}}
	}
	old := b.plan(edit("x-one: 1\n"))
	b.must(edit("x-two: 2\n"))
	if run := b.finish(old); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "in the meantime") {
		t.Errorf("run = %v", run)
	}
	if got := b.app("photos").GetCompose(); strings.Contains(got, "x-one") || !strings.Contains(got, "x-two") {
		t.Errorf("compose.yaml = %s", got)
	}

	// The app itself has written to OpenBao until the user applies the plan.
	plan := b.plan(setSecret("apps/photos", "OTHER", "x"))
	values := maps.Clone(s.Vault.Get("apps/photos"))
	values["TOKEN"] = "from the app"
	s.Vault.Set("apps/photos", values)
	if run := b.finish(plan); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if got := s.Vault.Get("apps/photos"); got["TOKEN"] != "from the app" || got["OTHER"] != "" {
		t.Errorf("secrets = %v", got)
	}

	// Nothing uses this one, so no container starts again.
	remove := b.plan(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSecret{RemoveSecret: &nodekeepv1.RemoveSecret{Path: "apps/photos", Name: "TOKEN"}}})
	values = maps.Clone(s.Vault.Get("apps/photos"))
	values["OTHER"] = "from the app"
	s.Vault.Set("apps/photos", values)
	if run := b.finish(remove); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || s.Vault.Get("apps/photos")["OTHER"] != "from the app" {
		t.Errorf("run = %v, secrets = %v", run, s.Vault.Get("apps/photos"))
	}

	request := &nodekeepv1.AddApp{Name: "links", Title: "Links", Compose: "services: {web: {image: 'ghcr.io/example/links:1.0.0'}}"}
	second := b.plan(addApp(request))
	b.must(addApp(request))
	if run := b.finish(second); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if b.app("links").GetVersion() != 1 || s.Engine.Find("links-web") == nil {
		t.Error("the first app is gone")
	}
}

func TestNameOfADraft(t *testing.T) {
	_, b := admin(t)
	draft, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Compose{Compose: "name: photos\nservices: {web: {image: 'a:1', expose: [80]}}"}}))
	if err != nil {
		t.Fatal(err)
	}
	app := draft.Msg.GetApp()
	if app.GetName() != "photos-2" || !strings.HasPrefix(app.GetRoutes()[0].GetHost(), "photos-2.") || app.GetRoutes()[0].GetContainer() != "photos-2-web" {
		t.Errorf("app = %v", app)
	}
}

func TestSecretsOfARemovedApp(t *testing.T) {
	s, b := admin(t)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: "photos"}}})
	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSecret{RemoveSecret: &nodekeepv1.RemoveSecret{Path: "apps/photos", Name: "DB_PASSWORD"}}})
	if got := s.Vault.Get("apps/photos"); got["DB_PASSWORD"] != "" {
		t.Errorf("secrets = %v", got)
	}
	b.undo(run)
	if got := s.Vault.Get("apps/photos"); got["DB_PASSWORD"] != "fake-password" {
		t.Errorf("secrets after the undo = %v", got)
	}
	b.refused(setSecret("apps/nobody", "KEY", "x"))
}

// TestFollowTheRepository checks that an app gets what is new in the Compose file of its
// repository, and keeps what the user has changed.
func TestFollowTheRepository(t *testing.T) {
	s, b := admin(t)
	const file = "example/budget/compose.yaml"
	b.must(setSecret("platform/github", "TOKEN", fake.Token))
	draft, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Repository{Repository: "example/budget"}}))
	if err != nil {
		t.Fatal(err)
	}
	app := draft.Msg.GetApp()
	b.must(addApp(&nodekeepv1.AddApp{
		Name: "budget", Title: "Budget", Source: app.GetSource(), Compose: strings.Replace(app.GetCompose(), "image: postgres:18.1", "image: postgres:18.2", 1),
		Values: []*nodekeepv1.SecretValue{{Name: "DB_PASSWORD"}},
	}))
	look := func() *nodekeepv1.SourceChange {
		b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{VersionsOnly: true}}})
		return b.app("budget").GetSourceChange()
	}
	if got := look(); got != nil {
		t.Fatalf("nothing has changed, but %v", got)
	}

	before := s.Internet.Files[file]
	release := func(version string, changes ...string) {
		s.Internet.Files["example/budget@"+s.Internet.Releases["example/budget"]+"/compose.yaml"] = s.Internet.Files[file]
		s.Internet.Files[file], s.Internet.Releases["example/budget"] = strings.NewReplacer(changes...).Replace(before), version
	}
	release("v1.3.0", "      DATABASE_URL", "      CURRENCY: CHF\n      DATABASE_URL", "postgres:18.1", "postgres:18.3")
	found := look()
	if found.GetRef() != "v1.3.0" || !slices.Contains(found.GetChanges(), "+      CURRENCY: CHF") || !slices.Contains(found.GetConflicts(), "+    image: postgres:18.3") {
		t.Fatalf("change = %v", found)
	}
	for text, want := range map[string]bool{"CURRENCY: CHF": true, "ghcr.io/example/budget:1.2.0": true, "postgres:18.2": true, "build:": false, "8080:8080": false} {
		if strings.Contains(found.GetCompose(), text) != want {
			t.Errorf("%q is in the file: %t\n%s", text, !want, found.GetCompose())
		}
	}
	workloads, err := b.api.ListWorkloads(t.Context(), connect.NewRequest(&nodekeepv1.ListWorkloadsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range workloads.Msg.GetApps() {
		if item.GetSourceChanged() == (item.GetName() == "recipes") {
			t.Errorf("%s has changed: %t", item.GetName(), item.GetSourceChanged())
		}
	}

	edit := func(compose, id string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "budget", Compose: compose, SourceChange: id}}}
	}
	if got := b.refused(edit(found.GetCompose(), "another")); !strings.Contains(got, "once more") {
		t.Errorf("another change: %s", got)
	}
	run := b.must(edit(found.GetCompose(), found.GetId()))
	if got := b.app("budget"); got.GetSourceChange() != nil || got.GetSource().GetRef() != "v1.3.0" || !strings.Contains(got.GetCompose(), "CURRENCY: CHF") {
		t.Errorf("app = %v", got)
	}
	if got := look(); got != nil {
		t.Errorf("the change is there again: %v", got)
	}
	b.undo(run)
	if got := b.app("budget").GetSourceChange(); got.GetId() != found.GetId() {
		t.Errorf("after the undo, the change is %v", got)
	}

	// The user can also stay with the own file.
	b.must(edit(b.app("budget").GetCompose(), found.GetId()))
	if got := b.app("budget"); got.GetSourceChange() != nil || strings.Contains(got.GetCompose(), "CURRENCY") {
		t.Errorf("app = %v", got)
	}
	release("v1.4.0", "      DATABASE_URL", "      CURRENCY: EUR\n      DATABASE_URL")
	if got := look(); got.GetRef() != "v1.4.0" || !slices.Contains(got.GetChanges(), "+      CURRENCY: EUR") {
		t.Errorf("the next change = %v", got)
	}
}

// TestChangeTheSource lets an app that the user has written follow a repository, and no other one again.
func TestChangeTheSource(t *testing.T) {
	_, b := admin(t)
	b.must(setSecret("platform/github", "TOKEN", fake.Token))
	b.must(addApp(&nodekeepv1.AddApp{Name: "budget", Title: "Budget", Compose: "services:\n  web:\n    image: ghcr.io/example/budget:1.2.0\n"}))
	source := func(repository string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetAppSource{SetAppSource: &nodekeepv1.SetAppSource{Name: "budget", Repository: repository}}}
	}
	if got := b.refused(source("example/missing")); got == "" {
		t.Error("a repository that does not exist works")
	}
	before := b.app("budget")
	run := b.must(source("https://github.com/example/budget"))
	app := b.app("budget")
	if got := app.GetSource(); got.GetRepository() != "example/budget" || got.GetFile() != "compose.yaml" || !got.GetReleases() {
		t.Errorf("source = %v", got)
	}
	if app.GetCompose() != before.GetCompose() || len(app.GetSourceChange().GetChanges()) == 0 || !strings.Contains(app.GetSourceChange().GetCompose(), "DATABASE_URL") {
		t.Errorf("app = %v", app)
	}
	b.undo(run)
	if got := b.app("budget"); got.GetSource() != nil || got.GetSourceChange() != nil {
		t.Errorf("after the undo, the app is %v", got)
	}
	b.must(source("example/budget"))
	b.must(source(""))
	if got := b.app("budget"); got.GetSource() != nil || got.GetSourceChange() != nil {
		t.Errorf("without a source, the app is %v", got)
	}
}

// TestChangeTheSourceBack checks that a change in the repository which nobody has looked at is still
// there after the app has followed another one, or none.
func TestChangeTheSourceBack(t *testing.T) {
	const file = "example/budget/compose.yaml"
	s, b := admin(t)
	delete(s.Internet.Releases, "example/budget") // It follows the branch main then.
	b.must(setSecret("platform/github", "TOKEN", fake.Token))
	draft, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Repository{Repository: "example/budget"}}))
	if err != nil {
		t.Fatal(err)
	}
	app := draft.Msg.GetApp()
	b.must(addApp(&nodekeepv1.AddApp{Name: "budget", Source: app.GetSource(), Compose: app.GetCompose(), Values: []*nodekeepv1.SecretValue{{Name: "DB_PASSWORD"}}}))
	s.Internet.Files[file] = strings.Replace(s.Internet.Files[file], "      DATABASE_URL", "      CURRENCY: CHF\n      DATABASE_URL", 1)
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	want := b.app("budget").GetSourceChange().GetId()
	if want == "" {
		t.Fatal("nothing has changed in the repository")
	}
	for _, repository := range []string{"example/ops", ""} {
		run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SetAppSource{SetAppSource: &nodekeepv1.SetAppSource{Name: "budget", Repository: repository}}})
		b.scan(&nodekeepv1.Scan{VersionsOnly: true})
		if got := b.app("budget"); got.GetSource().GetRepository() != repository || got.GetSourceChange().GetId() == want {
			t.Errorf("with the source %q, the app is %v", repository, got)
		}
		b.undo(run)
		if got := b.app("budget").GetSourceChange().GetId(); got != want {
			t.Errorf("after the undo of %q, the change is %q, want %q", repository, got, want)
		}
	}
}

// TestFollowTheRepositoryAgain checks an app that has the name of one that was there before,
// and one whose repository nobody may see any more.
func TestFollowTheRepositoryAgain(t *testing.T) {
	const file = "example/budget/compose.yaml"
	s, b := admin(t)
	delete(s.Internet.Releases, "example/budget") // It follows the branch main then.
	b.must(setSecret("platform/github", "TOKEN", fake.Token))
	add := func() {
		t.Helper()
		draft, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Repository{Repository: "example/budget"}}))
		if err != nil {
			t.Fatal(err)
		}
		app := draft.Msg.GetApp()
		b.must(addApp(&nodekeepv1.AddApp{Name: "budget", Source: app.GetSource(), Compose: app.GetCompose(), Values: []*nodekeepv1.SecretValue{{Name: "DB_PASSWORD"}}}))
	}
	edit := func(line string) {
		s.Internet.Files[file] = strings.Replace(s.Internet.Files[file], "      DATABASE_URL", "      "+line+"\n      DATABASE_URL", 1)
	}
	changes := func() []string {
		b.scan(&nodekeepv1.Scan{VersionsOnly: true})
		return b.app("budget").GetSourceChange().GetChanges()
	}

	add()
	edit("CURRENCY: CHF") // Before the first scan.
	if got := changes(); !slices.Equal(got, []string{"+      CURRENCY: CHF"}) {
		t.Errorf("changes = %q", got)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: "budget"}}})
	add()
	if got := b.app("budget").GetSourceChange(); got != nil {
		t.Errorf("the new app has what the old one had: %v", got)
	}
	if got := changes(); got != nil {
		t.Errorf("the new app has the changes %q", got)
	}

	edit("LANGUAGE: en")
	want := []string{"+      LANGUAGE: en"}
	if got := changes(); !slices.Equal(got, want) {
		t.Errorf("changes = %q", got)
	}
	s.Internet.Revoked = true
	if got := changes(); !slices.Equal(got, want) {
		t.Errorf("with a revoked token, the changes = %q", got)
	}

	if got := b.refused(addApp(&nodekeepv1.AddApp{Name: "links", Compose: "services: {web: {image: ghcr.io/example/links:1.0.0}}", Source: &nodekeepv1.AppSource{Repository: "../user"}})); !strings.Contains(got, "not a repository") {
		t.Errorf("a wrong repository: %s", got)
	}
}

// TestDataOfApp lists the volumes and folders of an app, with who uses them and how large they are.
func TestDataOfApp(t *testing.T) {
	_, b := admin(t)
	app := b.app("photos")
	compose := strings.Replace(app.GetCompose(), "data:/var/lib/postgresql", "data:/var/lib/postgresql, ./settings:/settings, /srv/albums:/albums:ro", 1)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose}}})
	sizes, err := b.api.GetVolumeSizes(t.Context(), connect.NewRequest(&nodekeepv1.GetVolumeSizesRequest{App: "photos"}))
	if err != nil {
		t.Fatal(err)
	}
	volumes := b.app("photos").GetVolumes()
	if len(volumes) != 3 || volumes[0].GetName() != "photos_data" || volumes[1].GetName() != "/srv/albums" || !strings.HasSuffix(volumes[2].GetName(), "/photos/settings") {
		t.Fatalf("volumes = %v", volumes)
	}
	if use := volumes[1].GetUses()[0]; use.GetContainer() != "photos-db" || use.GetTarget() != "/albums" || !use.GetReadOnly() || volumes[1].GetProblem() == "" {
		t.Errorf("the folder is %v", volumes[1])
	}
	if !volumes[2].GetAlwaysSaved() || !volumes[2].GetFolder() || volumes[2].GetProblem() != "" {
		t.Errorf("the own folder is %v", volumes[2])
	}
	for _, volume := range volumes {
		if sizes.Msg.GetSizes()[volume.GetName()] == 0 {
			t.Errorf("%s has no size in %v", volume.GetName(), sizes.Msg.GetSizes())
		}
	}
	if len(sizes.Msg.GetSizes()) != len(volumes) {
		t.Errorf("sizes = %v", sizes.Msg.GetSizes())
	}
}

// TestAppWithRefusedFile checks that the page of an app still says where its data is if Nodekeep does not
// accept its file any more.
func TestAppWithRefusedFile(t *testing.T) {
	s, b := admin(t)
	app, _, err := store.Load[apps.App](t.Context(), s.Store, platform.KindApp, "photos")
	if err != nil {
		t.Fatal(err)
	}
	app.Compose = strings.Replace(app.Compose, "  web:\n", "  web:\n    security_opt: [\"seccomp=profile.json\"]\n", 1)
	if err := store.Save(t.Context(), s.Store, "Alex", platform.KindApp, "photos", app); err != nil {
		t.Fatal(err)
	}
	got := b.app("photos")
	if !strings.Contains(got.GetComposition().GetError(), "seccomp") {
		t.Errorf("composition = %v", got.GetComposition())
	}
	if len(got.GetVolumes()) != 1 || got.GetVolumes()[0].GetName() != "photos_data" || got.GetVolumes()[0].GetProblem() != "" {
		t.Errorf("volumes = %v", got.GetVolumes())
	}
}

// TestVersionOfApp says since when an app has its version, and each of its images.
func TestVersionOfApp(t *testing.T) {
	_, b := admin(t)
	before := b.app("photos")
	compose := strings.Replace(before.GetCompose(), "postgres:18.1", "postgres:18.2", 1)
	if compose == before.GetCompose() {
		t.Fatalf("the file is\n%s", compose)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: before.GetVersion(), Compose: compose}}})
	app := b.app("photos")
	if !app.GetVersionTime().AsTime().After(before.GetVersionTime().AsTime()) || !strings.HasPrefix(app.GetVersionActor(), fake.Alex.Name) {
		t.Errorf("the version is from %v by %q", app.GetVersionTime(), app.GetVersionActor())
	}
	since := map[string]time.Time{}
	for _, service := range app.GetComposition().GetServices() {
		since[service.GetName()] = service.GetSinceTime().AsTime()
	}
	if !since["db"].Equal(app.GetVersionTime().AsTime()) || !since["web"].Equal(before.GetVersionTime().AsTime()) {
		t.Errorf("since = %v", since)
	}
}
