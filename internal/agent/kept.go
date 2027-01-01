package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/mirror"
	"github.com/mbrosenberg/nodekeep/internal/agent/pocketid"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factKept is a keptThing, by its ID.
	factKept = "kept"
	// factKeptName is the name of a file that an upload has replaced, by the ID of its keptThing and
	// where it waits.
	factKeptName = "kept-name"
	// keepRemoved is how long a removed thing stays.
	keepRemoved = 7 * 24 * time.Hour
	// quickSize is how long a run counts how much space a removed thing takes. TidyMoves has more time.
	quickSize = 3 * time.Second
	// comeBackTimeout is how long a removal has to take itself back, which can start an app again.
	comeBackTimeout = 30 * time.Minute
	// settleTime is how old a removed thing is before TidyMoves forgets it because its files are not
	// there. They can still be on their way.
	settleTime = time.Hour
	// keptValue is the only value of a secret at vault.Kept. It has a keptSecrets.
	keptValue = "content"
)

// How far a removed thing is on its way.
const (
	keptLeaving   = "leaving"   // A run has begun to set it aside.
	keptReturning = "returning" // A run has begun to bring it back.
	keptEnding    = "ending"    // It is being deleted, and nobody can bring it back any more.
)

var (
	errNotKept  = fault.Missing("Nodekeep does not keep this any more.")
	errHalfBack = fault.New("Only a part of it is back.")
)

// keptThing is something that somebody has removed. It has all that brings it back, but for what only
// OpenBao may know.
type keptThing struct {
	Kind nodekeepv1.KeptKind `json:"kind"`
	// Title, Place and Key are those of the contract.
	Title string `json:"title"`
	Place string `json:"place,omitempty"`
	Key   string `json:"key,omitempty"`
	// Actor has removed it with Run, which is empty for what was only replaced.
	Actor string    `json:"actor"`
	Run   string    `json:"run,omitempty"`
	At    time.Time `json:"at"`
	Until time.Time `json:"until"`
	// State is empty once all of it is aside.
	State string `json:"state,omitempty"`
	// Size is how much space it takes. It counts only if Counted is set.
	Size    uint64 `json:"size,omitempty"`
	Counted bool   `json:"counted,omitempty"`
	// Secret tells that OpenBao has a part of it.
	Secret bool `json:"secret,omitempty"`

	Volumes []keptVolume `json:"volumes,omitempty"`
	// Folder is the one of the app, with its compose.yaml, if that is gone too.
	Folder *keptMove `json:"folder,omitempty"`
	// Copies are the old copies of these volumes, from before their data has moved, by their keys.
	Copies  oldCopies   `json:"copies,omitempty"`
	Files   *keptFiles  `json:"files,omitempty"`
	App     *keptApp    `json:"app,omitempty"`
	Person  *keptPerson `json:"person,omitempty"`
	Group   *keptGroup  `json:"group,omitempty"`
	Backups *keptPlace  `json:"backups,omitempty"`
	Old     *keptOld    `json:"old,omitempty"`
}

// keptSecrets is what OpenBao knows about a removed thing.
type keptSecrets struct {
	// Values are those of an app, or the single one that somebody has removed.
	Values map[string]string `json:"values,omitempty"`
	// Options are those of volumes, by their names. They can have the password of a file server.
	Options map[string]map[string]string `json:"options,omitempty"`
	// First and Second open the places of the backups.
	First  backup.Login `json:"first,omitzero"`
	Second backup.Login `json:"second,omitzero"`
}

// takenError says that something else has the place or the name of a removed thing. Another attempt
// does not help before somebody has made room.
type takenError struct{ error }

func (e takenError) Unwrap() error { return e.error }

func taken(format string, args ...any) error { return takenError{fault.Newf(format, args...)} }

func isTaken(err error) bool { return errors.As(err, new(takenError)) }

// keptMove is a folder that has gone to another place on the same file system.
type keptMove struct {
	Disk string `json:"disk,omitempty"`
	// Top is the folder at the top of the file system, as diskTop has it.
	Top  string `json:"top"`
	From string `json:"from"`
	To   string `json:"to"`
	// Whole tells that From is a whole disk.
	Whole bool `json:"whole,omitempty"`
	// Link tells that From is a link to a folder, which stays where it is.
	Link bool `json:"link,omitempty"`
}

func (s *service) registerKept() {
	s.Changes.HandleRepair("restore_kept", s.planRestoreKept, func(c *nodekeepv1.Change) change.Scope {
		id := c.GetRestoreKept().GetId()
		scope := change.Scope{Locks: []string{keptLock(id)}, Holds: true, Unsafe: true, Firm: true}
		thing, err := s.findKept(context.Background(), id)
		if err == nil {
			scope.Locks = append(scope.Locks, thing.locks()...)
		}
		return scope
	})
	s.Changes.Handle("remove_kept", s.planRemoveKept)
}

func keptLock(id string) string { return "kept/" + id }

func restoreKept(id string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreKept{RestoreKept: &nodekeepv1.RestoreKept{Id: id}}}
}

