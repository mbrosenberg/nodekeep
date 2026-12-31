// Package files reads and changes the files of disks and apps.
//
// The agent is root, and an app can change its own folders at any moment, also while the agent is
// at work there. So no step trusts a path. The kernel resolves each one below a folder that is
// already open, and refuses it if a link is in the way. What is read or changed after that is
// always the thing that is open, or a name in a folder that is open. A link is shown as one, and
// never followed. Nobody opens a device, a socket, or a pipe.
package files

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
)

const (
	// Drafts is how the names of files begin that Nodekeep has not finished. Nobody sees them.
	Drafts = ".nodekeep-"
	// maxText bounds a file that can be shown and edited.
	maxText = 512 << 10
	// maxName is how long a name can be on all file systems.
	maxName = 255
	// maxDepth bounds how deep a folder can be. Each level needs an open file.
	maxDepth = 500
	// below keeps the kernel in a folder, whatever links are there.
	below = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS
)

var (
	errNoFile = fault.Missing("There is no such file.")
	errPath   = fault.New("This is not the path of a file here.")
	errDeep   = fault.New("The folders in it are too deep.")
)

// Kind is what a name in a folder stands for.
type Kind int

// The kinds. Other is a device, a socket, a pipe, or something whose name is no text.
const (
	Other Kind = iota
	File
	Folder
	Link
)

// DraftOf returns the name of a draft. The same thing always gets the same one.
func DraftOf(thing string) string {
	sum := sha256.Sum256([]byte(thing))
	return Drafts + hex.EncodeToString(sum[:16])
}

// Place is a folder in which somebody may work.
type Place struct{ top *os.File }

// Open opens a folder of the node. root is where the files of the node are, which is somewhere else
// in tests only. The path must not have a link in it: an app can put one into a folder in which
// another app has its own.
func Open(root, folder string) (Place, error) {
	base, err := os.Open(root)
	if err != nil {
		return Place{}, err
	}
	defer base.Close()
	top, err := openIn(base, cmp.Or(strings.Trim(path.Clean(folder), "/"), "."), unix.O_RDONLY|unix.O_DIRECTORY, 0, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return Place{}, fault.Missing("There is no folder %s on the node.", folder)
	}
	return Place{top}, explain(err)
}

// OpenVolume opens the folder of a volume. Docker chooses its path, so it can have links in it.
func OpenVolume(folder string) (Place, error) {
	top, err := os.OpenFile(folder, unix.O_DIRECTORY, 0) //nolint:gosec // Only Docker says where its volumes are.
	if err != nil {
		return Place{}, fault.Newf("the files of the volume cannot be read: %w", err)
	}
	return Place{top}, nil
}

// Close ends the access to the place.
func (p Place) Close() error { return p.top.Close() }

// Clean returns a path below a place in the shortest form, which is empty for the place itself.
func Clean(name string) (string, error) {
	name = strings.Trim(path.Clean("/"+name), "/")
	if strings.ContainsRune(name, 0) || !utf8.ValidString(name) {
		return "", errPath
	}
	if slices.ContainsFunc(strings.Split(name, "/"), isDraft) {
		return "", errNoFile
	}
	return name, nil
}

// CheckName returns why something cannot get a name.
func CheckName(name string) error {
	switch {
	case name == "" || name == "." || name == ".." || strings.Contains(name, "/"):
		return fault.New("This is not a name. It must not be empty, and have no slash in it.")
	case !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl):
		return fault.New("The name has a character in it that nobody can see.")
	case len(name) > maxName:
		return fault.New("The name is too long.")
	case isDraft(name):
		return fault.Newf("Only Nodekeep uses names that begin with %s.", Drafts)
	}
	return nil
}

// openIn opens something below a folder. more are further rules for the way there.
func openIn(dir *os.File, name string, flags int, mode uint32, more uint64) (*os.File, error) {
	how := &unix.OpenHow{Flags: uint64(flags | unix.O_CLOEXEC | unix.O_NOFOLLOW), Mode: uint64(mode), Resolve: below | more}
	for tries := 0; ; tries++ {
		fd, err := unix.Openat2(int(dir.Fd()), name, how)
		if err == nil {
			return os.NewFile(uintptr(fd), name), nil
		}
		// The kernel gives up when somebody moves folders right now.
		if !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) || tries > 100 {
			return nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
	}
}

