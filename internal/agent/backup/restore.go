package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/privatefile"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// testPrefix is the start of the names of directories for restore tests.
	testPrefix = "nodekeep-restore-"
	// spareBytes must stay free on the disk during a restore test.
	spareBytes = 256 << 20
)

// Test begins a run that restores the latest snapshot of this host to a temporary
// directory, verifies the files, and deletes them.
func (r *Restic) Test(actor string) (runs.Run, error) {
	if !command.Installed(restic) {
		return runs.Run{}, ErrNoRestic
	}
	run := runs.Run{Kind: runs.KindRestoreTest, Target: runs.TargetBackups, Actor: actor}
	return r.tracker.StartHeavy(run, testTimeout, func(ctx context.Context, log *runs.Log) (runs.Result, error) {
		started := time.Now()
		result := TestResult{Run: log.Run()}
		files, err := r.test(ctx, log, &result)
		result.FinishedAt, result.Duration = time.Now().UTC(), time.Since(started)
		summary := ""
		if err != nil {
			result.Problem = err.Error()
		} else {
			result.Files = files
			summary = fmt.Sprintf("Restored and verified %s of snapshot %.8s", runs.Count(files, "file", "files"), result.Snapshot)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.lastTest = &result
		return runs.Result{Summary: summary}, err
	})
}

func (r *Restic) test(ctx context.Context, log *runs.Log, result *TestResult) (files int, err error) {
	switch count, err := r.RemoveLeftovers(); {
	case err != nil:
		log.Warn("Cannot delete the files of an interrupted test: %s", err)
	case count > 0:
		log.Info("Deleted the files of an interrupted test")
	}
	snapshots, err := r.snapshots(ctx)
	if err != nil {
		return 0, err
	}
	snapshot := r.latest(snapshots)
	if snapshot == nil {
		if len(r.config.Paths) > 0 && slices.ContainsFunc(snapshots, func(other Snapshot) bool { return other.Hostname == r.hostname }) {
			return 0, errors.New("the repository contains no snapshot of this host with the configured paths")
		}
		return 0, errors.New("the repository contains no snapshot of this host")
	}
	result.Snapshot = snapshot.ID
	if err := r.checkTestDir(); err != nil {
		return 0, err
	}
	var content struct {
		Bytes   uint64 `json:"total_size"`
		Entries int    `json:"total_file_count"`
	}
	if err := r.query(ctx, &content, "stats", "--mode", "restore-size", "--", snapshot.ID); err != nil {
		return 0, err
	}
	if err := r.checkSpace(content.Bytes); err != nil {
		return 0, err
	}

	directory, err := os.MkdirTemp(r.config.TestDir, testPrefix)
	if err != nil {
		return 0, fmt.Errorf("cannot create a temporary directory: %w", err)
	}
	defer func() {
		// What remains is a copy of private data, so this is a failure as well.
		if removeErr := removeAll(directory); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("the restored files could not be deleted: %w", removeErr))
			return
		}
		log.Info("Deleted the restored files")
	}()
	// Other users must not see the files, whatever the umask is.
	if err := os.Chmod(directory, 0o700); err != nil {
		return 0, fmt.Errorf("cannot protect the temporary directory: %w", err)
	}

	// The paths show what the test is about. They are what the snapshot says.
	log.Info("Restoring snapshot %.8s of %s from %s with %s to a temporary directory",
		snapshot.ID, strings.Join(snapshot.Paths, ", "), snapshot.CreatedAt.Format(time.RFC3339), size(content.Bytes))
	// With --verify, restic reads the files again and compares their checksums.
	cmd, err := r.command(testTimeout, "restore", "--verify", "--target", directory, "--", snapshot.ID)
	if err != nil {
		return 0, err
	}
	if _, err := r.stream(ctx, cmd, log); err != nil {
		return 0, err
	}

	files, entries, err := count(directory)
	switch {
	case err != nil:
		return 0, fmt.Errorf("the restored files cannot be read: %w", err)
	case entries != content.Entries:
		return 0, fmt.Errorf("the snapshot contains %d files and directories, but %d were restored", content.Entries, entries)
	case files == 0:
		return 0, errors.New("the snapshot contains no files")
	}
	log.Info("Verified the content of %s", runs.Count(files, "file", "files"))
	return files, nil
}

// checkSpace makes sure that a test does not fill the disk. needed is what the
// snapshot says about its size, which can be any number.
func (r *Restic) checkSpace(needed uint64) error {
	var disk syscall.Statfs_t
	if err := syscall.Statfs(r.config.TestDir, &disk); err != nil {
		return fmt.Errorf("cannot determine the free space in %s: %w", r.config.TestDir, err)
	}
	return enoughSpace(r.config.TestDir, disk.Bavail*uint64(disk.Bsize), needed)
}

// enoughSpace returns an error unless needed bytes fit into free ones, with some
// to spare. It never adds to needed, which may be close to the largest number.
func enoughSpace(directory string, free, needed uint64) error {
	if needed > free || free-needed < spareBytes {
		total := "more than " + size(needed)
		if needed <= math.MaxUint64-spareBytes {
			total = size(needed + spareBytes)
		}
		return fmt.Errorf("%s has %s of free space, but the test needs %s", directory, size(free), total)
	}
	return nil
}

// checkTestDir makes sure that nobody else can get at the files of a test. Only a
// directory of root can hold them, and one that others can write to has to be
// sticky, like /var/tmp: otherwise they could replace the directory of the test.
func (r *Restic) checkTestDir() error {
	info, err := os.Stat(r.config.TestDir)
	if err != nil {
		return fmt.Errorf("the directory for restore tests cannot be used: %w", err)
	}
	if !info.IsDir() || !privatefile.Owned(info) || (info.Mode().Perm()&0o022 != 0 && info.Mode()&fs.ModeSticky == 0) {
		return fmt.Errorf("the directory for restore tests %s must belong to root, and must be sticky if others can write to it", r.config.TestDir)
	}
	return nil
}

// count returns the number of regular files, and that of all entries, below a
// directory.
func count(directory string) (files, entries int, err error) {
	err = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == directory {
			return err
		}
		entries++
		if entry.Type().IsRegular() {
			files++
		}
		return nil
	})
	return files, entries, err
}

// removeAll deletes a directory. Unless this process belongs to root, restored
// directories without write permission are in the way.
func removeAll(directory string) error {
	if os.RemoveAll(directory) == nil {
		return nil
	}
	_ = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, _ error) error {
		if entry != nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(directory)
}

// RemoveLeftovers deletes what remains of tests that were interrupted because the
// agent was killed, and returns how many there were. They contain private data, so
// the agent does this when it starts, before it accepts requests. Tests take turns
// and do it as well, so none is in progress.
func (r *Restic) RemoveLeftovers() (count int, err error) {
	entries, err := os.ReadDir(r.config.TestDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	var problems []error
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.IsDir() || !strings.HasPrefix(entry.Name(), testPrefix) {
			continue
		}
		// Everybody can create files in most temporary directories.
		if owner, ok := info.Sys().(*syscall.Stat_t); !ok || int(owner.Uid) != os.Geteuid() {
			continue
		}
		if err := removeAll(filepath.Join(r.config.TestDir, entry.Name())); err != nil {
			problems = append(problems, err)
			continue
		}
		count++
	}
	return count, errors.Join(problems...)
}
