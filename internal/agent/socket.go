package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"syscall"
	"time"
)

// socketMode lets only the socket's owner and group connect. The group is that of
// nodekeep-server.
const socketMode = 0o660

// Listen opens the agent's Unix socket at path for root and group. It replaces a stale socket left
// by a crashed agent, but refuses to touch a live socket or any other file.
//
// Listen briefly changes the process-wide umask, so call it during startup,
// before other goroutines create files.
func Listen(path string, group int) (net.Listener, error) {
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
	if err := errors.Join(os.Chown(path, -1, group), os.Chmod(path, socketMode)); err != nil {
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
