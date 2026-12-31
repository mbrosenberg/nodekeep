package agent

import (
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// TestAsBefore compares the containers of an app that does not work with those from before.
func TestAsBefore(t *testing.T) {
	container := func(name, state string, code int) docker.Container {
		return docker.Container{Name: name, State: state, ExitCode: code}
	}
	web, stopped := []string{"web"}, []string{"job"}
	for name, test := range map[string]struct {
		running, stopped []string
		containers       []docker.Container
		want             bool
	}{
		"it runs, and is unhealthy":             {web, nil, []docker.Container{container("web", "running", 0)}, true},
		"it has ended since then":               {web, nil, []docker.Container{container("web", "exited", 1)}, false},
		"it was stopped":                        {nil, stopped, []docker.Container{container("job", "exited", 137)}, true},
		"a job has failed before too":           {web, stopped, []docker.Container{container("web", "running", 0), container("job", "exited", 1)}, true},
		"only the job is there":                 {web, stopped, []docker.Container{container("web", "created", 0), container("job", "exited", 1)}, false},
		"one that never ran before":             {nil, stopped, []docker.Container{container("job", "created", 0)}, true},
		"nothing was there before":              {nil, nil, []docker.Container{container("web", "created", 0)}, true},
		"one that nobody knows has not started": {web, nil, []docker.Container{container("web", "running", 0), container("db", "created", 0)}, false},
	} {
		if got := asBefore(test.containers, &nodekeepv1.RepairWorkload{Running: test.running, Stopped: test.stopped}); got != test.want {
			t.Errorf("%s: asBefore() = %v", name, got)
		}
	}
}
