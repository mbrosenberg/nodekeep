package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// socketMode lets only the socket's owner and group connect. The group is that of
// nodekeep-server.
const socketMode = 0o660

// Listen opens the agent's Unix socket at path for root and group. It replaces a stale socket
// of an earlier agent, but refuses to touch a live socket or any other file.
func Listen(path string, group int) (net.Listener, error) {
	if err := removeStaleSocket(path); err != nil {
		return nil, err
	}
	// The socket gets its permissions where nobody else sees it. Otherwise, any local user
	// could connect in between.
	private, err := os.MkdirTemp(filepath.Dir(path), ".nodekeep-*")
	if err != nil {
		return nil, fmt.Errorf("listen on agent socket: %w", err)
	}
	defer os.RemoveAll(private)
	draft := filepath.Join(private, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: draft, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on agent socket: %w", err)
	}
	listener.SetUnlinkOnClose(false) // It would look for the draft.
	if err := errors.Join(os.Chown(draft, -1, group), os.Chmod(draft, socketMode), os.Rename(draft, path)); err != nil {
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
