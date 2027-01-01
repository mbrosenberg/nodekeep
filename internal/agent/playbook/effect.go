package playbook

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Effect says what happens to the work of a task if a later one fails.
type Effect int

const (
	// Nothing has to go back.
	Nothing Effect = iota
	// GoesBack tells that Nodekeep takes it back.
	GoesBack
	// Stays tells that nothing can take it back.
	Stays
)

// lookers are the modules of Ansible that change nothing on the node.
var lookers = []string{
	"add_host", "assert", "async_status", "debug", "fail", "find", "gather_facts", "getent", "group_by", "meta", "mount_facts", "package_facts", "pause", "ping",
	"service_facts", "set_fact", "set_stats", "setup", "slurp", "stat", "validate_argument_spec", "wait_for", "wait_for_connection",
}

// builtin returns the short name of a module of Ansible itself.
func builtin(module string) string {
	return strings.TrimPrefix(strings.TrimPrefix(module, "ansible.builtin."), "ansible.legacy.")
}

// effectOf returns what happens to the work of a module. known tells that arguments are all that it
// gets.
func effectOf(module string, arguments map[string]string, known bool) Effect {
	switch name := builtin(module); {
	case module == Collection+".app":
		// After a restart, there is nothing to take back.
		if state := arguments["state"]; known && (state == "" || state == "started" || state == "stopped") {
			return GoesBack
		}
		return Nothing
	case strings.HasPrefix(module, Collection+".") || slices.Contains(lookers, name):
		return Nothing
	case name == "uri":
		method := strings.ToUpper(arguments["method"])
		if _, file := arguments["dest"]; known && !file && (method == "" || method == "GET" || method == "HEAD" || method == "OPTIONS") {
			return Nothing
		}
	}
	return Stays
}

// waits are the options that bound how long a module waits, with their defaults.
var waits = map[string]struct {
	option   string
	standard int
}{
	"uri": {"timeout", 30}, "wait_for": {"timeout", 300}, "wait_for_connection": {"timeout", 600}, "pause": {"seconds", 0},
}

// waitOf returns how long a task waits at most, or zero if the text does not say it.
func (p *Playbook) waitOf(task map[string]yaml.Node, module string, arguments map[string]string, known bool) time.Duration {
	limit, waits := waits[builtin(module)]
	if !waits || !known {
		return 0
	}
	for key := range task {
		// Nobody knows how often a loop goes round.
		if key == "loop" || key == "async" || strings.HasPrefix(key, "with_") {
			return 0
		}
	}
	number := func(value string, standard int) int {
		if value == "" {
			return standard
		}
		return p.number(value)
	}
	once, minutes := number(arguments[limit.option], limit.standard), number(arguments["minutes"], 0)
	if builtin(module) == "pause" && minutes != 0 {
		once = minutes * 60
	}
	_, until := task["until"]
	again, delay := 0, number(task["delay"].Value, 5)
	if retries := task["retries"].Value; until || retries != "" {
		again = number(retries, 3)
	}
	if once <= 0 || minutes < 0 || again < 0 || delay < 0 {
		return 0
	}
	if wait := time.Duration(once*(again+1)+delay*again) * time.Second; wait <= Timeout {
		return wait
	}
	return 0
}

// argumentsOf returns the simple options of a module, and the kind of those that are lists or have
// options themselves. It fails if they are not all there. more are those that a task has besides.
func argumentsOf(options, more yaml.Node) (map[string]string, bool) {
	if more.Kind != 0 || options.Kind != yaml.MappingNode && options.ShortTag() != "!!null" {
		return nil, false
	}
	arguments := map[string]string{}
	for i := 0; i+1 < len(options.Content); i += 2 {
		name, value := options.Content[i].Value, written(options.Content[i+1])
		if name == "<<" {
			return nil, false
		}
		if arguments[name] = value.Value; value.Kind != yaml.ScalarNode {
			arguments[name] = value.ShortTag()
		}
	}
	return arguments, true
}

var onlyVariable = regexp.MustCompile(`^\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*(?:\|\s*int\s*)?\}\}$`)

// number returns a number up to the longest time that a playbook can take, also if it is the
// value of a variable. For anything else, it returns -1.
func (p *Playbook) number(value string) int {
	if name := onlyVariable.FindStringSubmatch(value); name != nil {
		i := slices.IndexFunc(p.Variables, func(v Variable) bool { return v.Name == name[1] })
		if i < 0 {
			return -1
		}
		value = p.Variables[i].Value
	}
	if number, err := strconv.Atoi(value); err == nil && number >= 0 && number <= int(Timeout.Seconds()) {
		return number
	}
	return -1
}