// explain turns an error of the file system into one for users.
func explain(err error) error {
	var known *fault.Error
	var problem *fs.PathError
	switch {
	case err == nil, errors.As(err, &known):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return errNoFile
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return fault.New("The disk is full.")
	case errors.Is(err, unix.EROFS):
		return fault.New("The node can only read this disk.")
	case errors.Is(err, unix.EIO):
		return fault.New("The disk cannot read or write this. It may be damaged.")
	case errors.Is(err, unix.ENOTEMPTY):
		return fault.New("The folder is not empty.")
	case !errors.As(err, &problem):
		return err
	}
	name := path.Base(problem.Path)
	switch {
	case errors.Is(err, unix.ELOOP):
		return fault.Newf("%s is a link, or a folder on the way there is one. Nodekeep does not follow links.", name)
	case errors.Is(err, unix.ENOTDIR):
		return fault.Newf("%s is not a folder.", name)
	case errors.Is(err, fs.ErrExist):
		return fault.Newf("There is something with the name %s already.", name)
	case errors.Is(err, unix.EXDEV):
		return fault.Newf("%s is on another disk.", name)
	case errors.Is(err, unix.ENAMETOOLONG):
		return fault.New("The name is too long.")
	}
	return fault.Newf("%s: %w", name, problem.Err)
}

func failed(op, name string, err error) error {
	if err == nil {
		return nil
	}
	return &fs.PathError{Op: op, Path: name, Err: err}
}

// folder opens a folder of the place.
func (p Place) folder(name string) (*os.File, error) {
	name, err := Clean(name)
	if err != nil {
		return nil, err
	}
	dir, err := openIn(p.top, cmp.Or(name, "."), unix.O_RDONLY|unix.O_DIRECTORY, 0, 0)
	return dir, explain(err)
}

// parent opens the folder that something is in, and returns the name that it has there.
func (p Place) parent(name string) (*os.File, string, error) {
	name, err := Clean(name)
	if err != nil {
		return nil, "", err
	}
	if name == "" {
		return nil, "", errPath
	}
	dir, err := p.folder(path.Dir(name))
	return dir, path.Base(name), err
}

func statIn(dir *os.File, name string) (unix.Stat_t, error) {
	var stat unix.Stat_t
	return stat, failed("stat", name, unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW))
}

func kindOf(stat unix.Stat_t) Kind {
	switch stat.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		return File
	case unix.S_IFDIR:
		return Folder
	case unix.S_IFLNK:
		return Link
	}
	return Other
}

// Entry is something in a folder.
type Entry struct {
	Name    string
	Kind    Kind
	Size    int64
	Changed time.Time
	// Text tells that it is a short text.
	Text bool
}

// Order is what a list is sorted by. The folders always come first.
type Order int

// The orders.
const (
	ByName Order = iota
	BySize
	ByTime
)

// Query says which part of a folder somebody wants to see.
type Query struct {
	Order      Order
	Descending bool
	// Search is a part of the names.
	Search string
	Limit  int
	// Hidden are names that are not shown.
	Hidden []string
}

