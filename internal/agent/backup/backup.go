// Package backup keeps copies of the node and of its apps in another place, with restic. It
// also brings them back, and tests that it can. Everything is encrypted with the recovery key
// of the node before it leaves.
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
)

const (
	// Node is the item with the settings, the people, and the secrets of the node itself.
	Node = "@node"
	// Secret is the name of the secret with the login for the target.
	Secret = "backups"

	// kind is that of the documents and facts of this package.
	kind       = "backup"
	targetName = "target"
	skipPrefix = "skip/"
	statusName = "status"
	pausedName = "paused"

	// cleanInterval is how often the space of old backups becomes free.
	cleanInterval = 7 * 24 * time.Hour
	// pauseTimeout bounds how long an app stands still for its backup.
	pauseTimeout = 30 * time.Minute
)

// ErrNoTarget means that the node makes no backups.
var ErrNoTarget = fault.New("Choose first where the backups go.")

// Backups makes and restores backups.
type Backups struct {
	Store    *store.Store
	Docker   *docker.Client
	Platform *platform.Platform
	Apps     *apps.Apps
	Runner   command.Runner
	// CacheDir keeps what restic would otherwise read again from the target.
	CacheDir string

	mu sync.Mutex // locked while the status changes
}

// Backup is one backup of an item.
type Backup struct {
	ID           string    `json:"id"`
	Item         string    `json:"item"`
	At           time.Time `json:"at"`
	Size         uint64    `json:"size"`
	BeforeChange bool      `json:"before_change,omitempty"`
}

// Test says what a test has found.
type Test struct {
	At      time.Time `json:"at"`
	Problem string    `json:"problem,omitempty"`
}

// Failure says why an item has no new backup.
type Failure struct {
	At      time.Time `json:"at"`
	Problem string    `json:"problem"`
}

// Status is what the node knows about its backups without asking the target.
type Status struct {
	Backups []Backup `json:"backups"` // newest first
	Stored  uint64   `json:"stored"`
	Free    *uint64  `json:"free,omitempty"`
	// Problem is why the target did not answer the last time.
	Problem string `json:"problem,omitempty"`
	// Failures are those of the last attempts by the name of the item, and Tests by the ID of
	// the backup.
	Failures  map[string]Failure `json:"failures,omitempty"`
	Tests     map[string]Test    `json:"tests,omitempty"`
	CleanedAt time.Time          `json:"cleaned_at"`
}

// Of returns the backups of an item, newest first.
func (s Status) Of(item string) []Backup {
	return slices.DeleteFunc(slices.Clone(s.Backups), func(b Backup) bool { return b.Item != item })
}

// Find returns a backup by its ID.
func (s Status) Find(id string) (Backup, error) {
	i := slices.IndexFunc(s.Backups, func(b Backup) bool { return b.ID == id })
	if i < 0 {
		return Backup{}, fault.New("There is no such backup any more.")
	}
	return s.Backups[i], nil
}

func validItem(name string) bool { return name == Node || compose.ValidName.MatchString(name) }

// Status returns what the node knows about its backups.
func (b *Backups) Status(ctx context.Context) (Status, error) {
	status, err := store.Fact[Status](ctx, b.Store, kind, statusName)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return status, err
}

func (b *Backups) update(ctx context.Context, edit func(*Status)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	status, err := b.Status(ctx)
	if err != nil {
		return err
	}
	if status.Failures == nil {
		status.Failures = map[string]Failure{}
	}
	if status.Tests == nil {
		status.Tests = map[string]Test{}
	}
	edit(&status)
	return b.Store.SaveFact(ctx, kind, statusName, status)
}

// Target returns where the backups go, or ErrNoTarget.
func (b *Backups) Target(ctx context.Context) (Target, error) {
	target, _, err := store.Load[Target](ctx, b.Store, kind, targetName)
	if errors.Is(err, store.ErrNotFound) {
		err = ErrNoTarget
	}
	return target, err
}

// Login returns what opens the target.
func (b *Backups) Login(ctx context.Context) (Login, error) {
	values, err := b.Platform.Vault.Values(ctx, vault.Service(Secret))
	return Login{User: values["USER"], Password: values["PASSWORD"]}, err
}

// PublicKey returns the key with which the node signs in at servers.
func (b *Backups) PublicKey() (string, error) {
	recovery, err := b.Platform.RecoveryKey()
	if err != nil {
		return "", err
	}
	key, err := signingKey(recovery)
	return publicKey(key), err
}

// Examine finds out what the node needs to know about a new target.
func (b *Backups) Examine(ctx context.Context, target *Target) (err error) {
	if target.Server != nil {
		return readServerKeys(ctx, b.Runner, target.Server)
	}
	if target.Folder != nil && target.Folder.Disk == "" {
		target.Folder.Apart, err = b.apart(target.Folder.Path)
	}
	return err
}

