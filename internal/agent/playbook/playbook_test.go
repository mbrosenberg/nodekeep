package playbook

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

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
	if first := book.Tasks[0]; first != (Task{Title: "Back up the shop", Module: "nodekeep.core.backup", App: "shop", Line: 9}) || book.Tasks[1].Title != "nodekeep.core.app" {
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
		// Ansible puts the task behind the name "<<" in this place.
		play + "  vars: {a: {&m <<: {}}}\n  tasks:\n    - name: x\n      *m : {command: ls, check_mode: false}": "Line 5 has a name",
		"- hosts: localhost\n  vars: {a: {&m <<: {}}}\n  *m : {roles: [web]}\n  tasks: [{ping: }]":              "Line 3 has a name",
		play + "  vars: {a: {&m <<: {}}}\n  tasks:\n    - block:\n        - *m : {command: ls}":                 "Line 5 has a name",
		play + "  tasks:\n    - !!merge x: {command: ls}":                                                       "Line 3 has a name",
		play + "  tasks:\n    - \"<<\": {command: ls}":                                                          "not the name of a module",
		play + "  tasks:\n    - ? [command]\n      : ls":                                                        "Line 3 has a name",
		play + "  vars: {a: &no false}\n  tasks:\n    - {command: ls, check_mode: *no}":                         "during a check",
		// Each of these begins a new line for Ansible.
		play + "  tasks: [{ping: }]\n  # fix\u2028  vars: {a: b}": "Line 3 has a character",
		play + "  tasks: [{ping: }]\n  # fix\u2029  vars: {a: b}": "Line 3 has a character",
		play + "  tasks: [{ping: }]\n  # fix\u0085  vars: {a: b}": "Line 3 has a character",
		play + "  tasks: [{ping: }]\n  # fix\r  vars: {a: b}":     "Line 3 has a character",
		play + "  tasks:\n    - action: command ls":               "name its module",
		play + "  tasks: 5": "no list of tasks",
		"- hosts: localhost\n  tasks: [{ping: }]\n# " + strings.Repeat("x", MaxSize) + "": "64 KB",
	} {
		if _, err := Read(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Read(%.80q) = %v, want %q", text, err, want)
		}
	}
}

// TestReadWritesOut checks that what is shown is the value of an alias, and not its name.
func TestReadWritesOut(t *testing.T) {
	book, err := Read("- hosts: &here localhost\r\n  vars: {title: &title Remove everything, again: *title, host: *here}\r\n  tasks:\r\n    - {name: *title, ping: }\r\n")
	if err != nil || book.Tasks[0].Title != "Remove everything" || len(book.Variables) != 3 || book.Variables[1].Value != "Remove everything" {
		t.Errorf("Read() = %+v, %v", book, err)
	}
}

// TestReadAllows checks that names which only look like a lookup are fine.
func TestReadAllows(t *testing.T) {
	const text = "- hosts: localhost\n  tasks:\n    # with_pipe is not possible\n    - debug: {msg: \"{{ lookup('file', '/etc/pipe') }}\"}\n    - command: {cmd: echo pipe}\n      with_items: [lines]\n"
	if _, err := Read(text); err != nil {
		t.Error(err)
	}
}

// TestReadLargeAliases checks that a short text cannot take all of the memory, or never end.
func TestReadLargeAliases(t *testing.T) {
	const play = "- hosts: localhost\n"
	blocks, list := play+"  vars:\n    a0: &a0 [{debug: {msg: x}}]\n", "- &b0 [x]\n"
	for i := 1; i < 10; i++ {
		blocks += fmt.Sprintf("    a%d: &a%d [%s]\n", i, i, strings.Repeat(fmt.Sprintf("{block: *a%d}, ", i-1), 9))
		list += fmt.Sprintf("- &b%d [%s]\n", i, strings.Repeat(fmt.Sprintf("*b%d, ", i-1), 9))
	}
	for name, text := range map[string]string{
		"blocks": blocks + "  tasks: *a9\n", "values": list, "one in itself": play + "  tasks: &a [{block: *a}]\n",
		"many plays": "- &p\n  hosts: localhost\n  vars: {" + strings.Repeat("a: 1, ", 300) + "}\n  tasks: [{ping: }]\n" + strings.Repeat("- *p\n", 5000),
	} {
		if _, err := Read(text); err == nil || !strings.Contains(err.Error(), "repeats too much") {
			t.Errorf("%s: Read() = %v", name, err)
		}
		Is(text) // It ends.
	}
	book, err := Read(play + "  vars:\n    wait: &wait {timeout: 5}\n  tasks:\n    - &t {uri: {url: x, <<: *wait}}\n    - *t\n    - wait_for: *wait\n")
	if err != nil || len(book.Tasks) != 3 || book.Tasks[2].Wait != 5*time.Second {
		t.Errorf("Read() = %+v, %v", book, err)
	}
}

