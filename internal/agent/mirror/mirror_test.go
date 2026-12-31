package mirror

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/maphash"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func must(t *testing.T, errs ...error) {
	t.Helper()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, name, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(content), 0o644))
}

// accessList lets another user read a file or a folder, and gives its owner these rights.
func accessList(owner uint32) []byte {
	list := binary.LittleEndian.AppendUint32(nil, 2)
	for _, entry := range [][3]uint32{{1, owner, 0xffffffff}, {2, 4, 1234}, {4, 4, 0xffffffff}, {16, 4, 0xffffffff}, {32, 0, 0xffffffff}} {
		list = binary.LittleEndian.AppendUint16(list, uint16(entry[0]))
		list = binary.LittleEndian.AppendUint16(list, uint16(entry[1]))
		list = binary.LittleEndian.AppendUint32(list, entry[2])
	}
	return list
}

// example makes a folder with everything that is hard to copy.
func example(t *testing.T) Mirror {
	t.Helper()
	top := t.TempDir()
	from := filepath.Join(top, "from")
	write(t, from+"/a/one.txt", "one")
	write(t, from+"/a/b/two.txt", "two")
	write(t, from+"/a/empty", "")
	write(t, from+"/run.sh", "#!/bin/sh")
	write(t, from+"/list.txt", "for one more")
	sparse, err := os.Create(from + "/sparse")
	must(t, err)
	_, err = sparse.WriteAt([]byte("far away"), 64<<20)
	must(t, err, sparse.Truncate(80<<20), sparse.Close())
	must(t,
		os.Link(from+"/a/one.txt", from+"/again.txt"),
		os.Symlink("../nowhere", from+"/a/link"),
		unix.Mkfifo(from+"/pipe", 0o620),
		os.Chmod(from+"/run.sh", 0o751|fs.ModeSetuid),
		unix.Setxattr(from+"/a/one.txt", "user.color", []byte("green"), 0),
		unix.Setxattr(from+"/list.txt", "system.posix_acl_access", accessList(6), 0),
		unix.Setxattr(from+"/a", "system.posix_acl_default", accessList(7), 0),
	)
	if os.Getuid() == 0 {
		must(t, os.Lchown(from+"/a/b/two.txt", 1001, 1002), os.Lchown(from+"/a/link", 1001, 1002), os.Lchown(from+"/run.sh", 1001, 1002), os.Chmod(from+"/run.sh", 0o751|fs.ModeSetuid))
	}
	past := time.Date(2020, 5, 17, 8, 30, 0, 123456789, time.UTC)
	for _, name := range []string{"a/one.txt", "a/b", "a", "run.sh", "sparse", "pipe"} {
		must(t, os.Chtimes(filepath.Join(from, name), past, past))
	}
	return Mirror{From: from, To: filepath.Join(top, "to")}
}

func (m Mirror) both(t *testing.T) uint64 {
	t.Helper()
	written, err := m.Sync(t.Context())
	must(t, err, m.Compare(t.Context()))
	return written
}

func TestSyncCopiesEverything(t *testing.T) {
	m := example(t)
	var done uint64
	m.Progress = func(bytes uint64) { done += bytes }
	written, err := m.Sync(t.Context())
	must(t, err)
	if written == 0 || written > 1<<20 || done != written {
		t.Errorf("copied %d bytes, and told about %d", written, done)
	}
	must(t, m.Compare(t.Context()))
	size, err := Measure(t.Context(), m.To, nil)
	if err != nil || size.Bytes > 1<<20 || size.Files != 10 || size.Shared != 0 {
		t.Errorf("the copy has %+v (%v)", size, err)
	}
	if written := m.both(t); written != 0 {
		t.Errorf("wrote %d bytes again", written)
	}
}

func TestSyncFollowsChanges(t *testing.T) {
	m := example(t)
	m.both(t)
	m.Trusted = time.Now().Add(-time.Hour)
	one := m.From + "/a/one.txt"
	info, err := os.Stat(m.From + "/list.txt")
	must(t, err)
	must(t, os.Remove(m.From+"/a/empty"), os.Mkdir(m.From+"/a/empty", 0o700), os.RemoveAll(m.From+"/a/b"),
		os.Remove(m.From+"/a/link"), os.Symlink("elsewhere", m.From+"/a/link"),
		os.Remove(m.From+"/again.txt"), os.Link(m.From+"/run.sh", m.From+"/again.txt"),
		unix.Removexattr(one, "user.color"), os.Truncate(m.From+"/sparse", 70<<20))
	write(t, m.From+"/new/file.txt", "new")
	// Neither its size nor its time tells that this one is another.
	write(t, m.From+"/list.txt", "for one less")
	must(t, os.Chtimes(m.From+"/list.txt", info.ModTime(), info.ModTime()))
	if m.both(t) == 0 {
		t.Error("nothing was copied")
	}
	if content, err := os.ReadFile(m.To + "/list.txt"); string(content) != "for one less" {
		t.Errorf("the copy has %q (%v)", content, err)
	}
}

