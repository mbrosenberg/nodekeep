// Package mirror makes a copy of a folder that nothing can tell from the original: with owners,
// rights, times, links, holes, and extended attributes, which also have the access control lists.
// Somebody may change the original meanwhile. Then the next run copies only what is new.
package mirror

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// maxUnreadable is after how many files that the disk cannot read a run ends at once. Each of them
// means more work for a disk that is about to fail.
const maxUnreadable = 10

// Mirror is a folder and its copy.
type Mirror struct {
	From, To string
	// FromTop and ToTop are folders around them that nobody else can replace, such as the top of a
	// disk. No link below them is followed, because whoever has had the disk can have put it there.
	FromTop, ToTop string
	// Base is an older copy on the disk of To, or empty. What has not changed since becomes another
	// name of its files, and takes neither time nor space. The older copy itself stays as it is.
	Base string
	// Except are names directly in From that are no part of it, and that the copy keeps too.
	Except []string
	// Trusted is until when a file counts as unchanged if its size and its time are the same. One
	// that has changed later is compared byte by byte. If it is zero, that is so for all of them.
	Trusted time.Time
	// Live tells that somebody changes the original meanwhile, so that files may come and go.
	Live bool
	// Compared tells that a comparison comes next, which reads all that is new. So the copy does not
	// read it too.
	Compared bool
	// Progress is called with how many bytes are done since the last call. It may be nil.
	Progress func(bytes uint64)
	// Read reads a part of a file of the original. It is nil except in tests, which have disks that
	// fail.
	Read func(file *os.File, data []byte, at int64) (int, error)
}

func (m Mirror) done(bytes uint64) {
	if m.Progress != nil {
		m.Progress(bytes)
	}
}

func (m Mirror) read(file *os.File, data []byte, at int64) (int, error) {
	if m.Read != nil {
		return m.Read(file, data, at)
	}
	return file.ReadAt(data, at)
}

// Size is how much is in a folder.
type Size struct {
	// Bytes are what the files take on their disk.
	Bytes uint64
	Files int
	// Shared are the files that also have a name outside of the folder. A copy of the folder is on
	// its own then.
	Shared int
}

// UnreadableError tells which files the disk cannot read.
type UnreadableError struct {
	Files []string
	// More tells that there can be others, because the run has ended early.
	More  bool
	cause error
}

func (e *UnreadableError) Error() string {
	return "cannot read " + strings.Join(e.Files, ", ") + ": " + e.cause.Error()
}

func (e *UnreadableError) Unwrap() error { return e.cause }

// DifferentError tells that a copy is not like the original.
type DifferentError struct{ File, What string }

func (e *DifferentError) Error() string { return "the copy of " + e.File + " has " + e.What }

// folder is an open folder. A name in it leads to that very folder, even if somebody has put a link
// in its place meanwhile.
type folder struct {
	*os.File
	// name is the path for the user, and relative the one below the folder that is copied.
	name, relative string
}

func open(name, shown, relative string) (folder, error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return folder{}, &fs.PathError{Op: "open", Path: shown, Err: err}
	}
	return folder{os.NewFile(uintptr(fd), shown), shown, relative}, nil
}

// openBelow opens a folder step by step from the one at the top, so that no link leads away from it.
// The top itself can be a link, because the administrator has made that one.
func openBelow(top, name string) (folder, error) {
	if top == "" {
		return open(name, name, "")
	}
	real, err := filepath.EvalSymlinks(top)
	if err != nil {
		return folder{}, err
	}
	at, err := open(real, top, "")
	if err != nil {
		return folder{}, err
	}
	relative, err := filepath.Rel(top, name)
	if err != nil || !filepath.IsLocal(relative) {
		return folder{}, errors.Join(fmt.Errorf("%s is not in %s", name, top), at.Close())
	}
	found := folder{}
	err = at.reach(filepath.Join(relative, "."), func(parent folder, entry string) (err error) {
		found, err = parent.enter(entry)
		return err
	})
	found.relative = ""
	return found, errors.Join(err, at.Close())
}