// locks returns what a run needs to bring the thing back.
func (k keptThing) locks() []string {
	var locks []string
	for _, volume := range k.Volumes {
		locks = append(locks, volumeLock(volume.Name))
	}
	switch k.Kind {
	case nodekeepv1.KeptKind_KEPT_KIND_APP:
		locks = append(locks, workloadLock(k.Key))
	case nodekeepv1.KeptKind_KEPT_KIND_SECRET:
		locks = append(locks, "secret/"+k.Key)
		if app := vault.Name(k.Key); k.Key == vault.App(app) {
			locks = append(locks, workloadLock(app))
		}
	case nodekeepv1.KeptKind_KEPT_KIND_PERSON, nodekeepv1.KeptKind_KEPT_KIND_GROUP:
		locks = append(locks, peopleLock)
	case nodekeepv1.KeptKind_KEPT_KIND_BACKUP_PLACE:
		locks = append(locks, backupLock)
	}
	if k.Files != nil {
		locks = append(locks, k.Files.locks()...)
	}
	return locks
}

// about returns what subjectsOf does not find in the locks.
func (k keptThing) about() []store.Subject {
	switch k.Kind {
	case nodekeepv1.KeptKind_KEPT_KIND_PERSON:
		return []store.Subject{change.Subject(aboutPerson, k.Key)}
	case nodekeepv1.KeptKind_KEPT_KIND_GROUP:
		return []store.Subject{change.Subject(aboutGroup, k.Key)}
	}
	return nil
}

// moves returns where the files of the thing are.
func (k keptThing) moves() []keptMove {
	var moves []keptMove
	for _, volume := range k.Volumes {
		if volume.Files != nil {
			moves = append(moves, *volume.Files)
		}
	}
	if k.Files != nil {
		moves = append(moves, k.Files.move())
	}
	if k.Folder != nil {
		moves = append(moves, *k.Folder)
	}
	if k.Old != nil {
		moves = append(moves, k.Old.Files...)
	}
	return moves
}

// ownersIn returns the apps whose volumes wait in a folder for moved volumes, or are still there. One that
// is gone has no name, because another app can have that now.
func (k keptThing) ownersIn(folder string) []string {
	var owners []string
	for _, volume := range k.Volumes {
		place := volume.Placed
		if volume.Files != nil {
			place = volume.Files.To
		}
		if !host.Within(place, folder) {
			continue
		}
		if k.App != nil && k.State == "" {
			volume.App = ""
		}
		owners = append(owners, volume.App)
	}
	return owners
}

// kept returns all that somebody has removed, by ID.
func (s *service) kept(ctx context.Context) (map[string]keptThing, error) {
	things, err := store.Facts[keptThing](ctx, s.Store, factKept)
	if err != nil {
		return nil, err
	}
	for id, thing := range things {
		if things[id], err = s.withNames(ctx, id, thing); err != nil {
			return nil, err
		}
	}
	return things, nil
}

// findKept returns one removed thing, or store.ErrNotFound.
func (s *service) findKept(ctx context.Context, id string) (keptThing, error) {
	thing, err := store.Fact[keptThing](ctx, s.Store, factKept, id)
	if err != nil {
		return thing, err
	}
	return s.withNames(ctx, id, thing)
}