func TestSyncLeavesOutWhatIsNoPart(t *testing.T) {
	m := example(t)
	write(t, m.From+"/lost+found/x", "x")
	write(t, m.To+"/nodekeep/y", "y")
	m.Except = []string{"lost+found", "nodekeep"}
	m.both(t)
	if _, err := os.Stat(m.To + "/lost+found"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("copied what is no part: %v", err)
	}
	if _, err := os.Stat(m.To + "/nodekeep/y"); err != nil {
		t.Error(err)
	}
}

func TestLinksOutside(t *testing.T) {
	m := example(t)
	m.From += "/a"
	size, err := Measure(t.Context(), m.From, nil)
	if err != nil || size.Shared != 1 {
		t.Errorf("found %+v (%v)", size, err)
	}
	m.both(t)
}

func TestCompareFindsEachDifference(t *testing.T) {
	for what, change := range map[string]func(to string) error{
		"another content": func(to string) error {
			return keepingTime(to+"/a/one.txt", func(f string) error { return os.WriteFile(f, []byte("ONE"), 0o644) })
		},
		"another size": func(to string) error {
			return keepingTime(to+"/a/one.txt", func(f string) error { return os.Truncate(f, 2) })
		},
		"another time":     func(to string) error { return os.Chtimes(to+"/run.sh", time.Now(), time.Now()) },
		"other rights":     func(to string) error { return os.Chmod(to+"/run.sh", 0o700) },
		"other attributes": func(to string) error { return unix.Setxattr(to+"/run.sh", "user.color", []byte("red"), 0) },
		"another place to which it leads": func(to string) error {
			return keepingTime(to+"/a", func(string) error { return relink(to + "/a/link") })
		},
		"other files in it": func(to string) error { return os.Remove(to + "/pipe") },
		"other names": func(to string) error {
			return keepingTime(to, func(string) error { return separate(to + "/again.txt") })
		},
	} {
		t.Run(what, func(t *testing.T) {
			m := example(t)
			m.both(t)
			must(t, change(m.To))
			var different *DifferentError
			if err := m.Compare(t.Context()); !errors.As(err, &different) || different.What != what {
				t.Errorf("got %v", err)
			}
			m.both(t)
		})
	}
}

func keepingTime(name string, change func(string) error) error {
	info, err := os.Stat(name)
	return errors.Join(err, change(name), os.Chtimes(name, info.ModTime(), info.ModTime()))
}

func relink(name string) error {
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	owner := info.Sys().(*syscall.Stat_t)
	when := unix.NsecToTimespec(info.ModTime().UnixNano())
	return errors.Join(os.Remove(name), os.Symlink("../n0where", name), os.Lchown(name, int(owner.Uid), int(owner.Gid)),
		unix.UtimesNanoAt(unix.AT_FDCWD, name, []unix.Timespec{when, when}, unix.AT_SYMLINK_NOFOLLOW))
}

// separate makes a file of its own from another name of one.
func separate(name string) error {
	info, err := os.Stat(name)
	if err != nil {
		return err
	}
	content, err := os.ReadFile(name)
	return errors.Join(err, os.Remove(name), os.WriteFile(name, content, info.Mode()), os.Chtimes(name, info.ModTime(), info.ModTime()))
}

// failing is a disk that cannot read some files.
func failing(names ...string) func(*os.File, []byte, int64) (int, error) {
	return func(file *os.File, data []byte, at int64) (int, error) {
		if slices.ContainsFunc(names, func(name string) bool { return strings.HasSuffix(file.Name(), name) }) {
			return 0, &fs.PathError{Op: "read", Path: file.Name(), Err: unix.EIO}
		}
		return file.ReadAt(data, at)
	}
}

