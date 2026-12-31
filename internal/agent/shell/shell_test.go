package shell

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// systemd runs what systemd-run is asked for, with a real terminal, but as whoever runs the test.
type systemd struct {
	command.Runner
	home string

	mu      sync.Mutex
	args    []string
	process *os.Process
	stopped []string
}

func (s *systemd) Output(_ context.Context, c command.Command) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Args[0] == "systemctl" {
		s.stopped = append(s.stopped, strings.Join(c.Args[1:], " "))
		if s.process != nil {
			_ = syscall.Kill(-s.process.Pid, syscall.SIGKILL)
		}
		return nil, nil
	}
	s.args = c.Args
	program := slices.Index(c.Args, "/bin/bash")
	cmd := exec.Command(c.Args[program], c.Args[program+1:]...)
	cmd.Dir, cmd.Env = s.home, []string{"HOME=" + s.home, "PATH=" + os.Getenv("PATH")}
	for _, arg := range c.Args[:program] {
		if variable, ok := strings.CutPrefix(arg, "--setenv="); ok {
			cmd.Env = append(cmd.Env, variable)
		}
		if path, ok := strings.CutPrefix(arg, "--property=TTYPath="); ok {
			tty, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
			if err != nil {
				return nil, err
			}
			defer tty.Close()
			cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s.process = cmd.Process
	go func() { _ = cmd.Wait() }()
	return nil, nil
}

// output reads what a shell writes, until it contains a text or ends.
type output struct {
	mu   sync.Mutex
	text string
	end  chan struct{}
}

func read(shell *Shell) *output {
	o := &output{end: make(chan struct{})}
	go func() {
		defer close(o.end)
		buffer := make([]byte, 4096)
		for {
			n, err := shell.Read(buffer)
			o.mu.Lock()
			o.text += string(buffer[:n])
			o.mu.Unlock()
			if errors.Is(err, io.EOF) {
				return
			}
		}
	}()
	return o
}

func (o *output) expect(t *testing.T, text string) string {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		o.mu.Lock()
		got := o.text
		o.mu.Unlock()
		if strings.Contains(got, text) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the shell has written %q, want %q", got, text)
		}
	}
}

func (o *output) ended(t *testing.T) {
	t.Helper()
	select {
	case <-o.end:
	case <-time.After(20 * time.Second):
		t.Fatal("the terminal does not end")
	}
}

func open(t *testing.T) (*systemd, *Shell, *output) {
	t.Helper()
	runner := &systemd{home: t.TempDir()}
	shell, err := Open(t.Context(), runner, "test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shell.Close() })
	return runner, shell, read(shell)
}

func enter(t *testing.T, shell *Shell, line string) {
	t.Helper()
	if _, err := shell.Write([]byte(line + "\r")); err != nil {
		t.Fatal(err)
	}
}

func TestShell(t *testing.T) {
	runner, shell, screen := open(t)
	if err := shell.Resize(t.Context(), 123, 45); err != nil {
		t.Fatal(err)
	}
	enter(t, shell, "stty size; echo $((6 * 7)) $TERM")
	got := screen.expect(t, "42 xterm-256color")
	if !strings.Contains(got, "45 123") {
		t.Errorf("the window has another size: %q", got)
	}
	if count := strings.Count(got, Mark); count != 1 {
		t.Errorf("one command has written %d marks: %q", count, got)
	}
	// What somebody types without seeing it never comes back.
	enter(t, shell, `read -r -s -p "Password: " word; echo "it has ${#word} characters"`)
	screen.expect(t, "Password: ")
	time.Sleep(200 * time.Millisecond) // The line with the command has the question too.
	enter(t, shell, "correct horse")
	if got := screen.expect(t, "it has 13 characters"); strings.Contains(got, "correct horse") {
		t.Errorf("the terminal shows the password: %q", got)
	}
	enter(t, shell, "exit")
	screen.ended(t)

	for _, want := range []string{"--unit=nodekeep-terminal-test.service", "--slice=nodekeep-terminal.slice", "--property=User=root", "--property=RuntimeMaxSec=70", "--property=BindsTo=nodekeep-agent.service"} {
		if !slices.Contains(runner.args, want) {
			t.Errorf("systemd-run does not get %s", want)
		}
	}
}

func TestClose(t *testing.T) {
	runner, shell, screen := open(t)
	enter(t, shell, "echo begun; sleep 1000")
	screen.expect(t, Mark+"begun")
	for range 2 {
		if err := shell.Close(); err != nil {
			t.Fatal(err)
		}
	}
	screen.ended(t)
	if _, err := shell.Write([]byte("x")); err == nil {
		t.Error("the terminal takes more after its end")
	}
	if want := []string{"stop nodekeep-terminal-test.service"}; !slices.Equal(runner.stopped, want) {
		t.Errorf("systemctl was asked for %q, want %q", runner.stopped, want)
	}
}

// refusing is a node on which no shell starts.
type refusing struct{ command.Runner }

func (refusing) Output(_ context.Context, c command.Command) ([]byte, error) {
	if c.Args[0] == "systemctl" {
		return nil, nil
	}
	return nil, errors.New("no")
}

func TestShellDoesNotStart(t *testing.T) {
	if _, err := Open(t.Context(), refusing{}, "test", time.Minute); err == nil || err.Error() != "no" {
		t.Errorf("Open() = %v", err)
	}
}
