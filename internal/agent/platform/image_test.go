package platform

import (
	"strings"
	"testing"
	"time"
)

func TestPin(t *testing.T) {
	image, digest := "ghcr.io/example/photos:2.4.0", "sha256:"+strings.Repeat("a", 64)
	if got := (Pin{}).Reference(image); got != image {
		t.Errorf("without a pin: %s", got)
	}
	if got := (Pin{Digest: digest}).Reference(image); got != image+"@"+digest {
		t.Errorf("with a digest: %s", got)
	}
	patched := Pin{Digest: digest, Packages: []string{"zlib"}, Tool: "apk", At: time.Unix(1, 0)}
	again := patched
	again.At = time.Unix(2, 0)
	if name := patched.Reference(image); !strings.HasPrefix(name, "nodekeep-patched/photos:") || name == again.Reference(image) || patched.Equal(again) {
		t.Errorf("patched: %s and %s", name, again.Reference(image))
	}
}

func TestFollows(t *testing.T) {
	for _, item := range []struct {
		old, new string
		want     bool
	}{
		{"traefik:v3.8.3", "traefik:v3.8.3", true}, {"traefik:v3.8.3", "traefik:v3.9.0", true}, {"traefik:v3.8.3", "traefik:v3.8.2", false},
		{"traefik:v3.8.3", "traefik:v4.0.0", false}, {"traefik:v3.8.3", "example/traefik:v3.9.0", false}, {"traefik:v3.8.3", "", false},
	} {
		if got := Follows(item.old, item.new); got != item.want {
			t.Errorf("Follows(%q, %q) = %t", item.old, item.new, got)
		}
	}
}

func TestValidUser(t *testing.T) {
	for user, want := range map[string]bool{"root": true, "1000:1000": true, "www-data": true, "root\nRUN id": false, "a b": false, "": false, "a:": false, "root\n": false} {
		if got := validUser.MatchString(user); got != want {
			t.Errorf("%q is a user: %t", user, got)
		}
	}
}

func TestValidPackage(t *testing.T) {
	for _, name := range []string{"zlib; reboot", "--help", "$(id)", ""} {
		if validPackage.MatchString(name) {
			t.Errorf("%q is a package", name)
		}
	}
}
