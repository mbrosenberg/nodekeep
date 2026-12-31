package mirror

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// sameTime compares two times. Some file systems only keep the second.
func sameTime(original, copied unix.Timespec) bool {
	return original.Sec == copied.Sec && (original.Nsec == copied.Nsec || copied.Nsec == 0)
}

// pathOf returns a path that leads to an open file itself, whatever has its name now.
func pathOf(file *os.File) string { return fmt.Sprintf("/proc/self/fd/%d", file.Fd()) }

// setMetadata gives a copy the owner, the rights, the attributes, and the time of the original. It
// changes only what is different.
func setMetadata(from folder, name string, copied *os.File, status unix.Stat_t) error {
	wanted, err := from.attributes(name)
	if err != nil {
		return readError{err}
	}
	var there unix.Stat_t
	if err := unix.Fstat(int(copied.Fd()), &there); err != nil {
		return err
	}
	if kindOf(there) != kindOf(status) {
		return fmt.Errorf("somebody has changed %s", copied.Name())
	}
	to := pathOf(copied)
	if there.Uid != status.Uid || there.Gid != status.Gid {
		if err := unix.Chown(to, int(status.Uid), int(status.Gid)); err != nil {
			return fmt.Errorf("give the copy its owner: %w", err)
		}
		there.Mode = 0 // The kernel takes away some rights then.
	}
	now, err := attributes(copied)
	if err != nil {
		return err
	}
	if link := kindOf(status) == unix.S_IFLNK; !link && (there.Mode != status.Mode || !maps.EqualFunc(now, wanted, bytes.Equal)) {
		if err := unix.Chmod(to, status.Mode&0o7777); err != nil {
			return fmt.Errorf("give the copy its rights: %w", err)
		}
	}
	for name := range now {
		if _, ok := wanted[name]; !ok {
			if err := unix.Removexattr(to, name); err != nil && !errors.Is(err, unix.ENODATA) {
				return fmt.Errorf("take the attribute %s away from the copy: %w", name, err)
			}
		}
	}
	for name, value := range wanted {
		if old, ok := now[name]; ok && bytes.Equal(old, value) {
			continue
		}
		if err := unix.Setxattr(to, name, value, 0); err != nil {
			return fmt.Errorf("give the copy the attribute %s: %w", name, err)
		}
	}
	if !sameTime(status.Mtim, there.Mtim) || kindOf(status) == unix.S_IFDIR {
		return unix.UtimesNanoAt(unix.AT_FDCWD, to, []unix.Timespec{{Nsec: unix.UTIME_OMIT}, status.Mtim}, 0)
	}
	return nil
}

// metadataDifference tells what is different about the owner, the rights, or the attributes of an
// entry. It is empty if nothing is.
func metadataDifference(from, to folder, name string, status, there unix.Stat_t) (string, error) {
	switch {
	case status.Uid != there.Uid || status.Gid != there.Gid:
		return "another owner", nil
	case status.Mode != there.Mode || status.Rdev != there.Rdev:
		return "other rights", nil
	}
	wanted, err := from.attributes(name)
	if err != nil {
		return "", readError{err}
	}
	now, err := to.attributes(name)
	if err != nil {
		return "", err
	}
	if !maps.EqualFunc(wanted, now, bytes.Equal) {
		return "other attributes", nil
	}
	return "", nil
}

func sameMetadata(from, to folder, name string, status, there unix.Stat_t) (bool, error) {
	what, err := metadataDifference(from, to, name, status, there)
	return what == "" && err == nil, err
}

// attributes returns the extended attributes of an entry. It does not follow a link.
func (f folder) attributes(entry string) (map[string][]byte, error) {
	file, err := f.hold(entry)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return attributes(file)
}

func attributes(file *os.File) (map[string][]byte, error) {
	name := pathOf(file)
	size, err := unix.Listxattr(name, nil)
	if errors.Is(err, unix.ENOTSUP) || err == nil && size == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	list := make([]byte, size)
	if size, err = unix.Listxattr(name, list); err != nil {
		return nil, err
	}
	found := map[string][]byte{}
	for key := range strings.SplitSeq(strings.TrimSuffix(string(list[:size]), "\x00"), "\x00") {
		size, err := unix.Getxattr(name, key, nil)
		if errors.Is(err, unix.ENODATA) {
			continue
		} else if err != nil {
			return nil, err
		}
		value := make([]byte, size)
		if size > 0 {
			if size, err = unix.Getxattr(name, key, value); err != nil {
				return nil, err
			}
		}
		found[key] = value[:size]
	}
	return found, nil
}
