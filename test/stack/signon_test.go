package stack

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func setSignOn(app string, callbacks ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSignOn{SetSignOn: &nodekeepv1.SetSignOn{App: app, Callbacks: callbacks}}}
}

func removeSignOn(app string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSignOn{RemoveSignOn: &nodekeepv1.RemoveSignOn{App: app}}}
}

func renewSignOn(app string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RenewSignOn{RenewSignOn: &nodekeepv1.RenewSignOn{App: app}}}
}

// useSignOn hands the variables of the single sign-on over to the container photos-web.
func (b *browser) useSignOn() {
	b.Helper()
	app := b.app("photos")
	compose := strings.Replace(app.GetCompose(), "    environment:\n", "    environment:\n      ISSUER: ${OIDC_ISSUER}\n      CLIENT: ${OIDC_CLIENT_ID}\n      SECRET: ${OIDC_CLIENT_SECRET}\n", 1)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose}}})
}

// checkSignOn checks that OpenBao, Pocket ID, and the container of an app agree about the
// secret of its single sign-on, and returns it.
func checkSignOn(t *testing.T, s *Stack, app, container string) string {
	t.Helper()
	values, env := s.Vault.Get(vault.App(app)), s.Engine.Find(container).Environment
	secret := values[platform.SignOnSecret]
	if accepted := s.People.Secrets("app-" + app); len(secret) < 32 || !slices.Equal(accepted, []string{secret}) {
		t.Errorf("OpenBao has the secret %q, and Pocket ID accepts %q", secret, accepted)
	}
	if env["SECRET"] != secret || env["CLIENT"] != "app-"+app || env["ISSUER"] != values[platform.SignOnIssuer] {
		t.Errorf("the container has %v, and OpenBao %v", env, values)
	}
	return secret
}

func TestSignOn(t *testing.T) {
	s, b := admin(t)
	plan := b.plan(setSignOn("photos", " /auth/callback ", "", "photos.example:///callback", "/auth/callback"))
	if warnings := plan.GetWarnings(); len(warnings) != 1 || !strings.Contains(warnings[0], "${OIDC_CLIENT_SECRET}") {
		t.Errorf("warnings = %q", warnings)
	}
	b.finish(plan)
	client := s.People.Client("app-photos")
	if callbacks := client["callbackURLs"].([]any); !slices.Equal(callbacks, []any{"https://photos.home.example.dev/auth/callback", "photos.example:///callback"}) {
		t.Errorf("callbacks = %v", callbacks)
	}
	if client["name"] != "Photos" || client["launchURL"] != "https://photos.home.example.dev" || client["isPublic"] != false || client["isGroupRestricted"] != true || !slices.Equal(client["userGroupIds"].([]any), []any{"group-family"}) {
		t.Errorf("client = %v", client)
	}
	signOn := b.app("photos").GetSignOn()
	variables := map[string]string{}
	for _, variable := range signOn.GetVariables() {
		variables[variable.GetName()] = variable.GetValue()
	}
	if want := map[string]string{platform.SignOnIssuer: "https://id.home.example.dev", platform.SignOnClient: "app-photos", platform.SignOnSecret: ""}; !maps.Equal(variables, want) || signOn.GetUsed() || len(signOn.GetCallbacks()) != 2 {
		t.Errorf("sign-on = %v", signOn)
	}

	b.useSignOn()
	first := checkSignOn(t, s, "photos", "photos-web")
	if !b.app("photos").GetSignOn().GetUsed() {
		t.Error("the app does not seem to use it")
	}
	b.must(renewSignOn("photos"))
	if second := checkSignOn(t, s, "photos", "photos-web"); second == first {
		t.Error("the secret is still the old one")
	}

	// Only Nodekeep changes the values, because Pocket ID has to know them.
	if problem := b.refused(setSecret("apps/photos", platform.SignOnSecret, "another-value")); !strings.Contains(problem, "single sign-on") {
		t.Errorf("problem = %q", problem)
	}
	run := b.must(setSecret("apps/photos", "OTHER", "another-value"))
	b.must(renewSignOn("photos"))
	now := checkSignOn(t, s, "photos", "photos-web")
	b.undo(run)
	if _, there := s.Vault.Get(vault.App("photos"))["OTHER"]; there || checkSignOn(t, s, "photos", "photos-web") != now {
		t.Error("the undo has not brought back the other secret alone")
	}

	// Who can open the app can sign in to it.
	route := b.address("photos.home.example.dev").GetRoute()
	route.Access, route.Groups = nodekeepv1.Access_ACCESS_EVERYONE, nil
	b.must(setRoute(route.GetHost(), route))
	if client := s.People.Client("app-photos"); client["isGroupRestricted"] != false {
		t.Errorf("client = %v", client)
	}

	if problem := b.refused(removeSignOn("photos")); !strings.Contains(problem, "OIDC_CLIENT_ID") {
		t.Errorf("problem = %q", problem)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreAppVersion{RestoreAppVersion: &nodekeepv1.RestoreAppVersion{Name: "photos", Version: 1}}})
	run = b.must(removeSignOn("photos"))
	if values := s.Vault.Get(vault.App("photos")); len(values) != 1 || s.People.Client("app-photos") != nil || b.app("photos").GetSignOn() != nil {
		t.Errorf("OpenBao has %v, and Pocket ID %v", values, s.People.Client("app-photos"))
	}
	b.undo(run)
	if s.People.Client("app-photos") == nil || len(b.app("photos").GetSignOn().GetCallbacks()) != 2 {
		t.Error("the undo has not brought it back")
	}
}

