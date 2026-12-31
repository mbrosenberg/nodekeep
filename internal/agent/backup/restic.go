package backup

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// hostname is what all backups say about where they come from. The name of the node can
	// change, and restic would then not find the backup before.
	hostname = "nodekeep"

	// Tags of a backup.
	itemTag   = "item="
	changeTag = "before-change"
	// draftTag marks a backup of an app that has changed its files meanwhile. Only the next
	// one, which is much faster after it, is good.
	draftTag = "draft"

	// markName is a file in a repository on this node. An app can see the folder around it, and
	// its backup would otherwise contain all backups.
	markName = ".nodekeep-backups"

	queryTimeout = 5 * time.Minute
	// Timeout bounds how long restic may take for anything that says nothing about its progress. If
	// it does, that is how long it may stand still.
	Timeout = 12 * time.Hour
	// CopyTimeout is longer than any disk takes for all of its files.
	CopyTimeout = 60 * 24 * time.Hour
	// maxLine is larger than any line that restic writes.
	maxLine = 1 << 20
)

// What is wrong with a repository, as restic says it with its exit code.
var (
	errNoRepository = errors.New("there are no backups in this place")
	errWrongKey     = fault.New("There are backups of another Nodekeep already. Enter its recovery key, or choose another place.")
	errOtherKey     = fault.New("This recovery key does not open the backups that are there.")
	errIncomplete   = errors.New("some files are missing")
	errLocked       = fault.New("Another program is using the backups. Try again later.")
	errAnswer       = errors.New("restic has given an unexpected answer")
	errStill        = fmt.Errorf("nothing has moved for %s", text.Duration(Timeout))
)

// Log takes what happens during a long job.
type Log interface {
	Log(line string)
	Warn(line string)
}

// repository is a place with backups, as long as it is open.
type repository struct {
	runner  command.Runner
	address string
	key     string
	env     []string // NAME=value
	options []string
	secrets []string
	// known is the file with the keys of servers, and knownKey that of this one. Both are
	// empty for other places.
	known, knownKey string
}

func (r repository) command(timeout time.Duration, args ...string) command.Command {
	return command.Command{
		// Everything else on the node matters more.
		Args: slices.Concat([]string{"nice", "-n", "10", "restic", "--json"}, r.options, args),
		// All users can see the arguments of a program, but not its environment.
		Env:     append([]string{"RESTIC_REPOSITORY=" + r.address, "RESTIC_PASSWORD=" + r.key, "RESTIC_PROGRESS_FPS=0.2"}, r.env...),
		Timeout: timeout, MaxLine: maxLine, Secrets: append([]string{r.key}, r.secrets...),
	}
}

