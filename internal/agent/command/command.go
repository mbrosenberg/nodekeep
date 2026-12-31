// Package command runs programs of the host. Arguments are passed as they are, and no
// shell is involved.
package command

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	defaultTimeout = time.Minute
	// maxOutput bounds the output that is kept in memory.
	maxOutput = 64 << 20
	maxLine   = 4 << 10
	// killDelay is how long a canceled program may take to end by itself.
	killDelay = 10 * time.Second
)

// passed are the variables of the agent that programs see, and proxy those that say how to reach
// the internet, which can have a password.
var (
	passed = []string{"PATH", "HOME", "SSL_CERT_FILE"}
	proxy  = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"}
)

// ErrNotInstalled is the error of a program that the node does not have.
var ErrNotInstalled = errors.New("not installed")

// Command describes a program to run.
type Command struct {
	// Args starts with the name of the program.
	Args  []string
	Dir   string
	Env   []string // additional variables, as NAME=value
	Stdin string
	// NoProxy keeps the proxy of the agent from a program that does not need it, but could pass
	// it on.
	NoProxy bool
	// Timeout is one minute if it is zero.
	Timeout time.Duration
	// MaxLine is where long lines of streamed output are cut. The default is 4 KB.
	MaxLine int
	// Secrets are values that must not appear in a log or an error.
	Secrets []string
}

// Runner runs programs. Tests use another one than the host.
type Runner interface {
	// Output returns what the program writes to its standard output.
	Output(ctx context.Context, c Command) ([]byte, error)
	// Stream calls yield for each line of its output.
	Stream(ctx context.Context, c Command, yield func(line string)) error
	// Pipe passes its standard output on as it is, however much that is.
	Pipe(ctx context.Context, c Command, to io.Writer) error
}

// ExitError tells that a program ran, and ended with an error.
type ExitError struct {
	Code int
	// Output is what the program wrote to its standard output before.
	Output []byte
	text   string
}

func (e *ExitError) Error() string { return e.text }

// ExitCode returns the exit code of a program that has failed, or -1.
func ExitCode(err error) int {
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	return -1
}

// Host runs programs on this host.
type Host struct{}

// Output implements Runner.
func (Host) Output(ctx context.Context, c Command) ([]byte, error) {
	stdout := &limitedBuffer{}
	err := Host{}.Pipe(ctx, c, stdout)
	if err == nil && stdout.exceeded {
		err = fmt.Errorf("%s produced too much output", c.Args[0])
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		exit.Output = stdout.buffer.Bytes()
	}
	return stdout.buffer.Bytes(), err
}

// Pipe implements Runner.
func (Host) Pipe(ctx context.Context, c Command, to io.Writer) error {
	var last string
	stderr := &LineWriter{Yield: func(line string) { last = cmp.Or(strings.TrimSpace(line), last) }}
	return c.run(ctx, to, stderr, func() string { return last })
}

// Stream implements Runner.
func (Host) Stream(ctx context.Context, c Command, yield func(line string)) error {
	redactor := NewRedactor(c.Secrets)
	var last string
	lines := &LineWriter{Max: c.MaxLine, Yield: func(line string) {
		line = redactor.Clean(line)
		last = cmp.Or(strings.TrimSpace(line), last)
		yield(line)
	}}
	// The same writer for both keeps the order, and is never called concurrently.
	return c.run(ctx, lines, lines, func() string { return last })
}

func (c Command) run(ctx context.Context, stdout, stderr io.Writer, explain func() string) error {
	timeout := cmp.Or(c.Timeout, defaultTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir, cmd.Env = c.Dir, append(c.environment(), c.Env...)
	if c.Stdin != "" {
		cmd.Stdin = strings.NewReader(c.Stdin)
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// The program and its children end together.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = killDelay
	err := cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	for _, writer := range []io.Writer{stdout, stderr} {
		if lines, ok := writer.(*LineWriter); ok {
			lines.Flush()
		}
	}
	if err == nil {
		return nil
	}
	detail := NewRedactor(c.Secrets).Clean(explain())
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errors.New(strings.TrimSuffix(fmt.Sprintf("%s did not finish within %s: %s", c.Args[0], timeout, detail), ": "))
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, exec.ErrNotFound):
		return fmt.Errorf("%s is %w", c.Args[0], ErrNotInstalled)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &ExitError{Code: exit.ExitCode(), text: cmp.Or(detail, fmt.Sprintf("%s failed: %v", c.Args[0], err))}
	}
	return fmt.Errorf("%s: %w", c.Args[0], err)
}

func (c Command) environment() []string {
	env, names := []string{"LC_ALL=C.UTF-8", "DEBIAN_FRONTEND=noninteractive"}, passed
	if !c.NoProxy {
		names = slices.Concat(passed, proxy)
	}
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// limitedBuffer keeps the first bytes that are written to it. The buffer is not
// embedded, because its ReadFrom method would bypass the limit.
type limitedBuffer struct {
	buffer   bytes.Buffer
	exceeded bool
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	kept := data[:min(len(data), maxOutput-b.buffer.Len())]
	b.exceeded = b.exceeded || len(kept) < len(data)
	b.buffer.Write(kept)
	return len(data), nil
}

// LineWriter calls Yield for each line that is written to it.
type LineWriter struct {
	Yield func(line string)
	// Max is where long lines are cut. Zero stands for a default.
	Max     int
	partial []byte
}

// Write implements io.Writer. It never fails.
func (w *LineWriter) Write(data []byte) (int, error) {
	for _, b := range data {
		// Progress indicators return to the start of the line instead of ending it.
		if b == '\n' || b == '\r' {
			w.Flush()
		} else if len(w.partial) < cmp.Or(w.Max, maxLine) {
			w.partial = append(w.partial, b)
		}
	}
	return len(data), nil
}

// Flush ends the last line.
func (w *LineWriter) Flush() {
	if len(w.partial) > 0 {
		w.Yield(string(w.partial))
		w.partial = w.partial[:0]
	}
}
