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

// namesAtOnce is how many names of a folder are in memory at once. An app can make millions of them.
const namesAtOnce = 100

// eachName calls do for each name in a folder.
func eachName(ctx context.Context, folder *os.File, do func(name string) error) error {
	for {
		names, err := folder.Readdirnames(namesAtOnce)
		slices.Sort(names)
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := do(name); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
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
	return explain(eachName(ctx, folder, func(child string) error {
		return walkFrom(ctx, folder, child, path.Join(name, child), more, depth+1, visit)
	}))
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
	return explain(removeIn(ctx, dir, base))
}

// RemoveOld removes what is somewhere else by now. It keeps the files that somebody has changed after a
// time, and returns how many these are. Something that is not there any more is no error.
func (p Place) RemoveOld(ctx context.Context, name string, until time.Time) (kept int, err error) {
	dir, base, err := p.parent(name)
	if err != nil {
		return 0, ignoreGone(err)
	}
	defer dir.Close()
	r := removal{ctx: ctx, until: until, linked: map[uint64]bool{}}
	err = r.remove(dir, base, 0)
	return r.kept, explain(gone(err, 1))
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

// removal removes things.
type removal struct {
	ctx context.Context
	// until is after what time a change of a file keeps it. If it is zero, nothing does.
	until time.Time
	// linked are the files that have lost one of their names, which counts as a change of the others.
	linked map[uint64]bool
	kept   int
}

func removeIn(ctx context.Context, dir *os.File, base string) error {
	return (&removal{ctx: ctx}).remove(dir, base, 0)
}

// keeps reports whether something has to stay.
func (r *removal) keeps(dir *os.File, base string) (bool, error) {
	if r.until.IsZero() {
		return false, nil
	}
	stat, err := statIn(dir, base)
	if err != nil || kindOf(stat) == Folder {
		return false, err
	}
	if time.Unix(stat.Ctim.Unix()).After(r.until) && !r.linked[stat.Ino] {
		return true, nil
	}
	if stat.Nlink > 1 {
		r.linked[stat.Ino] = true
	}
	return false, nil
}

func (r *removal) remove(dir *os.File, base string, depth int) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if depth > maxDepth {
		return errDeep
	}
	if keep, err := r.keeps(dir, base); err != nil {
		return gone(err, depth)
	} else if keep {
		r.kept++
		return nil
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
	before := r.kept
	// An app can put something into the folder meanwhile.
	for range 3 {
		if _, err := folder.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := eachName(r.ctx, folder, func(name string) error { return r.remove(folder, name, depth+1) }); err != nil {
			return err
		}
		if r.kept > before {
			return nil
		}
		if err = unix.Unlinkat(int(dir.Fd()), base, unix.AT_REMOVEDIR); !errors.Is(err, unix.ENOTEMPTY) {
			break
		}
	}
	return gone(failed("remove", base, err), depth)
}

func ignoreGone(err error) error {
	if errors.Is(err, errNoFile) {
		return nil
	}
	return err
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

// Owners says whose files the things are that have moved.
type Owners int

const (
	// FitOwners gives the files that belong to the owner of the old folder to the one of the new
	// folder. Otherwise, the app there could not use them. All others stay as they are. So does
	// everything if something in it belongs to the new owner already: then an app has made it that way,
	// and nothing could tell later which files were whose.
	FitOwners Owners = iota
	// KeepOwners changes nothing.
	KeepOwners
	// BackOwners takes back what FitOwners has done, on the way back.
	BackOwners
)

// Move gives something another name, or another folder that it can reach in one step. It never
// replaces anything. given tells that some files have another owner now, also if there is an error.
func (p Place) Move(ctx context.Context, name string, to Place, target string, owners Owners) (given bool, err error) {
	from, base, err := p.parent(name)
	if err != nil {
		return false, err
	}
	defer from.Close()
	into, wanted, err := to.parent(target)
	if err != nil {
		return false, err
	}
	defer into.Close()
	if err := rename(from, base, into, wanted); err != nil {
		return false, explain(err)
	}
	given, err = giveOver(ctx, from, into, wanted, owners)
	return given, errors.Join(err, into.Sync(), from.Sync())
}

// Link gives a file a second name in another folder on the same file system. If that does not know such
// names, the file moves there.
func (p Place) Link(name string, to Place, target string) error {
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
	file, _, err := regular(from, base, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	err = unix.Linkat(int(from.Fd()), base, int(into.Fd()), wanted, 0)
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EMLINK) {
		return explain(rename(from, base, into, wanted))
	}
	return explain(errors.Join(failed("link", wanted, err), into.Sync()))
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

// giveOver changes the owners of something that has come from one folder into another one. given tells
// that it has begun to.
func giveOver(ctx context.Context, from, into *os.File, name string, owners Owners) (given bool, err error) {
	before, err := from.Stat()
	if err != nil {
		return false, explain(err)
	}
	after, err := into.Stat()
	if err != nil {
		return false, explain(err)
	}
	oldUID, oldGID := owner.Of(before)
	uid, gid := owner.Of(after)
	if owners == KeepOwners || oldUID == uid && oldGID == gid {
		return false, nil
	}
	if owners == FitOwners {
		mixed := false
		if err := walk(ctx, into, name, name, unix.RESOLVE_NO_XDEV, func(found item) error {
			mixed = mixed || int(found.stat.Uid) == uid && int(found.stat.Gid) == gid
			return nil
		}); err != nil || mixed {
			return false, err
		}
	}
	err = walk(ctx, into, name, name, unix.RESOLVE_NO_XDEV, func(found item) error {
		if found.kind == Link || found.kind == Other {
			return nil
		}
		// The thing itself is open for that, so that nobody can put a link in its place.
		thing, err := openIn(found.dir, found.base, unix.O_PATH, 0, 0)
		if err != nil {
			return explain(gone(err, 1))
		}
		defer thing.Close()
		info, err := thing.Stat()
		if err != nil {
			return explain(err)
		}
		if hasUID, hasGID := owner.Of(info); hasUID != oldUID || hasGID != oldGID {
			return nil
		}
		given = true
		return explain(allowed(owner.SetOpen(int(thing.Fd()), uid, gid)))
	})
	return given, err
}

// CopyTo copies something to a draft in a folder of another place. progress gets how much has been
// written since the last time, and can end it with an error. The copy is on the disk only after a
// Flush of the other place. given is as for Move.
func (p Place) CopyTo(ctx context.Context, name string, to Place, folder, draft string, owners Owners, progress func(int64) error) (given bool, err error) {
	from, base, err := p.parent(name)
	if err != nil {
		return false, err
	}
	defer from.Close()
	into, err := to.folder(folder)
	if err != nil {
		return false, err
	}
	defer into.Close()
	c := copying{ctx, progress, make([]byte, 1<<20)}
	if err := c.copyIn(from, base, into, draft, 0); err != nil {
		return false, explain(err)
	}
	return giveOver(ctx, from, into, draft, owners)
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
	if err := eachName(c.ctx, folder, func(child string) error { return c.copyIn(folder, child, made, child, depth+1) }); err != nil {
		return err
	}
	return errors.Join(dress(made, info, info.Mode()&(fs.ModePerm|fs.ModeSetgid|fs.ModeSticky)), setTime(made, info))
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
	return errors.Join(err, dress(file, info, info.Mode().Perm()), setTime(file, info), file.Close())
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
