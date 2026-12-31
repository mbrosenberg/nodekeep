package stack

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	photosImage  = "ghcr.io/example/photos:2.4.0"
	recipesImage = "ghcr.io/example/recipes:1.9.2"
)

// checked returns what the node knows about the versions of an image.
func (b *browser) checked(image string) *nodekeepv1.VersionCheck {
	b.Helper()
	for _, target := range b.summary().GetTargets() {
		if target.GetImage() == image {
			return target.GetVersionCheck()
		}
	}
	b.Fatalf("%s does not run", image)
	return nil
}

// tags gives an image in the fake registry other tags.
func (s *Stack) tags(name string, tags ...string) {
	image := s.Internet.Images[name]
	image.Tags = tags
	s.Internet.Images[name] = image
}

// failingFor lets the node believe that no registry has answered for some time.
func (s *Stack) failingFor(t *testing.T, ago time.Duration, images ...string) {
	t.Helper()
	for _, image := range images {
		fact := map[string]any{"at": time.Now().Add(-ago - time.Hour), "since": time.Now().Add(-ago), "failures": 9, "why": "answer"}
		if err := s.Store.SaveFact(t.Context(), "versions", image, fact); err != nil {
			t.Fatal(err)
		}
	}
}

// lookNow looks for versions like every hour, without a run.
func (s *Stack) lookNow(b *browser) {
	b.Helper()
	s.overdue(b.T, 0, "scan", "hardening", "backup")
	s.overdue(b.T, 2*time.Hour, "versions")
	s.tick(b, "versions")
}

