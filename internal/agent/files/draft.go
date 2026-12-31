package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// maxCopies is how many files with nearly the same name there can be.
const maxCopies = 10000

func isDraft(name string) bool { return strings.HasPrefix(name, Drafts) }

// OpenDraft opens a file in a folder that nobody sees yet. Only root can read it.
func (p Place) OpenDraft(folder, draft string) (*os.File, error) {
	dir, err := p.folder(folder)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, _, err := regular(dir, draft, unix.O_RDWR)
	return file, err
}

// NewDraft makes such a file.
func (p Place) NewDraft(folder, draft string) (*os.File, error) {
	dir, err := p.folder(folder)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, err := openIn(dir, draft, unix.O_CREAT|unix.O_EXCL|unix.O_RDWR, 0o600, 0)
	return file, explain(err)
}

// RemoveDraft removes what nobody has seen, if it is still there.
func (p Place) RemoveDraft(ctx context.Context, folder, draft string) error {
	dir, err := p.folder(folder)
	if errors.Is(err, errNoFile) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	return explain(gone(removeIn(ctx, dir, draft, 0), 1))
}

// Reveal gives a draft in a folder its name. It never replaces anything.
func (p Place) Reveal(folder, draft, name string) error {
	dir, err := p.folder(folder)
	if err != nil {
		return err
	}
	defer dir.Close()
	return explain(errors.Join(rename(dir, draft, dir, name), dir.Sync()))
}

// Settle puts a draft that is a file into its place. name is a path below the folder with the
// draft, and the folders in it are made if they do not exist. With replace, it takes the place of a
// file. Otherwise, it gets a name that nothing has yet. before hears each name that it tries, as a
// path below the same folder.
func (p Place) Settle(folder, draft, name string, replace bool, changed time.Time, before func(string) error) error {
	from, err := p.folder(folder)
	if err != nil {
		return err
	}
	defer from.Close()
	file, _, err := regular(from, draft, unix.O_RDWR)
	if err != nil {
		return err
	}
	defer file.Close()
	into, err := folders(from, path.Dir(name))
	if err != nil {
		return err
	}
	defer into.Close()
	base := path.Base(name)
	like, err := into.Stat()
	if err != nil {
		return explain(err)
	}
	mode := rightsIn(like)
	if replace {
		if like, mode, err = lookOf(into, base, nil); err != nil {
			return err
		}
	}
	at := unix.NsecToTimespec(changed.UnixNano())
	if err := errors.Join(dress(file, like, mode), unix.UtimesNanoAt(int(file.Fd()), "", []unix.Timespec{at, at}, unix.AT_EMPTY_PATH), file.Sync()); err != nil {
		return explain(err)
	}
	for number := 1; number < maxCopies; number++ {
		target := base
		if number > 1 {
			end := path.Ext(base)
			if end == base { // A name such as .env
				end = ""
			}
			target = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(base, end), number, end)
		}
		if err := before(path.Join(path.Dir(name), target)); err != nil {
			return err
		}
		if replace {
			err = failed("rename", target, unix.Renameat(int(from.Fd()), draft, int(into.Fd()), target))
		} else {
			err = rename(from, draft, into, target)
		}
		if !errors.Is(err, fs.ErrExist) {
			return explain(errors.Join(err, into.Sync()))
		}
	}
	return fault.Newf("There are too many files with the name %s.", base)
}
