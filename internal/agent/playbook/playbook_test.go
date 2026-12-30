package playbook

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
	if !slices.Equal(book.Variables, []Variable{{Name: "release", Value: "newest"}, {Name: "api_token", Value: "abc"}}) {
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
		play + "  check_mode: false\n  tasks: [{ping: }]":                                           "Line 2",
		"- import_playbook: other.yml":                                                              "import_playbook",
		play + "  tasks:\n    - include_tasks: x.yml":                                               "include_tasks in line 3",
		play + "  tasks:\n    - ansible.builtin.import_role: {name: x}":                             "one file",
		play + "  tasks:\n    - name: nothing":                                                      "needs exactly one module",
		play + "  tasks:\n    - copy: {}\n      file: {}":                                           "2: copy, file",
		play + "  tasks:\n    - command: ls\n      check_mode: false":                               "during a check",
		play + "  tasks:\n    - command: ls\n      check_mode: \"{{ x }}\"":                         "during a check",
		play + "  tasks:\n    - block:\n        - command: ls\n          check_mode: no":            "during a check",
		play + "  tasks:\n    - debug: {msg: \"{{ lookup('pipe', 'reboot') }}\"}":                   "lookup pipe",
		play + "  tasks:\n    - debug: {msg: x}\n      with_pipe: reboot":                           "lookup pipe",
		play + "  tasks:\n    - debug: {msg: x}\n      with_ansible.builtin.pipe: reboot":           "lookup pipe",
		play + "  tasks:\n    - debug: {msg: x}\n      with_lines: reboot":                          "lookup lines",
		play + "  tasks:\n    - debug: {msg: '{{ query (\"ansible.legacy.lines\", \"reboot\") }}'}": "lookup lines",
		play + "  tasks:\n    - debug:\n        msg: \"{{ lookup(\\\"pipe\\\", 'reboot') }}\"":      "lookup pipe",
		play + "  tasks:\n    - action: command ls":                                                 "name its module",
		play + "  tasks: 5": "no list of tasks",
		"- hosts: localhost\n  tasks: [{ping: }]\n# " + strings.Repeat("x", maxSize) + "": "64 KB",
	} {
		if _, err := Read(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Read(%.80q) = %v, want %q", text, err, want)
		}
	}
}

// TestReadAllows checks that names which only look like a lookup are fine.
func TestReadAllows(t *testing.T) {
	const text = "- hosts: localhost\n  tasks:\n    # with_pipe is not possible\n    - debug: {msg: \"{{ lookup('file', '/etc/pipe') }}\"}\n    - command: {cmd: echo pipe}\n      with_items: [lines]\n"
	if _, err := Read(text); err != nil {
		t.Error(err)
	}
}

func TestValues(t *testing.T) {
	book, err := Read("- hosts: localhost\n  vars: {on_: yes, count: 3, part: 0.5, version: 2.1, text: \"5\", word: \"no\"}\n  tasks: [{ping: }]\n")
	if err != nil {
		t.Fatal(err)
	}
	got := book.Values(map[string]string{"on_": "false", "count": "7", "part": "0.25", "version": "2.10", "text": "6", "word": "yes"})
	want := map[string]any{"on_": false, "count": int64(7), "part": 0.25, "version": "2.10", "text": "6", "word": "yes"}
	if !maps.Equal(got, want) {
		t.Errorf("Values() = %#v, want %#v", got, want)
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
		job := Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Content: content, Variables: map[string]string{"path": file, "text": "two"}, Check: check}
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
	if _, err := Run(ctx, command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Content: tasks}, &book{}); err == nil {
		t.Error("Run() goes on although it was canceled")
	}
}

// TestRunLongLines checks that a large change is counted, and that a problem before the
// first task is told.
func TestRunLongLines(t *testing.T) {
	file := filepath.Join(t.TempDir(), "large")
	const start = "- hosts: localhost\n  gather_facts: false\n  vars: {count: 2, wanted: true}\n  tasks:\n"
	run := func(content string, variables map[string]string) (*book, []string, error) {
		log := &book{}
		changed, err := Run(t.Context(), command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Content: content, Variables: variables, Check: true}, log)
		return log, changed, err
	}
	log, changed, err := run(start+"    - name: Write\n      ansible.builtin.copy: {content: \"{{ ('ü' * 1000 + '\\n') * 50 }}\", dest: "+file+"}\n", nil)
	if err != nil || !slices.Equal(changed, []string{"Write"}) || !slices.Contains(log.lines, "  The rest is too long.") {
		t.Errorf("Run() = %q, %v, log %.500q", changed, err, log.lines)
	}
	if _, _, err := run(start+"    - ansible.builtin.cpoy: {}\n", nil); err == nil || !strings.Contains(err.Error(), "ansible.builtin.cpoy") {
		t.Errorf("Run() with an unknown module = %v", err)
	}
	_, _, err = run(start+"    - name: Wanted\n      ansible.builtin.fail: {msg: no}\n      when: wanted or count > 4\n", map[string]string{"wanted": "false", "count": "3"})
	if err != nil {
		t.Errorf("Run() with other values = %v", err)
	}
}

