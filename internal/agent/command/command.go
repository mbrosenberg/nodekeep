// Package command runs fixed programs of the host. Arguments are passed as they
// are; no shell is involved.
package command

import (
	"bytes"
	"cmp"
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
	// maxOutputBytes bounds the output of a command that is kept in memory, unless
	// the command sets another limit.
	maxOutputBytes = 1 << 20
	// maxOutputLine is where long lines of streamed output are cut.
	maxOutputLine = 4 << 10
	// killDelay is how long a canceled command may take to end by itself.
	killDelay = 10 * time.Second
)

// passedVariables are the variables of the agent that commands may see. All
// others are left out, so that nothing on the outside changes what a stack
// resolves to. Git reads http_proxy in lower case only.
var passedVariables = append([]string{"PATH", "HOME", "DOCKER_CONFIG", "SSL_CERT_FILE"}, ProxyVariables...)

// ProxyVariables configure proxies. Compose adds them to every container if the
// config.json of the Docker CLI contains proxies.
var ProxyVariables = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "FTP_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "no_proxy", "ftp_proxy", "all_proxy",
}

// PassedVariable returns a variable that commands see. Compose prefers these to
// the ones in .env files.
func PassedVariable(name string) (string, bool) {
	if name == "LC_ALL" {
		return "C", true
	}
	if !slices.Contains(passedVariables, name) {
		return "", false
	}
	return os.LookupEnv(name)
}

// Environment returns the environment of a command.
func Environment(extra ...string) []string {
	env := append([]string{"LC_ALL=C"}, Variables(passedVariables)...)
	return append(env, extra...)
}

// Variables returns those of the named variables of the agent that are set, in
// the form name=value.
func Variables(names []string) []string {
	var env []string
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// Installed tells whether a program can be found.
func Installed(program string) bool {
	_, err := exec.LookPath(program)
	return err == nil
}

// urlCredentials matches the credentials in a URL. They end at the last @ before
// the path, because a password may contain one.
var urlCredentials = regexp.MustCompile(`(://)[^/\s]+@`)

// WithoutCredentials removes credentials from all URLs in text.
func WithoutCredentials(text string) string { return urlCredentials.ReplaceAllString(text, "$1") }

// Command describes a program to run.
type Command struct {
	Dir     string
	Env     []string
	Timeout time.Duration
	// Args starts with the name of the program.
	Args []string
	// MaxOutput bounds the result of Output and OutputBytes. Zero means 1 MiB.
	MaxOutput int
	// Diagnostic is called by Output and OutputBytes for each line of standard
	// error, unless it is nil. It returns the line as it may be shown, or an empty
	// string to leave it out of the explanation of a failure.
	Diagnostic func(line string) string
}

// prepare returns a process that is ended, with its children, when ctx is done.
func (c Command) prepare(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir, cmd.Env = c.Dir, c.Env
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
func (c Command) failure(ctx context.Context, err error, detail string) error {
	detail = WithoutCredentials(strings.TrimSpace(detail))
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		text := fmt.Sprintf("%s did not finish within %s", c.Args[0], c.Timeout)
		if detail != "" {
			// Some programs, such as restic, repeat what fails until they are stopped.
			text += ": " + detail
		}
		return errors.New(text)
	case ctx.Err() != nil:
		return ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%s is not installed", c.Args[0])
	}
	if detail != "" {
		return fmt.Errorf("%s: %w", detail, err)
	}
	return fmt.Errorf("%s failed: %w", c.Args[0], err)
}

// lastLine remembers the last line that yield did not suppress.
type lastLine struct {
	yield func(string) string
	line  string
}

func (l *lastLine) add(line string) {
	if line = l.yield(line); line != "" {
		l.line = line
	}
}

// Output is like OutputBytes, but returns a text.
func (c Command) Output(ctx context.Context) (string, error) {
	output, err := c.OutputBytes(ctx)
	return string(output), err
}

// OutputBytes runs the command and returns what it writes to its standard output.
func (c Command) OutputBytes(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	cmd := c.prepare(ctx)
	stdout := limitedBuffer{limit: cmp.Or(c.MaxOutput, maxOutputBytes)}
	show := c.Diagnostic
	if show == nil {
		show = strings.TrimSpace
	}
	stderr := lastLine{yield: show}
	lines := lineWriter{yield: stderr.add}
	cmd.Stdout, cmd.Stderr = &stdout, &lines
	err := run(ctx, cmd)
	lines.flush()
	if err != nil {
		return nil, c.failure(ctx, err, stderr.line)
	}
	if stdout.exceeded {
		return nil, fmt.Errorf("%s produced too much output", c.Args[0])
	}
	return stdout.buffer.Bytes(), nil
}

// Stream runs the command and calls yield for each line of its output. yield
// returns the line as it may be shown, which is also used to explain a failure.
func (c Command) Stream(ctx context.Context, yield func(line string) string) error {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	cmd := c.prepare(ctx)
	last := lastLine{yield: yield}
	lines := lineWriter{yield: last.add}
	// The same writer for both keeps the order, and is never called concurrently.
	cmd.Stdout, cmd.Stderr = &lines, &lines
	err := run(ctx, cmd)
	lines.flush()
	if err != nil {
		return c.failure(ctx, err, last.line)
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
