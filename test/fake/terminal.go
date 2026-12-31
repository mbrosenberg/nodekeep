package fake

import (
	"bufio"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/shell"
)

const (
	shellSlice  = "nodekeep-terminal.slice"
	shellPrompt = "root@node:~# "
)

// openShell gives a real terminal to a shell of root that knows only a few commands, and none that
// changes anything.
func (h *Host) openShell(args []string) error {
	var unit, terminal string
	for _, arg := range args {
		if name, ok := strings.CutPrefix(arg, "--unit="); ok {
			unit = name
		}
		if file, ok := strings.CutPrefix(arg, "--property=TTYPath="); ok {
			terminal = file
		}
	}
	if terminal == "" { // It is for something else.
		return nil
	}
	tty, err := os.OpenFile(terminal, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shells == nil {
		h.shells = map[string]*os.File{}
	}
	h.shells[unit] = tty
	go func() {
		rootShell(tty)
		h.mu.Lock()
		defer h.mu.Unlock()
		_ = tty.Close()
		delete(h.shells, unit)
	}()
	return nil
}

// Shells returns how many shells of root run.
func (h *Host) Shells() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.shells)
}

// stopShells ends one shell, or all of them.
func (h *Host) stopShells(unit string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if unit != shellSlice && h.shells[unit] == nil {
		return &command.ExitError{Code: 5} // systemd does not know it any more.
	}
	for name, tty := range h.shells {
		if unit == shellSlice || unit == name {
			_ = tty.Close()
			delete(h.shells, name)
		}
	}
	return nil
}

func isShell(unit string) bool { return strings.HasPrefix(unit, "nodekeep-terminal") }

// rootShell answers what somebody enters in a terminal. The kernel shows what they type.
func rootShell(tty *os.File) {
	lines := bufio.NewReader(tty)
	for {
		_, _ = tty.WriteString(shellPrompt)
		line, err := lines.ReadString('\n')
		if err != nil {
			return
		}
		entered := strings.TrimSpace(line)
		if entered == "" {
			continue
		}
		_, _ = tty.WriteString(shell.Mark)
		name, rest, _ := strings.Cut(entered, " ")
		switch name {
		case "exit":
			return
		case "echo":
			_, _ = tty.WriteString(rest + "\n")
		case "uptime":
			_, _ = tty.WriteString(" 21:07:12 up 12 days,  3:41,  0 users,  load average: 0.31, 0.24, 0.19\n")
		case "passwd":
			show(tty, false)
			_, _ = tty.WriteString("New password: ")
			_, err = lines.ReadString('\n')
			show(tty, true)
			_, _ = tty.WriteString("\npasswd: password updated successfully\n")
		case "clear":
			_, _ = tty.WriteString("\x1b[H\x1b[2J\x1b[3J")
		case "vi":
			ask(tty, lines)
		case "yes":
			for err == nil {
				_, err = tty.WriteString(strings.Repeat("y\n", 1000))
			}
		default:
			_, _ = tty.WriteString("-bash: " + name + ": command not found\n")
		}
		if err != nil {
			return
		}
	}
}

// ask lets the screen of the user say where its cursor is, as an editor does.
func ask(tty *os.File, answer *bufio.Reader) {
	setTerminal(tty, unix.ECHO|unix.ICANON, false)
	defer setTerminal(tty, unix.ECHO|unix.ICANON, true)
	_, _ = tty.WriteString("\x1b[6n")
	_, _ = answer.ReadString('R')
	_, _ = tty.WriteString("-- INSERT --\n")
}

// show sets whether a terminal shows what somebody types.
func show(tty *os.File, on bool) { setTerminal(tty, unix.ECHO, on) }

func setTerminal(tty *os.File, flags uint32, on bool) {
	control, err := tty.SyscallConn()
	if err != nil {
		return
	}
	_ = control.Control(func(fd uintptr) {
		state, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
		if err != nil {
			return
		}
		state.Lflag &^= flags
		if on {
			state.Lflag |= flags
		}
		_ = unix.IoctlSetTermios(int(fd), unix.TCSETS, state)
	})
}
