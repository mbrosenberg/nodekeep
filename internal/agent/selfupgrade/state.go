package selfupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/privatefile"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// maxStateBytes bounds the record of an upgrade.
	maxStateBytes = 16 << 10
	// maxTailBytes bounds what is read of the output of the script at once, and
	// maxLineBytes a line of it.
	maxTailBytes = 64 << 10
	maxLineBytes = 4 << 10
	// maxDrains bounds the looks at the output once the script has ended.
	maxDrains = 16
	// maxInitiatorBytes bounds the name of a user in the record.
	maxInitiatorBytes = 256
	// errorPrefix starts the line with which the upgrade script gives up.
	errorPrefix = "Error: "
)

var validRunID = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

// record is the content of the state file. It names no path and no secret.
type record struct {
	RunID      string     `json:"run_id"`
	State      State      `json:"state"`
	Target     string     `json:"target"`
	Previous   string     `json:"previous"`
	Initiator  string     `json:"initiator"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Message    string     `json:"message,omitempty"`
}

// finish records how the upgrade has ended.
func (r *record) finish(state State, message string) {
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.State, r.Message, r.FinishedAt = state, message, &at
}

// upgrade returns the record as callers see it.
func (r record) upgrade() *Upgrade {
	result := &Upgrade{
		RunID: r.RunID, State: r.State, Target: r.Target, Previous: r.Previous, Initiator: r.Initiator,
		StartedAt: r.StartedAt, Message: r.Message,
	}
	if r.FinishedAt != nil {
		result.FinishedAt = *r.FinishedAt
	}
	return result
}

// writeFile replaces a file of directory at once, so that nobody reads half of
// it.
func writeFile(directory, name string, mode fs.FileMode, content []byte) error {
	temporary, err := os.CreateTemp(directory, "."+name+".*")
	if err != nil {
		return err
	}
	// After the file was renamed, there is nothing left to remove.
	defer os.Remove(temporary.Name())
	if _, err = temporary.Write(content); err == nil {
		err = temporary.Chmod(mode)
	}
	if err == nil {
		err = temporary.Sync()
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temporary.Name(), filepath.Join(directory, name))
}

// write replaces the record of the upgrade. The caller holds the lock.
func (u *Upgrader) write(state record) error {
	content, err := json.Marshal(state)
	if err == nil {
		err = writeFile(u.config.StateDir, stateFile, 0o600, content)
	}
	if err != nil {
		return fmt.Errorf("the record of the upgrade cannot be written to %s", u.config.StateDir)
	}
	return nil
}

// save records the state of the upgrade that this process performs.
func (u *Upgrader) save(state record) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.write(state)
}

// conclude records the end of an upgrade that an earlier look has found in
// progress, and returns the record as it is afterwards. If the record has
// changed meanwhile, because the upgrade was concluded or another one has
// begun, it stays as it is.
func (u *Upgrader) conclude(state record) record {
	u.mu.Lock()
	defer u.mu.Unlock()
	if current, ok := u.load(); ok && (current.RunID != state.RunID || current.State != StateRunning) {
		return current
	}
	// Whoever reads the status next finds the same end, and the same time.
	if err := u.write(state); err != nil {
		slog.Warn("cannot record the end of an upgrade", "error", err)
	}
	return state
}

// load reads the record of the last upgrade. A record that is missing, or that
// this package cannot have written, counts as none.
func (u *Upgrader) load() (record, bool) {
	file, err := os.OpenFile(filepath.Join(u.config.StateDir, stateFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return record{}, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || privatefile.Check(info, stateFile) != nil || info.Size() > maxStateBytes {
		return record{}, false
	}
	content, err := io.ReadAll(io.LimitReader(file, maxStateBytes+1))
	if err != nil || len(content) > maxStateBytes {
		return record{}, false
	}
	var state record
	if json.Unmarshal(content, &state) != nil {
		return record{}, false
	}
	_, target := parseVersion(state.Target)
	_, previous := parseVersion(state.Previous)
	known := state.State == StateRunning || state.State == StateSucceeded || state.State == StateFailed
	if !target || !previous || !known || !validRunID.MatchString(state.RunID) || state.StartedAt.IsZero() {
		return record{}, false
	}
	state.Initiator = runs.Truncate(runs.CleanText(state.Initiator), maxInitiatorBytes)
	state.Message = runs.CleanText(state.Message)
	return state, true
}

// last returns the last upgrade of this host, or nil. An upgrade that was in
// progress when the agent was restarted is over once its unit is gone, and has
// succeeded if this agent is the wanted version.
func (u *Upgrader) last(ctx context.Context) *Upgrade {
	// Before the record is read: a run that ends in between has recorded its end
	// by then.
	performing := u.tracker.Running(runs.KindSelfUpgrade, runs.TargetHost)
	state, ok := u.load()
	if !ok {
		return nil
	}
	// The run of this process records the end itself, and systemd may not know
	// the unit yet.
	if state.State != StateRunning || performing {
		return state.upgrade()
	}
	switch u.unitActivity(ctx) {
	case active:
		return state.upgrade()
	case unknown:
		// Better to wait than to call a running upgrade a failure, but not forever.
		if time.Since(state.StartedAt) < staleAfter {
			return state.upgrade()
		}
	}

	if u.known && u.current.String() == state.Target {
		state.finish(StateSucceeded, fmt.Sprintf("Nodekeep %s is running.", state.Target))
		return u.conclude(state).upgrade()
	}
	running := "A development build"
	if u.known {
		running = "Nodekeep " + u.current.String()
	}
	output := filepath.Join(u.config.StateDir, logFile)
	message := fmt.Sprintf("The upgrade to %s did not take effect", state.Target)
	if reason := lastReason(output); reason != "" {
		message += ": " + strings.TrimSuffix(reason, ".")
	}
	state.finish(StateFailed, runs.CleanText(fmt.Sprintf("%s. %s is running; see journalctl -u %s and %s.", message, running, unit, output)))
	return u.conclude(state).upgrade()
}

// tail reads what the upgrade script prints, line by line. It is safe for
// concurrent use.
type tail struct {
	path string
	// yield is called for each line that is not empty.
	yield func(line string)

	mu      sync.Mutex
	offset  int64
	partial []byte
	// lastLine is the last line, and lastError the last one with which the script
	// gave up.
	lastLine, lastError string
}

// poll reads what was added to the file, up to a limit, and returns whether
// there was something.
func (t *tail) poll() bool {
	// The script creates the file. Not through a symbolic link, and a named pipe
	// does not block.
	file, err := os.OpenFile(t.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	buffer := make([]byte, maxTailBytes)
	read, err := file.ReadAt(buffer, t.offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	t.offset += int64(read)
	for _, b := range buffer[:read] {
		// Progress indicators return to the start of the line instead of ending it.
		if b == '\n' || b == '\r' {
			t.flush()
		} else if len(t.partial) < maxLineBytes {
			t.partial = append(t.partial, b)
		}
	}
	return read > 0
}

// flush ends the current line. The caller holds the lock.
func (t *tail) flush() {
	line := runs.CleanText(command.WithoutCredentials(string(t.partial)))
	t.partial = t.partial[:0]
	if line == "" {
		return
	}
	if t.lastLine = line; strings.HasPrefix(line, errorPrefix) {
		t.lastError = line
	}
	if t.yield != nil {
		t.yield(line)
	}
}

// follow polls the file until the returned function is called, which reads the
// rest.
func (t *tail) follow(interval time.Duration) (stop func()) {
	done := make(chan struct{})
	var polling sync.WaitGroup
	polling.Go(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				t.poll()
			}
		}
	})
	return func() {
		close(done)
		polling.Wait()
		for range maxDrains {
			if !t.poll() {
				break
			}
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		t.flush()
	}
}

// reason returns why the script gave up, in its own words, or else its last
// line. After a failure, the script goes on to tell what it has restored.
func (t *tail) reason() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lastError != "" {
		return strings.TrimPrefix(t.lastError, errorPrefix)
	}
	return t.lastLine
}

// lastReason returns why the script whose output is in the file at path gave
// up, or an empty string if it does not say so. It reads the end of the file.
func lastReason(path string) string {
	lines := &tail{path: path}
	if info, err := os.Lstat(path); err == nil {
		lines.offset = max(0, info.Size()-maxTailBytes)
	}
	lines.poll()
	lines.mu.Lock()
	defer lines.mu.Unlock()
	lines.flush()
	return strings.TrimPrefix(lines.lastError, errorPrefix)
}
