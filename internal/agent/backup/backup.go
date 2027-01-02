// Package backup keeps copies of the node and of its apps in another place, with restic. It
// also brings them back, and tests that it can. Everything is encrypted with the recovery key
// of the node before it leaves.
package backup

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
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
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// Node is the item with the settings, the people, and the secrets of the node itself.
	Node = "@node"

	// kind is that of the documents and facts of this package.
	kind       = "backup"
	skipPrefix = "skip/"
	pausedName = "paused"

	// cleanInterval is how often the space of old backups becomes free.
	cleanInterval = 7 * 24 * time.Hour
	// pauseTimeout bounds how long an app stands still for its backup, unless the copy before took
	// longer. restic has to look at each file then, also if hardly any has changed.
	pauseTimeout = 30 * time.Minute
)

// place names what the node stores about a place for backups: a document, and a fact.
type place struct{ target, status string }

var (
	first  = place{"target", "status"}
	second = place{"second", "second"}
)

// saved is the document of a place.
type saved struct {
	Target
	// Secret is the name of the one with the login. Without it, that is the first of secrets.
	Secret string `json:"secret,omitempty"`
}

// secrets are the names for the logins: one for each place, and one for a change.
var secrets = []string{"backups", "backups-2", "backups-3"}

func (s saved) secret() string { return vault.Service(cmp.Or(s.Secret, secrets[0])) }

// ErrNoTarget means that the node makes no backups.
var ErrNoTarget = fault.New("Choose first where the backups go.")

var errStarted = fault.New("One of its containers has started meanwhile, so the copy may be damaged. Try again.")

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
	// pausing is locked while containers stand still on purpose.
	pausing sync.Mutex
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

// Contents is how much of what a backup of an app has. It also has the settings of the app.
type Contents struct {
	Volumes int `json:"volumes,omitempty"`
	Folders int `json:"folders,omitempty"`
	Secrets int `json:"secrets,omitempty"`
}

// Status is what the node knows about its backups without asking the target.
type Status struct {
	Backups []Backup `json:"backups"` // newest first
	Stored  uint64   `json:"stored"`
	// Free and Total are the space at the target, if it says that.
	Free  *uint64 `json:"free,omitempty"`
	Total *uint64 `json:"total,omitempty"`
	// Problem is why the target did not answer the last time.
	Problem string `json:"problem,omitempty"`
	// Failures are those of the last attempts by the name of the item, and Tests by the ID of
	// the backup.
	Failures map[string]Failure `json:"failures,omitempty"`
	Tests    map[string]Test    `json:"tests,omitempty"`
	// Contents say what the last backup of an app has, by its name.
	Contents  map[string]Contents `json:"contents,omitempty"`
	CleanedAt time.Time           `json:"cleaned_at"`
}

// Of returns the backups of an item, newest first.
func (s Status) Of(item string) []Backup {
	return slices.DeleteFunc(slices.Clone(s.Backups), func(b Backup) bool { return b.Item != item })
}

// Find returns a backup by its ID.
func (s Status) Find(id string) (Backup, error) {
	i := slices.IndexFunc(s.Backups, func(b Backup) bool { return b.ID == id })
	if i < 0 {
		return Backup{}, fault.Missing("There is no such backup any more.")
	}
	return s.Backups[i], nil
}

func validItem(name string) bool { return name == Node || compose.ValidName.MatchString(name) }

// Status returns what the node knows about its backups.
func (b *Backups) Status(ctx context.Context) (Status, error) {
	return store.OptionalFact[Status](ctx, b.Store, kind, first.status)
}

func (b *Backups) update(ctx context.Context, edit func(*Status)) error {
	return b.updateAll(ctx, func(status *Status, attempts []Attempt) []Attempt {
		edit(status)
		return attempts
	})
}

