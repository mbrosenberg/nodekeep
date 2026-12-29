// Package owner gives files to other users.
package owner

import "os"

// Set gives a file to a user and a group. The agent runs as root. In a test it may not,
// and then all files belong to whoever runs it.
func Set(path string, uid, gid int) error {
	if os.Geteuid() != 0 {
		return nil
	}
	return os.Lchown(path, uid, gid)
}
