package stack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func (b *browser) images() map[string]*nodekeepv1.Image {
	b.Helper()
	response, err := b.api.ListImages(b.Context(), connect.NewRequest(&nodekeepv1.ListImagesRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	images := map[string]*nodekeepv1.Image{}
	for _, image := range response.Msg.GetImages() {
		for _, name := range image.GetNames() {
			images[name] = image
		}
	}
	return images
}

func removeImage(id string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveImage{RemoveImage: &nodekeepv1.RemoveImage{Id: id}}}
}

const (
	photosName = "ghcr.io/example/photos"
	toolsImage = "ghcr.io/example/tools:0.3.0"
)

// setVersion brings Photos to another version.
func (b *browser) setVersion(from, to string) *nodekeepv1.Run {
	b.Helper()
	app := b.app("photos")
	return b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: strings.Replace(app.GetCompose(), "photos:"+from, "photos:"+to, 1)}}})
}

// roles are those of some images by their name.
func (b *browser) roles(names ...string) []nodekeepv1.ImageRole {
	b.Helper()
	images := b.images()
	var roles []nodekeepv1.ImageRole
	for _, name := range names {
		roles = append(roles, images[name].GetRole())
	}
	return roles
}

const (
	roleGone      = nodekeepv1.ImageRole_IMAGE_ROLE_UNSPECIFIED
	roleInUse     = nodekeepv1.ImageRole_IMAGE_ROLE_IN_USE
	roleOneBack   = nodekeepv1.ImageRole_IMAGE_ROLE_ONE_BACK
	roleOld       = nodekeepv1.ImageRole_IMAGE_ROLE_OLD
	roleUnused    = nodekeepv1.ImageRole_IMAGE_ROLE_UNUSED
	roleBuiltHere = nodekeepv1.ImageRole_IMAGE_ROLE_BUILT_HERE
)

func TestImages(t *testing.T) {
	s, b := admin(t)
	s.Engine.Images = append(s.Engine.Images, "recipes-scanner:latest")
	s.Engine.Built = append(s.Engine.Built, "recipes-scanner:latest")
	b.setVersion("2.4.0", "2.4.1")
	first := b.setVersion("2.4.1", "2.4.2")
	names := []string{photosName + ":2.4.2", photosName + ":2.4.1", photosName + ":2.4.0", toolsImage, "recipes-scanner:latest"}
	if got, want := b.roles(names...), []nodekeepv1.ImageRole{roleInUse, roleOneBack, roleOld, roleUnused, roleBuiltHere}; !slices.Equal(got, want) {
		t.Fatalf("roles = %v, want %v", got, want)
	}
	images := b.images()
	now, before, last := images[names[0]], images[names[1]], images[names[2]]
	if !slices.Equal(now.GetContainers(), []string{"photos-web"}) || now.LastUseTime != nil || len(before.GetContainers()) > 0 || !slices.Equal(before.GetKeptFor(), []string{"Photos"}) {
		t.Errorf("images = %v and %v", now, before)
	}
	if last.GetOwner() != "Photos" || last.GetLastUseTime() == nil || images[toolsImage].GetOwner() != "" {
		t.Errorf("images = %v and %v", last, images[toolsImage])
	}
	b.refused(removeImage(now.GetId()))
	if why := b.refused(removeImage(before.GetId())); !strings.Contains(why, "Undo of Photos") {
		t.Errorf("the image of the version before stays because of %q", why)
	}

	list, err := b.api.ListImages(t.Context(), connect.NewRequest(&nodekeepv1.ListImagesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	run := b.must(cleanUp())
	if got, want := b.roles(names...), []nodekeepv1.ImageRole{roleInUse, roleOneBack, roleGone, roleGone, roleBuiltHere}; !slices.Equal(got, want) {
		t.Errorf("after the clean-up, roles = %v, want %v", got, want)
	}
	after, err := b.api.ListImages(t.Context(), connect.NewRequest(&nodekeepv1.ListImagesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	said, freed := list.Msg.GetOldBytes()+list.Msg.GetUnusedBytes(), list.Msg.GetSizeBytes()-after.Msg.GetSizeBytes()
	if said == 0 || said != freed || after.Msg.GetOldBytes()+after.Msg.GetUnusedBytes() != 0 {
		t.Errorf("the clean-up has freed %d of %d", freed, said)
	}
	if !strings.HasPrefix(run.GetSummary(), "Freed ") {
		t.Errorf("summary = %q", run.GetSummary())
	}
	b.refused(cleanUp())
	// What it has kept is enough to go back.
	b.undo(first)
	if got, want := b.roles(names[:2]...), []nodekeepv1.ImageRole{roleOneBack, roleInUse}; !slices.Equal(got, want) {
		t.Errorf("after Undo, roles = %v, want %v", got, want)
	}
	b.must(removeImage(images["recipes-scanner:latest"].GetId()))
	if b.roles("recipes-scanner:latest")[0] != roleGone {
		t.Error("the image is still there")
	}
}

// A clean-up keeps what an app without containers, a removed app, and a container that Nodekeep does not
// manage need.
func TestCleanUpKeepsWhatIsNeeded(t *testing.T) {
	s, b := admin(t)
	recipes := s.Engine.Find("recipes-web").Image
	recipes, _, _ = strings.Cut(recipes, "@")
	s.Engine.Images = append(s.Engine.Images, recipes)
	s.Engine.Containers = slices.DeleteFunc(s.Engine.Containers, func(c *fake.Container) bool { return c.Project == "recipes" })
	s.Engine.Alter("wiki", func(c *fake.Container) { c.Running = false })
	wiki := s.Engine.Find("wiki").Image
	photos := s.Engine.Find("photos-web").Image
	s.Engine.Images = append(s.Engine.Images, photos)
	removed := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: "photos"}}})
	if got, want := b.roles(recipes, wiki, photos), []nodekeepv1.ImageRole{roleInUse, roleInUse, roleOneBack}; !slices.Equal(got, want) {
		t.Fatalf("roles = %v, want %v", got, want)
	}
	if image := b.images()[photos]; image.GetKeepUntil() == nil || image.GetOwner() != "Photos" {
		t.Errorf("image = %v", image)
	}
	b.must(cleanUp())
	if got, want := b.roles(recipes, wiki, photos), []nodekeepv1.ImageRole{roleInUse, roleInUse, roleOneBack}; !slices.Equal(got, want) {
		t.Errorf("after the clean-up, roles = %v, want %v", got, want)
	}
	b.undo(removed)
	if b.roles(photos)[0] != roleInUse {
		t.Error("Photos does not use its image again")
	}
}

