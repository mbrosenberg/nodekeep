package apps

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
)

func TestPlacement(t *testing.T) {
	var none Placement
	moved := none.With("photos_data", "", "/srv/archive/nodekeep-volumes/photos_data").With("", "/srv/photos", "/srv/archive/photos").With("", "/srv/photos/raw", "/srv/raw")
	for named, now := range map[string]string{
		"/srv/photos": "/srv/archive/photos", "/srv/photos/2026": "/srv/archive/photos/2026", "/srv/photos/raw/a": "/srv/raw/a", "/srv/photos-2": "/srv/photos-2",
	} {
		if got := moved.Now(named); got != now {
			t.Errorf("Now(%s) = %s, want %s", named, got, now)
		}
		if got := moved.Named(now); got != named {
			t.Errorf("Named(%s) = %s, want %s", now, got, named)
		}
	}
	if !moved.On("/srv/archive") || moved.On("/srv/media") {
		t.Error("On() does not know what is on the disk")
	}
	left := moved.Without("/srv/archive")
	if len(left.Volumes) > 0 || len(left.Folders) != 1 || len(moved.Folders) != 2 {
		t.Errorf("without the disk = %+v, and before = %+v", left, moved)
	}
	if back := moved.With("photos_data", "", "").With("", "/srv/photos", "/srv/photos").With("", "/srv/photos/raw", ""); !back.Equal(none) {
		t.Errorf("back = %+v", back)
	}
}

// TestLeads checks where the data is that was at a path at an earlier moment.
func TestLeads(t *testing.T) {
	var home Placement
	first := home.With("", "/srv/films", "/srv/films-2")
	second := home.With("", "/srv/films", "/srv/archive/films")
	for _, test := range []struct {
		path        string
		before, now Placement
		want        string
	}{
		{"/srv/films/a", home, home, "/srv/films/a"},
		{"/srv/films/a", home, first, "/srv/films-2/a"},
		{"/srv/films-2/a", first, second, "/srv/archive/films/a"},
		{"/srv/archive/films/a", second, home, "/srv/films/a"},
		{"/srv/films-2/a", first, first, "/srv/films-2/a"},
		{"/srv/films/a", first, second, "/srv/films/a"}, // The app had gone from there before.
		{"/srv/notes/a", home, first, "/srv/notes/a"},
	} {
		if got := test.before.Leads(test.path, test.now); got != test.want {
			t.Errorf("%s leads to %s, want %s", test.path, got, test.want)
		}
	}
}

// TestPlacementWithinAnother moves a folder out of one that has moved, and back into it.
func TestPlacementWithinAnother(t *testing.T) {
	outer := Placement{}.With("", "/srv/albums", "/srv/films/albums")
	for _, place := range []string{"/srv/albums/2026", "", "/srv/other/2026"} {
		moved := outer.With("", "/srv/albums/2026", place)
		if now := moved.Now("/srv/albums/2026/summer"); now != cmp.Or(place, "/srv/albums/2026")+"/summer" {
			t.Errorf("with %q it is at %s", place, now)
		}
		if named := moved.Named(cmp.Or(place, "/srv/albums/2026")); named != "/srv/albums/2026" {
			t.Errorf("with %q its name is %s", place, named)
		}
		if back := moved.With("", "/srv/albums/2026", "/srv/films/albums/2026"); !back.Equal(outer) {
			t.Errorf("back = %+v", back)
		}
	}
}

// TestComposeKnowsThePlace checks what Compose makes of a file whose data is somewhere else.
func TestComposeKnowsThePlace(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	c := &compose.Compose{Dir: t.TempDir(), RuntimeDir: t.TempDir(), Runner: command.Host{}}
	a := &Apps{Store: newStore(t), Compose: c, Platform: &platform.Platform{Dir: c.Dir, SocketDir: "/run/nodekeep", Compose: c}, resolved: newResolutions()}
	here, there := t.TempDir(), filepath.Join(t.TempDir(), "a$b")
	data := filepath.Join(there, "photos_data")
	if err := errors.Join(os.MkdirAll(filepath.Join(here, "raw"), 0o755), os.MkdirAll(filepath.Join(there, "raw"), 0o755), os.MkdirAll(data, 0o755)); err != nil {
		t.Fatal(err)
	}
	text := "services:\n  web: {image: 'a:1', mem_limit: 1m, volumes: ['data:/data', '" + here + ":/photos:ro', '" + here + "/raw:/raw', 'cache:/cache']}\nvolumes: {data: {}, cache: {}}\n"
	placement := Placement{}.With("photos_data", "", data).With("", here, there)
	if err := a.SavePlacement(t.Context(), "alex", "photos", placement); err != nil {
		t.Fatal(err)
	}
	_, definition, err := a.Define(t.Context(), "photos", text, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Volume{{Key: "cache", Name: "photos_cache"}, {Key: "data", Name: "photos_data", Folder: data}}; !slices.Equal(definition.Volumes, want) {
		t.Errorf("volumes = %+v", definition.Volumes)
	}
	if want := []Folder{{Path: there, ReadOnly: true}, {Path: filepath.Join(there, "raw")}}; !slices.Equal(definition.Folders, want) {
		t.Errorf("folders = %+v", definition.Folders)
	}
	if !slices.Contains(definition.Paths, data) {
		t.Errorf("paths = %q", definition.Paths)
	}

	extra, err := json.Marshal(object{"services": object{"web": object{"volumes": definition.moved["web"]}}, "volumes": definition.Placement.options(definition.Volumes)})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(text), 0o600), os.WriteFile(filepath.Join(dir, "extra.json"), extra, 0o600)); err != nil {
		t.Fatal(err)
	}
	answer, err := exec.Command("docker", "compose", "-p", "photos", "-f", filepath.Join(dir, "compose.yaml"), "-f", filepath.Join(dir, "extra.json"), "config", "--format", "json").CombinedOutput()
	if err != nil {
		t.Fatalf("%s", answer)
	}
	var both struct {
		Services map[string]struct {
			Volumes []struct{ Source, Target string }
		}
	}
	if err := json.Unmarshal([]byte(strings.ReplaceAll(string(answer), "$$", "$")), &both); err != nil {
		t.Fatal(err)
	}
	var sources []string
	for _, mount := range both.Services["web"].Volumes {
		sources = append(sources, mount.Source+":"+mount.Target)
	}
	slices.Sort(sources)
	want := []string{there + ":/photos", there + "/raw:/raw", "cache:/cache", "data:/data"}
	slices.Sort(want)
	if !slices.Equal(sources, want) {
		t.Errorf("mounts = %q, want %q", sources, want)
	}

	// Until the volume is gone, a folder takes its place.
	_, definition, err = a.defineWith(t.Context(), "photos", text, nil, map[string]string{"photos_data": there + "/new"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Volume{{Key: "cache", Name: "photos_cache"}}; !slices.Equal(definition.Volumes, want) {
		t.Errorf("volumes = %+v", definition.Volumes)
	}
	if err := a.SavePlacement(t.Context(), "alex", "photos", Placement{}); err != nil {
		t.Fatal(err)
	}
	if left, err := a.Placements(t.Context()); err != nil || len(left) > 0 {
		t.Errorf("left = %+v, %v", left, err)
	}
}
