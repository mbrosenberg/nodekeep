package files

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
)

// item is something that a walk has found. It is a name in a folder that is open.
type item struct {
	dir *os.File
	// base is the name in this folder, and path the way from where the walk has begun.
	base, path string
	kind       Kind
	stat       unix.Stat_t
}

// walk visits something, and everything in it, each folder before what it has. more are further
// rules for the way into a folder.
func walk(ctx context.Context, dir *os.File, base, name string, more uint64, visit func(item) error) error {
	return walkFrom(ctx, dir, base, name, more, 0, visit)
}

func walkFrom(ctx context.Context, dir *os.File, base, name string, more uint64, depth int, visit func(item) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > maxDepth {
		return errDeep
	}
	stat, err := statIn(dir, base)
	if err != nil {
		if depth > 0 && errors.Is(err, fs.ErrNotExist) {
			return nil // It has gone meanwhile.
		}
		return explain(err)
	}
	kind := kindOf(stat)
	if err := visit(item{dir, base, name, kind, stat}); err != nil || kind != Folder {
		return err
	}
	folder, err := openIn(dir, base, unix.O_RDONLY|unix.O_DIRECTORY, 0, more)
	if err != nil {
		if depth > 0 && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return explain(err)
	}
	defer folder.Close()
	names, err := folder.Readdirnames(-1)
	if err != nil {
		return explain(err)
	}
	slices.Sort(names)
	for _, child := range names {
		if err := walkFrom(ctx, folder, child, path.Join(name, child), more, depth+1, visit); err != nil {
			return err
		}
	}
	return nil
}

// Amount is how much something has in it.
type Amount struct {
	Files, Folders int
	Bytes          int64
	// Changed is when somebody has changed something in it the last time.
	Changed time.Time
}

// Measure counts what somebody wants to move or to remove. It refuses something with a part on
// another disk. If it is to go to another file system, also what cannot be copied.
func (p Place) Measure(ctx context.Context, name string, copied bool) (Amount, error) {
	var amount Amount
	dir, base, err := p.parent(name)
	if err != nil {
		return amount, err
	}
	defer dir.Close()
	err = walk(ctx, dir, base, base, unix.RESOLVE_NO_XDEV, func(found item) error {
		if changed := time.Unix(found.stat.Ctim.Unix()); changed.After(amount.Changed) {
			amount.Changed = changed
		}
		switch found.kind {
		case Folder:
			amount.Folders++
			return nil
		case Other:
			if copied {
				return fault.Newf("%s is a device, a socket, or a pipe. That cannot go to another disk.", found.path)
			}
		case File:
			amount.Bytes += found.stat.Size
		case Link:
		}
		amount.Files++
		return nil
	})
	return amount, err
}