func TestCleanUpLeavesWhatIsUsedAgain(t *testing.T) {
	s, b := admin(t)
	plan := b.plan(cleanUp())
	// Somebody starts a container with an image that the clean-up was about to remove.
	s.Engine.Alter("wiki", func(c *fake.Container) { c.Image = toolsImage })
	run := b.finish(plan)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || b.roles(toolsImage)[0] != roleInUse {
		t.Errorf("run = %v", run)
	}
}

// An app that changes can have just got the image that it is about to start with.
func TestCleanUpWhileAnAppChanges(t *testing.T) {
	s, b := admin(t)
	b.setVersion("2.4.0", "2.4.1")
	b.setVersion("2.4.1", "2.4.2")
	oldest := photosName + ":2.4.0"
	app := b.app("photos")
	plan := b.plan(editApp(app, strings.Replace(app.GetCompose(), "photos:2.4.2", "photos:2.4.0", 1)))
	s.Slow(2 * time.Second)
	id := b.begin(plan)
	b.must(cleanUp())
	s.Slow(0)
	if b.roles(oldest)[0] == roleGone {
		t.Error("the image of the app that changes is gone")
	}
	if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || b.roles(oldest)[0] != roleInUse {
		t.Errorf("run = %v", run)
	}
}

// After a power failure in the middle, the next clean-up removes the rest.
func TestCleanUpIsInterrupted(t *testing.T) {
	_, b := admin(t)
	b.setVersion("2.4.0", "2.4.1")
	b.setVersion("2.4.1", "2.4.2")
	names := []string{photosName + ":2.4.2", photosName + ":2.4.1", photosName + ":2.4.0", toolsImage}
	id := b.killDuring(cleanUp(), before("journalctl", "--vacuum"))
	b.restart(nil)
	if run := b.repaired(id); run.Status != store.RunFailed {
		t.Errorf("run = %+v", run)
	}
	b.must(cleanUp())
	if got, want := b.roles(names...), []nodekeepv1.ImageRole{roleInUse, roleOneBack, roleGone, roleGone}; !slices.Equal(got, want) {
		t.Errorf("roles = %v, want %v", got, want)
	}
}

