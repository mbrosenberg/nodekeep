package fake

import (
	"encoding/json"
	"os"
	"slices"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/playbook"
)

// play tells for each task of a playbook that it has changed something, like Ansible does.
func play(c command.Command, yield func(string)) error {
	content, err := os.ReadFile(c.Args[len(c.Args)-1])
	if err != nil {
		return err
	}
	book, err := playbook.Read(string(content))
	if err != nil {
		return err
	}
	for _, task := range book.Tasks {
		status := "changed"
		if task.Module == "ansible.builtin.debug" {
			status = "ok"
		}
		for _, event := range []map[string]any{{"event": "task", "title": task.Title, "line": task.Line}, {"event": "result", "title": task.Title, "status": status}} {
			line, err := json.Marshal(event)
			if err != nil {
				return err
			}
			yield(string(line))
		}
	}
	return nil
}

func isAnsible(c command.Command) bool { return slices.Contains(c.Args, playbook.Program) }