// Remove removes something, and everything in it. It never leaves the file system.
func (p Place) Remove(ctx context.Context, name string) error {
	dir, base, err := p.parent(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	return explain(removeIn(ctx, dir, base, 0))
}

// RemoveEmpty removes a folder if nothing is in it.
func (p Place) RemoveEmpty(name string) error {
	dir, base, err := p.parent(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	return explain(failed("remove", base, unix.Unlinkat(int(dir.Fd()), base, unix.AT_REMOVEDIR)))
}

func removeIn(ctx context.Context, dir *os.File, base string, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > maxDepth {
		return errDeep
	}
	err := unix.Unlinkat(int(dir.Fd()), base, 0)
	if !errors.Is(err, unix.EISDIR) && !errors.Is(err, unix.EPERM) {
		return gone(failed("remove", base, err), depth)
	}
	folder, err := openIn(dir, base, unix.O_RDONLY|unix.O_DIRECTORY, 0, unix.RESOLVE_NO_XDEV)
	if err != nil {
		return gone(err, depth)
	}
	defer folder.Close()
	// An app can put something into the folder meanwhile.
	for range 3 {
		if _, err = folder.Seek(0, io.SeekStart); err != nil {
			return err
		}
		names, readErr := folder.Readdirnames(-1)
		if readErr != nil {
			return readErr
		}
		for _, name := range names {
			if err := removeIn(ctx, folder, name, depth+1); err != nil {
				return err
			}
		}
		if err = unix.Unlinkat(int(dir.Fd()), base, unix.AT_REMOVEDIR); !errors.Is(err, unix.ENOTEMPTY) {
			break
		}
	}
	return gone(failed("remove", base, err), depth)
}

// gone ignores that something in a folder is not there any more.
func gone(err error, depth int) error {
	if depth > 0 && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// OneStep reports whether something can go from one folder to another one without a copy, because
// both are on the same file system, which the kernel sees at the same place.
func (p Place) OneStep(folder string, to Place, target string) (bool, error) {
	from, err := p.folder(folder)
	if err != nil {
		return false, err
	}
	defer from.Close()
	into, err := to.folder(target)
	if err != nil {
		return false, err
	}
	defer into.Close()
	var one, two unix.Statx_t
	for file, stat := range map[*os.File]*unix.Statx_t{from: &one, into: &two} {
		if err := unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, stat); err != nil {
			return false, err
		}
	}
	return one.Mnt_id == two.Mnt_id && one.Dev_major == two.Dev_major && one.Dev_minor == two.Dev_minor, nil
}

// Move gives something another name, or another folder that it can reach in one step. It never
// replaces anything. If the folder belongs to somebody else than the one before, so does what has
// moved.
func (p Place) Move(ctx context.Context, name string, to Place, target string) error {
	from, base, err := p.parent(name)
	if err != nil {
		return err
	}
	defer from.Close()
	into, wanted, err := to.parent(target)
	if err != nil {
		return err
	}
	defer into.Close()
	if err := rename(from, base, into, wanted); err != nil {
		return explain(err)
	}
	return errors.Join(giveOver(ctx, from, into, wanted), into.Sync(), from.Sync())
}

// rename never replaces anything. Some file systems cannot promise that, so it looks before then.
func rename(from *os.File, name string, to *os.File, target string) error {
	err := unix.Renameat2(int(from.Fd()), name, int(to.Fd()), target, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) {
		if _, err := statIn(to, target); !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(err, failed("rename", target, unix.EEXIST))
		}
		err = unix.Renameat(int(from.Fd()), name, int(to.Fd()), target)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return failed("rename", name, err)
	}
	return failed("rename", target, err)
}

// giveOver gives something that has come into a folder to the owner of this folder, if the one
// before had another. Otherwise, the app there could not use it.
func giveOver(ctx context.Context, from, into *os.File, name string) error {
	before, err := from.Stat()
	if err != nil {
		return explain(err)
	}
	after, err := into.Stat()
	if err != nil {
		return explain(err)
	}
	uid, gid := owner.Of(after)
	if oldUID, oldGID := owner.Of(before); oldUID == uid && oldGID == gid {
		return nil
	}
	return walk(ctx, into, name, name, unix.RESOLVE_NO_XDEV, func(found item) error {
		if found.kind == Link || found.kind == Other {
			return nil
		}
		// The thing itself is open for that, so that nobody can put a link in its place.
		thing, err := openIn(found.dir, found.base, unix.O_PATH, 0, 0)
		if err != nil {
			return explain(gone(err, 1))
		}
		defer thing.Close()
		return explain(allowed(owner.SetOpen(int(thing.Fd()), uid, gid)))
	})
}

// CopyTo copies something to a draft in a folder of another place. progress gets how much has been
// written since the last time, and can end it with an error.
func (p Place) CopyTo(ctx context.Context, name string, to Place, folder, draft string, progress func(int64) error) error {
	from, base, err := p.parent(name)
	if err != nil {
		return err
	}
	defer from.Close()
	into, err := to.folder(folder)
	if err != nil {
		return err
	}
	defer into.Close()
	c := copying{ctx, progress, make([]byte, 1<<20)}
	if err := c.copyIn(from, base, into, draft, 0); err != nil {
		return explain(err)
	}
	return giveOver(ctx, from, into, draft)
}

type copying struct {
	ctx      context.Context
	progress func(int64) error
	buffer   []byte
}

func (c copying) copyIn(from *os.File, name string, into *os.File, target string, depth int) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if depth > maxDepth {
		return errDeep
	}
	stat, err := statIn(from, name)
	if err != nil {
		return gone(err, depth)
	}
	switch kindOf(stat) {
	case Folder:
		return c.copyFolder(from, name, into, target, depth)
	case File:
		return c.copyFile(from, name, into, target)
	case Link:
		// The link itself moves. Nothing follows it.
		where := make([]byte, unix.PathMax)
		n, err := unix.Readlinkat(int(from.Fd()), name, where)
		if err != nil {
			return failed("read", name, err)
		}
		if err := unix.Symlinkat(string(where[:n]), int(into.Fd()), target); err != nil {
			return failed("link", target, err)
		}
		if os.Geteuid() != 0 {
			return nil
		}
		return failed("link", target, allowed(unix.Fchownat(int(into.Fd()), target, int(stat.Uid), int(stat.Gid), unix.AT_SYMLINK_NOFOLLOW)))
	case Other:
	}
	return fault.Newf("%s is a device, a socket, or a pipe. That cannot go to another disk.", name)
}