// Prepare checks that a target works, and makes it ready for the first backup. other is the
// recovery key of another node, which has made backups there before.
func (b *Backups) Prepare(ctx context.Context, target Target, login Login, other string) error {
	return b.at(ctx, target, login, func(r repository) error {
		return r.prepare(ctx, b.Platform.Compose.RuntimeDir, strings.TrimSpace(other))
	})
}

// SetTarget stores where backups go. Without a target, there are none any more.
func (b *Backups) SetTarget(ctx context.Context, actor string, target *Target, login Login) error {
	if err := b.Store.RemoveFact(ctx, kind, statusName); err != nil {
		return err
	}
	if target == nil {
		return errors.Join(store.Remove(ctx, b.Store, actor, kind, targetName), b.Platform.Vault.Delete(ctx, vault.Service(Secret)))
	}
	if login != (Login{}) {
		if err := b.Platform.Vault.Replace(ctx, vault.Service(Secret), map[string]string{"USER": login.User, "PASSWORD": login.Password}); err != nil {
			return err
		}
	} else if err := b.Platform.Vault.Delete(ctx, vault.Service(Secret)); err != nil {
		return err
	}
	return store.Save(ctx, b.Store, actor, kind, targetName, *target)
}

// at opens a target, does something there, and closes it again.
func (b *Backups) at(ctx context.Context, target Target, login Login, do func(repository) error) error {
	r, closeTarget, err := b.open(ctx, &target, login)
	if err == nil {
		err = do(r)
	}
	return errors.Join(err, closeTarget())
}

// with is at for the target of the node.
func (b *Backups) with(ctx context.Context, do func(repository) error) error {
	target, err := b.Target(ctx)
	if err != nil {
		return err
	}
	login, err := b.Login(ctx)
	if err != nil {
		return err
	}
	return b.at(ctx, target, login, do)
}

// Refresh reads the list of backups again.
func (b *Backups) Refresh(ctx context.Context) error {
	return b.with(ctx, func(r repository) error {
		_, err := b.refresh(ctx, r)
		return err
	})
}

func (b *Backups) refresh(ctx context.Context, r repository) (drafts []string, err error) {
	backups, drafts, err := r.list(ctx)
	var stored uint64
	if err == nil {
		stored, err = r.size(ctx)
	}
	return drafts, errors.Join(err, b.update(ctx, func(status *Status) {
		if status.Problem = ""; err != nil {
			status.Problem = err.Error()
			return
		}
		status.Backups, status.Stored, status.Free = backups, stored, r.free()
		maps.DeleteFunc(status.Tests, func(id string, _ Test) bool {
			return !slices.ContainsFunc(backups, func(b Backup) bool { return b.ID == id })
		})
	}))
}

// Save makes a backup of an item, and returns its ID.
func (b *Backups) Save(ctx context.Context, item string, beforeChange bool, log Log) (id string, err error) {
	err = b.with(ctx, func(r repository) error {
		if item == Node {
			id, err = b.saveNode(ctx, r, log)
		} else {
			id, err = b.saveApp(ctx, r, item, beforeChange, log)
		}
		return err
	})
	return id, errors.Join(err, b.update(context.WithoutCancel(ctx), func(status *Status) {
		if delete(status.Failures, item); err != nil {
			status.Failures[item] = Failure{At: time.Now().UTC(), Problem: err.Error()}
		}
	}))
}

// Finish removes backups that are too old, and reads which there are now.
func (b *Backups) Finish(ctx context.Context, log Log) error {
	status, err := b.Status(ctx)
	if err != nil {
		return err
	}
	return b.with(ctx, func(r repository) error {
		_, drafts, err := r.list(ctx)
		if err != nil {
			return err
		}
		// A program that has ended too early can have left a lock behind.
		if err := r.unlock(ctx); err != nil {
			return err
		}
		clean := !status.CleanedAt.IsZero() && time.Since(status.CleanedAt) > cleanInterval
		if err := r.keep(ctx, log, drafts, clean); err != nil {
			return err
		}
		if clean || status.CleanedAt.IsZero() {
			if err := b.update(ctx, func(status *Status) { status.CleanedAt = time.Now().UTC() }); err != nil {
				return err
			}
		}
		_, err = b.refresh(ctx, r)
		return err
	})
}

// recordFile has what a backup needs besides files. It is in memory, because it has secrets.
func (b *Backups) recordFile() string {
	return filepath.Join(b.Platform.Compose.RuntimeDir, "backup.json")
}

