package mirror

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

const (
	piece = 1 << 20
	// So much is written before the disk has to give it back for a comparison. Until then, it is in
	// memory only, and would always be right.
	batchBytes = 512 << 20
	batchFiles = 4096
)

// Sync makes the copy like the original, and returns how many bytes it has written. What it writes,
// it reads again from the disk. An error of the original is an [UnreadableError] with all files
// that it is about, and everything else is copied then.
func (m Mirror) Sync(ctx context.Context) (written uint64, err error) {
	from, err := open(m.From, m.From, "")
	if err != nil {
		return 0, err
	}
	if err := os.Mkdir(m.To, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return 0, errors.Join(err, from.Close())
	}
	to, err := open(m.To, m.To, "")
	if err != nil {
		return 0, errors.Join(err, from.Close())
	}
	defer to.Close()
	s := syncer{Mirror: m, top: to, links: map[inode]string{}, claimed: map[inode]inode{}, seed: maphash.MakeSeed(), buffer: make([]byte, piece), other: make([]byte, piece)}
	if err := s.folder(ctx, from, to); err != nil {
		return s.written, err
	}
	if err := s.check(ctx); err != nil {
		return s.written, err
	}
	if len(s.unreadable.Files) > 0 {
		return s.written, &s.unreadable
	}
	return s.written, nil
}

type syncer struct {
	Mirror
	top folder
	// links are where the copies of files with several names are, and claimed which file of the
	// original has a file of the copy.
	links   map[inode]string
	claimed map[inode]inode

	seed          maphash.Seed
	buffer, other []byte
	written       uint64
	unreadable    UnreadableError

	batch     []writtenFile
	batchSize uint64
}

// span is a part of a file without holes.
type span struct{ start, end int64 }

// writtenFile is a file that still has to be compared with what was read.
type writtenFile struct {
	relative string
	spans    []span
	sum      uint64
}

// readError marks an error of the original.
type readError struct{ error }

func (e readError) Unwrap() error { return e.error }

// note collects files that the disk cannot read. It returns an error if the run has to end.
func (s *syncer) note(name string, err error) error {
	var reading readError
	switch {
	case err == nil:
		return nil
	case s.Live && errors.Is(err, fs.ErrNotExist):
		return nil // The next run sees what has become of it.
	case !errors.As(err, &reading):
		return err
	}
	s.unreadable.Files, s.unreadable.cause = append(s.unreadable.Files, name), reading.error
	if len(s.unreadable.Files) < maxUnreadable {
		return nil
	}
	s.unreadable.More = true
	return &s.unreadable
}

// folder makes one folder like the other, and closes the original.
func (s *syncer) folder(ctx context.Context, from, to folder) error {
	defer from.Close()
	var status unix.Stat_t
	if err := unix.Fstat(int(from.Fd()), &status); err != nil {
		return readError{err}
	}
	names, err := from.entries(s.Except)
	if err != nil {
		if err := s.note(from.name, readError{err}); err != nil {
			return err
		}
	}
	there, err := to.entries(s.Except)
	if err != nil {
		return err
	}
	for _, name := range there {
		if _, found := slices.BinarySearch(names, name); !found {
			if err := os.RemoveAll(to.at(name)); err != nil {
				return err
			}
		}
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.note(from.shown(name), s.entry(ctx, from, to, name)); err != nil {
			return err
		}
	}
	return setMetadata(from.at("."), to.at("."), status)
}

func (s *syncer) entry(ctx context.Context, from, to folder, name string) error {
	status, err := from.stat(name)
	if err != nil {
		return readError{err}
	}
	there, err := to.stat(name)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if exists && (kindOf(there) != kindOf(status) || there.Rdev != status.Rdev) {
		if err := os.RemoveAll(to.at(name)); err != nil {
			return err
		}
		exists = false
	}
	if kindOf(status) == unix.S_IFDIR {
		if !exists {
			if err := os.Mkdir(to.at(name), 0o700); err != nil {
				return err
			}
		}
		inner, err := from.enter(name)
		if err != nil {
			return readError{err}
		}
		target, err := to.enter(name)
		if err != nil {
			return errors.Join(err, inner.Close())
		}
		defer target.Close()
		return s.folder(ctx, inner, target)
	}
	relative := filepath.Join(to.relative, name)
	if status.Nlink > 1 {
		if first, ok := s.links[inodeOf(status)]; ok {
			return s.link(first, to, name, there, exists)
		}
	}
	if exists && there.Nlink > 1 {
		if owner, ok := s.claimed[inodeOf(there)]; status.Nlink == 1 || ok && owner != inodeOf(status) {
			// It belongs to other names of the copy, but not to those of the original.
			if err := os.Remove(to.at(name)); err != nil {
				return err
			}
			exists = false
		}
	}
	if kindOf(status) == unix.S_IFREG {
		err = s.file(ctx, from, to, name, status, there, exists)
	} else {
		err = special(from, to, name, status, exists)
	}
	if err != nil || status.Nlink == 1 {
		return err
	}
	if there, err = to.stat(name); err != nil {
		return err
	}
	s.links[inodeOf(status)], s.claimed[inodeOf(there)] = relative, inodeOf(status)
	return nil
}

