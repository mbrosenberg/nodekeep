package agent

import (
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
)

func TestRunning(t *testing.T) {
	up, done, failed := docker.Container{State: "running", Status: "Up 3 days"}, docker.Container{State: "exited", Status: "Exited (0) 3 days ago"}, docker.Container{State: "exited", Status: "Exited (1) 3 days ago"}
	for name, test := range map[string]struct {
		containers []docker.Container
		want       bool
	}{
		"nothing":              {nil, false},
		"all run":              {[]docker.Container{up, up}, true},
		"one has done its job": {[]docker.Container{up, done}, true},
		"one has given up":     {[]docker.Container{up, failed}, false},
		"all are stopped":      {[]docker.Container{done, done}, false},
	} {
		if got := running(test.containers); got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