// stillKept returns one removed thing that can come back, unless something is in its way.
func (s *service) stillKept(ctx context.Context, id string) (keptThing, error) {
	thing, err := s.findKept(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && thing.State == keptEnding {
		return thing, errNotKept
	}
	return thing, err
}

// withNames adds the names of the files that are facts of their own.
func (s *service) withNames(ctx context.Context, id string, thing keptThing) (keptThing, error) {
	if thing.Files == nil || !thing.Files.Listed {
		return thing, nil
	}
	names, err := store.FactsBelow[string](ctx, s.Store, factKeptName, id)
	thing.Files.Names = slices.Sorted(maps.Values(names))
	thing.Title = titleOfNames(thing.Files.Names)
	return thing, err
}

func (s *service) saveKept(ctx context.Context, id string, thing keptThing) error {
	return errors.Join(s.storeKept(ctx, id, thing), s.Store.Sync(ctx))
}

// storeKept is saveKept for what a power failure may take back.
func (s *service) storeKept(ctx context.Context, id string, thing keptThing) error {
	if thing.Files != nil && thing.Files.Listed {
		files := *thing.Files
		files.Names, thing.Files = nil, &files
	}
	return s.Store.SaveFact(ctx, factKept, id, thing)
}

// keptStep sets something aside. Before anything happens, Nodekeep knows how all of it comes back, so a
// failure or the end of the agent does that. look completes what the thing is, and returns what only
// OpenBao may know, or nil. away does the rest, which can also be up to later steps. The last one of them
// calls isKept.
func (s *service) keptStep(user store.User, title, id string, thing *keptThing, look func(context.Context, *change.Run) (*keptSecrets, error), away func(context.Context, *change.Run) error) change.Step {
	return change.Step{
		Title: title, UndoTimeout: comeBackTimeout,
		Guard: func(context.Context) (*nodekeepv1.Change, error) { return restoreKept(id), nil },
		Do: func(ctx context.Context, run *change.Run) error {
			var hidden *keptSecrets
			if look != nil {
				var err error
				if hidden, err = look(ctx, run); err != nil {
					return err
				}
			}
			thing.Run = run.ID()
			if err := s.beginKeep(ctx, id, thing, hidden, run); err != nil || away == nil {
				return err
			}
			return away(ctx, run)
		},
		Undo: func(ctx context.Context, run *change.Run) error {
			thing, err := s.findKept(ctx, id)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			for _, step := range s.stepsBack(user, id, &thing) {
				if err := step.Do(ctx, run); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// beginKeep notes how a thing comes back, and who removes it. That is before anything happens to it.
func (s *service) beginKeep(ctx context.Context, id string, thing *keptThing, hidden *keptSecrets, run *change.Run) error {
	thing.Actor, thing.At = run.State().Actor, time.Now()
	thing.Until, thing.State, thing.Secret = thing.At.Add(keepRemoved), keptLeaving, hidden != nil
	// The fact comes first. Without it, nobody would find the secret again.
	if err := s.saveKept(ctx, id, *thing); err != nil || hidden == nil {
		return err
	}
	return s.hide(ctx, id, *hidden)
}

// isKept notes that all of a thing is aside.
func (s *service) isKept(ctx context.Context, id string, thing *keptThing) error {
	quick, cancel := context.WithTimeout(ctx, quickSize)
	defer cancel()
	thing.Size, thing.Counted = s.sizeOfKept(quick, *thing)
	thing.State = ""
	return s.saveKept(ctx, id, *thing)
}

// sizeOfKept returns how much space a thing takes, and whether that is all of it.
func (s *service) sizeOfKept(ctx context.Context, thing keptThing) (size uint64, all bool) {
	for _, move := range thing.moves() {
		if !s.isThere(move) {
			continue
		}
		part, err := s.sizeOf(ctx, s.System.Path(move.To))
		if err != nil || ctx.Err() != nil {
			return 0, false
		}
		size += part
	}
	return size, true
}

func (s *service) hide(ctx context.Context, id string, hidden keptSecrets) error {
	content, err := json.Marshal(hidden)
	if err != nil {
		return err
	}
	return s.Platform.Vault.Replace(ctx, vault.Kept(id), map[string]string{keptValue: string(content)})
}

// hiddenOf returns what OpenBao knows about a removed thing.
func (s *service) hiddenOf(ctx context.Context, id string, thing keptThing) (hidden keptSecrets, err error) {
	if !thing.Secret {
		return hidden, nil
	}
	values, err := s.Platform.Vault.Values(ctx, vault.Kept(id))
	if err != nil {
		return hidden, err
	}
	if values[keptValue] == "" {
		if thing.State == keptLeaving { // It has not come further than that.
			return hidden, nil
		}
		return hidden, fault.New("OpenBao does not have its secrets any more.")
	}
	return hidden, json.Unmarshal([]byte(values[keptValue]), &hidden)
}

// topFor returns the folder on the same file system as a path in which removed files can wait: the first
// one of some, or the one with the file system itself.
func topFor(table system.MountTable, path string, tops []string) string {
	mount := table.At(path)
	if i := slices.IndexFunc(tops, func(top string) bool { return top != "" && table.At(top) == mount }); i >= 0 {
		return tops[i]
	}
	return mount
}

// newMove returns how a folder goes aside. name is what it is called there.
//
// It is nil if there is nothing.
func (s *service) newMove(ctx context.Context, id, name, path, docker string) (*keptMove, error) {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, err
	}
	disk := diskAt(used, path)
	if err := s.works(ctx, used, disk); err != nil {
		return nil, err
	}
	info, err := os.Lstat(s.System.Path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // That is what a caller has to know.
	}
	if err != nil {
		return nil, err
	}
	table, err := s.System.MountTable()
	if err != nil {
		return nil, err
	}
	tops := []string{docker, folderOf(disk), s.Platform.Dir}
	top := topFor(table, path, slices.DeleteFunc(tops, func(top string) bool { return !host.Within(path, top) }))
	return &keptMove{Disk: disk, Top: top, From: path, To: filepath.Join(hidden(top, keptData, id), name), Link: info.Mode()&fs.ModeSymlink != 0}, nil
}

// reach returns an error if the disk of removed files is not there.
func (s *service) reach(ctx context.Context, move keptMove) error {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return err
	}
	return s.works(ctx, used, move.Disk)
}

func (s *service) isThere(move keptMove) bool {
	_, err := os.Lstat(s.System.Path(move.To))
	return err == nil
}

// makeAside creates the folder in which one removed thing waits. Only root gets into it.
func (s *service) makeAside(top, id string) error {
	if err := s.System.MakeVolumesFolder(top, keptData); err != nil {
		return err
	}
	return s.atTop(top, func(at diskTop) error {
		if err := at.root.Mkdir(at.relative(hidden(top, keptData, id)), 0o700); !errors.Is(err, fs.ErrExist) {
			return err
		}
		return nil
	})
}

// moveAway sets a folder aside.
func (s *service) moveAway(ctx context.Context, id string, move keptMove) error {
	if err := s.reach(ctx, move); err != nil {
		return err
	}
	if err := s.makeAside(move.Top, id); err != nil {
		return err
	}
	return s.atTop(move.Top, func(top diskTop) error {
		do := top.move
		if move.Whole {
			do = top.moveEntries
		}
		if err := do(move.From, move.To); err != nil {
			return explainMove(move.From, err)
		}
		return top.flush()
	})
}

// moveBack brings a folder back. It never replaces anything but an empty folder.
func (s *service) moveBack(ctx context.Context, move keptMove) error {
	if err := s.reach(ctx, move); err != nil {
		return err
	}
	if !s.isThere(move) {
		return nil
	}
	return s.atTop(move.Top, func(top diskTop) error {
		if move.Whole {
			if err := top.moveEntries(move.To, move.From); err != nil {
				return explainMove(move.From, err)
			}
			return top.flush()
		}
		// Whoever can change the disk could lead the volume to any folder of the node.
		if info, err := top.root.Lstat(top.relative(move.To)); err != nil {
			return err
		} else if info.Mode()&fs.ModeSymlink != 0 && !move.Link {
			return fault.Newf("Somebody has put a link in the place of what was in %s.", move.From)
		}
		_ = top.removeEmpty(move.From) // The next line finds out whether that was possible.
		from := top.relative(move.From)
		if _, err := top.root.Lstat(from); err == nil {
			return taken("%s is there again, and has files in it. Move them away first.", move.From)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := top.root.MkdirAll(filepath.Dir(from), 0o755); err != nil {
			return err
		}
		if err := top.move(move.To, move.From); err != nil {
			return explainMove(move.From, err)
		}
		return top.flush()
	})
}

// stepsBack returns what brings a thing back. Each of them can happen a second time.
func (s *service) stepsBack(user store.User, id string, thing *keptThing) []change.Step {
	var steps []change.Step
	switch thing.Kind {
	case nodekeepv1.KeptKind_KEPT_KIND_VOLUME:
		steps = []change.Step{{Title: "Bring back the volume", Do: func(ctx context.Context, run *change.Run) error {
			return s.returnVolumes(ctx, user.Actor(), id, *thing)
		}}}
	case nodekeepv1.KeptKind_KEPT_KIND_APP:
		steps = s.returnApp(user, id, thing)
	case nodekeepv1.KeptKind_KEPT_KIND_FILES:
		steps = []change.Step{{Title: "Bring back the files", UndoTimeout: cleanTimeout, Do: func(ctx context.Context, run *change.Run) error {
			return s.returnFiles(ctx, id, *thing, run)
		}}}
	case nodekeepv1.KeptKind_KEPT_KIND_PERSON:
		steps = []change.Step{{Title: "Tell Pocket ID", Do: func(ctx context.Context, run *change.Run) error {
			return s.returnPerson(ctx, *thing.Person, run)
		}}}
	case nodekeepv1.KeptKind_KEPT_KIND_GROUP:
		steps = []change.Step{{Title: "Tell Pocket ID", Do: func(ctx context.Context, _ *change.Run) error {
			return s.returnGroup(ctx, *thing.Group)
		}}}
	case nodekeepv1.KeptKind_KEPT_KIND_BACKUP_PLACE:
		steps = []change.Step{{Title: "Use the place again", Do: func(ctx context.Context, run *change.Run) error {
			return s.returnPlace(ctx, user, id, *thing, run)
		}}}
	case nodekeepv1.KeptKind_KEPT_KIND_OLD_DATA:
		steps = []change.Step{{Title: "Bring it back", Do: func(ctx context.Context, _ *change.Run) error { return s.returnOld(ctx, *thing.Old) }}}
	}
	first := steps[0].Do
	steps[0].Do = func(ctx context.Context, run *change.Run) error {
		if err := s.beginReturn(ctx, id, thing); err != nil {
			return err
		}
		return first(ctx, run)
	}
	last := &steps[len(steps)-1]
	do := last.Do
	last.Do = func(ctx context.Context, run *change.Run) error {
		if err := do(ctx, run); err != nil {
			return err
		}
		return s.dropKept(context.WithoutCancel(ctx), id, *thing, run.ID())
	}
	return steps
}

// beginReturn notes that a thing comes back, unless its time has run out this very moment. An upload can
// have added files to it since the plan.
func (s *service) beginReturn(ctx context.Context, id string, thing *keptThing) error {
	s.keeping.Lock()
	defer s.keeping.Unlock()
	now, err := s.stillKept(ctx, id)
	if err != nil {
		return err
	}
	*thing = now
	if thing.State != "" {
		return nil
	}
	thing.State = keptReturning
	return s.saveKept(ctx, id, *thing)
}

// surroundings are what can be in the way of a removed thing. What only some of them need is read once,
// and only then.
type surroundings struct {
	holdings
	people func() ([]pocketid.User, error)
	groups func() ([]pocketid.Group, error)
	// values are the secrets at a path.
	values func(path string) (map[string]string, error)
}

func (s *service) surroundings(ctx context.Context) (surroundings, error) {
	h, err := s.holdings(ctx)
	read := map[string]map[string]string{}
	return surroundings{
		holdings: h,
		people:   sync.OnceValues(func() ([]pocketid.User, error) { return s.Platform.People.Users(ctx) }),
		groups:   sync.OnceValues(func() ([]pocketid.Group, error) { return s.Platform.People.Groups(ctx) }),
		values: func(path string) (map[string]string, error) {
			if values, ok := read[path]; ok {
				return values, nil
			}
			values, err := s.Platform.Vault.Values(ctx, path)
			if err == nil {
				read[path] = values
			}
			return values, err
		},
	}, err
}

// mayReturn returns why a thing cannot come back right now, or nil.
func (s *service) mayReturn(ctx context.Context, h surroundings, id string, thing keptThing) error {
	moves := thing.moves()
	for _, move := range moves {
		if err := s.works(ctx, h.disks, move.Disk); err != nil {
			return err
		}
		if thing.State == "" && !s.isThere(move) {
			return fault.New("Its files are not there any more.")
		}
	}
	if thing.Files != nil {
		return s.freeForFiles(ctx, h.holdings, id, thing)
	}
	if thing.State == "" { // Otherwise, what has its name now is a part of it.
		if err := s.nameIsFree(ctx, h, thing); err != nil {
			return err
		}
		if err := h.safeFor(thing); err != nil {
			return err
		}
	}
	for _, move := range moves {
		if s.isThere(move) && s.hasFiles(move.From) && (!move.Whole || thing.State == "") {
			return taken("%s is there again, and has files in it. Move them away first.", move.From)
		}
	}
	return nil
}

// safeFor returns an error if an app has got a whole disk to which a volume of another one would come
// back. places.volumesIn says why that must not be.
func (h holdings) safeFor(thing keptThing) error {
	for _, volume := range thing.Volumes {
		for _, user := range h.users {
			if user.app != "" && user.app != volume.App && !user.reads && user.folder != "/" && ownPlace(volume.Placed) && host.Within(volume.Placed, user.folder) {
				return taken("%s can change all of %s now, so also the volume %s. Give it another folder first.", text.Capitalize(user.title), user.folder, volume.Name)
			}
		}
	}
	return nil
}

// nameIsFree returns an error if something else has the name of a removed thing.
func (s *service) nameIsFree(ctx context.Context, h surroundings, thing keptThing) error {
	switch thing.Kind {
	case nodekeepv1.KeptKind_KEPT_KIND_VOLUME:
		return freeVolumes(h.holdings, thing)
	case nodekeepv1.KeptKind_KEPT_KIND_APP:
		return s.freeForApp(ctx, h, thing)
	case nodekeepv1.KeptKind_KEPT_KIND_SECRET:
		return freeForSecret(h, thing)
	case nodekeepv1.KeptKind_KEPT_KIND_PERSON:
		return freeForPerson(h, *thing.Person)
	case nodekeepv1.KeptKind_KEPT_KIND_GROUP:
		return freeForGroup(h, *thing.Group)
	case nodekeepv1.KeptKind_KEPT_KIND_BACKUP_PLACE:
		return freeForPlace(h.holdings, *thing.Backups)
	}
	return nil
}

func (s *service) planRestoreKept(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	id := c.GetRestoreKept().GetId()
	repairs := s.owedAs(func(item change.Owed) bool { return item.Change.GetRestoreKept().GetId() == id })
	thing, err := s.stillKept(ctx, id)
	if errors.Is(err, errNotKept) && repairs != nil { // The run has not come so far, or all of it is back.
		return nil, change.ErrNothing
	}
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Bring back " + thing.Title, Summary: thing.Title + " is back.", Repairs: repairs, Completes: thing.State == keptReturning,
		Locks: append(thing.locks(), keptLock(id)), Topics: thing.topics(), Undo: thing.again(), About: thing.about(),
	}
	h, err := s.surroundings(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.mayReturn(ctx, h, id, thing); isTaken(err) && user.Subject == change.Recoverer {
		// Nothing gets lost, and nobody has to wait for this repair.
		plan.Completes = true
		plan.Summary, plan.Undo = thing.Title+" stays aside until "+text.When(thing.Until)+". "+text.Sentence(err.Error()), nil
		plan.Steps = []change.Step{{Title: "Keep what is aside", Do: func(ctx context.Context, _ *change.Run) error { return s.isKept(ctx, id, &thing) }}}
		return plan, nil
	} else if err != nil {
		return nil, err
	}
	if thing.Kind == nodekeepv1.KeptKind_KEPT_KIND_SECRET {
		return s.planReturnSecret(ctx, id, thing)
	}
	plan.Steps = s.stepsBack(user, id, &thing)
	if repairs == nil {
		first := &plan.Steps[0]
		first.Guard = func(context.Context) (*nodekeepv1.Change, error) { return restoreKept(id), nil }
		first.Undo = func(ctx context.Context, _ *change.Run) error {
			// A part of it can be in use already. So the rest follows, instead of all of it going away again.
			if _, err := s.findKept(ctx, id); !errors.Is(err, store.ErrNotFound) {
				return cmp.Or(err, errHalfBack)
			}
			return nil
		}
	}
	if thing.Kind == nodekeepv1.KeptKind_KEPT_KIND_APP {
		if err := s.planReturnApp(ctx, plan, thing); err != nil {
			return nil, err
		}
	}
	plan.Expect(func(ctx context.Context) error {
		// Another run can have brought it back since the plan, or removed it for good.
		now, err := s.stillKept(ctx, id)
		if err != nil {
			return err
		}
		h, err := s.surroundings(ctx)
		if err != nil {
			return err
		}
		return s.mayReturn(ctx, h, id, now)
	})
	return plan, nil
}

// again returns the change that removes the thing once more after it has come back.
func (k keptThing) again() *nodekeepv1.Change {
	switch k.Kind {
	case nodekeepv1.KeptKind_KEPT_KIND_VOLUME:
		if k.Key != "" {
			return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveVolume{RemoveVolume: &nodekeepv1.RemoveVolume{Name: k.Key}}}
		}
	case nodekeepv1.KeptKind_KEPT_KIND_APP:
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveApp{RemoveApp: &nodekeepv1.RemoveApp{Name: k.Key, DeleteData: k.App.Data}}}
	case nodekeepv1.KeptKind_KEPT_KIND_FILES:
		if slices.ContainsFunc(k.Files.Names, func(name string) bool { return strings.Contains(name, "/") }) {
			return nil // An upload has replaced files in several folders, which is no single change.
		}
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveFiles{RemoveFiles: &nodekeepv1.RemoveFiles{From: k.Files.From.filePath(), Names: k.Files.Names}}}
	case nodekeepv1.KeptKind_KEPT_KIND_SECRET:
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSecret{RemoveSecret: &nodekeepv1.RemoveSecret{Path: k.Key, Name: k.Title}}}
	case nodekeepv1.KeptKind_KEPT_KIND_PERSON:
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePerson{RemovePerson: &nodekeepv1.RemovePerson{Id: k.Key}}}
	case nodekeepv1.KeptKind_KEPT_KIND_GROUP:
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveGroup{RemoveGroup: &nodekeepv1.RemoveGroup{Name: k.Key}}}
	case nodekeepv1.KeptKind_KEPT_KIND_BACKUP_PLACE:
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetBackupTarget{SetBackupTarget: &nodekeepv1.SetBackupTarget{Second: k.Backups.First == nil}}}
	}
	return nil
}

