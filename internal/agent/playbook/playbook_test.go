package playbook

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

const release = `
- name: Release the shop
  hosts: localhost
  vars:
    release: newest
    list: [a, b]
    api_token: abc
  tasks:
    - name: Back up the shop
      nodekeep.core.backup:
        app: shop
    - when: release != ""
      block:
        - nodekeep.core.app: {name: shop, version: "{{ release }}"}
      rescue:
        - name: Tell somebody
          ansible.builtin.debug: {msg: failed}
  handlers:
    - name: Restart
      nodekeep.core.app: {name: shop, state: restarted}
`

func TestRead(t *testing.T) {
	book, err := Read(release)
	if err != nil {
		t.Fatal(err)
	}
	if book.Description != "Release the shop" || len(book.Tasks) != 4 {
		t.Errorf("Read() = %+v", book)
	}
	if first := book.Tasks[0]; first != (Task{"Back up the shop", "nodekeep.core.backup", "shop"}) || book.Tasks[1].Title != "nodekeep.core.app" {
		t.Errorf("tasks = %+v", book.Tasks)
	}
	if !slices.Equal(book.Variables, []Variable{{"release", "newest"}, {"api_token", "abc"}}) {
		t.Errorf("variables = %+v", book.Variables)
	}
	if len(book.Warnings) != 1 || !strings.Contains(book.Warnings[0], "api_token") {
		t.Errorf("warnings = %q", book.Warnings)
	}
}

func TestReadRefuses(t *testing.T) {
	const play = "- hosts: localhost\n"
	for text, want := range map[string]string{
		"":                                    "empty",
		"hosts: localhost":                    "list of plays",
		"- hosts: [":                          "list of plays",
		play + "---\n" + play:                 "single document",
		play:                                  "no tasks",
		"- hosts: other\n  tasks: [{ping: }]": "hosts: localhost",
		play + "  roles: [web]":               "roles",
		play + "  vars_files: [x.yml]":        "vars_files",
		play + "  check_mode: false\n  tasks: [{ping: }]":                                "Line 2",
		"- import_playbook: other.yml":                                                   "import_playbook",
		play + "  tasks:\n    - include_tasks: x.yml":                                    "include_tasks in line 3",
		play + "  tasks:\n    - ansible.builtin.import_role: {name: x}":                  "one file",
		play + "  tasks:\n    - name: nothing":                                           "needs exactly one module",
		play + "  tasks:\n    - copy: {}\n      file: {}":                                "2: copy, file",
		play + "  tasks:\n    - command: ls\n      check_mode: false":                    "during a check",
		play + "  tasks:\n    - command: ls\n      check_mode: \"{{ x }}\"":              "during a check",
		play + "  tasks:\n    - block:\n        - command: ls\n          check_mode: no": "during a check",
		play + "  tasks:\n    - debug: {msg: \"{{ lookup('pipe', 'reboot') }}\"}":        "lookup pipe",
		play + "  tasks:\n    - debug: {msg: x}\n      with_pipe: reboot":                "lookup pipe",
		play + "  tasks:\n    - action: command ls":                                      "name its module",
		play + "  tasks: 5": "no list of tasks",
		"- hosts: localhost\n  tasks: [{ping: }]\n# " + strings.Repeat("x", maxSize) + "": "64 KB",
	} {
		if _, err := Read(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Read(%.80q) = %v, want %q", text, err, want)
		}
	}
}

func TestCheckVariables(t *testing.T) {
	if err := CheckVariables(map[string]string{"release": "1.2.3"}); err != nil {
		t.Error(err)
	}
	for name, value := range map[string]string{"ansible_connection": "ssh", "a-b": "x", "release": "{{ lookup('pipe', 'id') }}", "other": "{% if x %}"} {
		if CheckVariables(map[string]string{name: value}) == nil {
			t.Errorf("CheckVariables() accepts %s=%s", name, value)
		}
	}
}

// book collects the log of a run.
type book struct{ lines, warnings []string }

func (b *book) Log(line string)       { b.lines = append(b.lines, line) }
func (b *book) LogAll(lines []string) { b.lines = append(b.lines, lines...) }
func (b *book) Warn(line string)      { b.warnings = append(b.warnings, line) }

// TestRun needs Ansible.
func TestRun(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file.txt")
	const tasks = `
- hosts: localhost
  gather_facts: false
  vars: {path: "", text: one}
  tasks:
    - name: Write a file
      ansible.builtin.copy: {content: "{{ text }}\n", dest: "{{ path }}", mode: "0600"}
    - name: Loop
      ansible.builtin.command: "echo {{ item }}"
      loop: [a, b]
      changed_when: item == "b"
    - name: Hide it
      ansible.builtin.command: echo secret-value
      no_log: true
      changed_when: false
    - name: Fail softly
      ansible.builtin.fail: {msg: never mind}
      ignore_errors: true
`
	if _, err := Read(tasks); err != nil {
		t.Fatal(err)
	}
	run := func(content string, check bool) (*book, []string, error) {
		log := &book{}
		job := Job{Dir: filepath.Join(t.TempDir(), "run"), Content: content, Variables: map[string]string{"path": file, "text": "two"}, Check: check}
		changed, err := Run(t.Context(), command.Host{}, job, log)
		if _, missing := os.Stat(job.Dir); !os.IsNotExist(missing) {
			t.Error("the files of the run are still there")
		}
		return log, changed, err
	}

	log, changed, err := run(tasks, true)
	if err != nil {
		t.Fatalf("Run() = %v, log %q %q", err, log.lines, log.warnings)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("a check has written a file")
	}
	if !slices.Contains(changed, "Write a file") || !slices.Contains(log.lines, "  +two") || !slices.Contains(log.lines, "  would change") {
		t.Errorf("changed %q, log %q", changed, log.lines)
	}

	log, changed, err = run(tasks, false)
	if err != nil {
		t.Fatalf("Run() = %v, log %q %q", err, log.lines, log.warnings)
	}
	if content, _ := os.ReadFile(file); string(content) != "two\n" {
		t.Errorf("file = %q", content)
	}
	if !slices.Equal(changed, []string{"Write a file", "Loop"}) || strings.Contains(strings.Join(log.lines, "\n"), "secret-value") || !slices.Contains(log.warnings, "  never mind") {
		t.Errorf("changed %q, log %q, warnings %q", changed, log.lines, log.warnings)
	}

	if _, _, err := run("- hosts: localhost\n  gather_facts: false\n  tasks:\n    - name: Stop\n      ansible.builtin.fail: {msg: no more}\n", false); err == nil || err.Error() != "Stop: no more" {
		t.Errorf("Run() of a failing playbook = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Run(ctx, command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), Content: tasks}, &book{}); err == nil {
		t.Error("Run() goes on although it was canceled")
	}
}
