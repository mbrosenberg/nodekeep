package agent

import (
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
)

func TestRunning(t *testing.T) {
	up, done, failed := docker.Container{State: "running", Status: "Up 3 days"}, docker.Container{State: "exited", ExitCode: 0}, docker.Container{State: "exited", ExitCode: 1}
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

func TestRenewed(t *testing.T) {
	old := time.Date(2027, 1, 2, 3, 0, 0, 0, time.UTC)
	since := old.Add(time.Hour)
	of := map[string]time.Time{"photos": old, "wiki": old}
	for name, test := range map[string]struct {
		now  map[string]time.Time
		want bool
	}{
		"all of them":           {map[string]time.Time{"photos": since, "wiki": since}, true},
		"one of them":           {map[string]time.Time{"photos": since, "wiki": old}, false},
		"the other one is gone": {map[string]time.Time{"photos": since}, true},
		"none is left":          {nil, false},
		// Later is too late only since somebody has changed the job.
		"none, but that is fine now": {map[string]time.Time{"photos": old, "wiki": old}, false},
	} {
		if got := (lasting{Of: of}).renewed(test.now); got != test.want {
			t.Errorf("%s: renewed = %t", name, got)
		}
	}
}
