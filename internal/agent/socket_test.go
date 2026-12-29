package agent

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

func TestListenRestrictsPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.sock")
	listener, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != socketMode {
		t.Errorf("socket mode = %o, want %o", got, socketMode)
	}
}

func TestListenReplacesStaleSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}

	listener, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen() with a stale socket: %v", err)
	}
	_ = listener.Close()
}

func TestListenRefusesLiveSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.sock")
	first, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	if second, err := Listen(path); err == nil {
		_ = second.Close()
		t.Error("Listen() took over a live socket")
	}
}

// A failed stream connection does not prove that a socket is dead: this one
// belongs to a running process but only accepts datagrams.
func TestListenRefusesLiveDatagramSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify.sock")
	conn, err := net.ListenPacket("unixgram", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if listener, err := Listen(path); err == nil {
		_ = listener.Close()
		t.Error("Listen() replaced a live datagram socket")
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("live socket is gone: %v", err)
	}
}

func TestListenRefusesRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.sock")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if listener, err := Listen(path); err == nil {
		_ = listener.Close()
		t.Fatal("Listen() replaced a regular file")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "keep" {
		t.Errorf("file content = %q, %v; want it untouched", got, err)
	}
}

func TestActivated(t *testing.T) {
	// Variables inherited from another process must not be used.
	t.Setenv("LISTEN_PID", "1")
	t.Setenv("LISTEN_FDS", "1")
	if listener, err := Activated(); listener != nil || err != nil {
		t.Errorf("foreign LISTEN_PID: Activated() = %v, %v; want nil", listener, err)
	}
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
	t.Setenv("LISTEN_FDS", "2")
	if _, err := Activated(); err == nil {
		t.Error("two sockets: Activated() = nil error, want an error")
	}
}

func TestListenerFromFD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.sock")
	original, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	file, err := original.(*net.UnixListener).File()
	if err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Dup(int(file.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()

	listener, err := listenerFromFD(uintptr(fd))
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	// systemd keeps the socket across restarts of the service.
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("closing an activated socket removed its file: %v", err)
	}
}