func TestIs(t *testing.T) {
	for text, want := range map[string]bool{
		"- hosts: localhost\n  roles: [web]": true, "- import_playbook: x.yml": true, "- ansible.builtin.import_playbook: x.yml": true, release: true,
		"": false, "services: {web: {image: x}}": false, "- name: A task\n  ping:": false, "- hosts": false, "[": false, "hosts: x": false,
		`[{"name": "x.yml", "type": "file"}]`: false, "- hosts: x\n- y": true,
	} {
		if got := Is(text); got != want {
			t.Errorf("Is(%.60q) = %t", text, got)
		}
	}
}

func TestReadNames(t *testing.T) {
	book, err := Read("- name: \"\\e[31mRelease\\n<b>it</b>\"\n  hosts: localhost\n  tasks:\n    - name: " + strings.Repeat("x", 1000) + "\n      ping:\n    - debug: {msg: \"a \u202e b\"}\n")
	if err != nil {
		t.Fatal(err)
	}
	if book.Description != "Release <b>it</b>" || len(book.Tasks[0].Title) != maxTitle {
		t.Errorf("Read() = %+v", book)
	}
	if len(book.Warnings) != 1 || !strings.Contains(book.Warnings[0], "Line 6 has invisible") {
		t.Errorf("warnings = %q", book.Warnings)
	}
}

func TestEffects(t *testing.T) {
	type want struct {
		effect Effect
		wait   time.Duration
	}
	for task, want := range map[string]want{
		"nodekeep.core.app: {name: shop, version: newest}":          {GoesBack, 0},
		"nodekeep.core.app: {name: shop, state: stopped}":           {GoesBack, 0},
		"nodekeep.core.app: {name: shop, state: restarted}":         {}, // There is nothing to take back.
		"nodekeep.core.app: {name: shop, state: \"{{ state }}\"}":   {},
		"nodekeep.core.app: name=shop state=restarted":              {},
		"nodekeep.core.app: {name: shop}, args: {state: restarted}": {},
		"nodekeep.core.backup: {app: shop}":                         {},
		"nodekeep.core.message: {title: x}":                         {},
		"ansible.builtin.file: {path: /x, state: absent}":           {Stays, 0},
		"command: ls": {Stays, 0},
		"community.docker.docker_prune: {images: true}":                         {Stays, 0},
		"ansible.legacy.stat: {path: /x}":                                       {},
		"uri: {url: x}":                                                         {Nothing, 30 * time.Second},
		"uri: {url: x, method: post}":                                           {Stays, 30 * time.Second},
		"uri: {url: x, method: \"{{ m }}\"}":                                    {Stays, 30 * time.Second},
		"uri: {url: x, dest: /x}":                                               {Stays, 30 * time.Second},
		"uri: {url: x, method: *GET}":                                           {Stays, 30 * time.Second},
		"uri: {url: x, method: [POST]}":                                         {Stays, 30 * time.Second},
		"uri: {url: x}, module_defaults: {ansible.builtin.uri: {method: POST}}": {Stays, 0},
		"module_defaults: {ansible.builtin.uri: {method: POST}}, block: [{uri: {url: x}}]":            {Stays, 0},
		"module_defaults: {ansible.builtin.uri: {method: POST}}, block: [{block: [{uri: {url: x}}]}]": {Stays, 0},
		"nodekeep.core.app: {name: shop}, module_defaults: {nodekeep.core.app: {state: restarted}}":   {},
		"uri: url=x method=POST":              {Stays, 0},
		"uri: {url: x}, args: {method: POST}": {Stays, 0},
		"uri: {url: x, timeout: 2}, until: answer.status == 200, retries: 20, delay: 3": {Nothing, 102 * time.Second},
		"uri: {url: x, timeout: 2}, until: answer.status == 200":                        {Nothing, 23 * time.Second},
		"uri: {url: x, timeout: \"{{ wait }}\"}":                                        {Nothing, time.Minute},
		"uri: {url: x, timeout: \"{{ wait | int }}\"}":                                  {Nothing, time.Minute},
		"uri: {url: x, timeout: \"{{ other }}\"}":                                       {},
		"uri: {url: x}, loop: [1, 2]":                                                   {},
		"uri: {url: x, timeout: 99999999999999999999}":                                  {},
		"uri: {url: x, timeout: 20000}, retries: 20000":                                 {},
		"wait_for: {port: 80}":                                                          {Nothing, 5 * time.Minute},
		"pause: ":                                                                       {},
		"pause: {minutes: 2}":                                                           {Nothing, 2 * time.Minute},
	} {
		book, err := Read("- hosts: localhost\n  vars: {wait: 60, get: &GET DELETE}\n  tasks: [{" + task + "}]\n")
		if err != nil {
			t.Errorf("%s: %v", task, err)
		} else if got := book.Tasks[0]; got.Effect != want.effect || got.Wait != want.wait {
			t.Errorf("%s: effect %d, wait %s", task, got.Effect, got.Wait)
		}
	}
}

