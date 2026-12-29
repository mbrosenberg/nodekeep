package agent

import (
	"strings"
	"testing"
)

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