// List returns what is in a folder, and how many there are.
func (p Place) List(ctx context.Context, name string, query Query) (entries []Entry, total int, err error) {
	dir, err := p.folder(name)
	if err != nil {
		return nil, 0, err
	}
	defer dir.Close()
	search := strings.ToLower(query.Search)
	if err := eachName(ctx, dir, func(name string) error {
		if isDraft(name) || slices.Contains(query.Hidden, name) || !strings.Contains(strings.ToLower(name), search) {
			return nil
		}
		stat, err := statIn(dir, name)
		if err != nil {
			return nil //nolint:nilerr // It has gone meanwhile.
		}
		entry := Entry{Name: name, Kind: kindOf(stat), Changed: time.Unix(stat.Mtim.Unix())}
		if entry.Kind == File {
			entry.Size = stat.Size
		}
		if !utf8.ValidString(name) {
			entry.Name, entry.Kind = strings.ToValidUTF8(name, "�"), Other
		}
		total++
		// An app can fill a folder with millions of files. Only those that somebody sees stay in memory.
		if entries = append(entries, entry); len(entries) >= 2*query.Limit+namesAtOnce {
			entries = query.first(entries)
		}
		return nil
	}); err != nil {
		return nil, 0, explain(err)
	}
	entries = query.first(entries)
	for i, entry := range entries {
		entries[i].Text = entry.Kind == File && entry.Size <= maxText && beginsWithText(dir, entry.Name)
	}
	return entries, total, nil
}

// first sorts entries, and returns as many of them as somebody wants to see.
func (q Query) first(entries []Entry) []Entry {
	direction := 1
	if q.Descending {
		direction = -1
	}
	slices.SortFunc(entries, func(a, b Entry) int {
		if a.Kind != b.Kind && (a.Kind == Folder || b.Kind == Folder) {
			if a.Kind == Folder {
				return -1
			}
			return 1
		}
		var by int
		switch q.Order {
		case BySize:
			by = cmp.Compare(a.Size, b.Size)
		case ByTime:
			by = a.Changed.Compare(b.Changed)
		case ByName:
		}
		return cmp.Or(direction*by, direction*cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name))
	})
	return entries[:min(len(entries), q.Limit)]
}

// noTexts are the ends of the names of files that nobody has to open to know that they are no
// text. A folder can have thousands of them.
var noTexts = []string{".7z", ".aac", ".avif", ".bin", ".bz2", ".db", ".flac", ".gif", ".gz", ".heic", ".ico", ".jpeg", ".jpg", ".m4a", ".mkv", ".mov", ".mp3", ".mp4", ".pdf", ".png", ".so", ".sqlite", ".sqlite3", ".webm", ".webp", ".xz", ".zip", ".zst"}

func beginsWithText(dir *os.File, name string) bool {
	if slices.Contains(noTexts, strings.ToLower(path.Ext(name))) {
		return false
	}
	file, _, err := regular(dir, name, unix.O_RDONLY)
	if err != nil {
		return false
	}
	defer file.Close()
	start := make([]byte, 512)
	n, err := io.ReadFull(file, start)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false
	}
	start = start[:n]
	// The last character can go on after what was read.
	for cut := 0; cut < utf8.UTFMax && n == 512 && !utf8.Valid(start); cut++ {
		start = start[:len(start)-1]
	}
	return isText(start)
}

func isText(content []byte) bool { return utf8.Valid(content) && !slices.Contains(content, 0) }

