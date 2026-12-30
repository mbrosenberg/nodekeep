// Package playbook reads playbooks of the user, and runs them on this node with Ansible.
package playbook

import (
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

const maxSize = 64 << 10

// Collection is the name of the modules that Nodekeep brings.
const Collection = "nodekeep.core"

// Playbook is what Nodekeep knows about the text of a playbook.
type Playbook struct {
	// Description is the name of the first play.
	Description string
	Tasks       []Task
	Variables   []Variable
	// Warnings are what the user should look at.
	Warnings []string
}

// Task is one step.
type Task struct {
	Title, Module string
	// App is the app that a module of Nodekeep changes, if the text names one.
	App string
}

// Variable is one that a play defines.
type Variable struct {
	Name, Value string
	// typed tells that the value is a number, or true or false, and no text.
	typed bool
}

// keywords are what a task has besides its module.
var keywords = []string{
	"any_errors_fatal", "args", "async", "become", "become_exe", "become_flags", "become_method", "become_user", "changed_when", "check_mode",
	"collections", "connection", "debugger", "delay", "delegate_facts", "delegate_to", "diff", "environment", "failed_when", "ignore_errors",
	"ignore_unreachable", "listen", "loop", "loop_control", "module_defaults", "name", "no_log", "notify", "poll", "port", "register", "remote_user",
	"retries", "run_once", "tags", "throttle", "timeout", "until", "vars", "when",
}

var (
	validVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	secretName    = regexp.MustCompile(`(?i)(password|passwd|secret|token|api_?key|private_?key)`)
	// program is a lookup that runs a program, also during a check.
	program = regexp.MustCompile(`(?:^with_|\b(?:lookup|query|q)\s*\(\s*['"])(?:ansible\.(?:builtin|legacy)\.)?(pipe|lines)\b`)
	// otherFile are modules that read another file, which nobody has seen and agreed to.
	otherFile = regexp.MustCompile(`^(ansible\.(builtin|legacy)\.)?(include|import)_(playbook|role|tasks|vars)$|^(ansible\.(builtin|legacy)\.)?include$`)
)

// Read understands a playbook, and says what is wrong with it.
func Read(content string) (Playbook, error) {
	var playbook Playbook
	if len(content) > maxSize {
		return playbook, fault.New("A playbook may have 64 KB at most.")
	}
	var plays []map[string]yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(content))
	if err := decoder.Decode(&plays); err != nil {
		if errors.Is(err, io.EOF) {
			return playbook, fault.New("The playbook is empty.")
		}
		return playbook, fault.New("A playbook is a list of plays. " + strings.TrimPrefix(err.Error(), "yaml: "))
	}
	if decoder.Decode(new(yaml.Node)) == nil {
		return playbook, fault.New("A playbook is a single document.")
	}
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		return playbook, err
	}
	if lookup := programIn(&document); lookup != "" {
		return playbook, fault.Newf("The lookup %s is not possible, because it would run a program during a check. Use a task with ansible.builtin.command.", lookup)
	}
	for i, play := range plays {
		if err := playbook.readPlay(i, play); err != nil {
			return playbook, err
		}
	}
	if len(playbook.Tasks) == 0 {
		return playbook, fault.New("The playbook has no tasks.")
	}
	return playbook, nil
}

// programIn returns the name of a lookup that runs a program, or nothing. It looks at the
// values and not at the text, in which the same value can be written in several ways.
func programIn(node *yaml.Node) string {
	if found := program.FindStringSubmatch(node.Value); node.Kind == yaml.ScalarNode && found != nil {
		return found[1]
	}
	for _, part := range node.Content {
		if lookup := programIn(part); lookup != "" {
			return lookup
		}
	}
	return ""
}