func (c copying) copyFolder(from *os.File, name string, into *os.File, target string, depth int) error {
	folder, err := openIn(from, name, unix.O_RDONLY|unix.O_DIRECTORY, 0, unix.RESOLVE_NO_XDEV)
	if err != nil {
		return gone(err, depth)
	}
	defer folder.Close()
	info, err := folder.Stat()
	if err != nil {
		return err
	}
	if err := unix.Mkdirat(int(into.Fd()), target, 0o700); err != nil {
		return failed("mkdir", target, err)
	}
	made, err := openIn(into, target, unix.O_RDONLY|unix.O_DIRECTORY, 0, 0)
	if err != nil {
		return err
	}
	defer made.Close()
	names, err := folder.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, child := range names {
		if err := c.copyIn(folder, child, made, child, depth+1); err != nil {
			return err
		}
	}
	return errors.Join(dress(made, info, info.Mode()&(fs.ModePerm|fs.ModeSetgid|fs.ModeSticky)), setTime(made, info), made.Sync())
}

func (c copying) copyFile(from *os.File, name string, into *os.File, target string) error {
	source, info, err := regular(from, name, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer source.Close()
	file, err := openIn(into, target, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY, 0o600, 0)
	if err != nil {
		return err
	}
	_, err = io.CopyBuffer(writer{c, file}, source, c.buffer)
	return errors.Join(err, dress(file, info, info.Mode().Perm()), setTime(file, info), file.Sync(), file.Close())
}

// writer tells about each piece that it writes, and stops with the context.
type writer struct {
	c    copying
	file *os.File
}

func (w writer) Write(data []byte) (int, error) {
	if err := w.c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.file.Write(data)
	if err != nil {
		return n, err
	}
	return n, w.c.progress(int64(n))
}

func setTime(file *os.File, like fs.FileInfo) error {
	at := unix.NsecToTimespec(like.ModTime().UnixNano())
	return failed("change", file.Name(), unix.UtimesNanoAt(int(file.Fd()), "", []unix.Timespec{at, at}, unix.AT_EMPTY_PATH))
}

// Visit calls yield for each folder and each file of something, with its path below the folder that
// has it. Links, and what is no file, are left out. A file is open while yield runs.
func (p Place) Visit(ctx context.Context, name string, yield func(name string, info fs.FileInfo, file io.ReadSeeker) error) error {
	dir, base, err := p.parent(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	return walk(ctx, dir, base, base, 0, func(found item) error {
		if found.kind == Folder {
			folder, err := openIn(found.dir, found.base, unix.O_PATH|unix.O_DIRECTORY, 0, 0)
			if err != nil {
				return explain(gone(err, 1))
			}
			defer folder.Close()
			info, err := folder.Stat()
			if err != nil {
				return explain(err)
			}
			return yield(found.path, info, nil)
		}
		if found.kind != File || isDraft(found.base) {
			return nil
		}
		file, info, err := regular(found.dir, found.base, unix.O_RDONLY)
		if errors.Is(err, errNoFile) {
			return nil // It has gone meanwhile.
		}
		if err != nil {
			return err
		}
		defer file.Close()
		return yield(found.path, info, file)
	})
}
