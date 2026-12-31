package backup

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// maxTestCopy is the size up to which a test writes all files of a backup. Larger ones
	// are only read, to spare the disk.
	maxTestCopy = 20 << 30
	// spare is the space that a test leaves on the disk.
	spare = 1 << 30
)

// Record returns what a backup says about its app.
func (b *Backups) Record(ctx context.Context, id string) (record Record, err error) {
	err = b.with(ctx, func(r repository) error {
		record, err = b.record(ctx, r, id)
		return err
	})
	return record, err
}

func (b *Backups) record(ctx context.Context, r repository, id string) (record Record, err error) {
	data, err := r.read(ctx, id, b.recordFile())
	if err != nil {
		return record, err
	}
	if json.Unmarshal(data, &record) != nil || !validItem(record.Name) || record.App.Compose == "" {
		return record, errors.New("the backup does not describe an app")
	}
	return record, nil
}

// Copy is something to bring back from a backup.
type Copy struct {
	From, To string
	// Path is what to bring back of it. Empty for all of it.
	Path string
	// Gone tells that the backup does not have it, so that it goes away.
	Gone bool
	// More leaves files alone that the backup does not have.
	More bool
}

var errTouched = errors.New("something has changed")

// Restore brings files back, and compares them with the backup. They are on the disk then, and
// survive a power failure.
func (b *Backups) Restore(ctx context.Context, id string, copies []Copy, log Log) error {
	return b.with(ctx, func(r repository) error {
		for _, item := range copies {
			log.Log("Bring back " + filepath.Join(item.To, item.Path))
			var err error
			switch {
			case item.Path != "":
				err = r.restoreIn(ctx, log, id, item)
			case item.Gone:
				err = os.RemoveAll(item.To)
			default:
				err = r.restore(ctx, log, id, item.From, item.To, item.More)
			}
			if err != nil {
				return err
			}
			if err := flush(item.To); err != nil {
				return err
			}
		}
		return nil
	})
}

// flush writes all changes of a file system to the disk. The folder in it may be gone.
func flush(folder string) error {
	file, err := os.Open(folder)
	if errors.Is(err, os.ErrNotExist) {
		file, err = os.Open(filepath.Dir(folder))
	}
	if err != nil {
		return err
	}
	defer file.Close()
	if err := unix.Syncfs(int(file.Fd())); err != nil {
		return fmt.Errorf("write %s to the disk: %w", folder, err)
	}
	return nil
}

// Untouched reports whether nothing in these folders has changed since a time, so that a
// restoration that has failed has not begun to write.
func Untouched(since time.Time, folders ...string) bool {
	// The clock of a file system is a little behind.
	since = since.Add(-100 * time.Millisecond)
	for _, folder := range folders {
		folder, err := filepath.EvalSymlinks(folder)
		if err == nil {
			err = filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				info, err := entry.Info()
				if err != nil {
					return err
				}
				if status, ok := info.Sys().(*syscall.Stat_t); !ok || !time.Unix(status.Ctim.Unix()).Before(since) {
					return errTouched
				}
				return nil
			})
		}
		if err != nil {
			return false
		}
	}
	return true
}

func (b *Backups) testDir() string { return filepath.Join(b.Platform.Dir, "backup-test") }

// Untested returns that backup whose item had no test for the longest time. Only the newest
// backup of each item counts.
func (s Status) Untested() (Backup, bool) {
	tested, newest := map[string]time.Time{}, map[string]Backup{}
	for _, backup := range slices.Backward(s.Backups) {
		newest[backup.Item] = backup
		if at := s.Tests[backup.ID].At; at.After(tested[backup.Item]) {
			tested[backup.Item] = at
		}
	}
	items := slices.Collect(maps.Values(newest))
	if len(items) == 0 {
		return Backup{}, false
	}
	return slices.MinFunc(items, func(a, b Backup) int {
		return cmp.Or(tested[a.Item].Compare(tested[b.Item]), strings.Compare(a.Item, b.Item))
	}), true
}

