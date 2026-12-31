package system

import (
	"os"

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
func (s *System) MakeFolder(name string) error { return os.MkdirAll(s.Path(name), 0o755) }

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
