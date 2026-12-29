package baseline

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestPlaybook checks conventions in the roles of deploy/ansible that ansible-lint does
// not know.
func TestPlaybook(t *testing.T) {
	var files []string
	for _, directory := range []string{"tasks", "handlers"} {
		found, err := filepath.Glob("../../../deploy/ansible/roles/*/" + directory + "/*.yml")
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, found...)
	}
	if len(files) < 5 {
		t.Fatalf("found only %q", files)
	}
	for _, path := range files {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var tasks []map[string]any
		if err := yaml.Unmarshal(content, &tasks); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		checkTasks(t, path, tasks)
	}
}

func checkTasks(t *testing.T, path string, tasks []map[string]any) {
	t.Helper()
	for _, task := range tasks {
		name, _ := task["name"].(string)
		// Ansible reports success for such a task even if the command failed. With the ID
		// of a control in its name, the control would pass although nothing was examined.
		if task["failed_when"] == false && taskName.MatchString(name) {
			t.Errorf("%s: the task %q cannot fail, so it must not name a control", path, name)
		}
		// Ubuntu 22.04 has ansible-core 2.12, which knows this module as systemd only.
		if _, found := task["ansible.builtin.systemd_service"]; found {
			t.Errorf("%s: the task %q must use ansible.builtin.systemd", path, name)
		}
		for _, key := range []string{"block", "rescue", "always"} {
			list, _ := task[key].([]any)
			var nested []map[string]any
			for _, item := range list {
				if task, ok := item.(map[string]any); ok {
					nested = append(nested, task)
				}
			}
			checkTasks(t, path, nested)
		}
	}
}
