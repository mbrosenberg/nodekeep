// Package atomicfile replaces files at once, so that the node never starts with half of one.
package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
)

// Write replaces a file, or creates it with its directory.
func Write(path, content string, mode fs.FileMode) error {
	return write(path, content, mode, func(string) error { return nil })
}

// WriteAs is like Write, and gives the file to a user and a group.
func WriteAs(path, content string, mode fs.FileMode, uid, gid int) error {
	return write(path, content, mode, func(draft string) error { return owner.Set(draft, uid, gid) })
}

func write(path, content string, mode fs.FileMode, give func(draft string) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".nodekeep-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(content)
	// A new owner takes away special rights, so they come after it.
	if err := errors.Join(err, give(file.Name()), file.Chmod(mode), file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	// Without this, the old file can be back after a power failure.
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