// Test finds out whether a backup can be restored. It restores it to a place that nobody
// uses, and compares all files.
func (b *Backups) Test(ctx context.Context, backup Backup, log Log) error {
	err := b.with(ctx, func(r repository) error { return b.test(ctx, r, backup, log) })
	if ctx.Err() != nil {
		return err
	}
	result := Test{At: time.Now().UTC()}
	if err != nil {
		result.Problem = err.Error()
	}
	return errors.Join(err, b.update(ctx, func(status *Status) { status.Tests[backup.ID] = result }))
}

func (b *Backups) test(ctx context.Context, r repository, backup Backup, log Log) error {
	disk, err := host.Statfs(b.Platform.Dir)
	if err != nil {
		return err
	}
	if backup.Size > maxTestCopy || backup.Size+spare > disk.Available {
		log.Log("Read and compare " + text.Size(backup.Size) + " without writing them")
		return r.readAll(ctx, log, backup.ID)
	}
	dir := b.testDir()
	defer os.RemoveAll(dir)
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return err
	}
	log.Log("Restore " + text.Size(backup.Size) + " for a test")
	// The record has secrets, which never reach the disk.
	if err := r.restore(ctx, log, backup.ID, "/", dir, false, b.recordFile()); err != nil {
		return err
	}
	if backup.Item == Node {
		return store.Check(ctx, filepath.Join(dir, b.nodeDatabase()))
	}
	record, err := b.record(ctx, r, backup.ID)
	if err != nil {
		return err
	}
	for _, volume := range record.Volumes {
		if _, err := os.Stat(filepath.Join(dir, volume.Folder)); err != nil {
			return err
		}
	}
	return nil
}

// RestoreNode brings back the settings, the people, and the secrets of another node to this
// one, on which nobody has set up anything. key is the recovery key of the other one. goesOn
// tells that an earlier attempt has done this already, and it only looks for the backups then.
func (b *Backups) RestoreNode(ctx context.Context, target Target, login Login, key string, log Log) (goesOn bool, err error) {
	if goesOn, err = b.CanRestoreNode(ctx, key); err != nil {
		return goesOn, err
	}
	if goesOn {
		return true, b.at(ctx, target, login, func(r repository) error {
			_, _, err := nodeBackup(ctx, r)
			if err == nil {
				log.Log("They are back already. The restoration goes on where it has stopped.")
			}
			return err
		})
	}
	if err := b.Platform.SetRecoveryKey(key); err != nil {
		return false, err
	}
	opened := false
	defer func() {
		// Another attempt may have another key. But if this one is right, the node needs it for
		// what is back already.
		if err != nil && !opened {
			err = errors.Join(err, b.Platform.SetRecoveryKey(""))
		}
	}()
	return false, b.at(ctx, target, login, func(r repository) error {
		saved, newest, err := nodeBackup(ctx, r)
		if err != nil {
			return err
		}
		opened = true
		log.Log("The backup is from " + text.When(saved.At))
		defer os.RemoveAll(filepath.Dir(b.nodeDatabase()))
		if err := os.MkdirAll(filepath.Dir(b.nodeDatabase()), 0o700); err != nil {
			return err
		}
		for _, path := range append(b.nodeFiles(), b.nodeDatabase()) {
			if err := r.restore(ctx, log, saved.ID, path, path, false); err != nil {
				return err
			}
		}
		// Another attempt does not bring back these files again as soon as there are settings.
		if err := flush(b.Platform.Dir); err != nil {
			return err
		}
		if err := b.SaveRestoration(ctx, &Restoration{Key: hashOf(key), Until: newest}); err != nil {
			return err
		}
		if err := b.Store.Import(ctx, b.nodeDatabase()); err != nil {
			return err
		}
		// The services change their files from now on, which must not come back a second time.
		return b.Store.Sync(ctx)
	})
}

// nodeBackup returns the newest backup of a node, and the time of the newest one of anything.
func nodeBackup(ctx context.Context, r repository) (saved Backup, newest time.Time, err error) {
	backups, _, err := r.list(ctx)
	if errors.Is(err, errWrongKey) {
		return saved, newest, errOtherKey
	} else if err != nil {
		return saved, newest, err
	}
	i := slices.IndexFunc(backups, func(b Backup) bool { return b.Item == Node })
	if i < 0 {
		return saved, newest, fault.New("There is no backup of a node.")
	}
	return backups[i], backups[0].At, nil
}
