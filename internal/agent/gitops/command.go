package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// maxOutputBytes bounds the output of a command that is kept in memory.
	maxOutputBytes = 1 << 20
	// maxOutputLine is where long lines of streamed output are cut.
	maxOutputLine = 4 << 10
	// killDelay is how long a canceled command may take to end by itself.
	killDelay = 10 * time.Second
)

// passedVariables are the variables of the agent that commands may see. All
// others are left out, so that nothing on the outside changes what a stack
// resolves to. Git reads http_proxy in lower case only.
var passedVariables = append([]string{"PATH", "HOME", "DOCKER_CONFIG", "SSL_CERT_FILE"}, proxyVariables...)

// proxyVariables configure proxies. Compose adds them to every container if the
// config.json of the Docker CLI contains proxies.
var proxyVariables = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "FTP_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "no_proxy", "ftp_proxy", "all_proxy",
}

// passedVariable returns a variable that commands see. Compose prefers these to
// the ones in .env files.
func passedVariable(name string) (string, bool) {
	if name == "LC_ALL" {
		return "C", true
	}
	if !slices.Contains(passedVariables, name) {
		return "", false
	}
	return os.LookupEnv(name)
}

// environment returns the environment of a command.
func environment(extra ...string) []string {
	env := []string{"LC_ALL=C"}
	for _, name := range passedVariables {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return append(env, extra...)
}

// urlCredentials matches the credentials in a URL. They end at the last @ before
// the path, because a password may contain one.
var urlCredentials = regexp.MustCompile(`(://)[^/\s]+@`)

// withoutCredentials removes credentials from all URLs in text.
func withoutCredentials(text string) string { return urlCredentials.ReplaceAllString(text, "$1") }

// command describes a program to run. Arguments are passed as they are; no shell
// is involved.
type command struct {
	dir     string
	env     []string
	timeout time.Duration
	argv    []string
}

// prepare returns a process that is ended, with its children, when ctx is done.
func (c command) prepare(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.argv[0], c.argv[1:]...)
	cmd.Dir, cmd.Env = c.dir, c.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = killDelay
	return cmd
}

// run runs a process of prepare. If ctx is done, no child survives: the caller
// may start the next command, which must not meet a leftover of this one.
func run(ctx context.Context, cmd *exec.Cmd) error {
	err := cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		// WaitDelay kills the process itself only, and children can ignore SIGTERM.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return err
}

// failure describes why a command failed, in words fit for users.
func (c command) failure(ctx context.Context, err error, output string) error {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("%s did not finish within %s", c.argv[0], c.timeout)
	case ctx.Err() != nil:
		return ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%s is not installed", c.argv[0])
	}
	if detail := lastLine(output); detail != "" {
		return fmt.Errorf("%s: %w", withoutCredentials(detail), err)
	}
	return fmt.Errorf("%s failed: %w", c.argv[0], err)
}

func lastLine(text string) string {
	text = strings.TrimSpace(text)
	return strings.TrimSpace(text[strings.LastIndexByte(text, '\n')+1:])
}

// output runs the command and returns what it writes to its standard output.
func (c command) output(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	cmd := c.prepare(ctx)
	stdout, stderr := limitedBuffer{limit: maxOutputBytes}, limitedBuffer{limit: maxOutputLine}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := run(ctx, cmd); err != nil {
		return "", c.failure(ctx, err, stderr.String())
	}
	if stdout.exceeded {
		return "", fmt.Errorf("%s produced too much output", c.argv[0])
	}
	return stdout.String(), nil
}

// stream runs the command and calls yield for each line of its output. yield
// returns the line as it may be shown, which is also used to explain a failure.
func (c command) stream(ctx context.Context, yield func(line string) string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	cmd := c.prepare(ctx)
	last := ""
	lines := lineWriter{yield: func(line string) {
		if line = yield(line); line != "" {
			last = line
		}
	}}
	// The same writer for both keeps the order, and is never called concurrently.
	cmd.Stdout, cmd.Stderr = &lines, &lines
	err := run(ctx, cmd)
	lines.flush()
	if err != nil {
		return c.failure(ctx, err, last)
	}
	return nil
}

// limitedBuffer keeps the first bytes that are written to it. The buffer is not
// embedded, because its ReadFrom method would bypass the limit.
type limitedBuffer struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) String() string { return b.buffer.String() }

func (b *limitedBuffer) Write(data []byte) (int, error) {
	room := max(0, b.limit-b.buffer.Len())
	if len(data) > room {
		b.exceeded = true
		b.buffer.Write(data[:room])
	} else {
		b.buffer.Write(data)
	}
	return len(data), nil
}

// lineWriter splits what is written to it into lines.
type lineWriter struct {
	yield   func(string)
	partial []byte
}

func (w *lineWriter) Write(data []byte) (int, error) {
	for _, b := range data {
		// Progress indicators return to the start of the line instead of ending it.
		if b == '\n' || b == '\r' {
			w.flush()
		} else if len(w.partial) < maxOutputLine {
			w.partial = append(w.partial, b)
		}
	}
	return len(data), nil
}

func (w *lineWriter) flush() {
	if len(w.partial) > 0 {
		w.yield(string(w.partial))
		w.partial = w.partial[:0]
	}
}
