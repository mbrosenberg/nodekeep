package system

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// Path returns where a folder below /srv is. That is somewhere else in tests only. Other paths stay
// as they are.
func (s *System) Path(name string) string {
	if !host.Within(name, disksDir) {
		return name
	}
	return s.path(name)
}

// MakeFolder creates a folder, and those around it.
func (s *System) MakeFolder(name string) error {
	if kept := filepath.Dir(name); filepath.Base(kept) == host.VolumesFolder {
		if err := s.MakeVolumesFolder(filepath.Dir(kept), ""); err != nil {
			return err
		}
		if info, err := os.Lstat(s.Path(name)); err == nil && !info.IsDir() {
			return notFolder(name)
		}
	}
	return os.MkdirAll(s.Path(name), 0o755)
}

func notFolder(name string) error {
	return fault.Newf("%s is not a folder, but Nodekeep needs it for its own files. Move it away.", name)
}

// MakeVolumesFolder creates the folder for moved volumes at the top of a disk, and one in it if it
// gets a name. Only root gets into it, like into the one that Docker has for volumes. Whoever has had
// the disk before can have made something else there.
func (s *System) MakeVolumesFolder(top, inner string) error {
	root, err := os.OpenRoot(s.Path(top))
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range slices.Compact([]string{host.VolumesFolder, filepath.Join(host.VolumesFolder, inner)}) {
		if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return notFolder(filepath.Join(top, name))
		}
		if owner, ok := info.Sys().(*syscall.Stat_t); !ok || int(owner.Uid) != os.Geteuid() {
			if err := root.Lchown(name, os.Geteuid(), os.Getegid()); err != nil {
				return err
			}
		}
		if info.Mode().Perm() != 0o700 {
			if err := root.Chmod(name, 0o700); err != nil {
				return err
			}
		}
	}
	return nil
}

// Space returns how much space the file system at a path has.
func (s *System) Space(path string) (Mount, error) { return s.Measure(path) }

// At returns where the file system is mounted that a folder is on. It is empty if nobody knows.
func (t MountTable) At(folder string) string {
	if mount := t.above(folder); mount != nil {
		return mount.path
	}
	return ""
}

// Shared names what the file system of a folder shares its space with. It is the same for two folders
// that can fill each other's disk.
func (t MountTable) Shared(folder string) string {
	if mount := t.above(folder); mount != nil {
		return mount.space()
	}
	return ""
}

// Inside returns what is mounted in a folder, or nothing.
func (t MountTable) Inside(folder string) string {
	for _, mount := range t {
		if mount.path != folder && host.Within(mount.path, folder) {
			return mount.path
		}
	}
	return ""
}
