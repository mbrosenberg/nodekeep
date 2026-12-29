package agent

import (
	"errors"
	"fmt"
	"net"
	"syscall"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
)

// peerCredentials asks the kernel which process opened conn. The kernel records
// the credentials when the connection is made, so a caller cannot forge them.
func peerCredentials(conn net.Conn) (*audit.Peer, error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errors.New("not a Unix socket connection")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return nil, fmt.Errorf("access socket: %w", err)
	}
	var cred *syscall.Ucred
	var credErr error
	err = raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err := errors.Join(err, credErr); err != nil {
		return nil, fmt.Errorf("read SO_PEERCRED: %w", err)
	}
	return &audit.Peer{UID: cred.Uid, GID: cred.Gid, PID: cred.Pid}, nil
}
