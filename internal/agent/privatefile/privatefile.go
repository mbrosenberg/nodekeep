// Package privatefile checks files with credentials.
package privatefile

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// Owned tells whether the file that info describes belongs to root, or the user of
// this process.
func Owned(info fs.FileInfo) bool {
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && (owner.Uid == 0 || int(owner.Uid) == os.Geteuid())
}

// Check returns an error unless only root, or the user of this process, can read
// or replace the file that info describes. The error contains the path.
func Check(info fs.FileInfo, path string) error {
	if !info.Mode().IsRegular() || !Owned(info) || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s must be a regular file that belongs to root and that nobody else can access (mode 0600 or 0400)", path)
	}
	return nil
}
