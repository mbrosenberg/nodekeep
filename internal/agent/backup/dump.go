package backup

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// checkSpace is after how many bytes a dump looks again how much space is left.
	checkSpace = 32 << 20
	// maxSilence is how long a database may write nothing. It can wait for a lock for ever.
	maxSilence = 15 * time.Minute
)

var (
	errNoSpace = fault.New("The disk of the node has not enough space for it.")
	errSilent  = fault.Newf("The database has written nothing for %s.", text.Count(int(maxSilence.Minutes()), "minute", "minutes"))
)

func (b *Backups) dumpDir() string { return filepath.Join(b.Platform.Dir, "backup-dumps") }

// dump lets the databases of an app write what they have as SQL, and returns the files. Another
// version of the program can read that, which cannot read the files of this one. The backup has
// those files anyway, so it is complete without a dump too. There is none of a database whose
// data the user wants in no backup. left are the names of these volumes and folders.
func (b *Backups) dump(ctx context.Context, log Log, app string, definition apps.Definition, left []string) ([]string, error) {
	// What an earlier attempt has left is in the way.
	if err := errors.Join(os.RemoveAll(b.dumpDir()), os.MkdirAll(b.dumpDir(), 0o700)); err != nil {
		return nil, err
	}
	containers, err := b.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, container := range containers {
		service := definition.Service(container.Service)
		if container.Stack != app || container.State != "running" || service == nil {
			continue
		}
		kind := service.Database()
		if kind == nil || kind.Dump == "" {
			continue
		}
		if slices.ContainsFunc(slices.Concat(container.Volumes, container.Folders), func(name string) bool { return slices.Contains(left, name) }) {
			log.Log("Without the database " + container.Name + ", because the backup leaves out its data")
			continue
		}
		log.Log("Write the database " + container.Name + " as SQL")
		file := filepath.Join(b.dumpDir(), container.Name+".sql")
		if err := WriteDump(ctx, b.Docker, file, container.ID, kind.Dump, nil); ctx.Err() != nil {
			return nil, ctx.Err()
		} else if err != nil {
			log.Log("The backup has only the files of " + container.Name + ". " + text.Sentence(err.Error()))
			continue
		}
		files = append(files, file)
	}
	return files, nil
}

// WriteDump writes what a script in a container says to a new file, and stops before the disk is
// full. through may be nil. Otherwise it returns what changes the text on its way to the file.
func WriteDump(ctx context.Context, engine *docker.Client, path, container, script string, through func(io.Writer) io.Writer) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	silence := time.AfterFunc(maxSilence, func() { cancel(errSilent) })
	defer silence.Stop()
	to := &spaceWriter{file: file, silence: silence}
	var target io.Writer = to
	if through != nil {
		target = through(to)
	}
	if err = engine.Pipe(ctx, container, script, target); err != nil {
		err = cmp.Or(context.Cause(ctx), err)
	}
	// The program only says that nobody reads its output any more.
	if err = errors.Join(cmp.Or(to.failed, err), file.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// spaceWriter writes to a file, and stops before its disk is full.
type spaceWriter struct {
	file    *os.File
	silence *time.Timer
	left    int
	failed  error
}

func (w *spaceWriter) Write(data []byte) (int, error) {
	w.silence.Reset(maxSilence)
	if w.left -= len(data); w.left < 0 {
		disk, err := host.Statfs(filepath.Dir(w.file.Name()))
		if err == nil && disk.Available < spare {
			err = errNoSpace
		}
		if err != nil {
			w.failed = err
			return 0, err
		}
		w.left = checkSpace
	}
	n, err := w.file.Write(data)
	w.failed = err
	return n, err
}