// updateAll is update for an edit that also changes which attempts the node remembers.
func (b *Backups) updateAll(ctx context.Context, edit func(*Status, []Attempt) []Attempt) error {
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
	if status.Contents == nil {
		status.Contents = map[string]Contents{}
	}
	known, err := store.OptionalFact[[]Attempt](ctx, b.Store, kind, attemptsName)
	if err != nil {
		return err
	}
	attempts := status.attempts(edit(&status, slices.Clone(known)), time.Now())
	findings := []store.Finding{{Kind: kind, Name: first.status, Value: status}}
	if !slices.EqualFunc(attempts, known, Attempt.same) {
		findings = append(findings, store.Finding{Kind: kind, Name: attemptsName, Value: attempts})
	}
	return b.Store.SaveFacts(ctx, findings...)
}

// Target returns where the backups go, or ErrNoTarget.
func (b *Backups) Target(ctx context.Context) (Target, error) {
	saved, err := b.placed(ctx, first)
	return saved.Target, err
}

func (b *Backups) placed(ctx context.Context, p place) (saved, error) {
	document, _, err := store.Load[saved](ctx, b.Store, kind, p.target)
	if errors.Is(err, store.ErrNotFound) {
		err = ErrNoTarget
	}
	return document, err
}

// TargetSince returns when the target was changed the last time. It is zero without one.
func (b *Backups) TargetSince(ctx context.Context) (time.Time, error) {
	document, err := b.Store.Document(ctx, kind, first.target, 0)
	if errors.Is(err, store.ErrNotFound) {
		return time.Time{}, nil
	}
	return document.CreatedAt, err
}

// Login returns what opens the target.
func (b *Backups) Login(ctx context.Context) (Login, error) { return b.login(ctx, first) }

func (b *Backups) login(ctx context.Context, p place) (Login, error) {
	saved, err := b.placed(ctx, p)
	if err != nil {
		return Login{}, err
	}
	values, err := b.Platform.Vault.Values(ctx, saved.secret())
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
		return readServerKey(ctx, b.Runner, target.Server)
	}
	if target.Folder != nil && target.Folder.Disk == "" {
		target.Folder.Apart, err = b.apart(target.Folder.Path)
	}
	return err
}

// Prepare checks that a target works, and makes it ready for the first backup. other is the
// recovery key of another node, which has made backups there before.
func (b *Backups) Prepare(ctx context.Context, target Target, login Login, other string) error {
	prepare := func(like *repository) error {
		return b.at(ctx, target, login, func(r repository) error { return b.prepare(ctx, r, other, like) })
	}
	opened := false
	err := b.in(ctx, second, func(r repository) error {
		if _, err := r.query(ctx, "--no-lock", "cat", "config"); err != nil {
			return err
		}
		opened = true
		return prepare(&r)
	})
	if opened || ctx.Err() != nil {
		return err
	}
	// There may be no second place, and a broken one must not keep anybody from having a first.
	return prepare(nil)
}

func (b *Backups) prepare(ctx context.Context, r repository, other string, like *repository) error {
	if err := r.prepare(ctx, b.Platform.Compose.RuntimeDir, strings.TrimSpace(other), like); err != nil {
		return err
	}
	return r.mark()
}

// SetTarget stores where backups go. Without a target, there are none any more, and so no
// copies either.
func (b *Backups) SetTarget(ctx context.Context, actor string, target *Target, login Login) error {
	other, err := b.Second(ctx)
	if err != nil {
		return err
	}
	if other != nil && (target == nil || target.Same(other)) {
		if err := b.SetSecond(ctx, actor, nil, Login{}); err != nil {
			return err
		}
	}
	return b.put(ctx, actor, first, target, login)
}

