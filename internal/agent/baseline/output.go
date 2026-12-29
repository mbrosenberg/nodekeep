package baseline

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// The output of the default callback of Ansible. The baseline names its tasks
// after the control they belong to, for example:
//
//	TASK [docker_host : docker-log-rotation | Configure the Docker daemon] ****
//	changed: [localhost]
//
// Lines of a diff start with a sign or a space, and cannot be confused with these.
var (
	header     = regexp.MustCompile(`^(PLAY|TASK|RUNNING HANDLER) .*\*$`)
	taskLine   = regexp.MustCompile(`^(TASK|RUNNING HANDLER) \[(?:[^\]|]* : )?(.*)\][ *]*$`)
	taskName   = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*) \| (.+)$`)
	resultLine = regexp.MustCompile(`^(ok|changed|skipping|failed|fatal): \[[^\]]+\]`)
	// messageField finds the reason in a result, which is a JSON object on one or
	// several lines. Long lines are cut, so the object may be incomplete.
	messageField = regexp.MustCompile(`"msg": ("(?:[^"\\]|\\.)*")`)
	errorLine    = regexp.MustCompile(`^(?:\[ERROR\]: |ERROR! )(.+)$`)
)

// ignoredLine follows a failure that does not end the playbook.
const ignoredLine = "...ignoring"

// task is what a task of the playbook has reported.
type task struct {
	control, title              string
	ok, changed, failed, waived bool
	reason                      string
}

// report collects the results of a playbook from its output.
type report struct {
	tasks []*task
	// problem is the last error that Ansible has printed.
	problem string
}

func (r *report) current() *task {
	if len(r.tasks) == 0 {
		return &task{}
	}
	return r.tasks[len(r.tasks)-1]
}

// add reads one line, and returns the level at which it is logged.
func (r *report) add(line string) (level string) {
	if match := taskLine.FindStringSubmatch(line); match != nil {
		next := &task{title: match[2]}
		if name := taskName.FindStringSubmatch(match[2]); name != nil {
			next.control, next.title = name[1], name[2]
		}
		r.tasks = append(r.tasks, next)
		return runs.LevelInfo
	}
	if strings.HasPrefix(line, "PLAY RECAP") {
		// The lines that follow belong to no task.
		r.tasks = append(r.tasks, &task{})
		return runs.LevelInfo
	}
	current := r.current()
	if match := errorLine.FindStringSubmatch(line); match != nil {
		r.problem = match[1]
		return runs.LevelWarn
	}
	match := resultLine.FindStringSubmatch(line)
	switch {
	case match == nil && line == ignoredLine:
		current.waived = true
	case match == nil && strings.HasPrefix(line, "[WARNING]"):
		return runs.LevelWarn
	case match == nil:
		if current.failed && current.reason == "" {
			current.reason = message(line)
		}
	case match[1] == "ok":
		current.ok = true
	case match[1] == "changed":
		current.changed = true
	case match[1] == "failed" || match[1] == "fatal":
		// A loop reports every item, and the first failure explains it best.
		if current.failed = true; current.reason == "" {
			current.reason = message(line)
		}
		return runs.LevelWarn
	}
	return runs.LevelInfo
}

func message(line string) string {
	match := messageField.FindStringSubmatch(line)
	if match == nil {
		return ""
	}
	var text string
	if json.Unmarshal([]byte(match[1]), &text) != nil {
		return ""
	}
	return strings.TrimSpace(text)
}

// explain describes a failed task.
func (t *task) explain() string {
	if t.reason == "" {
		return t.title
	}
	return t.title + ": " + t.reason
}

// failure returns why the playbook ended early, or an empty string.
func (r *report) failure() string {
	for _, task := range slices.Backward(r.tasks) {
		if task.failed && !task.waived {
			return task.explain()
		}
	}
	return r.problem
}

// evaluate sets the state of each control. A task that reports a change has found
// a difference. If applied is true, it has corrected it as well. ended tells
// whether the playbook ran to its end. If it did not, a service may lack the restart
// that a change needs: handlers belong to no control, so any of them may have failed.
func (r *report) evaluate(controls []Control, applied, ended bool) {
	for i := range controls {
		control := &controls[i]
		var failed, changed []*task
		seen, passed := false, false
		for _, task := range r.tasks {
			if task.control != control.ID {
				continue
			}
			seen = true
			switch {
			case task.failed:
				failed = append(failed, task)
			case task.changed:
				changed = append(changed, task)
			case task.ok:
				passed = true
			}
		}
		switch {
		case len(failed) > 0:
			control.State, control.Summary = Failed, failed[0].explain()
		case len(changed) > 0 && !applied:
			control.State, control.Summary = Drifted, "Differs from the playbook: "+changed[0].title
			if more := len(changed) - 1; more > 0 {
				control.Summary += ", and " + runs.Count(more, "other task", "other tasks")
			}
		case len(changed) > 0 && !ended:
			control.State, control.Summary = Unknown, "Changed by the last apply, which did not finish, so the change may not be in effect"
		case len(changed) > 0:
			control.State, control.Summary = Pass, "Corrected by the last apply"
		case passed:
			control.State, control.Summary = Pass, "Matches the playbook"
		case !ended:
			control.State, control.Summary = Unknown, "The playbook ended before this control"
		case seen:
			control.State, control.Summary = Unknown, "Skipped on this host"
		default:
			control.State, control.Summary = Unknown, "No task of the playbook belongs to this control"
		}
		control.Summary = runs.Sentence(control.Summary)
	}
}