// reach does something with the folder around an entry that is somewhere below this one.
func (f folder) reach(relative string, do func(parent folder, entry string) error) error {
	parts, at := strings.Split(filepath.Clean(relative), "/"), f
	for _, part := range parts[:len(parts)-1] {
		inner, err := at.enter(part)
		if at.File != f.File {
			_ = at.Close()
		}
		if err != nil {
			return err
		}
		at = inner
	}
	if at.File != f.File {
		defer at.Close()
	}
	return do(at, parts[len(parts)-1])
}

// hold opens an entry only to know which one it is. Whatever takes its name after that, the path of
// what is open leads to this one. It neither follows a link nor waits for the other end of a pipe.
func (f folder) hold(entry string) (*os.File, error) {
	fd, err := unix.Open(f.at(entry), unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: f.shown(entry), Err: err}
	}
	return os.NewFile(uintptr(fd), f.shown(entry)), nil
}

// at returns the path of an entry for the kernel. It stays short in a deep folder.
func (f folder) at(entry string) string { return fmt.Sprintf("/proc/self/fd/%d/%s", f.Fd(), entry) }

// shown returns the path of an entry for the user.
func (f folder) shown(entry string) string { return filepath.Join(f.name, entry) }

func (f folder) enter(entry string) (folder, error) {
	return open(f.at(entry), f.shown(entry), filepath.Join(f.relative, entry))
}

func (f folder) entries(except []string) ([]string, error) {
	names, err := f.Readdirnames(-1)
	slices.Sort(names)
	if f.relative == "" {
		names = slices.DeleteFunc(names, func(name string) bool { return slices.Contains(except, name) })
	}
	return names, err
}

func (f folder) stat(entry string) (status unix.Stat_t, err error) {
	if err = unix.Lstat(f.at(entry), &status); err != nil {
		err = &fs.PathError{Op: "lstat", Path: f.shown(entry), Err: err}
	}
	return status, err
}

// inode tells whether two names are the same file.
type inode struct{ device, number uint64 }

func inodeOf(status unix.Stat_t) inode {
	return inode{uint64(status.Dev), status.Ino} //nolint:unconvert // It is smaller on some processors.
}

func kindOf(status unix.Stat_t) uint32 { return status.Mode & unix.S_IFMT }

// weight is how many bytes there are to read in a file with holes.
func weight(status unix.Stat_t) uint64 {
	if kindOf(status) != unix.S_IFREG {
		return 0
	}
	return uint64(max(0, min(status.Size, status.Blocks*512)))
}

// Measure returns how much is in a folder.
func Measure(ctx context.Context, name string, except []string) (Size, error) {
	top, err := open(name, name, "")
	if err != nil {
		return Size{}, err
	}
	m := measurer{except: except, seen: map[inode]uint64{}}
	err = m.walk(ctx, top)
	for _, missing := range m.seen {
		if missing > 0 {
			m.size.Shared++
		}
	}
	return m.size, err
}

type measurer struct {
	except []string
	// seen has how many names of a file have not come yet.
	seen map[inode]uint64
	size Size
}

func (m *measurer) walk(ctx context.Context, dir folder) error {
	defer dir.Close()
	names, err := dir.entries(m.except)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		status, err := dir.stat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if status.Nlink > 1 && kindOf(status) != unix.S_IFDIR {
			if missing, ok := m.seen[inodeOf(status)]; ok {
				m.seen[inodeOf(status)] = missing - 1
				continue
			}
			m.seen[inodeOf(status)] = uint64(status.Nlink) - 1 //nolint:unconvert // It is smaller on some processors.
		}
		m.size.Files++
		m.size.Bytes += uint64(max(0, status.Blocks)) * 512
		if kindOf(status) != unix.S_IFDIR {
			continue
		}
		inner, err := dir.enter(name)
		if err == nil {
			err = m.walk(ctx, inner)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Quietly does something that leaves the disks to all others whenever they need them.
func Quietly(do func() error) error {
	done := make(chan error)
	go func() {
		// The thread ends together with this function, so nothing else gets its priority.
		runtime.LockOSThread()
		const (
			process   = 1
			idleClass = 3 << 13
		)
		_ = unix.Setpriority(unix.PRIO_PROCESS, unix.Gettid(), 19)
		_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, process, uintptr(unix.Gettid()), idleClass)
		done <- do()
	}()
	return <-done
}

// Flush writes all that is new to the disk of a folder.
func Flush(name string) error {
	dir, err := os.Open(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.Syncfs(int(dir.Fd()))
}