func (k keptThing) topics() []nodekeepv1.Topic {
	switch k.Kind {
	case nodekeepv1.KeptKind_KEPT_KIND_VOLUME:
		return []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_DOCKER, nodekeepv1.Topic_TOPIC_NODE}
	case nodekeepv1.KeptKind_KEPT_KIND_APP:
		return []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_NETWORK, nodekeepv1.Topic_TOPIC_SETTINGS, nodekeepv1.Topic_TOPIC_DOCKER, nodekeepv1.Topic_TOPIC_NODE}
	case nodekeepv1.KeptKind_KEPT_KIND_FILES:
		return []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FILES, nodekeepv1.Topic_TOPIC_NODE}
	case nodekeepv1.KeptKind_KEPT_KIND_SECRET:
		return []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_WORKLOADS}
	case nodekeepv1.KeptKind_KEPT_KIND_PERSON, nodekeepv1.KeptKind_KEPT_KIND_GROUP:
		return []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_PEOPLE}
	case nodekeepv1.KeptKind_KEPT_KIND_BACKUP_PLACE:
		return []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_BACKUPS}
	default:
		return []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE}
	}
}

func (s *service) planRemoveKept(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	id := c.GetRemoveKept().GetId()
	find := func(ctx context.Context) (keptThing, error) {
		thing, err := s.findKept(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return thing, errNotKept
		}
		if err == nil && thing.State == keptReturning {
			err = fault.New("It is on its way back.")
		}
		return thing, err
	}
	thing, err := find(ctx)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Remove " + thing.Title + " for good", Summary: thing.Title + " is gone for good.",
		Locks: append(thing.locks(), keptLock(id)), Topics: thing.topics(), About: thing.about(),
	}
	if thing.Size > 0 {
		plan.Summary += " " + text.Size(thing.Size) + " are free again."
	}
	plan.Steps = []change.Step{{Title: "Remove it", Do: func(ctx context.Context, _ *change.Run) error {
		thing, err := find(ctx)
		if err != nil {
			return err
		}
		return s.endKept(context.WithoutCancel(ctx), id, thing)
	}}}
	return plan, nil
}

