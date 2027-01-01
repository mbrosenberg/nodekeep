package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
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
		{"ghcr.io/example/photos", "ghcr.io/example/photos:2.4.1", "ghcr.io/example/photos:${TAG}", "ghcr.io/example/photos@sha256:" + strings.Repeat("a", 64)},
		{"localhost:5000/photos", "localhost:5000/photos:$VERSION"},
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
			list = append(list, imageUse{image, image})
		}
		return list
	}
	needs := imageNeeds{map[string][]imageNeed{}, map[string][]imageNeed{}, map[string]imageNeed{}}
	// The newest version only has another setting, so the step back is the one before the last two.
	needs.addVersions(imageNeed{title: "Photos"}, []imageVersion{
		{uses("photos:3", "db:1"), at(9)}, {uses("photos:3", "db:1"), at(7)}, {uses("photos:2", "db:1"), at(5)}, {uses("photos:1", "db:1"), at(3)},
	})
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
	// Nobody knows which version a variable stands for, so all of them count as in use.
	needs.addVersions(imageNeed{title: "Wiki"}, []imageVersion{{uses("wiki:${TAG}"), at(9)}})
	if found := needs.of(docker.Image{Names: []string{"wiki:7"}}); len(found) != 1 || found[0].role != roleInUse {
		t.Errorf("wiki:7: %+v", found)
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