// regular opens a file in a folder. To open anything else could already do something, such as start
// the watchdog of the node, so it looks first at what is there, and then opens just that.
func regular(dir *os.File, name string, flags int) (*os.File, fs.FileInfo, error) {
	found, err := openIn(dir, name, unix.O_PATH, 0, 0)
	if err != nil {
		return nil, nil, explain(err)
	}
	defer found.Close()
	info, err := found.Stat()
	if err != nil {
		return nil, nil, explain(err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fault.Newf("%s is not a file.", name)
	}
	fd, err := unix.Open(fmt.Sprintf("/proc/self/fd/%d", found.Fd()), flags|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, explain(failed("open", name, err))
	}
	return os.NewFile(uintptr(fd), name), info, nil
}

// OpenFile opens a file for reading.
func (p Place) OpenFile(name string) (*os.File, fs.FileInfo, error) {
	dir, base, err := p.parent(name)
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	return regular(dir, base, unix.O_RDONLY)
}

// Text returns the content of a text file.
func (p Place) Text(name string) (string, error) {
	file, info, err := p.OpenFile(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if info.Size() > maxText {
		return "", fault.Newf("%s is too large to be shown.", path.Base(name))
	}
	content, err := io.ReadAll(io.LimitReader(file, maxText+1))
	if err != nil {
		return "", explain(err)
	}
	if len(content) > maxText {
		return "", fault.Newf("%s is too large to be shown.", path.Base(name))
	}
	if !isText(content) {
		return "", fault.Newf("%s is not a text.", path.Base(name))
	}
	return string(content), nil
}

// Find returns what is at a path. exists is false if nothing is there.
func (p Place) Find(name string) (entry Entry, exists bool, err error) {
	if name, err = Clean(name); err != nil {
		return Entry{}, false, err
	}
	if name == "" {
		return Entry{Kind: Folder}, true, nil
	}
	dir, base, err := p.parent(name)
	if errors.Is(err, errNoFile) {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, err
	}
	defer dir.Close()
	stat, err := statIn(dir, base)
	if errors.Is(err, fs.ErrNotExist) {
		return Entry{}, false, nil
	}
	return Entry{Name: base, Kind: kindOf(stat), Size: stat.Size, Changed: time.Unix(stat.Mtim.Unix())}, err == nil, explain(err)
}

// Size returns the size of a file, and refuses everything else. exists is false if nothing is
// there.
func (p Place) Size(name string) (size int64, exists bool, err error) {
	entry, exists, err := p.Find(name)
	if exists && entry.Kind != File {
		return 0, false, fault.Newf("%s is not a file.", cmp.Or(path.Base(name), "This"))
	}
	return entry.Size, exists, err
}

// Copy writes a file of the place to a new file outside, with the same owner and rights. It refuses
// one that is larger than a limit, also if it grows only now.
func (p Place) Copy(name, target string, limit int64) error {
	from, info, err := p.OpenFile(name)
	if err != nil {
		return err
	}
	defer from.Close()
	tooLarge := fault.Newf("%s has become too large to keep a copy of it.", path.Base(name))
	if info.Size() > limit {
		return tooLarge
	}
	to, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // The agent chooses the path.
	if err != nil {
		return err
	}
	written, err := io.Copy(to, io.LimitReader(from, limit+1))
	if written > limit {
		err = tooLarge
	}
	if err = errors.Join(err, dress(to, info, info.Mode().Perm()), to.Close()); err != nil {
		// A part of it is of no use, and the disk may be full.
		return errors.Join(err, os.Remove(target))
	}
	return nil
}

// dress gives a file the owner of another one, and rights.
func dress(file *os.File, like fs.FileInfo, mode fs.FileMode) error {
	uid, gid := owner.Of(like)
	return errors.Join(allowed(owner.SetOpen(int(file.Fd()), uid, gid)), allowed(file.Chmod(mode)))
}

// allowed ignores what a file system such as exFAT cannot do. Root may do it on all others.
func allowed(err error) error {
	if errors.Is(err, unix.EPERM) && os.Geteuid() == 0 {
		return nil
	}
	return err
}

// rightsIn returns the rights of a new file in a folder. Whoever may use the folder may use it.
func rightsIn(folder fs.FileInfo) fs.FileMode { return folder.Mode().Perm()&0o666 | 0o600 }

// Mkdir makes a folder with the owner and the rights of the one that it is in.
func (p Place) Mkdir(name string) error {
	dir, base, err := p.parent(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := failed("mkdir", base, unix.Mkdirat(int(dir.Fd()), base, 0o700)); err != nil {
		return explain(err)
	}
	made, err := dressFolder(dir, base)
	if err != nil {
		return err
	}
	return errors.Join(made.Close(), dir.Sync())
}

// MkdirAll is like Mkdir, but also makes the folders on the way. made is false if it exists already.
func (p Place) MkdirAll(name string) (made bool, err error) {
	if name, err = Clean(name); err != nil {
		return false, err
	}
	if _, exists, err := p.Find(name); err != nil || exists {
		if exists {
			_, err = p.folder(name)
		}
		return false, err
	}
	dir, err := folders(p.top, name)
	if err != nil {
		return false, err
	}
	return true, errors.Join(dir.Sync(), dir.Close())
}

// Space returns how large the file system is that a folder is on, and how much of it is free.
func (p Place) Space(folder string) (total, free uint64, err error) {
	dir, err := p.folder(folder)
	if err != nil {
		return 0, 0, err
	}
	defer dir.Close()
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &stat); err != nil {
		return 0, 0, err
	}
	size := uint64(stat.Bsize) //nolint:gosec // It is never negative.
	return stat.Blocks * size, stat.Bavail * size, nil
}

// Flush writes all that has changed on the file system of the place to its disk.
func (p Place) Flush() error {
	return explain(failed("write", p.top.Name(), unix.Syncfs(int(p.top.Fd()))))
}

// dressFolder gives a new folder the owner and the rights of the one that it is in, and returns it.
func dressFolder(dir *os.File, name string) (*os.File, error) {
	above, err := dir.Stat()
	if err != nil {
		return nil, explain(err)
	}
	made, err := openIn(dir, name, unix.O_RDONLY|unix.O_DIRECTORY, 0, 0)
	if err != nil {
		return nil, explain(err)
	}
	if err := dress(made, above, above.Mode()&(fs.ModePerm|fs.ModeSetgid)); err != nil {
		return nil, errors.Join(explain(err), made.Close())
	}
	return made, nil
}

// folders opens a folder below another one, and makes those on the way that do not exist.
func folders(dir *os.File, name string) (*os.File, error) {
	at, err := openIn(dir, ".", unix.O_RDONLY|unix.O_DIRECTORY, 0, 0)
	if err != nil {
		return nil, explain(err)
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." {
			continue
		}
		next, err := openIn(at, part, unix.O_RDONLY|unix.O_DIRECTORY, 0, 0)
		if errors.Is(err, fs.ErrNotExist) {
			if err = unix.Mkdirat(int(at.Fd()), part, 0o700); err == nil || errors.Is(err, unix.EEXIST) {
				next, err = dressFolder(at, part)
			}
		}
		_ = at.Close()
		if err != nil {
			return nil, explain(err)
		}
		at = next
	}
	return at, nil
}

// Write replaces a file in one step, or creates it. It keeps the owner and the rights. A new one
// gets those of like, or what fits its folder if like is nil.
func (p Place) Write(name string, content io.Reader, like fs.FileInfo) error {
	name, err := Clean(name)
	if err != nil {
		return err
	}
	if name == "" {
		return errPath
	}
	dir, err := folders(p.top, path.Dir(name))
	if err != nil {
		return err
	}
	defer dir.Close()
	base := path.Base(name)
	like, mode, err := lookOf(dir, base, like)
	if err != nil {
		return err
	}
	draft := DraftOf(base)
	_ = unix.Unlinkat(int(dir.Fd()), draft, 0)
	file, err := openIn(dir, draft, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY, 0o600, 0)
	if err != nil {
		return explain(err)
	}
	_, err = io.Copy(file, content)
	if err = errors.Join(err, dress(file, like, mode), file.Sync(), file.Close()); err == nil {
		err = failed("rename", base, unix.Renameat(int(dir.Fd()), draft, int(dir.Fd()), base))
	}
	if err != nil {
		_ = unix.Unlinkat(int(dir.Fd()), draft, 0)
		return explain(err)
	}
	return explain(dir.Sync())
}

// lookOf returns whose owner a file gets, and its rights: those of the file that it replaces, of
// like if that is not nil, or of its folder.
func lookOf(dir *os.File, name string, like fs.FileInfo) (fs.FileInfo, fs.FileMode, error) {
	before, info, err := regular(dir, name, unix.O_RDONLY)
	switch {
	case err == nil:
		return info, info.Mode().Perm(), before.Close()
	case !errors.Is(err, errNoFile):
		return nil, 0, err
	case like != nil:
		return like, like.Mode().Perm(), nil
	}
	folder, err := dir.Stat()
	if err != nil {
		return nil, 0, explain(err)
	}
	return folder, rightsIn(folder), nil
}