// put stores a place. It writes the login next to the one of today, so that neither ever
// belongs to the other target, even if the agent ends meanwhile.
func (b *Backups) put(ctx context.Context, actor string, p place, target *Target, login Login) error {
	unused, err := b.unusedSecrets(ctx)
	if err != nil {
		return err
	}
	if err := b.Store.RemoveFact(ctx, kind, p.status); err != nil {
		return err
	}
	if target == nil {
		if err := store.Remove(ctx, b.Store, actor, kind, p.target); err != nil {
			return err
		}
		return b.dropSecrets(ctx)
	}
	document := saved{Target: *target, Secret: unused[0]}
	if login != (Login{}) {
		if err := b.Platform.Vault.Replace(ctx, document.secret(), map[string]string{"USER": login.User, "PASSWORD": login.Password}); err != nil {
			return err
		}
	} else if err := b.Platform.Vault.Delete(ctx, document.secret()); err != nil {
		return err
	}
	if err := store.Save(ctx, b.Store, actor, kind, p.target, document); err != nil {
		return err
	}
	return b.dropSecrets(ctx)
}

// unusedSecrets returns the names of secrets that belong to no place.
func (b *Backups) unusedSecrets(ctx context.Context) ([]string, error) {
	unused := slices.Clone(secrets)
	for _, p := range []place{first, second} {
		document, err := b.placed(ctx, p)
		if err != nil && !errors.Is(err, ErrNoTarget) {
			return nil, err
		}
		if err == nil {
			unused = slices.DeleteFunc(unused, func(name string) bool { return vault.Service(name) == document.secret() })
		}
	}
	return unused, nil
}

// dropSecrets deletes the logins that belong to no place.
func (b *Backups) dropSecrets(ctx context.Context) error {
	unused, err := b.unusedSecrets(ctx)
	for _, name := range unused {
		err = errors.Join(err, b.Platform.Vault.Delete(ctx, vault.Service(name)))
	}
	return err
}

// at opens a target, does something there, and closes it again.
func (b *Backups) at(ctx context.Context, target Target, login Login, do func(repository) error) error {
	r, closeTarget, err := b.open(ctx, &target, login)
	if err == nil {
		err = do(r)
	}
	return errors.Join(err, closeTarget())
}

// in is at for a place of the node.
func (b *Backups) in(ctx context.Context, p place, do func(repository) error) error {
	document, err := b.placed(ctx, p)
	if err != nil {
		return err
	}
	login, err := b.login(ctx, p)
	if err != nil {
		return err
	}
	return b.at(ctx, document.Target, login, do)
}

// with is in for the first place.
func (b *Backups) with(ctx context.Context, do func(repository) error) error {
	return b.in(ctx, first, do)
}

// Refresh reads the list of backups again, and notes if the place does not answer.
func (b *Backups) Refresh(ctx context.Context) error {
	err := b.with(ctx, func(r repository) error {
		status, err := b.Status(ctx)
		if err != nil {
			return err
		}
		return b.refresh(ctx, r, status.Stored == 0)
	})
	if err == nil || ctx.Err() != nil || errors.Is(err, ErrNoTarget) {
		return err
	}
	return errors.Join(err, b.update(ctx, func(status *Status) { status.Problem = err.Error() }))
}

// refresh reads the list again, and with measure also how much space all backups need. That
// takes a while.
func (b *Backups) refresh(ctx context.Context, r repository, measure bool) error {
	backups, _, err := r.list(ctx)
	if err != nil {
		return err
	}
	var stored uint64
	if measure && len(backups) > 0 {
		if stored, err = r.size(ctx); err != nil {
			// That takes longest at a place that is new to this node. Only a number is missing.
			slog.Warn("cannot measure the backups", "error", err)
			measure = false
		}
	}
	return b.update(ctx, func(status *Status) {
		if status.Problem, status.Backups = "", backups; measure {
			status.Stored = stored
		}
		status.Free, status.Total = r.space()
		maps.DeleteFunc(status.Tests, func(id string, _ Test) bool {
			return !slices.ContainsFunc(backups, func(b Backup) bool { return b.ID == id })
		})
	})
}

