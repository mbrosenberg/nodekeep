package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"syscall"
	"time"
)

// socketMode lets only the socket's owner and group connect. The group is the
// one shared with nodekeep-server.
const socketMode = 0o660

// firstActivationFD is the first file descriptor systemd passes to a service.
const firstActivationFD = 3

// Activated returns the socket passed by systemd socket activation, or nil if
// the process was started without one. systemd then owns the socket file and its
// permissions.
func Activated() (net.Listener, error) {
	// LISTEN_PID guards against variables inherited from a parent process.
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) {
		return nil, nil
	}
	if count := os.Getenv("LISTEN_FDS"); count != "1" {
		return nil, fmt.Errorf("systemd passed %q sockets, want exactly one", count)
	}
	return listenerFromFD(firstActivationFD)
}

func listenerFromFD(fd uintptr) (net.Listener, error) {
	file := os.NewFile(fd, "agent-socket")
	defer file.Close()
	listener, err := net.FileListener(file)
	if err != nil {
		return nil, fmt.Errorf("use activated socket: %w", err)
	}
	if _, ok := listener.(*net.UnixListener); !ok {
		_ = listener.Close()
		return nil, errors.New("activated socket is not a Unix socket")
	}
	return listener, nil
}

// Listen opens the agent's Unix socket at path. It replaces a stale socket left
// by a crashed agent, but refuses to touch a live socket or any other file.
//
// Listen briefly changes the process-wide umask, so call it during startup,
// before other goroutines create files.
func Listen(path string) (net.Listener, error) {
	if err := removeStaleSocket(path); err != nil {
		return nil, err
	}

	// The umask restricts the socket from the moment it exists. With chmod alone,
	// a permissive inherited umask would let any local user connect in between.
	oldMask := syscall.Umask(0o777 &^ socketMode)
	listener, err := net.Listen("unix", path)
	syscall.Umask(oldMask)
	if err != nil {
		return nil, fmt.Errorf("listen on agent socket: %w", err)
	}
	if err := os.Chmod(path, socketMode); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("restrict agent socket: %w", err)
	}
	return listener, nil
}

// removeStaleSocket deletes the socket at path if nothing is listening on it.
// It succeeds when path does not exist.
func removeStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect socket path: %w", err)
	}
	if info.Mode().Type() != fs.ModeSocket {
		return fmt.Errorf("%s exists and is not a socket", path)
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("another agent is already listening on %s", path)
	}
	// Only a refused connection proves that nobody is listening. A busy agent, a
	// permission error, or a socket of another type fails differently.
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("%s may be in use: %w", path, err)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove stale socket: %w", err)
	}
	return nil
}
