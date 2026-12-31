// Package shell opens a shell of root on the node. systemd runs it on its own, so the agent
// passes on only what goes over its terminal.
package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

const (
	// slice has all shells, so that the agent finds those that it has lost.
	slice = "nodekeep-terminal.slice"
	// Spare is how much longer than its time systemd lets a shell run. It ends one that the agent
	// has not ended.
	Spare = 10 * time.Second
	// stopTimeout is how long systemd may take to end a shell and all of its programs.
	stopTimeout  = 20 * time.Second
	writeTimeout = 10 * time.Second
)

// Mark is what a shell writes before each command that somebody enters. Terminals do not show it.
const Mark = "\x1b]133;C\a"

// Shell is a login shell of root.
type Shell struct {
	runner command.Runner
	unit   string
	// master is the end of the terminal that a person sees.
	master *os.File

	once   sync.Once
	closed error
}

// Open starts a shell that ends after lifetime at the latest. id makes the name of its service.
func Open(ctx context.Context, runner command.Runner, id string, lifetime time.Duration) (*Shell, error) {
	master, path, err := openTerminal()
	if err != nil {
		return nil, fmt.Errorf("open a terminal: %w", err)
	}
	s := &Shell{runner: runner, unit: "nodekeep-terminal-" + id + ".service", master: master}
	if err := s.Resize(ctx, 80, 24); err != nil {
		return nil, errors.Join(err, master.Close())
	}
	// Without another program that has it open, reading would fail until the shell has begun.
	side, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, errors.Join(err, master.Close())
	}
	defer side.Close()
	if _, err := runner.Output(ctx, command.Command{Args: s.start(path, lifetime)}); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// start returns the command that lets systemd run the shell.
func (s *Shell) start(path string, lifetime time.Duration) []string {
	args := []string{"systemd-run", "--quiet", "--collect", "--no-ask-password", "--service-type=exec", "--unit=" + s.unit, "--slice=" + slice, "--description=Terminal of Nodekeep"}
	for _, property := range []string{
		"User=root", "WorkingDirectory=~",
		"StandardInput=tty-force", "StandardOutput=tty", "StandardError=tty", "TTYPath=" + path, "TTYReset=yes", "TTYVHangup=yes",
		// It ends with the agent.
		"BindsTo=nodekeep-agent.service", "After=nodekeep-agent.service",
		"RuntimeMaxSec=" + strconv.Itoa(int((lifetime + Spare).Seconds())),
		// A shell ignores the signal that ends other programs, but not that its terminal is gone.
		"SendSIGHUP=yes", "TimeoutStopSec=2",
		"MemoryMax=50%", "TasksMax=1024", "OOMPolicy=continue",
		"Environment=LANG=C.UTF-8", "EnvironmentFile=-/etc/default/locale",
	} {
		args = append(args, "--property="+property)
	}
	return append(args, "--setenv=TERM=xterm-256color", `--setenv=PS0=\e]133;C\a`, "/bin/bash", "--login")
}

// EndAll ends the shells that an agent before this one has left.
func EndAll(ctx context.Context, runner command.Runner) error {
	_, err := runner.Output(ctx, command.Command{Args: []string{"systemctl", "stop", slice}, Timeout: stopTimeout})
	return err
}

// openTerminal returns one end of a new terminal, and the path of the other one.
func openTerminal() (*os.File, string, error) {
	// Only a file that never blocks can be closed while somebody reads it.
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", err
	}
	master := os.NewFile(uintptr(fd), "/dev/ptmx")
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	}
	if err != nil {
		return nil, "", errors.Join(err, master.Close())
	}
	return master, "/dev/pts/" + strconv.Itoa(number), nil
}

// Read returns what the shell writes, until it and all of its programs have ended.
func (s *Shell) Read(data []byte) (int, error) {
	n, err := s.master.Read(data)
	if errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed) {
		err = io.EOF
	}
	return n, err
}

func (s *Shell) Write(data []byte) (int, error) {
	_ = s.master.SetWriteDeadline(time.Now().Add(writeTimeout))
	return s.master.Write(data)
}

// Resize tells the shell the size of the window.
func (s *Shell) Resize(_ context.Context, columns, rows int) error {
	control, err := s.master.SyscallConn()
	if err != nil {
		return err
	}
	size := &unix.Winsize{Col: uint16(columns), Row: uint16(rows)} //nolint:gosec // Terminals are smaller.
	var problem error
	err = control.Control(func(fd uintptr) { problem = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, size) })
	return errors.Join(err, problem)
}

// Close ends the shell and all that it has started. Closing it again changes nothing.
func (s *Shell) Close() error {
	s.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
		defer cancel()
		// A shell that has ended by itself is not there any more.
		_, err := s.runner.Output(ctx, command.Command{Args: []string{"systemctl", "stop", s.unit}})
		if command.ExitCode(err) == notLoaded {
			err = nil
		}
		s.closed = errors.Join(err, s.master.Close())
	})
	return s.closed
}

// notLoaded is what systemctl answers about a service that does not exist.
const notLoaded = 5
