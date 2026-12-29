// Package baselinetest provides a baseline for tests that does not touch the host.
package baselinetest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/baseline"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// output is the same for a check and an apply. The former finds a difference, and
// the latter corrects it.
const output = `cat <<'END'
TASK [ssh_and_users : ssh-root-login | Refuse root login] ***
ok: [localhost]
TASK [docker_host : docker-log-rotation | Configure the Docker daemon] ***
changed: [localhost]
END
`

// New returns a baseline with the controls ssh-root-login, which passes, and
// docker-log-rotation, which has drifted until the baseline is applied. It installs
// a fake ansible-playbook.
func New(t *testing.T, tracker *runs.Tracker) *baseline.Baseline {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"site.yml": "- hosts: all\n",
		"controls.yml": `controls:
  - {id: ssh-root-login, name: SSH root login disabled, category: Access}
  - {id: docker-log-rotation, name: Docker daemon log rotation, category: Containers}
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	faketool.Install(t, "ansible-playbook", output)
	return baseline.New(baseline.Config{Dir: dir, Playbook: "site.yml"}, tracker)
}
