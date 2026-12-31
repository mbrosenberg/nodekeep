package mirror

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"strings"

	"golang.org/x/sys/unix"
)

// sameTime compares two times. Some file systems only keep the second.
func sameTime(original, copied unix.Timespec) bool {
	return original.Sec == copied.Sec && (original.Nsec == copied.Nsec || copied.Nsec == 0)
}

// setMetadata gives a copy the owner, the rights, the attributes, and the time of the original. It
// changes only what is different.
func setMetadata(from, to string, status unix.Stat_t) error {
	wanted, err := attributes(from)
	if err != nil {
		return readError{err}
	}
	var there unix.Stat_t
	if err := unix.Lstat(to, &there); err != nil {
		return err
	}
	link := kindOf(status) == unix.S_IFLNK
	if there.Uid != status.Uid || there.Gid != status.Gid {
		if err := unix.Lchown(to, int(status.Uid), int(status.Gid)); err != nil {
			return fmt.Errorf("give the copy its owner: %w", err)
		}
		there.Mode = 0 // The kernel takes away some rights then.
	}
	now, err := attributes(to)
	if err != nil {
		return err
	}
	if !link && (there.Mode != status.Mode || !maps.EqualFunc(now, wanted, bytes.Equal)) {
		if err := unix.Chmod(to, status.Mode&0o7777); err != nil {
			return fmt.Errorf("give the copy its rights: %w", err)
		}
	}
	for name := range now {
		if _, ok := wanted[name]; !ok {
			if err := unix.Lremovexattr(to, name); err != nil && !errors.Is(err, unix.ENODATA) {
				return fmt.Errorf("take the attribute %s away from the copy: %w", name, err)
			}
		}
	}
	for name, value := range wanted {
		if old, ok := now[name]; ok && bytes.Equal(old, value) {
			continue
		}
		if err := unix.Lsetxattr(to, name, value, 0); err != nil {
			return fmt.Errorf("give the copy the attribute %s: %w", name, err)
		}
	}
	if !sameTime(status.Mtim, there.Mtim) || kindOf(status) == unix.S_IFDIR {
		times := []unix.Timespec{{Nsec: unix.UTIME_OMIT}, status.Mtim}
		return unix.UtimesNanoAt(unix.AT_FDCWD, to, times, unix.AT_SYMLINK_NOFOLLOW)
	}
	return nil
}

// attributes returns the extended attributes of a file. It does not follow a link.
func attributes(name string) (map[string][]byte, error) {
	size, err := unix.Llistxattr(name, nil)
	if errors.Is(err, unix.ENOTSUP) || err == nil && size == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	list := make([]byte, size)
	if size, err = unix.Llistxattr(name, list); err != nil {
		return nil, err
	}
	found := map[string][]byte{}
	for key := range strings.SplitSeq(strings.TrimSuffix(string(list[:size]), "\x00"), "\x00") {
		size, err := unix.Lgetxattr(name, key, nil)
		if errors.Is(err, unix.ENODATA) {
			continue
		} else if err != nil {
			return nil, err
		}
		value := make([]byte, size)
		if size > 0 {
			if size, err = unix.Lgetxattr(name, key, value); err != nil {
				return nil, err
			}
		}
		found[key] = value[:size]
	}
	return found, nil
}