// link gives a file of the copy another name.
func (s *syncer) link(first string, to folder, name string, there unix.Stat_t, exists bool) error {
	target, err := s.top.stat(first)
	if err != nil {
		return err
	}
	if exists && inodeOf(there) == inodeOf(target) {
		return nil
	}
	if exists {
		if err := os.Remove(to.at(name)); err != nil {
			return err
		}
	}
	return os.Link(s.top.at(first), to.at(name))
}

// special copies what is neither a file nor a folder.
func special(from, to folder, name string, status unix.Stat_t, exists bool) error {
	if kindOf(status) != unix.S_IFLNK {
		if !exists {
			if err := unix.Mknod(to.at(name), status.Mode, int(status.Rdev)); err != nil { //nolint:gosec // The kernel has said it.
				return fmt.Errorf("make %s: %w", to.shown(name), err)
			}
		}
		return setMetadata(from.at(name), to.at(name), status)
	}
	leads, err := os.Readlink(from.at(name))
	if err != nil {
		return readError{err}
	}
	if exists {
		if now, err := os.Readlink(to.at(name)); err != nil || now != leads {
			if err := os.Remove(to.at(name)); err != nil {
				return err
			}
			exists = false
		}
	}
	if !exists {
		if err := os.Symlink(leads, to.at(name)); err != nil {
			return err
		}
	}
	return setMetadata(from.at(name), to.at(name), status)
}

func (s *syncer) file(ctx context.Context, from, to folder, name string, status, there unix.Stat_t, exists bool) error {
	source, err := from.open(name)
	if err != nil {
		return readError{err}
	}
	defer source.Close()
	// It can be another one than a moment ago.
	if err := unix.Fstat(int(source.Fd()), &status); err != nil {
		return readError{err}
	}
	if kindOf(status) != unix.S_IFREG {
		return fs.ErrNotExist
	}
	if exists {
		same := status.Size == there.Size && sameTime(status.Mtim, there.Mtim)
		if same && !time.Unix(status.Ctim.Unix()).Before(s.Trusted) {
			if same, err = s.sameContent(ctx, source, to, name); err != nil {
				return err
			}
		} else if same {
			s.done(weight(status))
		}
		if same {
			return setMetadata(from.at(name), to.at(name), status)
		}
		if err := os.Remove(to.at(name)); err != nil {
			return err
		}
	}
	target, err := to.openFile(name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	copied, err := s.content(ctx, source, target, status.Size)
	if err := errors.Join(err, target.Close()); err != nil {
		return err
	}
	if err := setMetadata(from.at(name), to.at(name), status); err != nil {
		return err
	}
	copied.relative = filepath.Join(to.relative, name)
	s.batch = append(s.batch, copied)
	if s.batchSize < batchBytes && len(s.batch) < batchFiles {
		return nil
	}
	return s.check(ctx)
}

func (f folder) open(entry string) (*os.File, error) { return f.openFile(entry, unix.O_RDONLY, 0) }

// openFile opens a file, but follows no link and waits for nobody.
func (f folder) openFile(entry string, flags int, mode uint32) (*os.File, error) {
	fd, err := unix.Open(f.at(entry), flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: f.shown(entry), Err: err}
	}
	return os.NewFile(uintptr(fd), f.shown(entry)), nil
}

// next returns the next part of a file that has data, or false behind the last one.
func next(file *os.File, from, size int64) (span, bool, error) {
	if from >= size {
		return span{}, false, nil
	}
	start, err := unix.Seek(int(file.Fd()), from, unix.SEEK_DATA)
	switch {
	case errors.Is(err, unix.ENXIO):
		return span{}, false, nil
	case errors.Is(err, unix.EINVAL): // This file system does not know what a hole is.
		return span{from, size}, true, nil
	case err != nil:
		return span{}, false, err
	case start >= size:
		return span{}, false, nil
	}
	end, err := unix.Seek(int(file.Fd()), start, unix.SEEK_HOLE)
	if errors.Is(err, unix.ENXIO) { // It has become shorter.
		return span{}, false, nil
	}
	return span{start, min(end, size)}, true, err
}

