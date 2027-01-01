package agent

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// An image can share all it has with another one, and then takes no space of its own.
func TestImagesWithoutOwnSpace(t *testing.T) {
	s := &service{}
	if rests := s.rests(storageUse{images: cleaning{unused: []nodeImage{{}}}}); len(rests) != 1 {
		t.Errorf("rests = %v", rests)
	}
	if rests := s.rests(storageUse{}); len(rests) != 0 {
		t.Errorf("rests = %v", rests)
	}
}

func TestSameImage(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, pair := range [][2]string{{"nginx", "docker.io/library/nginx:latest"}, {"nginx:1.27@" + digest, "nginx@" + digest}} {
		if a, b := sameImage(pair[0]), sameImage(pair[1]); a != b {
			t.Errorf("%s is %s, and %s is %s", pair[0], a, pair[1], b)
		}
	}
	if sameImage("nginx:1") == sameImage("nginx:2") {
		t.Error("two versions count as the same")
	}
}

func TestRepositoryOf(t *testing.T) {
	for _, names := range [][]string{
		{"nginx", "docker.io/library/nginx:1.27"},
		{"ghcr.io/example/photos", "ghcr.io/example/photos:2.4.1", "ghcr.io/example/photos@sha256:" + strings.Repeat("a", 64)},
		{"localhost:5000/photos", "localhost:5000/photos:2"},
	} {
		for _, name := range names[1:] {
			if got, want := repositoryOf(name), repositoryOf(names[0]); got != want {
				t.Errorf("repositoryOf(%q) = %q, want %q", name, got, want)
			}
		}
	}
	if repositoryOf("nginx") == repositoryOf("example/nginx") {
		t.Error("two repositories count as the same")
	}
}

func TestVersionsOfImages(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2026, 9, day, 0, 0, 0, 0, time.UTC) }
	uses := func(images ...string) (list []imageUse) {
		for _, image := range images {
			list = append(list, imageUse{image, image, true})
		}
		return list
	}
	needs := newImageNeeds()
	// The newest version only has another setting, so the step back is the one before the last two.
	needs.addVersions(imageNeed{title: "Photos"}, []imageVersion{
		{uses: uses("photos:3", "db:1"), from: at(9)}, {uses: uses("photos:3", "db:1"), from: at(7)}, {uses: uses("photos:2", "db:1"), from: at(5)}, {uses: uses("photos:1", "db:1"), from: at(3)},
	}, imageValues{known: true})
	for _, test := range []struct {
		image string
		role  nodekeepv1.ImageRole
		last  time.Time
	}{{"photos:3", roleInUse, time.Time{}}, {"photos:2", roleOneBack, at(7)}, {"photos:1", roleOld, at(5)}, {"db:1", roleInUse, time.Time{}}} {
		found := needs.of(docker.Image{Names: []string{test.image}})
		if len(found) == 0 || found[0].role != test.role || !found[0].last.Equal(test.last) {
			t.Errorf("%s: %+v, want %s until %s", test.image, found, test.role, test.last)
		}
	}
}

