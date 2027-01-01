// Package playbook reads playbooks of the user, and runs them on this node with Ansible.
package playbook

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// MaxSize is how long a playbook can be.
	MaxSize = 64 << 10
	// maxNodes bounds the values of a playbook with all of its aliases written out. A short text
	// can otherwise stand for more than the memory holds.
	maxNodes = 50_000
	// maxTitle bounds the names that a playbook gives itself and its tasks.
	maxTitle = 200
)

// Collection is the name of the modules that Nodekeep brings.
const Collection = "nodekeep.core"

// Playbook is what Nodekeep knows about the text of a playbook.
type Playbook struct {
	// Description is the name of the first play.
	Description string
	Tasks       []Task
	Variables   []Variable
	// Secrets are those that the text names, such as "apps/shop/TOKEN", by name.
	Secrets []string
	// ComputesSecrets tells that it works out the name of another one while it runs.
	ComputesSecrets bool
	// Warnings are what the user should look at.
	Warnings []string
}

// Task is one step.
type Task struct {
	Title, Module string
	// App is the app that a module of Nodekeep changes, if the text names one.
	App string
	// Effect is what happens to its work if a later task fails.
	Effect Effect
	// Wait is how long it waits at most for something. It is zero if the text does not say it.
	Wait time.Duration
	// Line is where the task begins.
	Line int
}

// Kind says with which field somebody gives a variable its value.
type Kind int

const (
	// Line is a line of text.
	Line Kind = iota
	// App is the name of an app.
	App
	// Apps are names of apps with a space in between.
	Apps
	// Lines is a text with several lines.
	Lines
	// Switch is true or false.
	Switch
)

// Variable is one that a play defines.
type Variable struct {
	Name, Value string
	Kind        Kind
	// Hint says what to enter, Required that it does not work without a value, and OnlyApps that it takes
	// nothing but names of apps. Only a template knows that.
	Hint               string
	Required, OnlyApps bool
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
	validModule   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)
	secretName    = regexp.MustCompile(`(?i)(password|passwd|secret|token|api_?key|private_?key)`)
	// program is a lookup that runs a program, also during a check.
	program = regexp.MustCompile(`(?:^with_|\b(?:lookup|query|q)\s*\(\s*['"])(?:ansible\.(?:builtin|legacy)\.)?(pipe|lines)\b`)
	// otherFile are modules that read another file, which nobody has seen and agreed to.
	otherFile = regexp.MustCompile(`^(ansible\.(builtin|legacy)\.)?(include|import)_(playbook|role|tasks|vars)$|^(ansible\.(builtin|legacy)\.)?include$`)
)