func listTags(b *browser, app, service string) (*nodekeepv1.ListImageTagsResponse, error) {
	response, err := b.api.ListImageTags(b.Context(), connect.NewRequest(&nodekeepv1.ListImageTagsRequest{App: app, Service: service}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

var lookForVersions = &nodekeepv1.Scan{VersionsOnly: true}

func TestVersionChecks(t *testing.T) {
	s, b := admin(t)
	if got := b.checked(recipesImage); got.GetState() != nodekeepv1.VersionState_VERSION_STATE_NEW {
		t.Errorf("before the first look: %v", got)
	}
	b.scan(lookForVersions)
	if got := b.checked(recipesImage); got.GetState() != nodekeepv1.VersionState_VERSION_STATE_COMPARED || got.GetCheckTime() == nil || got.GetReason() != "" {
		t.Errorf("recipes = %v", got)
	}
	if got := b.checked("postgres:18.1"); got.GetOtherData() != "PostgreSQL 19 is there. Its data does not fit." {
		t.Errorf("postgres = %v", got)
	}

	// Without the internet for a moment, the last answer still counts.
	s.Internet.Troubles["ghcr.io"] = fake.NoAnswer
	run := b.scan(lookForVersions)
	if !strings.Contains(run.GetSummary(), "could not check") {
		t.Errorf("run = %v", run)
	}
	if got := b.checked(recipesImage); got.GetState() != nodekeepv1.VersionState_VERSION_STATE_COMPARED {
		t.Errorf("after a minute without an answer: %v", got)
	}
	s.failingFor(t, 30*time.Hour, recipesImage)
	b.scan(lookForVersions)
	got := b.checked(recipesImage)
	if got.GetState() != nodekeepv1.VersionState_VERSION_STATE_UNCHECKED || got.GetReason() != "The registry of GitHub does not answer." || got.GetToken() || time.Since(got.GetCheckTime().AsTime()) < 30*time.Hour {
		t.Errorf("after a day without an answer: %v", got)
	}

	// The registry can refuse the token, or not know the image.
	for _, test := range []struct {
		token  bool
		status int
		reason string
	}{
		{true, http.StatusForbidden, "GitHub refuses the token for images. It may have ended."},
		{true, http.StatusNotFound, "The registry has no such image, or Nodekeep may not see it."},
	} {
		s.Vault.Set(vault.Service(apps.GitHub), map[string]string{apps.PackagesToken: fake.Token})
		s.Internet.Troubles["ghcr.io"] = test.status
		b.scan(lookForVersions)
		if got := b.checked(recipesImage); got.GetState() != nodekeepv1.VersionState_VERSION_STATE_UNCHECKED || got.GetReason() != test.reason || got.GetToken() != test.token {
			t.Errorf("with %d: %v", test.status, got)
		}
		if got := b.checked("postgres:18.1"); got.GetState() != nodekeepv1.VersionState_VERSION_STATE_COMPARED {
			t.Errorf("another registry with %d: %v", test.status, got)
		}
	}
	delete(s.Internet.Troubles, "ghcr.io")
	b.scan(lookForVersions)
	if got := b.checked(recipesImage); got.GetState() != nodekeepv1.VersionState_VERSION_STATE_COMPARED || got.GetReason() != "" {
		t.Errorf("after all: %v", got)
	}
}

// TestChooseVersion checks the way from a tag that names no version to one that does.
func TestChooseVersion(t *testing.T) {
	s, b := admin(t)
	s.tags("ghcr.io/example/recipes", "1.9.2", "2.0.0", "nightly", "2.1.0-rc1", "2.0.0-windowsservercore")
	recipes := b.app("recipes")
	b.must(editApp(recipes, strings.Replace(recipes.GetCompose(), "1.9.2", "nightly", 1)))
	b.scan(lookForVersions)
	got := b.checked("ghcr.io/example/recipes:nightly")
	if got.GetState() != nodekeepv1.VersionState_VERSION_STATE_INCOMPARABLE || got.GetReason() != "It names no version. 2.0.0 is the newest one that does." {
		t.Errorf("nightly = %v", got)
	}

	choice, err := listTags(b, "recipes", "")
	if err != nil || choice.GetImage() != "ghcr.io/example/recipes" || choice.GetTag() != "nightly" || choice.GetDatabase() || !slices.Equal(choice.GetTags(), []string{"2.0.0", "1.9.2", "2.1.0-rc1", "nightly"}) {
		t.Errorf("choice = %v, %v", choice, err)
	}
	if choice, err = listTags(b, "photos", "db"); err != nil || !choice.GetDatabase() {
		t.Errorf("choice of the database = %v, %v", choice, err)
	}
	for _, wrong := range [][2]string{{"photos", ""}, {"photos", "nothing"}, {"nothing", ""}, {"traefik", ""}} {
		if choice, err := listTags(b, wrong[0], wrong[1]); !isRefusal(err) {
			t.Errorf("choice of %q = %v, %v", wrong, choice, err)
		}
	}
	for _, version := range []string{"nightly", "9.9.9", "a tag", "../x"} {
		b.refused(setVersion("recipes", "", version))
	}
	b.refused(setVersion("traefik", "", "v3.8.4"))
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	if _, err := listTags(sam, "recipes", ""); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("somebody without the right gets %v", err)
	}

	plan := b.plan(setVersion("recipes", "", "2.0.0"))
	if warnings := strings.Join(plan.GetWarnings(), " "); !strings.Contains(warnings, "Nobody can say whether 2.0.0 is newer than nightly.") {
		t.Errorf("warnings = %q", warnings)
	}
	run, _ := b.follow(b.begin(plan))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(b.app("recipes").GetCompose(), "recipes:2.0.0") {
		t.Fatalf("run = %v", run)
	}
	b.undo(run)
	if compose := b.app("recipes").GetCompose(); !strings.Contains(compose, "recipes:nightly") {
		t.Errorf("after the undo: %s", compose)
	}
	if warnings := strings.Join(b.plan(setVersion("photos", "db", "18.2")).GetWarnings(), " "); strings.Contains(warnings, "understand") {
		t.Errorf("warnings = %q", warnings)
	}
}

// TestVersionOfAVariable checks that an update changes the value of a variable where it stands.
func TestVersionOfAVariable(t *testing.T) {
	_, b := admin(t)
	photos := b.app("photos")
	b.must(editApp(photos, strings.Replace(photos.GetCompose(), "photos:2.4.0", "photos:${VERSION:-2.4.0}", 1)))
	b.scan(lookForVersions)
	run := b.must(setVersion("photos", "web", ""))
	if compose := b.app("photos").GetCompose(); !strings.Contains(compose, "photos:${VERSION:-2.4.1}") {
		t.Errorf("after the update: %s", compose)
	}
	b.undo(run)
	if compose := b.app("photos").GetCompose(); !strings.Contains(compose, "photos:${VERSION:-2.4.0}") {
		t.Errorf("after the undo: %s", compose)
	}
}

// TestVersionInSecrets checks the same for a value that is not in the file.
func TestVersionInSecrets(t *testing.T) {
	s, b, _ := withBackups(t)
	b.must(addApp(&nodekeepv1.AddApp{Name: "gallery", Compose: "services:\n  web:\n    image: ghcr.io/example/photos:${VERSION}\n", Values: []*nodekeepv1.SecretValue{{Name: "VERSION", Value: "2.4.0"}, {Name: "KEY", Value: "a"}}}))
	b.scan(lookForVersions)
	stored := func() map[string]string { return maps.Clone(s.Vault.Get(vault.App("gallery"))) }
	run := b.must(setVersion("gallery", "", ""))
	if got := stored(); got["VERSION"] != "2.4.1" || got["KEY"] != "a" || !strings.Contains(s.Engine.Find("gallery-web").Image, "photos:2.4.1") {
		t.Errorf("after the update: %v, %s", got, s.Engine.Find("gallery-web").Image)
	}
	if len(b.saved("gallery")) != 1 {
		t.Error("there is no backup from before the update")
	}
	b.undo(run)
	if got := stored(); got["VERSION"] != "2.4.0" || !strings.Contains(s.Engine.Find("gallery-web").Image, "photos:2.4.0") {
		t.Errorf("after the undo: %v, %s", got, s.Engine.Find("gallery-web").Image)
	}

	// If something else in the file has the value too, nobody knows what the update would change.
	b.must(editApp(b.app("gallery"), b.app("gallery").GetCompose()+"    environment:\n      VERSION: ${VERSION}\n"))
	if got := b.refused(setVersion("gallery", "", "")); !strings.Contains(got, "not clear") {
		t.Errorf("a value that is somewhere else too: %s", got)
	}
}

// TestVersionInSecretsIsInterrupted brings back the version of before, in OpenBao and in the app.
func TestVersionInSecretsIsInterrupted(t *testing.T) {
	s, b, _ := withBackups(t)
	b.must(addApp(&nodekeepv1.AddApp{Name: "gallery", Compose: "services:\n  web:\n    image: ghcr.io/example/photos:${VERSION}\n", Values: []*nodekeepv1.SecretValue{{Name: "VERSION", Value: "2.4.0"}}}))
	b.scan(lookForVersions)
	b.interrupted(setVersion("gallery", "", ""), before(composeUp))
	if got := s.Vault.Get(vault.App("gallery"))["VERSION"]; got != "2.4.0" || !strings.Contains(s.Engine.Find("gallery-web").Image, "photos:2.4.0") {
		t.Errorf("after the repair: %s, %s", got, s.Engine.Find("gallery-web").Image)
	}
	b.must(setVersion("gallery", "", ""))
}

// TestMessagesAboutVersions checks that each new version is news once, and that a registry without
// an answer is only news after a day.
func TestMessagesAboutVersions(t *testing.T) {
	s, b := admin(t)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"problems", "patches", "disk", "release", "jobs"}}, ""))
	s.told(b)
	s.Internet.Messages()
	expect := func(when string, want ...string) {
		t.Helper()
		if got := s.told(b); !slices.Equal(got, want) {
			t.Errorf("%s, the phone has %q, want %q", when, got, want)
		}
	}
	b.scan(lookForVersions)
	expect("after the first look", "Photos has new versions")
	expect("a minute later")
	b.scan(lookForVersions)
	expect("after the next look")
	s.tags("ghcr.io/example/recipes", "1.9.2", "1.10.0")
	s.lookNow(b)
	expect("an hour later", "Recipes 1.10.0 is there")
	run := b.must(setVersion("recipes", "", ""))
	b.undo(run)
	b.scan(lookForVersions)
	expect("after somebody has gone back")

	s.Internet.Troubles["ghcr.io"] = fake.NoAnswer
	s.lookNow(b)
	expect("without the internet")
	s.failingFor(t, 25*time.Hour, photosImage, recipesImage)
	s.lookNow(b)
	expect("after a day", "Nodekeep cannot look for new versions")
	expect("a minute later")
	delete(s.Internet.Troubles, "ghcr.io")
	s.lookNow(b)
	expect("with the internet again", "Nodekeep looks for new versions again")
	expect("in the end")
}
