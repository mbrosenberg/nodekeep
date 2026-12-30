package backup

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// checkSpace is after how many bytes a dump looks again how much space is left.
const checkSpace = 32 << 20

var errNoSpace = fault.New("The disk of the node has not enough space for it.")

func (b *Backups) dumpDir() string { return filepath.Join(b.Platform.Dir, "backup-dumps") }

// dump lets the databases of an app write what they have as SQL, and returns the files. Another
// version of the program can read that, which cannot read the files of this one. The backup has
// those files anyway, so it is complete without a dump too.
func (b *Backups) dump(ctx context.Context, log Log, app string, definition apps.Definition) ([]string, error) {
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
		log.Log("Write the database " + container.Name + " as SQL")
		file := filepath.Join(b.dumpDir(), container.Name+".sql")
		if err := b.dumpTo(ctx, file, container.ID, kind.Dump); ctx.Err() != nil {
			return nil, ctx.Err()
		} else if err != nil {
			log.Log("The backup has only the files of " + container.Name + ". " + text.Sentence(err.Error()))
			continue
		}
		files = append(files, file)
	}
	return files, nil
}

func (b *Backups) dumpTo(ctx context.Context, path, container, script string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	to := &spaceWriter{file: file}
	err = b.Runner.Pipe(ctx, command.Command{Args: []string{"docker", "exec", container, "sh", "-c", script}, Timeout: Timeout}, to)
	// The program only says that nobody reads its output any more.
	if err = errors.Join(cmp.Or(to.failed, err), file.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// spaceWriter writes to a file, and stops before its disk is full.
type spaceWriter struct {
	file   *os.File
	left   int
	failed error
}

func (w *spaceWriter) Write(data []byte) (int, error) {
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