// TestSignOnThatFails takes everything back if the app does not start.
func TestSignOnThatFails(t *testing.T) {
	s, b := admin(t)
	b.must(setSignOn("photos", "/callback"))
	b.useSignOn()
	before := checkSignOn(t, s, "photos", "photos-web")
	s.Engine.Break("ghcr.io/example/photos:2.4.0")
	run, _ := b.apply(renewSignOn("photos"))
	if run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || checkSignOn(t, s, "photos", "photos-web") != before {
		t.Errorf("run = %v", run)
	}
}

func TestAppSignsIn(t *testing.T) {
	_, b := admin(t)
	route := b.address("photos.home.example.dev").GetRoute()
	route.AppSignsIn = true
	b.must(setSignOn("photos", "/callback"))
	b.must(setRoute(route.GetHost(), route))
	visitor := b.visitor(route.GetHost())
	if resp, _ := visitor.get("/"); resp.StatusCode != http.StatusOK || resp.Header.Get("Remote-User") != "" {
		t.Errorf("an app that asks itself = %d, %v", resp.StatusCode, resp.Header)
	}
	if !b.address(route.GetHost()).GetRoute().GetAppSignsIn() {
		t.Error("nobody sees that the app asks itself")
	}

	// Without a single sign-on, the app would be open to everyone.
	run := b.must(removeSignOn("photos"))
	if resp, _ := visitor.get("/"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("without a single sign-on = %d", resp.StatusCode)
	}
	if plan := b.plan(setSignOn("photos", "/callback")); !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool {
		return strings.HasPrefix(warning, "Only the app asks for the sign-in at photos.home.example.dev")
	}) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	b.undo(run)
	if resp, _ := visitor.get("/"); resp.StatusCode != http.StatusOK {
		t.Errorf("after the undo = %d", resp.StatusCode)
	}
}

// TestNobodyLeavesTheSignInToTheAppUnseen checks that a choice without effect is not stored.
func TestNobodyLeavesTheSignInToTheAppUnseen(t *testing.T) {
	_, b := admin(t)
	route := b.address("photos.home.example.dev").GetRoute()
	route.Port, route.AppSignsIn = 8081, true
	b.must(setRoute(route.GetHost(), route))
	b.must(setSignOn("photos", "/callback"))
	if b.address(route.GetHost()).GetRoute().GetAppSignsIn() {
		t.Error("the single sign-on has opened the address")
	}
}

// TestSignOnBehindAnotherContainer checks that the container that signs people in finds
// Pocket ID, even if the address leads to another one.
func TestSignOnBehindAnotherContainer(t *testing.T) {
	s, b := admin(t)
	image := "{image: 'ghcr.io/example/photos:2.4.0'"
	b.must(addApp(&nodekeepv1.AddApp{
		Name: "wiki", Title: "Wiki", Callbacks: []string{"/callback"},
		Compose: "services:\n  web: " + image + "}\n  api: " + image + ", environment: {ISSUER: '${OIDC_ISSUER}', CLIENT: '${OIDC_CLIENT_ID}', SECRET: '${OIDC_CLIENT_SECRET}'}}\n  jobs: " + image + "}\n",
		Values:  []*nodekeepv1.SecretValue{{Name: platform.SignOnIssuer}, {Name: platform.SignOnClient}, {Name: platform.SignOnSecret}},
		Route:   &nodekeepv1.Route{Host: "wiki.home.example.dev", Container: "wiki-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE},
	}))
	checkSignOn(t, s, "wiki", "wiki-api")
	for container, want := range map[string]bool{"wiki-web": true, "wiki-api": true, "wiki-jobs": false} {
		if networks := s.Engine.Find(container).Networks; slices.Contains(networks, platform.Network("wiki")) != want {
			t.Errorf("%s is in %v", container, networks)
		}
	}
}

func TestSignOnNeedsAnAddress(t *testing.T) {
	s, b := admin(t)
	remove := &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveRoute{RemoveRoute: &nodekeepv1.RemoveRoute{Host: "photos.home.example.dev"}}}
	run := b.must(remove)
	if problem := b.refused(setSignOn("photos", "/callback")); !strings.Contains(problem, "needs an address") {
		t.Errorf("problem = %q", problem)
	}
	b.undo(run)
	b.must(setSignOn("photos", "/callback"))
	run = b.must(remove)
	if s.People.Client("app-photos") != nil {
		t.Error("Pocket ID signs people in to an app without an address")
	}
	b.undo(run)
	if s.People.Client("app-photos") == nil {
		t.Error("Pocket ID does not know the app any more")
	}
}