// The names of images can have variables. The secrets of the app, or the defaults in the file, tell which
// image is meant.
func TestVariableImages(t *testing.T) {
	app := func(image string, pins ...string) apps.App {
		app := apps.App{Compose: "services: {web: {image: '" + image + "'}}"}
		for _, pin := range pins {
			if app.Images == nil {
				app.Images = map[string]platform.Pin{}
			}
			app.Images[pin] = platform.Pin{}
		}
		return app
	}
	version := func(number int) string { return fmt.Sprintf("ghcr.io/example/photos:%d", number) }
	here := []docker.Image{{Names: []string{"ghcr.io/example/tools:1"}}}
	for number := range 5 {
		here = append(here, docker.Image{Names: []string{version(number)}, CreatedAt: time.Unix(int64(number), 0)})
	}
	sealed := imageValues{}
	known := func(values map[string]string) imageValues { return imageValues{values, true} }
	for name, test := range map[string]struct {
		versions []apps.App // the newest first
		values   imageValues
		want     map[string]nodekeepv1.ImageRole // all others have none
	}{
		"a default": {
			[]apps.App{app("ghcr.io/example/photos:${V:-4}"), app("ghcr.io/example/photos:${V:-3}"), app("ghcr.io/example/photos:${V:-2}")}, known(nil),
			map[string]nodekeepv1.ImageRole{version(4): roleInUse, version(3): roleOneBack, version(2): roleOld},
		},
		"the registry":   {[]apps.App{app("${REGISTRY:-ghcr.io}/example/photos:4")}, known(nil), map[string]nodekeepv1.ImageRole{version(4): roleInUse}},
		"the whole name": {[]apps.App{app("${IMAGE}")}, known(map[string]string{"IMAGE": version(4)}), map[string]nodekeepv1.ImageRole{version(4): roleInUse, version(3): roleOneBack}},
		"a stored value": {
			[]apps.App{app("ghcr.io/example/photos:${V:?}")}, known(map[string]string{"V": "4"}),
			map[string]nodekeepv1.ImageRole{version(4): roleInUse, version(3): roleOneBack},
		},
		"a stored value after updates": {
			[]apps.App{app("ghcr.io/example/photos:$V", version(4), version(2)), app("ghcr.io/example/photos:$V", version(2), version(1))}, known(map[string]string{"V": "4"}),
			map[string]nodekeepv1.ImageRole{version(4): roleInUse, version(2): roleOneBack, version(1): roleOld},
		},
		"OpenBao does not answer": {
			[]apps.App{app("ghcr.io/example/photos:${V:-4}")}, sealed,
			map[string]nodekeepv1.ImageRole{version(0): roleInUse, version(1): roleInUse, version(2): roleInUse, version(3): roleInUse, version(4): roleInUse},
		},
		"nobody knows the value": {
			[]apps.App{app("ghcr.io/example/photos:3"), app("${R}/photos:2")}, known(nil),
			map[string]nodekeepv1.ImageRole{version(3): roleInUse, version(2): roleOneBack},
		},
	} {
		t.Run(name, func(t *testing.T) {
			needs := newImageNeeds()
			var versions []imageVersion
			for i, app := range test.versions {
				version := imagesOfApp(app)
				version.from = time.Unix(int64(1000-i), 0)
				versions = append(versions, version)
			}
			needs.addVersions(imageNeed{workload: "photos", title: "Photos"}, versions, test.values)
			var images []nodeImage
			for _, image := range here {
				item := imageLook{needs: needs}.describe(image)
				if item.role == nodekeepv1.ImageRole_IMAGE_ROLE_UNSPECIFIED && image.Names[0] != "ghcr.io/example/tools:1" {
					item.role = roleUnused
				}
				images = append(images, item)
			}
			needs.keepLast(images)
			for _, image := range images {
				want, ok := test.want[image.title]
				if !ok && image.role == roleUnused {
					continue
				}
				if image.role != want {
					t.Errorf("%s is %s, want %s", image.title, image.role, want)
				}
			}
		})
	}
}

func TestImagesTogether(t *testing.T) {
	image := func(id string, size, own uint64) nodeImage {
		return nodeImage{Image: docker.Image{ID: id, Size: size, Own: own}}
	}
	// a and b share 30 that c does not have, and all three share 10.
	a, b, c := image("a", 45, 5), image("b", 46, 6), image("c", 17, 7)
	sizes := sizing{map[string][]docker.Layer{
		"a": {{Chain: "base", Size: 10}, {Chain: "base photos", Size: 30}, {Chain: "base photos a", Size: 5}},
		"b": {{Chain: "base", Size: 10}, {Chain: "base photos", Size: 30}, {Chain: "base photos b", Size: 6}},
		"c": {{Chain: "base", Size: 10}, {Chain: "base c", Size: 7}},
	}, map[string]int{"base": 3, "base photos": 2, "base photos a": 1, "base photos b": 1, "base c": 1}}
	for name, test := range map[string]struct {
		images      []nodeImage
		size, freed uint64
	}{
		"one":      {[]nodeImage{a}, 45, 5},
		"two":      {[]nodeImage{a, b}, 51, 41},
		"all":      {[]nodeImage{a, b, c}, 58, 58},
		"no image": {nil, 0, 0},
	} {
		if size, freed := sizes.together(test.images); size != test.size || freed != test.freed {
			t.Errorf("%s: %d and %d, want %d and %d", name, size, freed, test.size, test.freed)
		}
	}
}