// Record describes an app in a backup.
type Record struct {
	Name    string            `json:"name"`
	App     apps.App          `json:"app"`
	Routes  []platform.Route  `json:"routes,omitempty"`
	Access  platform.Access   `json:"access,omitzero"`
	Secrets map[string]string `json:"secrets,omitempty"`
	// Dir is the folder of the app itself, with its compose.yaml.
	Dir     string   `json:"dir,omitempty"`
	Volumes []Volume `json:"volumes,omitempty"`
	// Folders are other folders of the node that the app uses.
	Folders []string `json:"folders,omitempty"`
}

// Volume is a volume in a backup.
type Volume struct {
	// Key is what the compose.yaml calls it, and Name its real name.
	Key    string `json:"key"`
	Name   string `json:"name"`
	Folder string `json:"folder"`
	// External tells that the volume is older than the app.
	External bool `json:"external,omitempty"`
}

// Part is a volume or a folder of an app.
type Part struct {
	Volume
	// Problem is why a backup cannot have it.
	Problem string
	Skipped bool
}

// Parts returns the volumes and folders of an app. Folders have no key.
func (b *Backups) Parts(ctx context.Context, name string, app apps.App) ([]Part, error) {
	values, err := b.Apps.Values(ctx, name)
	if err != nil {
		return nil, err
	}
	_, definition, err := b.Apps.Define(ctx, name, app.Compose, values)
	if err != nil {
		return nil, err
	}
	skipped, err := b.Skipped(ctx, name)
	if err != nil {
		return nil, err
	}
	var parts []Part
	for _, volume := range definition.Volumes {
		part := Part{Volume: Volume{Key: volume.Key, Name: volume.Name, External: volume.External}, Skipped: slices.Contains(skipped, volume.Name)}
		switch found, err := b.Docker.Volume(ctx, volume.Name); {
		case errors.Is(err, docker.ErrNotFound):
			part.Problem = "It does not exist yet."
		case err != nil:
			return nil, err
		case found.Folder == "":
			part.Problem = "Its files are not on this node."
		default:
			part.Folder = found.Folder
		}
		parts = append(parts, part)
	}
	for _, folder := range definition.Folders {
		if folder.ReadOnly && folder.System {
			continue // Such as the time zone.
		}
		part := Part{Volume: Volume{Name: folder.Path, Folder: folder.Path}, Skipped: slices.Contains(skipped, folder.Path)}
		switch {
		case folder.ReadOnly:
			part.Folder, part.Problem = "", "The app only reads it."
		case folder.System:
			part.Folder, part.Problem = "", "It belongs to the system."
		}
		parts = append(parts, part)
	}
	return parts, nil
}

// Skipped returns the names of the parts that the backups of an app leave out.
func (b *Backups) Skipped(ctx context.Context, app string) ([]string, error) {
	names, _, err := store.Load[[]string](ctx, b.Store, kind, skipPrefix+app)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return names, err
}

// Skip chooses which parts the backups of an app leave out.
func (b *Backups) Skip(ctx context.Context, actor, app string, names []string) error {
	if len(names) == 0 {
		return store.Remove(ctx, b.Store, actor, kind, skipPrefix+app)
	}
	return store.Save(ctx, b.Store, actor, kind, skipPrefix+app, names)
}

func (b *Backups) saveApp(ctx context.Context, r repository, name string, beforeChange bool, log Log) (string, error) {
	app, _, err := b.Apps.Load(ctx, name)
	if err != nil {
		return "", err
	}
	record := Record{Name: name, App: app, Dir: b.Platform.Compose.Path(name)}
	parts, err := b.Parts(ctx, name, app)
	if err != nil {
		return "", err
	}
	paths := []string{record.Dir}
	if _, err := os.Stat(record.Dir); errors.Is(err, os.ErrNotExist) {
		record.Dir, paths = "", nil
	}
	for _, part := range parts {
		switch {
		case part.Folder == "" || part.Skipped:
			if part.Problem != "" {
				log.Log("Without " + part.Name + ". " + part.Problem)
			}
			continue
		case part.Key != "":
			record.Volumes = append(record.Volumes, part.Volume)
		default:
			record.Folders = append(record.Folders, part.Folder)
		}
		paths = append(paths, part.Folder)
	}
	if record.Routes, err = b.Platform.RoutesOf(ctx, name); err != nil {
		return "", err
	}
	if record.Access, err = b.Platform.Access(ctx, name); err != nil {
		return "", err
	}
	if record.Secrets, err = b.Apps.Values(ctx, name); err != nil {
		return "", err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(b.recordFile()), 0o700), atomicfile.Write(b.recordFile(), string(data), 0o600)); err != nil {
		return "", err
	}
	defer os.Remove(b.recordFile())

	tags := []string{itemTag + name}
	if beforeChange {
		tags = append(tags, changeTag)
	}
	return b.save(ctx, r, log, name, append(paths, b.recordFile()), []string{filepath.Join(b.Platform.Compose.Path(name), ".env")}, tags, func(c docker.Container) bool { return c.Stack == name })
}