func TestAddAppWithSignOn(t *testing.T) {
	s, b := admin(t)
	request := &nodekeepv1.AddApp{
		Name: "wiki", Title: "Wiki",
		Compose: "services:\n  web:\n    image: ghcr.io/example/photos:2.4.0\n    environment:\n      ISSUER: ${OIDC_ISSUER}\n      CLIENT: ${OIDC_CLIENT_ID}\n      SECRET: ${OIDC_CLIENT_SECRET}\n",
		Values:  []*nodekeepv1.SecretValue{{Name: platform.SignOnIssuer}, {Name: platform.SignOnClient}, {Name: platform.SignOnSecret}},
		Route:   &nodekeepv1.Route{Host: "wiki.home.example.dev", Container: "wiki-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE},
	}
	// A random issuer would not work.
	if problem := b.refused(addApp(request)); !strings.Contains(problem, "A random value does not work") {
		t.Errorf("problem = %q", problem)
	}
	request.Callbacks = []string{"/callback"}
	run := b.must(addApp(request))
	checkSignOn(t, s, "wiki", "wiki-web")
	if client := s.People.Client("app-wiki"); client["name"] != "Wiki" || client["isGroupRestricted"] != false {
		t.Errorf("client = %v", client)
	}
	b.undo(run)
	if s.People.Client("app-wiki") != nil || len(s.Vault.Get(vault.App("wiki"))) != 0 {
		t.Error("the app has left its single sign-on")
	}
}

func TestRestoreSignOn(t *testing.T) {
	s, b, _ := withBackups(t)
	b.must(setSignOn("photos", "/callback"))
	b.useSignOn()
	route := b.address("photos.home.example.dev").GetRoute()
	route.AppSignsIn = true
	b.must(setRoute(route.GetHost(), route))
	b.must(backUp("photos"))
	id := b.saved("photos")[0].GetId()

	// Pocket ID does not accept the secret from then any more.
	b.must(renewSignOn("photos"))
	now := checkSignOn(t, s, "photos", "photos-web")
	b.must(restoreApp(id, false))
	if checkSignOn(t, s, "photos", "photos-web") != now {
		t.Error("the restoration has changed the secret")
	}

	// The copy signs people in too, but nobody can take it for the app.
	run := b.must(restoreApp(id, true))
	if checkSignOn(t, s, "photos-restored", "photos-restored-web") == now {
		t.Error("the copy has the secret of the app")
	}
	if b.address("photos-restored.home.example.dev").GetRoute().GetAppSignsIn() {
		t.Error("the address of the copy asks for no sign-in")
	}
	b.undo(run)
	if s.People.Client("app-photos-restored") != nil || s.People.Client("app-photos") == nil {
		t.Error("the undo has not removed the client of the copy alone")
	}

	// Bringing the single sign-on back opens the address again.
	app := b.app("photos")
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreAppVersion{RestoreAppVersion: &nodekeepv1.RestoreAppVersion{Name: "photos", Version: app.GetVersion() - 1}}})
	b.must(removeSignOn("photos"))
	if warnings := b.plan(restoreApp(id, false)).GetWarnings(); !slices.ContainsFunc(warnings, func(warning string) bool {
		return strings.HasPrefix(warning, "Only the app asks for the sign-in at photos.home.example.dev")
	}) {
		t.Errorf("warnings = %q", warnings)
	}

	b.must(removeApp("photos", false))
	if s.People.Client("app-photos") != nil {
		t.Error("Pocket ID still knows the app")
	}
	b.must(restoreApp(id, false))
	checkSignOn(t, s, "photos", "photos-web")
	if !b.address("photos.home.example.dev").GetRoute().GetAppSignsIn() {
		t.Error("the address asks for the sign-in itself")
	}
}
