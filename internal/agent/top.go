package agent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
)

// In the folder for moved volumes of each file system:
const (
	newData  = ".new"     // copies that are not complete
	oldFiles = ".old"     // what has gone somewhere else
	keptData = ".removed" // what somebody has removed, and can still get back
	garbage  = ".gone"    // what is being deleted
)

// diskRoots are the entries at the top of a disk that belong to nobody's data.
var diskRoots = []string{"lost+found", host.VolumesFolder}

// folderOf returns where the data of apps is on a disk in use, or on that with the system.
func folderOf(disk string) string {
	if disk == "" {
		return systemFolder
	}
	return system.DiskFolder(disk)
}

// topOf returns the folder that has a place on the same file system for what is on its way, and for
// old copies.
func topOf(table system.MountTable, disk, path string) string {
	switch mount := table.At(path); {
	case disk != "":
		return folderOf(disk)
	case !strings.HasPrefix(path, systemFolder+"/"):
		return dockerFolder(path)
	case strings.HasPrefix(mount, systemFolder+"/"):
		return mount
	}
	return systemFolder
}

// hidden returns where something is that no app sees, below the top of a file system.
func hidden(top, kind, key string) string {
	return filepath.Join(top, host.VolumesFolder, kind, key)
}

// ownPlace reports whether a path is in a folder that only Nodekeep has.
func ownPlace(path string) bool { return strings.Contains(path, "/"+host.VolumesFolder+"/") }

// diskTop is the top of a file system. No link on it leads out of it, because whoever has had the
// disk can have put it there.
type diskTop struct {
	root *os.Root
	path string
}

// atTop does something with the files below the top of a file system.
func (s *service) atTop(top string, do func(diskTop) error) error {
	root, err := os.OpenRoot(s.System.Path(top))
	if err != nil {
		return err
	}
	defer root.Close()
	return do(diskTop{root, top})
}

func (t diskTop) relative(path string) string {
	relative, err := filepath.Rel(t.path, path)
	if err != nil {
		return path // The root refuses it.
	}
	return relative
}

// move gives a file or a folder another name, if it is there.
func (t diskTop) move(from, to string) error {
	from, to = t.relative(from), t.relative(to)
	if _, err := t.root.Lstat(from); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return t.root.Rename(from, to)
}

// flush makes sure that a power failure takes back nothing of what has happened on the disk.
func (t diskTop) flush() error {
	folder, err := t.root.Open(".")
	if err != nil {
		return err
	}
	defer folder.Close()
	return unix.Syncfs(int(folder.Fd()))
}

func (t diskTop) remove(path string) error { return t.root.RemoveAll(t.relative(path)) }

// removeEmpty removes an empty folder, if it is there. It never removes a file.
func (t diskTop) removeEmpty(path string) error {
	around, err := t.root.Open(t.relative(filepath.Dir(path)))
	if err == nil {
		defer around.Close()
		err = unix.Unlinkat(int(around.Fd()), filepath.Base(path), unix.AT_REMOVEDIR)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// moveEntries brings all that is in one folder to another one. They can both be whole disks, with
// things that belong to nobody's data.
func (t diskTop) moveEntries(from, to string) error {
	from, to = t.relative(from), t.relative(to)
	entries, err := fs.ReadDir(t.root.FS(), from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := t.root.Mkdir(to, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	for _, entry := range entries {
		if slices.Contains(diskRoots, entry.Name()) {
			continue
		}
		if err := t.root.Rename(filepath.Join(from, entry.Name()), filepath.Join(to, entry.Name())); err != nil {
			return err
		}
	}
	info, err := t.root.Lstat(from)
	if err != nil {
		return err
	}
	if owner, ok := info.Sys().(*syscall.Stat_t); ok {
		if err := errors.Join(t.root.Chown(to, int(owner.Uid), int(owner.Gid)), t.root.Chmod(to, info.Mode())); err != nil {
			return err
		}
	}
	if from == "." { // The disk itself stays.
		return nil
	}
	if err := t.root.Remove(from); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
		return err
	}
	return nil
}

// straight returns an error if a link is on the way from the top of a file system to a path.
func (s *service) straight(top, path string) error {
	follow := func(path string) string { return host.Follow("", s.System.Path(path), func(string) {}) }
	relative, err := filepath.Rel(top, path)
	if real := follow(path); err != nil || real != filepath.Join(follow(top), relative) {
		return fault.Newf("%s leads to %s through a link. Nothing goes there.", path, real)
	}
	return nil
}