func (b *Backups) saveNode(ctx context.Context, r repository, log Log) (string, error) {
	dir := filepath.Join(b.Platform.Dir, "backup")
	defer os.RemoveAll(dir)
	database := filepath.Join(dir, filepath.Base(b.nodeDatabase()))
	// What an earlier attempt has left is in the way.
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return "", err
	}
	if err := b.Store.CopyTo(ctx, database); err != nil {
		return "", err
	}
	return b.save(ctx, r, log, Node, append(b.nodeFiles(), database), nil, []string{itemTag + Node}, func(c docker.Container) bool {
		// These two write all the time, and nobody notices when they wait for a moment.
		return c.Stack == platform.OpenBao || c.Stack == platform.PocketID
	})
}

func (b *Backups) nodeDatabase() string {
	return filepath.Join(b.Platform.Dir, "backup", "nodekeep.db")
}

// nodeFiles are the data of the platform, and the keys.
func (b *Backups) nodeFiles() []string {
	return []string{filepath.Join(b.Platform.Dir, "data"), filepath.Join(b.Platform.Dir, "keys"), filepath.Join(b.Platform.Dir, "authority.crt")}
}

// save copies files while containers use them, and then once more while they stand still. The
// second time takes a moment, because only what has changed meanwhile is copied.
func (b *Backups) save(ctx context.Context, r repository, log Log, name string, paths, excluded, tags []string, uses func(docker.Container) bool) (id string, err error) {
	containers, err := b.Docker.List(ctx)
	if err != nil {
		return "", err
	}
	containers = slices.DeleteFunc(containers, func(c docker.Container) bool { return !uses(c) || c.State != "running" })
	if len(containers) == 0 {
		return r.save(ctx, log, paths, excluded, tags, "")
	}
	log.Log("Copy what has changed")
	draft, err := r.save(ctx, drafts{log}, paths, excluded, []string{itemTag + name, draftTag}, "")
	if err != nil && ctx.Err() == nil && !strings.HasPrefix(err.Error(), "some files are missing") { // They have come and gone.
		return "", err
	}
	err = b.paused(ctx, containers, func(ctx context.Context) error {
		log.Log("Copy the rest while it stands still")
		id, err = r.save(ctx, log, paths, excluded, tags, draft)
		return err
	})
	return id, err
}

// drafts leaves out warnings, because the next backup tells the same again.
type drafts struct{ log Log }

func (d drafts) Log(line string) { d.log.Log(line) }

func (drafts) Warn(string) {}

// paused does something while containers stand still. If the agent ends meanwhile, it wakes
// them up when it starts again.
func (b *Backups) paused(ctx context.Context, containers []docker.Container, do func(context.Context) error) error {
	var ids []string
	for _, container := range containers {
		ids = append(ids, container.ID)
	}
	if err := b.Store.SaveFact(ctx, kind, pausedName, ids); err != nil {
		return err
	}
	pausing, cancel := context.WithTimeoutCause(ctx, pauseTimeout, fmt.Errorf("the copy took longer than %s", pauseTimeout))
	defer cancel()
	var err error
	for _, id := range ids {
		if err = b.Docker.Pause(pausing, id); err != nil {
			break
		}
	}
	if err == nil {
		if err = do(pausing); err != nil && pausing.Err() != nil {
			err = context.Cause(pausing)
		}
	}
	return errors.Join(err, b.wake(context.WithoutCancel(ctx), ids))
}

func (b *Backups) wake(ctx context.Context, ids []string) error {
	containers, err := b.Docker.List(ctx)
	if err != nil {
		return err
	}
	for _, container := range containers {
		if slices.Contains(ids, container.ID) && container.State == "paused" {
			err = errors.Join(err, b.Docker.Unpause(ctx, container.ID))
		}
	}
	return errors.Join(err, b.Store.RemoveFact(ctx, kind, pausedName))
}

// CleanUp takes back what a backup has left behind that ended together with the agent.
func (b *Backups) CleanUp(ctx context.Context) error {
	err := errors.Join(b.removeLeftovers(ctx), os.RemoveAll(b.testDir()), os.RemoveAll(filepath.Dir(b.nodeDatabase())))
	ids, failed := store.Fact[[]string](ctx, b.Store, kind, pausedName)
	if errors.Is(failed, store.ErrNotFound) {
		return err
	}
	return errors.Join(err, failed, b.wake(ctx, ids))
}