// content copies what is in a file.
func (s *syncer) content(ctx context.Context, source, target *os.File, size int64) (writtenFile, error) {
	var copied writtenFile
	var sum maphash.Hash
	sum.SetSeed(s.seed)
	if err := target.Truncate(size); err != nil {
		return copied, err
	}
	for at := int64(0); ; {
		part, more, err := next(source, at, size)
		if err != nil {
			return copied, readError{err}
		}
		if !more {
			break
		}
		for at = part.start; at < part.end; {
			if err := ctx.Err(); err != nil {
				return copied, err
			}
			count, err := s.read(source, s.buffer[:min(piece, part.end-at)], at)
			if count == 0 && errors.Is(err, io.EOF) { // It has become shorter.
				part.end, size = at, at
				break
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return copied, readError{err}
			}
			if _, err := target.WriteAt(s.buffer[:count], at); err != nil {
				return copied, err
			}
			_, _ = sum.Write(s.buffer[:count])
			at += int64(count)
			s.written, s.batchSize = s.written+uint64(count), s.batchSize+uint64(count)
			s.done(uint64(count))
		}
		copied.spans = append(copied.spans, part)
	}
	copied.sum = sum.Sum64()
	return copied, nil
}

// check reads what was written since the last time, and compares it with what the original has
// said.
func (s *syncer) check(ctx context.Context) error {
	if len(s.batch) == 0 {
		return nil
	}
	if err := unix.Syncfs(int(s.top.Fd())); err != nil {
		return err
	}
	for _, copied := range s.batch {
		file, err := s.top.open(copied.relative)
		if err != nil {
			return err
		}
		err = s.checkFile(ctx, file, copied)
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
	}
	s.batch, s.batchSize = nil, 0
	return nil
}

func (s *syncer) checkFile(ctx context.Context, file *os.File, copied writtenFile) error {
	forget(file)
	var sum maphash.Hash
	sum.SetSeed(s.seed)
	for _, part := range copied.spans {
		for at := part.start; at < part.end; {
			if err := ctx.Err(); err != nil {
				return err
			}
			count, err := file.ReadAt(s.buffer[:min(piece, part.end-at)], at)
			if count == 0 {
				return errors.Join(err, &DifferentError{s.top.shown(copied.relative), "another content"})
			}
			_, _ = sum.Write(s.buffer[:count])
			at += int64(count)
		}
	}
	if sum.Sum64() != copied.sum {
		return &DifferentError{s.top.shown(copied.relative), "another content"}
	}
	return nil
}

// forget lets the kernel read a file from the disk again.
func forget(file *os.File) { _ = unix.Fadvise(int(file.Fd()), 0, 0, unix.FADV_DONTNEED) }

// sameContent compares a file with its copy, byte by byte.
func (s *syncer) sameContent(ctx context.Context, source *os.File, to folder, name string) (bool, error) {
	target, err := to.open(name)
	if err != nil {
		return false, err
	}
	defer target.Close()
	return s.equal(ctx, source, target, s.buffer, s.other)
}

// equal reports whether two files have the same content. Holes are like zeros.
func (m Mirror) equal(ctx context.Context, source, target *os.File, one, two []byte) (bool, error) {
	var status, there unix.Stat_t
	if err := errors.Join(unix.Fstat(int(source.Fd()), &status), unix.Fstat(int(target.Fd()), &there)); err != nil {
		return false, err
	}
	if status.Size != there.Size {
		return false, nil
	}
	for at := int64(0); at < status.Size; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		first, more, err := next(source, at, status.Size)
		if err != nil {
			return false, readError{err}
		}
		second, others, err := next(target, at, status.Size)
		if err != nil {
			return false, err
		}
		start, end := first.start, first.end
		switch {
		case !more && !others:
			return true, nil
		case !more || others && second.start < first.start:
			start, end = second.start, second.end
		}
		length := min(piece, end-start)
		if _, err := m.read(source, one[:length], start); err != nil {
			if errors.Is(err, io.EOF) {
				return false, nil
			}
			return false, readError{err}
		}
		if _, err := target.ReadAt(two[:length], start); err != nil {
			return false, err
		}
		if !bytes.Equal(one[:length], two[:length]) {
			return false, nil
		}
		at = start + length
		m.done(uint64(length))
	}
	return true, nil
}