func TestNoteImages(t *testing.T) {
	s, b := admin(t)
	if err := s.Agent.NoteImages(t.Context()); err != nil {
		t.Fatal(err)
	}
	if b.images()[toolsImage].LastUseTime != nil {
		t.Error("nobody knows when something has used the image")
	}
	s.Engine.Alter("wiki", func(c *fake.Container) { s.Engine.Images, c.Image = append(s.Engine.Images, c.Image), toolsImage })
	if err := s.Agent.NoteImages(t.Context()); err != nil {
		t.Fatal(err)
	}
	if image := b.images()["ghcr.io/example/wiki:3.2.0"]; image.GetLastUseTime() == nil || image.GetRole() != roleUnused {
		t.Errorf("image = %v", image)
	}
}

func TestVolumes(t *testing.T) {
	s, b := admin(t)
	response, err := b.api.ListVolumes(t.Context(), connect.NewRequest(&nodekeepv1.ListVolumesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, volume := range response.Msg.GetVolumes() {
		got = append(got, volume.GetName()+" "+volume.GetApp()+" "+strings.Join(volume.GetContainers(), ","))
	}
	if want := []string{"nobody_data  ", "old_wiki  wiki", "photos_data Photos photos-db", "recipes_data Recipes recipes-web"}; !slices.Equal(got, want) {
		t.Errorf("volumes = %q", got)
	}
	remove := func(name string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveVolume{RemoveVolume: &nodekeepv1.RemoveVolume{Name: name}}}
	}
	b.refused(remove("old_wiki"))
	b.refused(remove("../photos_data"))
	b.must(remove("nobody_data"))
	if _, err := os.Stat(filepath.Join(s.Engine.Volumes, "nobody_data")); err == nil {
		t.Error("the volume is still there")
	}
}

func TestTakeOver(t *testing.T) {
	s, b := admin(t)
	s.Vault.Set("apps/wiki", map[string]string{"WIKI_PASSWORD": "of an app from before"})
	response, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Container{Container: "wiki"}}))
	if err != nil {
		t.Fatal(err)
	}
	app := response.Msg.GetApp()
	if strings.Contains(app.GetCompose(), "fake-wiki-password") || !strings.Contains(app.GetCompose(), "Home $$1") || !slices.Equal(response.Msg.GetReplaces(), []string{"wiki"}) {
		t.Errorf("draft = %v", response.Msg)
	}
	for _, variable := range app.GetComposition().GetVariables() {
		if !variable.GetHasValue() {
			t.Errorf("%s has no value", variable.GetName())
		}
	}
	add := func(compose string) *nodekeepv1.Change {
		return addApp(&nodekeepv1.AddApp{Name: app.GetName(), Title: app.GetTitle(), Compose: compose, Route: app.GetRoutes()[0], TakeOver: "wiki"})
	}

	run, _ := b.apply(add(strings.Replace(app.GetCompose(), "wiki:3.2.0", "broken:3.2.0", 1)))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	if old := s.Engine.Find("wiki"); old == nil || !old.Running || old.Project != "" {
		t.Errorf("after a failure, the container is %v", old)
	}

	// An empty value, or that of an app from before, must not replace the one in use.
	taken := add(app.GetCompose())
	taken.GetAddApp().Values = []*nodekeepv1.SecretValue{{Name: "WIKI_PASSWORD"}}
	b.must(taken)
	container := s.Engine.Find("wiki")
	if s.Engine.Find("wiki-before") != nil || container == nil || container.Project != "wiki" {
		t.Fatalf("container = %v", container)
	}
	if container.Environment["WIKI_PASSWORD"] != "fake-wiki-password" || container.Environment["WIKI_NAME"] != "Home $1" || !slices.Equal(container.Volumes, []string{"old_wiki"}) {
		t.Errorf("container = %v", container)
	}
	if s.Vault.Get("apps/wiki")["WIKI_PASSWORD"] != "fake-wiki-password" {
		t.Error("OpenBao does not have the password")
	}
}

func TestRemoveContainer(t *testing.T) {
	s, b := admin(t)
	remove := func(name string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveContainer{RemoveContainer: &nodekeepv1.RemoveContainer{Name: name}}}
	}
	b.refused(remove("photos-web"))
	b.refused(remove("traefik"))
	b.must(remove("wiki"))
	if s.Engine.Find("wiki") != nil {
		t.Error("the container is still there")
	}
}
