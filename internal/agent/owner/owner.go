// Package owner gives files to other users.
package owner

import (
	"os"

	"golang.org/x/sys/unix"
)

// Set gives a file to a user and a group. The agent runs as root. In a test it may not,
// and then all files belong to whoever runs it.
func Set(path string, uid, gid int) error {
	if os.Geteuid() != 0 {
		return nil
	}
	return os.Lchown(path, uid, gid)
}

// SetOpen is like Set for a file that is open, even if only with O_PATH.
func SetOpen(fd, uid, gid int) error {
	if os.Geteuid() != 0 {
		return nil
	}
	return unix.Fchownat(fd, "", uid, gid, unix.AT_EMPTY_PATH)
}

// SetIn is like Set for a file below a directory that belongs to somebody else.
func SetIn(root *os.Root, name string, uid, gid int) error {
	if os.Geteuid() != 0 {
		return nil
	}
	return root.Lchown(name, uid, gid)
}