// endKept deletes a removed thing for good. The fact goes last, so that the next attempt finds what is
// left.
func (s *service) endKept(ctx context.Context, id string, thing keptThing) error {
	for _, move := range thing.moves() {
		if err := s.reach(ctx, move); err != nil {
			return err
		}
	}
	if thing.Kind == nodekeepv1.KeptKind_KEPT_KIND_SECRET && s.owed(vault.Name(thing.Key)) != nil {
		return fault.New("Its app has to be repaired first, and that can need the secret.")
	}
	thing, ok, err := s.beginEnd(ctx, id)
	if err != nil || !ok {
		return err
	}
	if thing.Kind == nodekeepv1.KeptKind_KEPT_KIND_SECRET {
		if err := s.forgetSecret(ctx, id, thing); err != nil {
			return err
		}
	}
	if thing.Person != nil {
		if err := s.forgetPerson(ctx, id, *thing.Person); err != nil {
			return err
		}
	}
	return s.dropKept(ctx, id, thing, "")
}

// beginEnd notes that a thing is about to be deleted. It returns false if somebody brings it back.
func (s *service) beginEnd(ctx context.Context, id string) (thing keptThing, ok bool, err error) {
	s.keeping.Lock()
	defer s.keeping.Unlock()
	thing, err = s.findKept(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && thing.State == keptReturning {
		return thing, false, nil
	}
	if err != nil {
		return thing, false, err
	}
	thing.State = keptEnding
	return thing, true, s.saveKept(ctx, id, thing)
}

// dropKept forgets a thing, with all that is still aside. by is the run that has brought it back, or
// empty if nobody can any more.
func (s *service) dropKept(ctx context.Context, id string, thing keptThing, by string) error {
	var tops []string
	for _, move := range thing.moves() {
		if !slices.Contains(tops, move.Top) {
			tops = append(tops, move.Top)
		}
	}
	for _, top := range tops {
		if err := ignoreMissing(s.throwAwayAt(top, hidden(top, keptData, id), false, func() error { return nil })); err != nil {
			return err
		}
	}
	if thing.Secret {
		if err := s.Platform.Vault.Delete(ctx, vault.Kept(id)); err != nil && !errors.Is(err, vault.ErrNotFound) {
			return err
		}
	}
	if err := s.Store.RemoveFactsBelow(ctx, factKeptName, id); err != nil {
		return err
	}
	if err := errors.Join(s.Store.RemoveFact(ctx, factKept, id), s.Store.Sync(ctx)); err != nil {
		return err
	}
	return s.settleRemoval(ctx, thing.Run, by)
}

// settleRemoval notes that nobody can undo a run any more that has removed something. by is the run that
// has brought it back, or empty.
func (s *service) settleRemoval(ctx context.Context, id, by string) error {
	if id == "" || id == by || s.Changes.Running(id) != nil {
		return nil
	}
	run, err := s.Store.Run(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	things, err := s.kept(ctx)
	if err != nil {
		return err
	}
	for _, other := range things {
		if other.Run == id { // One run can have removed several things, and has only one undo for them.
			by = ""
		}
	}
	if by == "" {
		run.Undo = ""
	} else {
		run.UndoneBy = by
	}
	defer s.Events.Publish(nodekeepv1.Topic_TOPIC_RUNS)
	return s.Changes.Amend(ctx, run)
}

// tidyKept deletes the removed things whose time is over, and forgets those that are not there any more.
func (s *service) tidyKept(ctx context.Context) error {
	things, err := s.kept(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for id, thing := range things {
		if s.Changes.Running(thing.Run) != nil {
			continue
		}
		owed := s.owedAs(func(item change.Owed) bool { return item.Change.GetRestoreKept().GetId() == id })
		if owed != nil || s.Changes.Locked(append(thing.locks(), keptLock(id))...) {
			continue
		}
		moves, away, there := thing.moves(), false, false
		for _, move := range moves {
			away = away || s.reach(ctx, move) != nil
			there = there || s.isThere(move)
		}
		secret := thing.Kind == nodekeepv1.KeptKind_KEPT_KIND_SECRET
		switch over := thing.State == keptEnding || time.Now().After(thing.Until); {
		case secret && s.owed(vault.Name(thing.Key)) != nil: // The repair can need the secret.
		case secret && thing.State == keptLeaving:
			problems = append(problems, s.settleSecret(ctx, id, thing))
		case away && over && s.lostDisk(ctx, moves):
			// Its files are on a disk that the node does not use any more.
			problems = append(problems, s.forgetKept(ctx, id, thing))
		case away:
		case over || len(moves) > 0 && !there && thing.App == nil && time.Since(thing.At) > settleTime:
			slog.Info("delete what was removed", "title", thing.Title, "until", thing.Until)
			problems = append(problems, s.endKept(ctx, id, thing))
		case !thing.Counted:
			if thing.Size, thing.Counted = s.sizeOfKept(ctx, thing); thing.Counted {
				problems = append(problems, s.saveCounted(ctx, id, thing))
			}
		}
	}
	return errors.Join(append(problems, s.sweepKept(ctx, things))...)
}

// saveCounted stores how much space a thing takes, unless somebody has begun to do something with it.
func (s *service) saveCounted(ctx context.Context, id string, thing keptThing) error {
	s.keeping.Lock()
	defer s.keeping.Unlock()
	now, err := s.findKept(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && (now.State != thing.State || !now.At.Equal(thing.At)) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.storeKept(ctx, id, thing)
}

// lostDisk reports whether files are on a disk that the node does not use any more.
func (s *service) lostDisk(ctx context.Context, moves []keptMove) bool {
	used, err := s.usedDisks(ctx)
	return err == nil && slices.ContainsFunc(moves, func(move keptMove) bool {
		_, ok := used[move.Disk]
		return move.Disk != "" && !ok
	})
}

// forgetKept is endKept without the files, which nothing reaches.
func (s *service) forgetKept(ctx context.Context, id string, thing keptThing) error {
	thing.Volumes, thing.Folder, thing.Files, thing.Old = nil, nil, nil, nil
	return s.dropKept(ctx, id, thing, "")
}

// sweepKept deletes removed files that nothing knows any more, once their time is over. A disk can bring
// them from another node, or from the time before it was out of use.
func (s *service) sweepKept(ctx context.Context, things map[string]keptThing) error {
	tops, err := s.tops(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for _, top := range tops {
		folder := filepath.Join(top, host.VolumesFolder, keptData)
		problems = append(problems, ignoreMissing(s.atTop(top, func(at diskTop) error {
			entries, err := fs.ReadDir(at.root.FS(), at.relative(folder))
			for _, entry := range entries {
				info, infoErr := entry.Info()
				if _, ok := things[entry.Name()]; ok || infoErr != nil || time.Since(info.ModTime()) < keepRemoved {
					continue
				}
				err = errors.Join(err, mirror.Quietly(func() error { return at.remove(filepath.Join(folder, entry.Name())) }))
			}
			return err
		})))
	}
	return errors.Join(problems...)
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// tops returns the folders at the top of the file systems that Nodekeep has files on.
func (s *service) tops(ctx context.Context) ([]string, error) {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, err
	}
	volumes, err := s.Docker.Volumes(ctx)
	if err != nil {
		return nil, err
	}
	tops := []string{systemFolder, s.Platform.Dir}
	for name := range used {
		if s.works(ctx, used, name) == nil {
			tops = append(tops, system.DiskFolder(name))
		}
	}
	if i := slices.IndexFunc(volumes, func(v docker.Volume) bool { return v.Kept != "" }); i >= 0 {
		tops = append(tops, dockerFolder(volumes[i].Kept))
	}
	return tops, nil
}

func (s *service) ListKept(ctx context.Context, _ *connect.Request[nodekeepv1.ListKeptRequest]) (*connect.Response[nodekeepv1.ListKeptResponse], error) {
	things, err := s.kept(ctx)
	if err != nil {
		return nil, err
	}
	h, err := s.surroundings(ctx)
	if err != nil {
		return nil, err
	}
	quick, cancel := context.WithTimeout(ctx, quickSize)
	defer cancel()
	response := &nodekeepv1.ListKeptResponse{}
	for id, thing := range things {
		if thing.State == keptEnding || thing.State == keptLeaving && s.Changes.Running(thing.Run) != nil {
			continue
		}
		if thing.Files != nil && len(thing.Files.Names) == 0 { // The upload has not come so far.
			continue
		}
		item := &nodekeepv1.Kept{
			Id: id, Kind: thing.Kind, Title: thing.Title, Place: thing.Place, Key: thing.Key, Actor: thing.Actor, RunId: thing.Run,
			RemoveTime: timestamppb.New(thing.At), EndTime: timestamppb.New(thing.Until), Disks: thing.disks(),
		}
		if !thing.Counted { // The hourly look stores the size, also of what takes longer.
			thing.Size, thing.Counted = s.sizeOfKept(quick, thing)
		}
		if thing.Counted && thing.Size > 0 {
			item.SizeBytes = &thing.Size
		}
		if thing.Files != nil {
			item.Folder, item.Names = thing.Files.From.filePath(), thing.Files.Names
		}
		if err := s.mayReturn(ctx, h, id, thing); err != nil {
			item.Blocked = text.Sentence(publicText(err))
		}
		response.Kept = append(response.Kept, item)
	}
	slices.SortFunc(response.Kept, func(a, b *nodekeepv1.Kept) int {
		return cmp.Or(b.GetRemoveTime().AsTime().Compare(a.GetRemoveTime().AsTime()), cmp.Compare(a.GetId(), b.GetId()))
	})
	return connect.NewResponse(response), nil
}

// publicText returns what a user may read of an error.
func publicText(err error) string {
	var public *fault.Error
	if errors.As(err, &public) {
		return public.Error()
	}
	slog.Warn("cannot find out whether something can come back", "error", err)
	return "Nodekeep cannot find out right now whether it can come back."
}

func (k keptThing) disks() []string {
	var disks []string
	for _, move := range k.moves() {
		disks = append(disks, titleOf(cmp.Or(move.Disk, "system")))
	}
	return unique(disks)
}

// keptUntil returns until when a run can bring back what it has removed, or nil.
func (s *service) keptUntil(ctx context.Context, run store.Run) *timestamppb.Timestamp {
	// The stream of an open page asks for each of the last runs again and again.
	if !strings.Contains(run.Undo, "restore_kept") && !strings.Contains(run.Undo, "restore_service") || !change.CanUndo(run) {
		return nil
	}
	undo := &nodekeepv1.Change{}
	if err := protojson.Unmarshal([]byte(run.Undo), undo); err != nil {
		slog.Warn("cannot read how a run goes back", "run", run.ID, "error", err)
		return nil
	}
	if id := undo.GetRestoreService().GetKeptId(); id != "" {
		return s.serviceKeptUntil(id)
	}
	var until *timestamppb.Timestamp
	for _, item := range append(undo.GetSeveral().GetChanges(), undo) {
		id := item.GetRestoreKept().GetId()
		if id == "" {
			continue
		}
		thing, err := store.Fact[keptThing](ctx, s.Store, factKept, id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			slog.Warn("cannot read until when something stays", "run", run.ID, "error", err)
		}
		if err == nil && thing.State == "" && (until == nil || thing.Until.Before(until.AsTime())) {
			until = timestamppb.New(thing.Until)
		}
	}
	return until
}

// keptOnSystem returns how much space removed things take on the disk of the system.
func (s *service) keptOnSystem(ctx context.Context) (uint64, error) {
	things, err := s.kept(ctx)
	var size uint64
	for _, thing := range things {
		if moves := thing.moves(); len(moves) > 0 && !slices.ContainsFunc(moves, func(move keptMove) bool { return move.Disk != "" }) {
			size += thing.Size
		}
	}
	return size, err
}