// TestRunPrints covers a task that only prints something, for example to find a mistake.
func TestRunPrints(t *testing.T) {
	log := &book{}
	changed, err := Run(t.Context(), command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Check: true, Content: `- hosts: localhost
  gather_facts: false
  vars: {ports: {web: 80}}
  tasks:
    - ansible.builtin.debug: {msg: "The shop\nworks"}
    - ansible.builtin.debug: {msg: [one, two]}
    - ansible.builtin.debug: {var: ports}
    - ansible.builtin.debug: {var: ansible_check_mode}
    - ansible.builtin.debug: {var: item}
      loop: [first]
    - ansible.builtin.debug: {msg: a password}
      no_log: true
    - ansible.builtin.debug: {msg: not this}
      when: false
`}, log)
	if err != nil || len(changed) > 0 {
		t.Fatalf("Run() = %q, %v", changed, err)
	}
	// Python can warn before the first task.
	lines := slices.Clone(log.lines[max(0, slices.Index(log.lines, "ansible.builtin.debug")):])
	lines = slices.DeleteFunc(lines, func(line string) bool { return !strings.HasPrefix(line, "  ") })
	want := []string{"The shop", "works", "one", "two", "{", `  "ports": {`, `    "web": 80`, "  }", "}", "{", `  "ansible_check_mode": true`, "}", "{", `  "item": "first"`, "}"}
	for i := range want {
		want[i] = "  " + want[i]
	}
	if !slices.Equal(lines, want) {
		t.Errorf("the log has %q, want %q", lines, want)
	}
}

// TestRunCanceled checks that nothing of a module stays, because its values can be secrets.
func TestRunCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	temporary := t.TempDir()
	started := filepath.Join(t.TempDir(), "started")
	go func() {
		for range 600 {
			if _, err := os.Stat(started); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
	}()
	content := "- hosts: localhost\n  gather_facts: false\n  tasks:\n    - ansible.builtin.shell: touch " + started + "; sleep 60\n"
	if _, err := Run(ctx, command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: temporary, Content: content}, &book{}); err == nil {
		t.Error("Run() goes on although it was canceled")
	}
	if after, err := os.ReadDir(temporary); err != nil || len(after) > 0 {
		t.Errorf("there are still files: %v, %v", after, err)
	}
	if _, err := os.Stat(started); err != nil {
		t.Error("the task did not begin")
	}
}

// TestRunIsQuiet checks that modules do not write their arguments, which can be secrets, into
// the log of the system.
func TestRunIsQuiet(t *testing.T) {
	const content = `
- hosts: localhost
  gather_facts: false
  tasks:
    - ansible.builtin.assert: {that: "lookup('ansible.builtin.config', 'DEFAULT_NO_TARGET_SYSLOG')"}
`
	if _, err := Run(t.Context(), command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Content: content}, &book{}); err != nil {
		t.Error(err)
	}
}

// TestCheckRunsNoProgram checks that a check runs no program, also if a playbook hides the name
// of the lookup from Read.
func TestCheckRunsNoProgram(t *testing.T) {
	for name, expression := range map[string]string{
		"variable": "{{ lookup(kind, 'touch ' ~ path) }}",
		"joined":   "{{ query('ansible.builtin.' ~ 'pi' ~ 'pe', 'touch ' ~ path) }}",
		"legacy":   "{{ lookup('ansible.legacy.' ~ 'pipe', 'touch ' ~ path) }}",
		"renamed":  "{% set find = lookup %}{{ find('li' ~ 'nes', 'touch ' ~ path) }}",
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "file")
			content := "- hosts: localhost\n  gather_facts: false\n  vars: {kind: pipe, path: " + file + "}\n  tasks:\n    - ansible.builtin.debug: {msg: \"" + expression + "\"}\n"
			run := func(check bool) error {
				_, err := Run(t.Context(), command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Content: content, Check: check}, &book{})
				return err
			}
			if err := run(true); err == nil || !strings.Contains(err.Error(), "during a check") {
				t.Errorf("a check = %v", err)
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Error("a check has run a program")
			}
			if err := run(false); err != nil {
				t.Errorf("a run = %v", err)
			}
			if _, err := os.Stat(file); err != nil {
				t.Errorf("the lookup does not work in a run: %v", err)
			}
		})
	}
}