func TestSyncNamesFilesThatCannotBeRead(t *testing.T) {
	m := example(t)
	m.Read = failing("/two.txt", "/list.txt")
	_, err := m.Sync(t.Context())
	var unreadable *UnreadableError
	if !errors.As(err, &unreadable) || !errors.Is(err, unix.EIO) || unreadable.More || !slices.Equal(unreadable.Files, []string{m.From + "/a/b/two.txt", m.From + "/list.txt"}) {
		t.Fatalf("got %v", err)
	}
	if content, err := os.ReadFile(m.To + "/run.sh"); err != nil || !bytes.HasPrefix(content, []byte("#!")) {
		t.Errorf("did not copy the rest: %v", err)
	}
	for _, name := range strings.Split("abcdefghijklmn", "") {
		write(t, m.From+"/bad/"+name, name)
	}
	m.Read = failing(strings.Split("/bad/a /bad/b /bad/c /bad/d /bad/e /bad/f /bad/g /bad/h /bad/i /bad/j /bad/k", " ")...)
	if _, err = m.Sync(t.Context()); !errors.As(err, &unreadable) || !unreadable.More || len(unreadable.Files) != maxUnreadable {
		t.Errorf("a disk with many errors gives %v", err)
	}
	m.Read = failing("/one.txt")
	if err := m.Compare(t.Context()); !errors.As(err, &unreadable) && !strings.Contains(err.Error(), "other files") {
		t.Errorf("the comparison gives %v", err)
	}
}

func TestSyncWhileFilesChange(t *testing.T) {
	m := example(t)
	m.Live = true
	ended, stop := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for i := 0; ended.Err() == nil; i++ {
			name := m.From + "/busy/" + string(rune('a'+i%26))
			_ = os.MkdirAll(name, 0o755)
			_ = os.WriteFile(name+"/log", bytes.Repeat([]byte("x"), i%5000), 0o600)
			_ = os.WriteFile(m.From+"/log", bytes.Repeat([]byte("y"), i%70000), 0o600)
			_ = os.RemoveAll(m.From + "/busy/" + string(rune('a'+(i+13)%26)))
		}
	}()
	for range 20 {
		if _, err := m.Sync(t.Context()); err != nil {
			t.Errorf("a pass gives %v", err)
		}
	}
	stop()
	<-stopped
	m.Live = false
	m.both(t)
}

