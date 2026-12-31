package stack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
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

func TestImages(t *testing.T) {
	_, b := admin(t)
	app := b.app("photos")
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: strings.Replace(app.GetCompose(), "photos:2.4.0", "photos:2.4.1", 1)}}})
	images := b.images()
	now, before := images["ghcr.io/example/photos:2.4.1"], images["ghcr.io/example/photos:2.4.0"]
	if !slices.Equal(now.GetContainers(), []string{"photos-web"}) || len(before.GetContainers()) > 0 || !slices.Equal(before.GetKeptFor(), []string{"Photos"}) {
		t.Errorf("images = %v and %v", now, before)
	}
	b.refused(removeImage(now.GetId()))
	b.must(cleanUp())
	images = b.images()
	if images["ghcr.io/example/photos:2.4.0"] == nil || images["ghcr.io/example/tools:0.3.0"] != nil {
		t.Errorf("images = %v", images)
	}
	b.refused(cleanUp())
	b.must(removeImage(before.GetId()))
	if b.images()["ghcr.io/example/photos:2.4.0"] != nil {
		t.Error("the image is still there")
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