// message is a line that restic writes.
type message struct {
	Type string `json:"message_type"`
	// Of its progress.
	Done float64 `json:"percent_done"`
	// Of a file that it could not read or write.
	Item  string `json:"item"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
	// Of the end.
	Message  string `json:"message"`
	Snapshot string `json:"snapshot_id"`
}

func parse(line string) (message, bool) {
	var m message
	return m, strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &m) == nil && m.Type != ""
}

// explain makes an error of restic fit for users.
func explain(err error) error {
	switch command.ExitCode(err) {
	case 10:
		return errNoRepository
	case 11:
		return errLocked
	case 12:
		return errWrongKey
	}
	if err == nil {
		return nil
	}
	if m, ok := parse(err.Error()); ok && m.Message != "" {
		first, _, _ := strings.Cut(strings.TrimPrefix(m.Message, "Fatal: "), "\n")
		return errors.New(first)
	}
	return err
}

// query runs a command that answers soon.
func (r repository) query(ctx context.Context, args ...string) ([]byte, error) {
	output, err := r.runner.Output(ctx, r.command(queryTimeout, args...))
	return output, explain(err)
}

// stream runs a command that takes a while, and returns the last message of it.
func (r repository) stream(ctx context.Context, log Log, args ...string) (message, error) {
	var last message
	var failed string
	shown, done := 0, -1.0
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	still := time.AfterFunc(Timeout, func() { cancel(errStill) })
	defer still.Stop()
	err := r.runner.Stream(ctx, r.command(CopyTimeout, args...), func(line string) {
		m, ok := parse(line)
		if ok && m.Done != done {
			done = m.Done
			still.Reset(Timeout)
		}
		switch {
		case !ok:
			log.Warn(line)
		case m.Type == "status":
			if percent := int(100 * m.Done); percent >= shown+10 {
				shown = percent - percent%10
				log.Log(fmt.Sprintf("%d%%", shown))
			}
		case m.Type == "error":
			failed = strings.TrimSpace(m.Item + " " + m.Error.Message)
			log.Warn(failed)
		case m.Type == "summary":
			last = m
		}
	})
	if errors.Is(context.Cause(ctx), errStill) {
		return last, errStill
	}
	if failed != "" && command.ExitCode(err) >= 0 {
		return last, fmt.Errorf("%w: %s", errIncomplete, failed)
	}
	return last, explain(err)
}

// prepare makes the repository if there is none. It adds the key of this node if another
// one has made the backups, whose key the user knows. dir is in memory. A new repository cuts
// files into the same parts as like, if there is one. Whatever goes to both needs its space
// only once. Both cannot be the same.
func (r repository) prepare(ctx context.Context, dir, other string, like *repository) error {
	_, err := r.query(ctx, "cat", "config")
	if err == nil && like != nil {
		return r.differs(ctx, *like)
	}
	if errors.Is(err, errNoRepository) {
		args := []string{"init"}
		if like != nil {
			if r, err = r.reading(*like); err != nil {
				return err
			}
			args = append(args, "--copy-chunker-params")
		}
		_, err = r.query(ctx, args...)
		return err
	}
	if !errors.Is(err, errWrongKey) || other == "" {
		return err
	}
	own := r.key
	r.key, r.secrets = other, append([]string{own}, r.secrets...)
	if _, err := r.query(ctx, "cat", "config"); err != nil {
		if errors.Is(err, errWrongKey) {
			return errOtherKey
		}
		return err
	}
	return r.addKey(ctx, dir, own)
}

// differs returns an error if another repository is the same one. There can be several ways to
// a place, such as the name and the address of a server.
func (r repository) differs(ctx context.Context, other repository) error {
	own, err := r.query(ctx, "--no-lock", "cat", "config")
	if err != nil {
		return err
	}
	config, err := other.query(ctx, "--no-lock", "cat", "config")
	if err == nil && bytes.Equal(own, config) {
		err = errSame
	}
	return err
}

// mark keeps a repository on this node out of all backups.
func (r repository) mark() error {
	if !filepath.IsAbs(r.address) {
		return nil
	}
	return os.WriteFile(filepath.Join(r.address, markName), nil, 0o600)
}

var snapshotID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// snapshot is a backup, as restic describes it.
type snapshot struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Tags    []string  `json:"tags"`
	Summary struct {
		Bytes uint64 `json:"total_bytes_processed"`
	} `json:"summary"`
}

// list returns the backups of Nodekeep, newest first, and the IDs of drafts.
func (r repository) list(ctx context.Context) (backups []Backup, drafts []string, err error) {
	output, err := r.query(ctx, "--no-lock", "snapshots", "--host", hostname)
	if err != nil {
		return nil, nil, err
	}
	var all []snapshot
	if json.Unmarshal(output, &all) != nil {
		return nil, nil, errAnswer
	}
	for _, s := range all {
		if !snapshotID.MatchString(s.ID) { // It becomes an argument.
			return nil, nil, errAnswer
		}
		if slices.Contains(s.Tags, draftTag) {
			drafts = append(drafts, s.ID)
			continue
		}
		b := Backup{ID: s.ID, At: s.Time.UTC(), Size: s.Summary.Bytes, BeforeChange: slices.Contains(s.Tags, changeTag)}
		for _, tag := range s.Tags {
			if item, ok := strings.CutPrefix(tag, itemTag); ok {
				b.Item = item
			}
		}
		if validItem(b.Item) {
			backups = append(backups, b)
		}
	}
	slices.SortStableFunc(backups, func(a, b Backup) int { return b.At.Compare(a.At) })
	return backups, drafts, nil
}

// size returns how much space all backups need together.
func (r repository) size(ctx context.Context) (uint64, error) {
	output, err := r.query(ctx, "--no-lock", "stats", "--mode", "raw-data")
	if err != nil {
		return 0, err
	}
	var stats struct {
		Size uint64 `json:"total_size"`
	}
	if json.Unmarshal(output, &stats) != nil {
		return 0, errAnswer
	}
	return stats.Size, nil
}

// save makes a backup of files and folders, and returns its ID. It leaves out paths that do
// not exist. With errIncomplete, there is a backup, but without some of the files.
func (r repository) save(ctx context.Context, log Log, paths, excluded, tags []string, parent string) (string, error) {
	args := []string{"backup", "--host", hostname, "--exclude-if-present", markName}
	for _, tag := range tags {
		args = append(args, "--tag", tag)
	}
	for _, path := range excluded {
		args = append(args, "--exclude", pattern(path))
	}
	if parent != "" {
		args = append(args, "--parent", parent)
	}
	args = append(args, "--")
	for _, path := range paths {
		// Newer versions of restic complain otherwise.
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			args = append(args, path)
		}
	}
	var m message
	err := r.locking(ctx, func() (err error) {
		m, err = r.stream(ctx, log, args...)
		return err
	})
	if err != nil && !errors.Is(err, errIncomplete) {
		return "", err
	}
	if !snapshotID.MatchString(m.Snapshot) {
		return "", cmp.Or(err, errAnswer)
	}
	return m.Snapshot, err
}

// pattern returns a pattern for exactly one path.
func pattern(path string) string {
	return regexp.MustCompile(`[\\*?\[\]]`).ReplaceAllString(path, `\$0`)
}

// read returns a small file of a backup.
func (r repository) read(ctx context.Context, id, path string) ([]byte, error) {
	return r.query(ctx, "--no-lock", "dump", id, path)
}

// readAll reads and compares all files of a backup, but writes none.
func (r repository) readAll(ctx context.Context, log Log, id string) error {
	_, err := r.stream(ctx, log, "--no-lock", "dump", "--archive", "tar", "--target", "/dev/null", id, "/")
	return err
}

// policy says which backups are not too old.
var policy = []string{"--host", hostname, "--group-by", "tags", "--keep-within", "3d", "--keep-daily", "14", "--keep-weekly", "8", "--keep-monthly", "12"}

// old returns the IDs of the backups that keep would remove.
func (r repository) old(ctx context.Context) (ids []string, err error) {
	output, err := r.query(ctx, append([]string{"--no-lock", "forget", "--dry-run"}, policy...)...)
	if err != nil {
		return nil, err
	}
	var groups []struct{ Remove []snapshot }
	if json.Unmarshal(output, &groups) != nil {
		return nil, errAnswer
	}
	for _, group := range groups {
		for _, s := range group.Remove {
			ids = append(ids, s.ID)
		}
	}
	return ids, nil
}

// keep removes backups that are too old, and drafts. With clean, it also frees their space,
// which takes a while.
func (r repository) keep(ctx context.Context, log Log, drafts []string, clean bool) error {
	calls := [][]string{policy}
	if len(drafts) > 0 {
		calls = append(calls, drafts)
	}
	for _, args := range calls {
		if kept, err := r.remove(ctx, args...); err != nil {
			return err
		} else if kept {
			log.Log(stay)
			return nil
		}
	}
	if !clean {
		return nil
	}
	// With "forget --prune", restic frees nothing unless that very call removes a backup.
	log.Log("Free the space of old backups")
	return r.locking(ctx, func() error {
		_, err := r.runner.Output(ctx, r.command(Timeout, "prune"))
		return explain(err)
	})
}

const stay = "The place does not let this node remove old backups, so they stay."

// forget removes backups by their IDs, if the place lets it.
func (r repository) forget(ctx context.Context, log Log, ids ...string) error {
	kept, err := r.remove(ctx, ids...)
	if kept {
		log.Log(stay)
	}
	return err
}

// remove removes backups from the list. kept tells that the place does not allow it.
func (r repository) remove(ctx context.Context, args ...string) (kept bool, err error) {
	err = r.locking(ctx, func() error {
		_, err := r.runner.Output(ctx, r.command(Timeout, append([]string{"forget"}, args...)...))
		// A REST server can keep everything. Before 0.19, restic did not say so.
		if kept = command.ExitCode(err) == 3; kept {
			return nil
		}
		return explain(err)
	})
	return kept, err
}

// locking does something that waits for no other program. If one has ended too early, it has
// left a lock behind, which goes away first.
func (r repository) locking(ctx context.Context, do func() error) error {
	err := do()
	if !errors.Is(err, errLocked) {
		return err
	}
	if _, err := r.query(ctx, "unlock"); err != nil { // It leaves the locks of programs that still run.
		return err
	}
	return do()
}

// addKey lets another recovery key open the backups too.
func (r repository) addKey(ctx context.Context, dir, key string) error {
	file := filepath.Join(dir, "new-key")
	if err := os.WriteFile(file, []byte(key), 0o600); err != nil {
		return err
	}
	_, err := r.query(ctx, "key", "add", "--new-password-file", file)
	return errors.Join(err, os.Remove(file))
}

// restoreIn brings back something within a folder.
func (r repository) restoreIn(ctx context.Context, log Log, id string, item Copy) error {
	// restic follows a link on the way, which a container can have put there.
	first, err := FirstNew(item.To, item.Path)
	if err != nil {
		return err
	}
	if item.Gone {
		root, err := os.OpenRoot(item.To)
		if err != nil {
			return err
		}
		defer root.Close()
		return root.RemoveAll(item.Path)
	}
	// restic also gives each folder below its target the owner and the rights of the backup.
	// Those that are there already keep theirs.
	there := filepath.Dir(first)
	rest, err := filepath.Rel(there, item.Path)
	if err != nil {
		return err
	}
	_, err = r.stream(ctx, log, "--no-lock", "restore", "--verify", "--delete", "--include", "/"+pattern(rest), "--target", filepath.Join(item.To, there), id+":"+filepath.Join(item.From, there))
	return err
}

// restore writes a file or a folder of a backup to another place, and compares the result.
// Unless more is set, files that the backup does not have are gone afterwards. It leaves out
// the paths in excluded, which only works if the place has another name.
func (r repository) restore(ctx context.Context, log Log, id, from, to string, more bool, excluded ...string) error {
	args := []string{"--no-lock", "restore", "--verify"}
	if !more {
		args = append(args, "--delete")
	}
	if filepath.Base(from) == filepath.Base(to) && from != "/" {
		// Only what is within the target gets its owner and its permissions back.
		args = append(args, "--include", "/"+pattern(filepath.Base(from)), "--target", filepath.Dir(to), id+":"+filepath.Dir(from))
	} else {
		for _, path := range excluded {
			args = append(args, "--exclude", pattern(path))
		}
		args = append(args, "--target", to, id+":"+from)
	}
	_, err := r.stream(ctx, log, args...)
	return err
}