func TestSyncEnds(t *testing.T) {
	m := example(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Sync(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if err := Quietly(func() error { _, err := m.Sync(t.Context()); return err }); err != nil {
		t.Error(err)
	}
	must(t, Flush(m.To), m.Compare(t.Context()))
}

func inodeAt(t *testing.T, name string) uint64 {
	t.Helper()
	info, err := os.Lstat(name)
	must(t, err)
	return info.Sys().(*syscall.Stat_t).Ino
}

func TestSyncTakesWhatIsTheSameFromAnOlderCopy(t *testing.T) {
	m := example(t)
	older := m
	older.both(t)
	m.Base, m.To = m.To, m.To+"-new"
	before := Mirror{From: m.Base, To: m.Base + "-untouched"}
	before.both(t)
	write(t, m.From+"/a/one.txt", "ONE") // It has another name too.
	must(t, os.Chmod(m.From+"/sparse", 0o600), os.Remove(m.From+"/a/empty"), os.Mkdir(m.From+"/a/empty", 0o755))
	write(t, m.From+"/late.txt", "late")
	m.Trusted = time.Now().Add(-time.Hour)
	m.both(t)
	if inodeAt(t, m.To+"/a/b/two.txt") != inodeAt(t, m.Base+"/a/b/two.txt") {
		t.Error("copied a file that is in the older copy")
	}
	// What changes after that is not a change of the older copy.
	must(t, os.Chmod(m.From+"/a/b/two.txt", 0o600), unix.Setxattr(m.From+"/run.sh", "user.color", []byte("red"), 0),
		os.Chtimes(m.From+"/list.txt", time.Now(), time.Now()), os.WriteFile(m.From+"/a/one.txt", []byte("two"), 0o644))
	m.both(t)
	m.both(t)
	must(t, before.Compare(t.Context()))
}

// TestSyncSeparatesFilesOfAnOlderCopy has one file with two names there, and two files here.
func TestSyncSeparatesFilesOfAnOlderCopy(t *testing.T) {
	m := example(t)
	m.both(t)
	m.Base, m.To = m.To, m.To+"-new"
	must(t, keepingTime(m.From, func(from string) error { return separate(from + "/again.txt") }))
	m.both(t)
}

// TestNoLinkLeadsAway has a link on the way to the copy and to the original.
func TestNoLinkLeadsAway(t *testing.T) {
	m := example(t)
	disk, others := t.TempDir(), t.TempDir()
	must(t, os.Symlink(others, disk+"/kept"), os.Mkdir(others+"/photos", 0o755))
	write(t, others+"/photos/theirs", "theirs")
	m.To, m.ToTop = disk+"/kept/photos", disk
	if _, err := m.Sync(t.Context()); err == nil {
		t.Error("copied to where a link leads")
	}
	if err := m.Compare(t.Context()); err == nil || errors.As(err, new(*DifferentError)) {
		t.Errorf("the comparison gives %v", err)
	}
	if left, err := os.ReadDir(others + "/photos"); err != nil || len(left) != 1 {
		t.Errorf("the others have %v (%v)", left, err)
	}
	m = Mirror{From: disk + "/kept/photos", FromTop: disk, To: t.TempDir() + "/copy"}
	if _, err := m.Sync(t.Context()); err == nil {
		t.Error("copied from where a link leads")
	}
	real := example(t)
	must(t, os.MkdirAll(disk+"/new/deep", 0o755))
	real.To, real.ToTop, real.FromTop = disk+"/new/deep/photos", disk, filepath.Dir(real.From)
	real.both(t)
	must(t, real.Compare(t.Context()))

	// The administrator can have put the folder of Docker somewhere else.
	other := t.TempDir() + "/docker"
	must(t, os.Symlink(disk, other))
	for _, to := range []string{other + "/linked", other + "/new/deep/photos"} {
		real.To, real.ToTop = to, other
		real.both(t)
	}
	whole := example(t)
	must(t, os.Mkdir(disk+"/whole", 0o755), os.Symlink(disk+"/whole", other+"-whole"))
	whole.To, whole.ToTop = other+"-whole", other+"-whole"
	whole.both(t)
}

// TestMetadataStaysWithTheCopy replaces a copy with a link before it gets its owner and its rights.
func TestMetadataStaysWithTheCopy(t *testing.T) {
	top := t.TempDir()
	write(t, top+"/from", "from")
	write(t, top+"/copy", "copy")
	write(t, top+"/theirs", "theirs")
	must(t, os.Chmod(top+"/from", 0o777), unix.Setxattr(top+"/from", "user.color", []byte("red"), 0))
	dir, err := open(top, top, "")
	must(t, err)
	defer dir.Close()
	status, err := dir.stat("from")
	must(t, err)
	copied, err := dir.hold("copy")
	must(t, err)
	defer copied.Close()
	must(t, os.Rename(top+"/copy", top+"/moved"), os.Symlink("theirs", top+"/copy"))
	must(t, setMetadata(dir, "from", copied, status))
	if info, err := os.Stat(top + "/theirs"); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("the file of the others has %v (%v)", info.Mode(), err)
	}
	if info, err := os.Stat(top + "/moved"); err != nil || info.Mode().Perm() != 0o777 {
		t.Errorf("the copy has %v (%v)", info.Mode(), err)
	}
	if err := setMetadataOf(dir, dir, "copy", status); err == nil {
		t.Error("gave a link the rights of a file")
	}
}

// TestComparedReadsWhatTheComparisonDoesNot moves an old file while nothing else changes, so that
// only its folder is new.
func TestComparedReadsWhatTheComparisonDoesNot(t *testing.T) {
	m := example(t)
	m.both(t)
	must(t, os.Rename(m.From+"/a", m.From+"/z"))
	m.Trusted, m.Compared = time.Now().Add(time.Hour), true
	from, to, s := syncerOf(t, m)
	must(t, s.folder(t.Context(), from, to, folder{}))
	if len(s.batch) == 0 {
		t.Error("nobody reads the copies of the files in it")
	}
	m.Trusted = time.Time{}
	must(t, os.RemoveAll(m.To), os.Mkdir(m.To, 0o755))
	from, to, s = syncerOf(t, m)
	must(t, s.folder(t.Context(), from, to, folder{}))
	if len(s.batch) != 0 {
		t.Errorf("%d files are read twice", len(s.batch))
	}
}

func syncerOf(t *testing.T, m Mirror) (from, to folder, s *syncer) {
	t.Helper()
	from, err := openBelow("", m.From)
	must(t, err)
	to, err = m.makeCopy()
	must(t, err)
	t.Cleanup(func() { _ = to.Close() })
	return from, to, &syncer{Mirror: m, top: to, links: map[inode]string{}, claimed: map[inode]inode{}, seed: maphash.MakeSeed(), buffer: make([]byte, piece), other: make([]byte, piece)}
}