// Read understands a playbook, and says what is wrong with it.
func Read(content string) (Playbook, error) {
	var playbook Playbook
	if len(content) > MaxSize {
		return playbook, fault.New("A playbook may have 64 KB at most.")
	}
	noList := func(err error) error {
		return fault.New("A playbook is a list of plays. " + strings.TrimPrefix(err.Error(), "yaml: "))
	}
	// The document itself has its aliases as they are written, so reading it takes little.
	var document yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(content))
	if err := decoder.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			return playbook, fault.New("The playbook is empty.")
		}
		return playbook, noList(err)
	}
	if line := hiddenLine(content); line > 0 {
		return playbook, fault.Newf("Line %d has a character that begins a new line for Ansible, but does not look like it. Remove it.", line)
	}
	if err := checkAliases(&document); err != nil {
		return playbook, err
	}
	if err := checkNames(&document); err != nil {
		return playbook, err
	}
	if decoder.Decode(new(yaml.Node)) == nil {
		return playbook, fault.New("A playbook is a single document.")
	}
	var plays []map[string]yaml.Node
	if err := document.Decode(&plays); err != nil {
		return playbook, noList(err)
	}
	writeOut(plays)
	if len(plays) > 0 {
		playbook.Description = titleOf(plays[0]["name"])
	}
	if line := turnedLine(content); line > 0 {
		playbook.Warnings = append(playbook.Warnings, fmt.Sprintf("Line %d has invisible characters that turn the direction of the text. It can do something else than it seems to.", line))
	}
	playbook.findSecrets(&document)
	if lookup := programIn(&document); lookup != "" {
		return playbook, fault.Newf("The lookup %s is not possible, because it would run a program during a check. Use a task with ansible.builtin.command.", lookup)
	}
	for _, play := range plays {
		if err := playbook.readPlay(play); err != nil {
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

// Is reports whether a text is a list of plays, also if it cannot run here.
func Is(content string) bool {
	var document yaml.Node
	if len(content) > MaxSize || yaml.Unmarshal([]byte(content), &document) != nil || len(document.Content) != 1 || document.Content[0].Kind != yaml.SequenceNode {
		return false
	}
	for _, item := range document.Content[0].Content {
		if item.Kind != yaml.MappingNode {
			return false
		}
		for i := 0; i < len(item.Content); i += 2 {
			if key := item.Content[i].Value; key == "hosts" || strings.HasSuffix(key, "import_playbook") {
				return true
			}
		}
	}
	return false
}

// titleOf returns a name that the text gives something.
func titleOf(node yaml.Node) string { return text.Truncate(text.Whole(node.Value), maxTitle) }

// turnedLine returns the first line with characters that let a text look different from what it
// is, or zero.
func turnedLine(content string) int {
	i := strings.IndexFunc(content, func(r rune) bool { return unicode.Is(unicode.Bidi_Control, r) })
	if i < 0 {
		return 0
	}
	return strings.Count(content[:i], "\n") + 1
}

// hiddenLine returns the first line in which another one begins that an editor or a comparison of
// two texts does not show, or zero.
func hiddenLine(content string) int {
	for i, char := range content {
		if strings.ContainsRune("\u0085\u2028\u2029", char) || char == '\r' && !strings.HasPrefix(content[i+1:], "\n") {
			return strings.Count(content[:i], "\n") + 1
		}
	}
	return 0
}

// checkNames refuses names of values that Ansible can read as another one than is written there. It
// takes an alias or a tag for the sign that puts a whole other task in this place.
func checkNames(node *yaml.Node) error {
	for i, part := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 && (part.Kind != yaml.ScalarNode || part.Style&yaml.TaggedStyle != 0) {
			return fault.Newf("Line %d has a name that is not written out. Write it without an alias, a tag, or a list.", part.Line)
		}
		if err := checkNames(part); err != nil {
			return err
		}
	}
	return nil
}

// writeOut puts what aliases stand for in their place.
func writeOut(items []map[string]yaml.Node) {
	for _, item := range items {
		for name, value := range item {
			item[name] = *written(&value)
		}
	}
}

// written returns what an alias stands for, or the value itself.
func written(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

// checkAliases refuses a document that has too much in it once each alias is written out, or an
// alias that contains itself.
func checkAliases(document *yaml.Node) error {
	sizes := map[*yaml.Node]int{}
	var size func(node *yaml.Node) int
	size = func(node *yaml.Node) int {
		if node.Kind == yaml.AliasNode {
			node = node.Alias
		}
		if known, ok := sizes[node]; ok {
			return known
		}
		sizes[node] = maxNodes + 1 // It counts as this for what is inside of it.
		sum := 1
		for _, part := range node.Content {
			if sum += size(part); sum > maxNodes {
				return maxNodes + 1
			}
		}
		sizes[node] = sum
		return sum
	}
	if size(document) > maxNodes {
		return fault.New("The playbook repeats too much with aliases.")
	}
	return nil
}

func (p *Playbook) readPlay(play map[string]yaml.Node) error {
	hosts := play["hosts"].Value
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
		key, value := vars.Content[i].Value, written(vars.Content[i+1])
		if value.Kind != yaml.ScalarNode {
			continue
		}
		if secretName.MatchString(key) && value.Value != "" && !strings.Contains(value.Value, "{{") {
			p.Warnings = append(p.Warnings, "Everyone who may read the playbook sees "+key+". Keep it in Secrets, and read it from there.")
		}
		if !slices.ContainsFunc(p.Variables, func(v Variable) bool { return v.Name == key }) {
			p.Variables = append(p.Variables, Variable{Name: key, Value: value.Value, Kind: kindOf(key, value), typed: isTyped(value)})
		}
	}
	_, defaults := play["module_defaults"]
	for _, section := range []string{"pre_tasks", "tasks", "post_tasks", "handlers"} {
		if tasks, ok := play[section]; ok {
			if err := p.readTasks(&tasks, defaults); err != nil {
				return err
			}
		}
	}
	return nil
}

// readTasks reads a list of tasks. defaults tells that something around them has options for their
// modules.
func (p *Playbook) readTasks(list *yaml.Node, defaults bool) error {
	if list.Kind == yaml.ScalarNode && list.Tag == "!!null" {
		return nil
	}
	var tasks []map[string]yaml.Node
	if err := list.Decode(&tasks); err != nil {
		return fault.Newf("Line %d has no list of tasks.", list.Line)
	}
	writeOut(tasks)
	for i, task := range tasks {
		line := list.Line
		if i < len(list.Content) {
			line = list.Content[i].Line
		}
		if err := p.readTask(line, task, defaults); err != nil {
			return err
		}
	}
	return nil
}

// checkMode refuses to change something during a check.
func checkMode(item map[string]yaml.Node) error {
	mode, ok := item["check_mode"]
	if value := false; !ok || mode.Decode(&value) == nil && value {
		return nil
	}
	return fault.Newf("Line %d would change something during a check. Remove check_mode.", mode.Line)
}

func (p *Playbook) readTask(line int, task map[string]yaml.Node, defaults bool) error {
	if _, ok := task["module_defaults"]; ok {
		defaults = true
	}
	if err := checkMode(task); err != nil {
		return err
	}
	if _, ok := task["block"]; ok {
		for _, section := range []string{"block", "rescue", "always"} {
			if tasks, ok := task[section]; ok {
				if err := p.readTasks(&tasks, defaults); err != nil {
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
	if !validModule.MatchString(module) {
		return fault.Newf("%q in line %d is not the name of a module.", module, line)
	}
	if otherFile.MatchString(module) {
		return fault.Newf("%s in line %d is not possible, because a playbook here is one file.", module, line)
	}
	result := Task{Title: titleOf(task["name"]), Module: module, Line: line}
	arguments, known := argumentsOf(task[module], task["args"])
	known = known && !defaults
	result.Effect, result.Wait = effectOf(module, arguments, known), p.waitOf(task, module, arguments, known)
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

// kindOf guesses from the name and the value of a variable what it takes.
func kindOf(name string, value *yaml.Node) Kind {
	switch _, isTruth := truth[strings.ToLower(value.Value)]; {
	case name == "app" || strings.HasSuffix(name, "_app"):
		return App
	case name == "apps" || strings.HasSuffix(name, "_apps"):
		return Apps
	case isTruth && isTyped(value):
		return Switch
	case strings.Contains(strings.TrimRight(value.Value, "\n"), "\n"):
		return Lines
	}
	return Line
}

// Title returns the name of the field for a variable, such as "Older than days".
func (v Variable) Title() string {
	words := strings.TrimSpace(strings.ReplaceAll(v.Name, "_", " "))
	if words == "" {
		return v.Name
	}
	return text.Capitalize(words)
}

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
