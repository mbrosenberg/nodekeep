package mirror

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

// Compare returns a [DifferentError] if anything in the copy is not like the original. It reads the
// content of all files that have changed since Trusted, and everything else about all of them.
func (m Mirror) Compare(ctx context.Context) error {
	from, err := open(m.From, m.From, "")
	if err != nil {
		return err
	}
	to, err := open(m.To, m.To, "")
	if err != nil {
		return errors.Join(err, from.Close())
	}
	defer to.Close()
	if err := unix.Syncfs(int(to.Fd())); err != nil {
		return errors.Join(err, from.Close())
	}
	c := comparer{Mirror: m, there: map[inode]inode{}, back: map[inode]inode{}, one: make([]byte, piece), two: make([]byte, piece)}
	err = c.folder(ctx, from, to)
	var reading readError
	if errors.As(err, &reading) {
		return &UnreadableError{Files: []string{c.at}, More: true, cause: reading.error}
	}
	return err
}

type comparer struct {
	Mirror
	// there is the file of the copy for each one of the original with several names, and back the
	// other way round.
	there, back map[inode]inode
	one, two    []byte
	// at is what it looks at.
	at string
}

func (c *comparer) folder(ctx context.Context, from, to folder) error {
	defer from.Close()
	c.at = from.name
	names, err := from.entries(c.Except)
	if err != nil {
		return readError{err}
	}
	copied, err := to.entries(c.Except)
	if err != nil {
		return err
	}
	if !slices.Equal(names, copied) {
		return &DifferentError{from.name, "other files in it"}
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.entry(ctx, from, to, name); err != nil {
			return err
		}
	}
	if from.relative != "" {
		return nil // The folder around it has looked at the rest.
	}
	status, err := from.stat(".")
	if err != nil {
		return readError{err}
	}
	there, err := to.stat(".")
	if err != nil {
		return err
	}
	return c.metadata(from, to, ".", status, there)
}

func (c *comparer) entry(ctx context.Context, from, to folder, name string) error {
	c.at = from.shown(name)
	status, err := from.stat(name)
	if err != nil {
		return readError{err}
	}
	there, err := to.stat(name)
	if err != nil {
		return err
	}
	if err := c.metadata(from, to, name, status, there); err != nil {
		return err
	}
	switch kindOf(status) {
	case unix.S_IFDIR:
		inner, err := from.enter(name)
		if err != nil {
			return readError{err}
		}
		target, err := to.enter(name)
		if err != nil {
			return errors.Join(err, inner.Close())
		}
		defer target.Close()
		return c.folder(ctx, inner, target)
	case unix.S_IFLNK:
		leads, err := os.Readlink(from.at(name))
		if err != nil {
			return readError{err}
		}
		if now, err := os.Readlink(to.at(name)); err != nil || now != leads {
			return errors.Join(err, &DifferentError{c.at, "another place to which it leads"})
		}
	case unix.S_IFREG:
		return c.file(ctx, from, to, name, status)
	}
	return nil
}

func (c *comparer) metadata(from, to folder, name string, status, there unix.Stat_t) error {
	different := func(what string) error { return &DifferentError{from.shown(name), what} }
	one, two := inodeOf(status), inodeOf(there)
	switch directory := kindOf(status) == unix.S_IFDIR; {
	case status.Uid != there.Uid || status.Gid != there.Gid:
		return different("another owner")
	case status.Mode != there.Mode || status.Rdev != there.Rdev:
		return different("other rights")
	case !directory && status.Size != there.Size:
		return different("another size")
	case !sameTime(status.Mtim, there.Mtim):
		return different("another time")
	case !directory && (status.Nlink > 1 || there.Nlink > 1): // It can have names outside of the folder.
		if known, ok := c.there[one]; ok && known != two {
			return different("other names")
		}
		if known, ok := c.back[two]; ok && known != one {
			return different("other names")
		}
		c.there[one], c.back[two] = two, one
	}
	wanted, err := attributes(from.at(name))
	if err != nil {
		return readError{err}
	}
	now, err := attributes(to.at(name))
	if err != nil {
		return err
	}
	if !maps.EqualFunc(wanted, now, bytes.Equal) {
		return different("other attributes")
	}
	return nil
}

func (c *comparer) file(ctx context.Context, from, to folder, name string, status unix.Stat_t) error {
	if time.Unix(status.Ctim.Unix()).Before(c.Trusted) {
		c.done(weight(status))
		return nil
	}
	source, err := from.open(name)
	if err != nil {
		return readError{err}
	}
	defer source.Close()
	target, err := to.open(name)
	if err != nil {
		return err
	}
	defer target.Close()
	forget(target)
	same, err := c.equal(ctx, source, target, c.one, c.two)
	if err == nil && !same {
		err = &DifferentError{from.shown(name), "another content"}
	}
	return err
}