func (p *Playbook) readPlay(index int, play map[string]yaml.Node) error {
	name, hosts := play["name"].Value, play["hosts"].Value
	if index == 0 {
		p.Description = name
	}
	for _, key := range []string{"import_playbook", "ansible.builtin.import_playbook", "roles", "vars_files"} {
		if _, ok := play[key]; ok {
			return fault.Newf("%s is not possible, because a playbook here is one file.", key)
		}
	}
	if _, ok := play["vars_prompt"]; ok {
		return fault.New("vars_prompt is not possible, because nobody can answer.")
	}
	if err := checkMode(play); err != nil {
		return err
	}
	if hosts != "localhost" && hosts != "all" {
		return fault.New("Write hosts: localhost, because a playbook here is for this node.")
	}
	vars := play["vars"]
	if vars.Kind != 0 && vars.Kind != yaml.MappingNode {
		return fault.New("vars has names and values.")
	}
	for i := 0; i+1 < len(vars.Content); i += 2 {
		key, value := vars.Content[i].Value, vars.Content[i+1]
		if value.Kind != yaml.ScalarNode {
			continue
		}
		if secretName.MatchString(key) && value.Value != "" && !strings.Contains(value.Value, "{{") {
			p.Warnings = append(p.Warnings, "Everyone who may read the playbook sees "+key+". Keep it in Secrets, and read it from there.")
		}
		if !slices.ContainsFunc(p.Variables, func(v Variable) bool { return v.Name == key }) {
			p.Variables = append(p.Variables, Variable{key, value.Value, isTyped(value)})
		}
	}
	for _, section := range []string{"pre_tasks", "tasks", "post_tasks", "handlers"} {
		if tasks, ok := play[section]; ok {
			if err := p.readTasks(&tasks); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Playbook) readTasks(list *yaml.Node) error {
	if list.Kind == yaml.ScalarNode && list.Tag == "!!null" {
		return nil
	}
	var tasks []map[string]yaml.Node
	if err := list.Decode(&tasks); err != nil {
		return fault.Newf("Line %d has no list of tasks.", list.Line)
	}
	for i, task := range tasks {
		line := list.Line
		if i < len(list.Content) {
			line = list.Content[i].Line
		}
		if err := p.readTask(line, task); err != nil {
			return err
		}
	}
	return nil
}

// checkMode refuses to change something during a check, which needs no passkey.
func checkMode(item map[string]yaml.Node) error {
	mode, ok := item["check_mode"]
	if value := false; !ok || mode.Decode(&value) == nil && value {
		return nil
	}
	return fault.Newf("Line %d would change something during a check. Remove check_mode.", mode.Line)
}

func (p *Playbook) readTask(line int, task map[string]yaml.Node) error {
	if err := checkMode(task); err != nil {
		return err
	}
	if _, ok := task["block"]; ok {
		for _, section := range []string{"block", "rescue", "always"} {
			if tasks, ok := task[section]; ok {
				if err := p.readTasks(&tasks); err != nil {
					return err
				}
			}
		}
		return nil
	}
	var modules []string
	for key := range task {
		if !slices.Contains(keywords, key) && !strings.HasPrefix(key, "with_") {
			modules = append(modules, key)
		}
	}
	slices.Sort(modules)
	if len(modules) != 1 {
		return fault.Newf("The task in line %d needs exactly one module, but it has %d: %s.", line, len(modules), strings.Join(modules, ", "))
	}
	module := modules[0]
	if module == "action" || module == "local_action" {
		return fault.Newf("The task in line %d should name its module directly.", line)
	}
	if otherFile.MatchString(module) {
		return fault.Newf("%s in line %d is not possible, because a playbook here is one file.", module, line)
	}
	result := Task{Title: task["name"].Value, Module: module}
	if result.Title == "" {
		result.Title = module
	}
	if strings.HasPrefix(module, Collection+".") {
		var arguments struct{ Name, App string }
		node := task[module]
		if node.Kind == yaml.MappingNode && node.Decode(&arguments) == nil {
			if result.App = arguments.Name + arguments.App; strings.Contains(result.App, "{{") {
				result.App = ""
			}
		}
	}
	p.Tasks = append(p.Tasks, result)
	return nil
}

// truth has the words that Ansible reads as true or false.
var truth = map[string]bool{"true": true, "yes": true, "on": true, "false": false, "no": false, "off": false}

func isTyped(value *yaml.Node) bool {
	_, isTruth := truth[strings.ToLower(value.Value)]
	tag := value.ShortTag()
	return tag == "!!int" || tag == "!!float" || isTruth && value.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0
}

// Values returns other values for variables as Ansible needs them. A condition fails with the
// text "false" if the playbook itself has true or false there. A text stays one if it would
// not be the same as a number, such as the version 2.10.
func (p Playbook) Values(texts map[string]string) map[string]any {
	values := make(map[string]any, len(texts))
	for name, text := range texts {
		values[name] = text
		if !slices.ContainsFunc(p.Variables, func(v Variable) bool { return v.Name == name && v.typed }) {
			continue
		}
		if value, ok := truth[strings.ToLower(text)]; ok {
			values[name] = value
		} else if number, err := strconv.ParseInt(text, 10, 64); err == nil && strconv.FormatInt(number, 10) == text {
			values[name] = number
		} else if number, err := strconv.ParseFloat(text, 64); err == nil && strconv.FormatFloat(number, 'f', -1, 64) == text {
			values[name] = number
		}
	}
	return values
}

// CheckVariables refuses values that Ansible would not take as they are. Whoever may only
// look must not run a program with them.
func CheckVariables(values map[string]string) error {
	for name, value := range values {
		if !validVariable.MatchString(name) || strings.HasPrefix(name, "ansible_") {
			return fault.Newf("%q is not the name of a variable.", name)
		}
		if strings.Contains(value, "{{") || strings.Contains(value, "{%") || strings.Contains(value, "{#") {
			return fault.Newf("The value of %s must not be a template.", name)
		}
		if len(value) > 4<<10 {
			return fault.Newf("The value of %s is too long.", name)
		}
	}
	return nil
}