// Save makes a backup of an item, and returns its ID. It has the parts in needed even if the
// user wants no backup of them.
func (b *Backups) Save(ctx context.Context, item string, beforeChange bool, log Log, needed ...string) (id string, err error) {
	var contents Contents
	err = b.with(ctx, func(r repository) error {
		if item == Node {
			id, err = b.saveNode(ctx, r, beforeChange, log)
		} else {
			id, contents, err = b.saveApp(ctx, r, item, beforeChange, log, needed)
		}
		return err
	})
	if err != nil && ctx.Err() != nil { // Somebody has canceled it, so nothing is wrong.
		return "", err
	}
	ctx = context.WithoutCancel(ctx)
	if err != nil {
		return "", errors.Join(err, b.update(ctx, func(status *Status) {
			status.Failures[item] = Failure{At: time.Now().UTC(), Problem: err.Error()}
		}))
	}
	return id, b.update(ctx, func(status *Status) {
		if delete(status.Failures, item); item != Node {
			status.Contents[item] = contents
		}
	})
}

// Finish removes backups that are too old, and reads which there are now. With clean, it also
// frees their space now and then. Nothing may copy the backups meanwhile, because that reads
// them without a lock.
func (b *Backups) Finish(ctx context.Context, log Log, clean bool) error {
	status, err := b.Status(ctx)
	if err != nil {
		return err
	}
	err = b.with(ctx, func(r repository) error {
		cleaned := status.CleanedAt
		if err := r.tidy(ctx, log, clean, &cleaned); err != nil {
			return err
		}
		if err := b.update(ctx, func(status *Status) { status.CleanedAt = cleaned }); err != nil {
			return err
		}
		return b.refresh(ctx, r, true)
	})
	if err != nil && ctx.Err() == nil {
		// It fails for the same reason again if the place does not answer, and notes that.
		_ = b.Refresh(ctx)
	}
	return err
}

// tidy removes backups that are too old. With clean, it also frees their space now and then.
// cleaned is when it has done so the last time.
func (r repository) tidy(ctx context.Context, log Log, clean bool, cleaned *time.Time) error {
	_, drafts, err := r.list(ctx)
	if err != nil {
		return err
	}
	clean = clean && !cleaned.IsZero() && time.Since(*cleaned) > cleanInterval
	if err := r.keep(ctx, log, drafts, clean); err != nil {
		return err
	}
	if clean || cleaned.IsZero() {
		*cleaned = time.Now().UTC()
	}
	return nil
}

// recordFile has what a backup needs besides files. It is in memory, because it has secrets.
func (b *Backups) recordFile() string {
	return filepath.Join(b.Platform.Compose.RuntimeDir, "backup.json")
}

// Record describes an app in a backup.
type Record struct {
	Name   string           `json:"name"`
	App    apps.App         `json:"app"`
	Routes []platform.Route `json:"routes,omitempty"`
	Access platform.Access  `json:"access,omitzero"`
	// SignOn is missing if the app has no single sign-on.
	SignOn *platform.SignOn `json:"signOn,omitempty"`
	// Outgoing is missing if the app may connect to everything.
	Outgoing *platform.Outgoing `json:"outgoing,omitempty"`
	// Email is missing if the app may not send emails.
	Email   *platform.Email   `json:"email,omitempty"`
	Secrets map[string]string `json:"secrets,omitempty"`
	// Dir is the folder of the app itself, with its compose.yaml.
	Dir     string   `json:"dir,omitempty"`
	Volumes []Volume `json:"volumes,omitempty"`
	// Folders are other folders of the node that the app uses.
	Folders []string `json:"folders,omitempty"`
	// Placement is where the app had its data then.
	Placement apps.Placement `json:"placement,omitzero"`
	// Dumps are the files with databases as SQL.
	Dumps []string `json:"dumps,omitempty"`
}

// Volume is a volume in a backup.
type Volume struct {
	// Key is what the compose.yaml calls it, and Name its real name.
	Key    string `json:"key"`
	Name   string `json:"name"`
	Folder string `json:"folder"`
}

// Part is a volume or a folder of an app.
type Part struct {
	Volume
	// Problem is why a backup cannot have it.
	Problem string
	// Container has it if it is a volume without a name. It is empty for all others.
	Container string
	Skipped   bool
}

// unknownPart is the problem of a volume for which nobody could ask Docker.
const unknownPart = "Nodekeep cannot look at it now."

