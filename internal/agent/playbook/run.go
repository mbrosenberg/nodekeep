package playbook

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
)

//go:embed ansible_collections
var collection embed.FS

// Timeout bounds how long a playbook may take.
const Timeout = 6 * time.Hour

// Program is what runs playbooks, and Package has it in Debian.
const (
	Program = "ansible-playbook"
	Package = "ansible-core"
)

// Job is a playbook to run.
type Job struct {
	// Dir takes the files for this run alone. It is in memory, and gone afterwards.
	Dir string
	// TempDir takes the files of modules. It is not in memory, because modules download
	// files there.
	TempDir string
	// Content is a playbook that Read has understood.
	Content   string
	Variables map[string]string
	// Check finds out what would change, and changes nothing.
	Check bool
	// Socket is that of the agent, and Run the ID of the run, which the modules of Nodekeep
	// belong to.
	Socket, Run string
	// Begin hears of each task that begins, by its index in the playbook, in the order of them. It may
	// be nil.
	Begin func(task int)
}

// Log takes what happens.
type Log interface {
	Log(line string)
	LogAll(lines []string)
	Warn(line string)
}

// event is a line that the callback of the collection writes.
type event struct {
	Event  string   `json:"event"`
	Line   int      `json:"line"`
	Title  string   `json:"title"`
	Text   string   `json:"text"`
	Lines  []string `json:"lines"`
	Status string   `json:"status"`
	// Says is the title of a message that the task has sent, or the only line that it prints.
	Says string `json:"says"`
}

// Result is what has come out of a playbook.
type Result struct {
	// Changed are the titles of the tasks that have changed something, or that would do so.
	Changed []string
	// Says is what the playbook itself says about it: what its last task prints, or else the title of its
	// last message. It is empty if it says nothing.
	Says string
}

// temporaryName is how the folder for the files of modules begins. One playbook runs at a time.
const temporaryName = "nodekeep-playbook-"

// Run performs a playbook.
func Run(ctx context.Context, runner command.Runner, job Job, log Log) (result Result, err error) {
	// Ansible leaves a module with all of its values behind if somebody cancels the run, and
	// everything stays if the agent is killed.
	old, _ := filepath.Glob(filepath.Join(job.TempDir, temporaryName+"*"))
	for _, dir := range old {
		if err := os.RemoveAll(dir); err != nil {
			return result, err
		}
	}
	temporary, err := os.MkdirTemp(job.TempDir, temporaryName)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(job.Dir), os.RemoveAll(temporary)) }()
	// A task can become another user, who makes files there too, but does not see those of others.
	if err := os.Chmod(temporary, 0o733|os.ModeSticky); err != nil {
		return result, err
	}
	if err := errors.Join(os.RemoveAll(job.Dir), os.MkdirAll(job.Dir, 0o700), os.CopyFS(filepath.Join(job.Dir, "collections"), collection)); err != nil {
		return result, err
	}
	understood, err := Read(job.Content)
	if err != nil {
		return result, err
	}
	variables, err := json.Marshal(understood.Values(job.Variables))
	if err != nil {
		return result, err
	}
	// An empty file keeps the settings of the node out.
	settings, book, values := filepath.Join(job.Dir, "ansible.cfg"), filepath.Join(job.Dir, "playbook.yml"), filepath.Join(job.Dir, "variables.json")
	if err := errors.Join(os.WriteFile(settings, nil, 0o600), os.WriteFile(book, []byte(job.Content), 0o600), os.WriteFile(values, variables, 0o600)); err != nil {
		return result, err
	}
	args := []string{Program, "--inventory", "localhost,", "--connection", "local", "--diff"}
	if len(job.Variables) > 0 {
		args = append(args, "--extra-vars", "@"+values)
	}
	if job.Check {
		args = append(args, "--check")
	}
	verb := "changed"
	if job.Check {
		verb = "would change"
	}
	// problem is why Ansible does not begin, for example with a module that it does not know.
	seen, failure, problem, at := map[string]bool{}, "", "", -1
	message, printed := "", ""
	err = runner.Stream(ctx, command.Command{
		Args: append(args, "--", book), Dir: job.Dir, Timeout: Timeout, MaxLine: 256 << 10,
		Env: []string{
			"ANSIBLE_CONFIG=" + settings, "ANSIBLE_HOME=" + filepath.Join(job.Dir, "home"), "ANSIBLE_COLLECTIONS_PATH=" + filepath.Join(job.Dir, "collections"),
			"ANSIBLE_REMOTE_TMP=" + temporary, "ANSIBLE_SYSTEM_TMPDIRS=" + temporary,
			"ANSIBLE_STDOUT_CALLBACK=" + Collection + ".lines", "ANSIBLE_LOCALHOST_WARNING=False", "ANSIBLE_NOCOLOR=True", "ANSIBLE_RETRY_FILES_ENABLED=False",
			// Otherwise, each module writes its arguments into the log of the system, with secrets.
			"ANSIBLE_NO_TARGET_SYSLOG=True",
			"ANSIBLE_PYTHON_INTERPRETER=auto_silent", "PYTHONDONTWRITEBYTECODE=1", "PYTHONUNBUFFERED=1",
			agentclient.SocketVariable + "=" + job.Socket, agentclient.RunVariable + "=" + job.Run,
		},
	}, func(line string) {
		var e event
		if json.Unmarshal([]byte(line), &e) != nil || e.Event == "" {
			log.Log(line)
			if text, ok := strings.CutPrefix(line, "[ERROR]: "); ok {
				problem = text
			}
			return
		}
		switch e.Event {
		case "task":
			log.Log(e.Title)
			if next := understood.taskAt(e.Line); next > at && job.Begin != nil {
				at = next
				job.Begin(at)
			}
		case "result":
			lines := e.Lines
			if e.Status == "changed" {
				lines = append(lines, verb)
			}
			for i, text := range lines {
				lines[i] = "  " + text
			}
			log.LogAll(lines)
			switch {
			case e.Status == "skipped":
			case e.Status == "changed" && e.Says != "": // Only a message counts as a change.
				message, printed = e.Says, ""
			default: // Only the last task has the last word. What others print is for the log.
				printed = e.Says
			}
			switch e.Status {
			case "changed":
				if !seen[e.Title] {
					seen[e.Title] = true
					result.Changed = append(result.Changed, e.Title)
				}
			case "failed":
				failure = e.Title + ": " + e.Text
				log.Warn("  " + e.Text)
			case "ignored":
				log.Warn("  " + e.Text)
			}
		}
	})
	if reason := cmp.Or(failure, problem); err != nil && reason != "" && command.ExitCode(err) >= 0 {
		err = errors.New(reason)
	}
	result.Says = cmp.Or(printed, message)
	return result, err
}

// taskAt returns the index of the task in a line, or -1. Ansible writes the variables in a name out,
// so only the line tells which one it is.
func (p Playbook) taskAt(line int) int {
	return slices.IndexFunc(p.Tasks, func(task Task) bool { return line > 0 && task.Line == line })
}