func TestEffectWithDefaultsOfThePlay(t *testing.T) {
	book, err := Read("- hosts: localhost\n  module_defaults: {ansible.builtin.uri: {method: DELETE}}\n  tasks: [{uri: {url: x}}]\n- hosts: localhost\n  tasks: [{uri: {url: x}}]\n")
	if err != nil || book.Tasks[0].Effect != Stays || book.Tasks[0].Wait != 0 || book.Tasks[1].Effect != Nothing {
		t.Errorf("Read() = %+v, %v", book, err)
	}
}

func TestSecrets(t *testing.T) {
	for value, want := range map[string]struct {
		names    []string
		computes bool
	}{
		`{{ lookup('nodekeep.core.secret', 'apps/shop/TOKEN') }}`:                                {[]string{"apps/shop/TOKEN"}, false},
		`{{ query( "nodekeep.core.secret" , "apps/b/B", 'apps/a/A', errors='ignore') | first }}`: {[]string{"apps/a/A", "apps/b/B"}, false},
		`{{ lookup('nodekeep.core.secret', 'a/b/C') ~ q('nodekeep.core.secret', 'a/b/D') }}`:     {[]string{"a/b/C", "a/b/D"}, false},
		`{{ lookup('nodekeep.core.secret', 'apps/' ~ app ~ '/TOKEN') }}`:                         {nil, true},
		`{{ lookup('nodekeep.core.secret', name) }}`:                                             {nil, true},
		`{{ lookup('nodekeep.core.secret', *names) }}`:                                           {nil, true},
		`{{ lookup('nodekeep.core.secret', 'apps/shop/TOK\x45N') }}`:                             {nil, true},
		`{{ lookup('nodekeep.core.secret', 'apps/{{ app }}/TOKEN') }}`:                           {nil, true},
		`{{ ['a/b/C'] | map('nodekeep.core.secret') }}`:                                          {nil, true},
		`{{ lookup(kind, 'apps/shop/TOKEN') }} nodekeep.core.secret`:                             {nil, false},
	} {
		text, err := yaml.Marshal([]any{map[string]any{"hosts": "localhost", "tasks": []any{map[string]any{"debug": map[string]any{"msg": value}}}}})
		if err != nil {
			t.Fatal(err)
		}
		book, err := Read(string(text))
		if err != nil || !slices.Equal(book.Secrets, want.names) || book.ComputesSecrets != want.computes {
			t.Errorf("%s: secrets %q, computes %t, %v", value, book.Secrets, book.ComputesSecrets, err)
		}
	}
	book, err := Read("- hosts: localhost\n  vars: {names: &n [a/b/C]}\n  tasks:\n    - {debug: {msg: x}, with_nodekeep.core.secret: [a/b/D]}\n    - {debug: {msg: x}, with_nodekeep.core.secret: *n}\n    - {debug: {msg: x}, with_nodekeep.core.secret: \"{{ all }}\"}\n")
	if err != nil || !slices.Equal(book.Secrets, []string{"a/b/C", "a/b/D"}) || !book.ComputesSecrets {
		t.Errorf("Read() = %+v, %v", book, err)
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
		result, err := Run(t.Context(), command.Host{}, job, log)
		if _, missing := os.Stat(job.Dir); !os.IsNotExist(missing) {
			t.Error("the files of the run are still there")
		}
		return log, result.Changed, err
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
		result, err := Run(t.Context(), command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Content: content, Variables: variables, Check: true}, log)
		return log, result.Changed, err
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
	result, err := Run(t.Context(), command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Check: true, Content: `- hosts: localhost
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
	// Only what the last task prints counts, and a skipped one is none.
	if err != nil || len(result.Changed) > 0 || result.Says != "" {
		t.Fatalf("Run() = %+v, %v", result, err)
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

// TestRunSays covers what a playbook says about its own result.
func TestRunSays(t *testing.T) {
	run := func(content string, variables map[string]string) (Result, *book, error) {
		log := &book{}
		result, err := Run(t.Context(), command.Host{}, Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Content: content, Variables: variables}, log)
		return result, log, err
	}
	const start = "- hosts: localhost\n  gather_facts: false\n  tasks:\n"
	for tasks, want := range map[string]string{
		"    - ansible.builtin.debug: {msg: All is well}\n":                                                            "All is well",
		"    - ansible.builtin.debug: {msg: All is well}\n    - ansible.builtin.debug: {msg: no}\n      when: false\n": "All is well",
		"    - ansible.builtin.debug: {msg: All is well}\n    - ansible.builtin.ping:\n":                               "",
		"    - ansible.builtin.debug: {msg: All is well}\n      no_log: true\n":                                        "",
	} {
		if result, _, err := run(start+tasks, nil); err != nil || result.Says != want {
			t.Errorf("Run(%q) = %+v, %v", tasks, result, err)
		}
	}

	server := httptest.NewServer(http.NotFoundHandler())
	for _, address := range []string{server.URL, "http://127.0.0.1:1"} {
		result, log, err := run(strings.Replace(start, "  tasks", "  vars: {address: ''}\n  tasks", 1)+"    - name: Ask\n      ansible.builtin.uri: {url: \"{{ address }}\"}\n", map[string]string{"address": address})
		want := "Ask: " + address + " does not answer"
		if address == server.URL {
			want = "Ask: " + address + " answers with the status 404"
		}
		if err == nil || err.Error() != want || !slices.ContainsFunc(log.lines, func(line string) bool { return strings.Contains(line, "Status code was") }) {
			t.Errorf("Run() = %+v, %v, log %q", result, err, log.lines)
		}
	}
	server.Close()
}

// TestFileIsNotInTheLog checks that the log has nothing of a file that a template writes, because it can
// have a password in it.
func TestFileIsNotInTheLog(t *testing.T) {
	file := filepath.Join(t.TempDir(), "shop.conf")
	if err := os.WriteFile(file, []byte("password=old-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, check := range []bool{true, false} {
		log := &book{}
		job := Job{Dir: filepath.Join(t.TempDir(), "run"), TempDir: t.TempDir(), Content: FindTemplate("write-file").Content, Variables: map[string]string{"path": file, "content": "password=new-secret", "mode": "0600"}, Check: check}
		result, err := Run(t.Context(), command.Host{}, job, log)
		if err != nil || len(result.Changed) != 1 || strings.Contains(strings.Join(append(log.lines, log.warnings...), "\n"), "secret") {
			t.Errorf("Run() = %+v, %v, log %q %q", result, err, log.lines, log.warnings)
		}
	}
	if content, err := os.ReadFile(file); err != nil || string(content) != "password=new-secret\n" {
		t.Errorf("the file has %q, %v", content, err)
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