// Parts returns the volumes and folders of an app. Folders have no key. If Docker does not answer, it
// returns the error, and also what it knows without Docker.
func (b *Backups) Parts(ctx context.Context, name string, definition apps.Definition) ([]Part, error) {
	left, err := b.Skipped(ctx, name)
	if err != nil {
		return nil, err
	}
	var parts []Part
	var failed error
	for _, volume := range definition.Volumes {
		part := Part{Volume: Volume{Key: volume.Key, Name: volume.Name}, Skipped: slices.Contains(left, volume.Name)}
		if failed != nil { // Docker would let each volume wait again.
			part.Problem = unknownPart
			parts = append(parts, part)
			continue
		}
		switch found, err := b.Docker.Volume(ctx, volume.Name); {
		case errors.Is(err, docker.ErrNotFound):
			part.Problem = "It does not exist yet."
		case err != nil:
			part.Problem, failed = unknownPart, err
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
		part := Part{Volume: Volume{Name: folder.Path, Folder: folder.Path}, Skipped: slices.Contains(left, folder.Path)}
		switch {
		case folder.ReadOnly:
			part.Folder, part.Problem = "", "The app only reads it."
		case folder.System:
			part.Folder, part.Problem = "", "It belongs to the system."
		}
		parts = append(parts, part)
	}
	if failed != nil {
		return parts, failed
	}
	unnamed, err := b.Unnamed(ctx, name)
	for _, container := range unnamed {
		parts = append(parts, Part{Volume: Volume{Name: "Unnamed volume of " + container}, Container: container, Problem: "Give it a name in the compose.yaml, so that Nodekeep can find it again."})
	}
	return parts, err
}

// unnamedVolume is what Docker calls a volume for which neither the compose.yaml nor the image
// has a name.
var unnamedVolume = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Unnamed returns the containers of an app that keep data in a volume without a name. Once
// they are made again, they get another one, which is empty.
func (b *Backups) Unnamed(ctx context.Context, app string) ([]string, error) {
	containers, err := b.Docker.List(ctx)
	var names []string
	for _, container := range containers {
		if container.Stack == app && slices.ContainsFunc(container.Volumes, unnamedVolume.MatchString) {
			names = append(names, container.Name)
		}
	}
	return names, err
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

// Forget removes what the node knows about an app that is gone with its data. Another app can
// have the same name later. The backups stay.
func (b *Backups) Forget(ctx context.Context, actor, app string) error {
	if err := b.Skip(ctx, actor, app, nil); err != nil {
		return err
	}
	// Another app with this name did not fail.
	return b.updateAll(ctx, func(status *Status, attempts []Attempt) []Attempt {
		delete(status.Failures, app)
		delete(status.Contents, app)
		return slices.DeleteFunc(attempts, func(a Attempt) bool { return a.Item == app && a.Problem != "" })
	})
}

func (b *Backups) saveApp(ctx context.Context, r repository, name string, beforeChange bool, log Log, needed []string) (string, Contents, error) {
	app, _, err := b.Apps.Load(ctx, name)
	if err != nil {
		return "", Contents{}, err
	}
	definition, err := b.Apps.Definition(ctx, name, app)
	if err != nil {
		return "", Contents{}, err
	}
	record := Record{Placement: definition.Placement, Name: name, App: app, Dir: b.Platform.Compose.Path(name)}
	parts, err := b.Parts(ctx, name, definition)
	if err != nil {
		return "", Contents{}, err
	}
	paths := []string{record.Dir}
	if _, err := os.Stat(record.Dir); errors.Is(err, os.ErrNotExist) {
		record.Dir, paths = "", nil
	}
	var left []string
	for _, part := range parts {
		skipped := part.Skipped && !slices.Contains(needed, part.Name)
		if skipped {
			left = append(left, part.Name)
		}
		switch {
		case part.Folder == "" || skipped:
			if part.Problem != "" {
				log.Log("Without " + part.Name + ". " + part.Problem)
			}
			continue
		case part.Key != "":
			record.Volumes = append(record.Volumes, part.Volume)
		default:
			record.Folders = append(record.Folders, part.Folder)
		}
		if host.Lost(part.Folder) {
			return "", Contents{}, fault.Newf("The disk with %s is missing, so %s has no new backup. Connect the disk.", part.Folder, app.Title)
		}
		paths = append(paths, part.Folder)
	}
	if record.Routes, err = b.Platform.RoutesOf(ctx, name); err != nil {
		return "", Contents{}, err
	}
	if record.Access, err = b.Platform.Access(ctx, name); err != nil {
		return "", Contents{}, err
	}
	if record.SignOn, _, err = b.Platform.SignOn(ctx, name); err != nil {
		return "", Contents{}, err
	}
	if record.Outgoing, _, err = b.Platform.Outgoing(ctx, name); err != nil {
		return "", Contents{}, err
	}
	if record.Email, _, err = b.Platform.Email(ctx, name); err != nil {
		return "", Contents{}, err
	}
	if record.Secrets, err = b.Apps.Values(ctx, name); err != nil {
		return "", Contents{}, err
	}
	defer os.RemoveAll(b.dumpDir())
	if record.Dumps, err = b.dump(ctx, log, name, definition, left); err != nil {
		return "", Contents{}, err
	}
	paths = append(paths, record.Dumps...)
	data, err := json.Marshal(record)
	if err != nil {
		return "", Contents{}, err
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(b.recordFile()), 0o700), atomicfile.Write(b.recordFile(), string(data), 0o600)); err != nil {
		return "", Contents{}, err
	}
	defer os.Remove(b.recordFile())

	excluded := append(foreignVolumes(record), filepath.Join(b.Platform.Compose.Path(name), ".env"))
	id, err := b.save(ctx, r, log, name, beforeChange, append(paths, b.recordFile()), excluded, func(c docker.Container) bool { return c.Stack == name })
	return id, Contents{Volumes: len(record.Volumes), Folders: len(record.Folders), Secrets: len(record.Secrets)}, err
}

// foreignVolumes returns the volumes that Nodekeep has brought to a folder of the app, because the
// app has all of a disk. They belong to other apps, whose backups have them.
func foreignVolumes(record Record) []string {
	var foreign []string
	for _, folder := range record.Folders {
		for _, place := range []string{host.VolumesFolder, filepath.Join("*", host.VolumesFolder)} {
			found, _ := filepath.Glob(filepath.Join(pattern(folder), place, "*"))
			foreign = append(foreign, slices.DeleteFunc(found, func(path string) bool {
				return slices.ContainsFunc(record.Volumes, func(volume Volume) bool { return volume.Folder == path })
			})...)
		}
	}
	return foreign
}

func (b *Backups) saveNode(ctx context.Context, r repository, beforeChange bool, log Log) (string, error) {
	database := b.nodeDatabase()
	dir := filepath.Dir(database)
	defer os.RemoveAll(dir)
	// What an earlier attempt has left is in the way.
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return "", err
	}
	if err := b.Store.CopyTo(ctx, database); err != nil {
		return "", err
	}
	return b.save(ctx, r, log, Node, beforeChange, append(b.nodeFiles(), database), nil, func(c docker.Container) bool {
		service, ok := platform.Find(c.Stack)
		return ok && service.Stateful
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
func (b *Backups) save(ctx context.Context, r repository, log Log, name string, beforeChange bool, paths, excluded []string, uses func(docker.Container) bool) (id string, err error) {
	tags := []string{itemTag + name}
	if beforeChange {
		tags = append(tags, changeTag)
	}
	in := func(state string) ([]docker.Container, error) {
		containers, err := b.Docker.List(ctx)
		return slices.DeleteFunc(containers, func(c docker.Container) bool { return !uses(c) || c.State != state }), err
	}
	running, err := in("running")
	if err != nil {
		return "", err
	}
	draft, limit := "", pauseTimeout
	if len(running) > 0 {
		log.Log("Copy what has changed")
		began := time.Now()
		draft, err = r.save(ctx, drafts{log}, paths, excluded, []string{itemTag + name, draftTag}, "")
		if err != nil && (ctx.Err() != nil || !errors.Is(err, errIncomplete)) { // They have come and gone.
			return "", err
		}
		limit = max(limit, time.Since(began))
		// That can take hours, so others may run now.
		if running, err = in("running"); err != nil {
			return "", err
		}
	}
	// They fail again and again, and nobody can make them stand still.
	broken, err := in("restarting")
	if err != nil {
		return "", err
	}
	good := false
	copyAll := func(ctx context.Context) error {
		if id, err = r.save(ctx, log, paths, excluded, tags, draft); err != nil {
			return err
		}
		started, err := in("running")
		started = slices.DeleteFunc(started, func(c docker.Container) bool {
			return slices.ContainsFunc(broken, func(other docker.Container) bool { return other.ID == c.ID })
		})
		if err == nil && len(started) > 0 {
			err = errStarted
		}
		good = err == nil
		return err
	}
	if len(running) == 0 {
		err = copyAll(ctx)
	} else {
		err = b.paused(ctx, running, limit, func(ctx context.Context) error {
			log.Log("Copy the rest while it stands still")
			return copyAll(ctx)
		})
	}
	if id != "" && !good { // Nobody must take it for a good one.
		return "", errors.Join(err, r.forget(context.WithoutCancel(ctx), log, id))
	}
	return id, err
}

// drafts leaves out warnings, because the next backup tells the same again.
type drafts struct{ log Log }

func (d drafts) Log(line string) { d.log.Log(line) }

func (drafts) Warn(string) {}

// paused does something while containers stand still. If the agent ends meanwhile, it wakes
// them up when it starts again.
func (b *Backups) paused(ctx context.Context, containers []docker.Container, limit time.Duration, do func(context.Context) error) error {
	b.pausing.Lock()
	defer b.pausing.Unlock()
	// Those that an earlier attempt could not wake up get another chance.
	ids, err := store.OptionalFact[[]string](ctx, b.Store, kind, pausedName)
	if err != nil {
		return err
	}
	for _, container := range containers {
		ids = append(ids, container.ID)
	}
	if err := b.Store.SaveFact(ctx, kind, pausedName, ids); err != nil {
		return err
	}
	pausing, cancel := context.WithTimeoutCause(ctx, limit, fmt.Errorf("the copy took longer than %s", text.Duration(limit)))
	defer cancel()
	for _, container := range containers {
		if err = b.Docker.Pause(pausing, container.ID); err != nil {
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

// wake lets containers go on. It remembers them until that has worked.
func (b *Backups) wake(ctx context.Context, ids []string) error {
	containers, err := b.Docker.List(ctx)
	var failed error
	for _, id := range ids {
		// Without the list, any of them could stand still.
		if err != nil || slices.ContainsFunc(containers, func(c docker.Container) bool { return c.ID == id && c.State == "paused" }) {
			failed = errors.Join(failed, b.Docker.Unpause(ctx, id))
		}
	}
	if failed != nil {
		return failed
	}
	return b.Store.RemoveFact(ctx, kind, pausedName)
}

// Wake lets containers go on that still stand still after a backup, for example because Docker
// did not answer.
func (b *Backups) Wake(ctx context.Context) error {
	if !b.pausing.TryLock() {
		return nil
	}
	defer b.pausing.Unlock()
	ids, err := store.OptionalFact[[]string](ctx, b.Store, kind, pausedName)
	if err != nil || len(ids) == 0 {
		return err
	}
	return b.wake(ctx, ids)
}

// CleanUp takes back what a backup has left behind that ended together with the agent. The apps
// come first, because nobody can use them.
func (b *Backups) CleanUp(ctx context.Context) error {
	return errors.Join(b.Wake(ctx), b.removeLeftovers(ctx), os.RemoveAll(b.testDir()), os.RemoveAll(b.dumpDir()), os.RemoveAll(filepath.Dir(b.nodeDatabase())))
}
