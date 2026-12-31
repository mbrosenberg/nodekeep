package agent

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/mirror"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factMove is a dataMove, by its key. The store has it from the first copied byte until the apps
	// work with the data in the new place.
	factMove = "move"
	// keepOld is how long the old copy of moved data stays.
	keepOld = 7 * 24 * time.Hour
	// clockSlack is how much the clock of a node may have been wrong when a program has changed a
	// file.
	clockSlack = time.Hour
	// While a copy takes longer than longPass, the apps change much. Another one before they stop
	// makes the time shorter in which they do not answer.
	longPass  = 10 * time.Minute
	maxPasses = 3
	// progressPause is the time between two lines about how far a copy is.
	progressPause = time.Minute
)

// dataMove is data of apps on its way to another place.
type dataMove struct {
	Apps  []movingApp  `json:"apps"`
	Items []movingItem `json:"items"`
	// Switched tells that the new places count, since At. Until then, all is as before.
	Switched bool      `json:"switched,omitempty"`
	At       time.Time `json:"at,omitzero"`
	// Started tells that the apps have worked with the data in the new places, so that these can have
	// something that is nowhere else.
	Started bool `json:"started,omitempty"`
	// Drops are the keys of old copies that are of no use afterwards.
	Drops []string `json:"drops,omitempty"`
}

type movingApp struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// Running are the containers that ran before, and Sick those of them that did not work.
	Running []string `json:"running,omitempty"`
	Sick    []string `json:"sick,omitempty"`
}

// movingItem is a volume or a folder on its way. All paths are those of the node.
type movingItem struct {
	App string `json:"app"`
	// Volume is the name of the volume, or Folder what the compose.yaml calls the folder.
	Volume string            `json:"volume,omitempty"`
	Folder string            `json:"folder,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	From   string            `json:"from"`
	To     string            `json:"to"`
	// Place is what the placement of the app says afterwards, and Before what it says until then.
	// Both are empty for a volume that Docker keeps.
	Place  string `json:"place,omitempty"`
	Before string `json:"before,omitempty"`
	// Staged is where the copy grows, and Old where the original goes. Both are on the same file
	// system as what they are for, so that nothing has to be copied there. FromTop and ToTop are the
	// tops of these file systems.
	Staged  string `json:"staged"`
	Old     string `json:"old"`
	FromTop string `json:"from_top"`
	ToTop   string `json:"to_top"`
	// FromWhole and ToWhole tell that the folder is a whole disk, which nobody can rename.
	FromWhole bool   `json:"from_whole,omitempty"`
	ToWhole   bool   `json:"to_whole,omitempty"`
	FromDisk  string `json:"from_disk,omitempty"`
	ToDisk    string `json:"to_disk,omitempty"`
	// Key is that of the old copy.
	Key string `json:"key"`
	// Size and Files are how much it is.
	Size  uint64 `json:"size,omitempty"`
	Files int    `json:"files,omitempty"`
	// Base is the key of an older copy on the disk of the new place, from which the copy takes all
	// that has not changed. It is at BasePath, and has what the original had at Trusted.
	Base     string    `json:"base,omitempty"`
	BasePath string    `json:"base_path,omitempty"`
	Trusted  time.Time `json:"trusted,omitzero"`
	// Exact tells that the app goes on with data from before, and that nothing has to be copied. What
	// it leaves behind has data then that nothing else has.
	Exact bool `json:"exact,omitempty"`
	// Back is where a copy grows of what the app has made of the data in the new place, for the way
	// back. It is on the file system of the old one.
	Back string `json:"back,omitempty"`
}

func (i movingItem) title() string {
	if i.Volume != "" {
		return "the volume " + i.Volume
	}
	return "the folder " + i.Folder
}

func (m dataMove) titles() []string {
	var titles []string
	for _, app := range m.Apps {
		titles = append(titles, app.Title)
	}
	return titles
}

func (m dataMove) names() []string {
	var names []string
	for _, app := range m.Apps {
		names = append(names, app.Name)
	}
	return names
}

// back returns the change that brings everything to where it was.
func (m dataMove) back() *nodekeepv1.Change {
	back := &nodekeepv1.MoveData{}
	for _, item := range m.Items {
		back.Back = append(back.Back, &nodekeepv1.MovedData{App: item.App, Volume: item.Volume, Folder: item.Folder, Place: item.Before})
	}
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_MoveData{MoveData: back}}
}

// mover moves the data of apps.
type mover struct {
	*service
	actor string
	key   string
	move  dataMove
	// expect returns an error if something is not as it was when the plan was made.
	expect func(context.Context) error
	// passed is when the last complete copy of everything has begun. All that has changed since is
	// compared byte by byte.
	passed time.Time
	// since is from when the old copies are with which the apps go on.
	since time.Time
	// turned tells that the move goes back already.
	turned bool
}

func (s *service) newMover(user store.User) *mover {
	return &mover{service: s, actor: user.Actor(), key: change.NewID()}
}

// add notes a part that goes to another place.
func (m *mover) add(look *dataLook, part appPart, to, place string) (*movingItem, error) {
	disk, known := look.diskOf(to)
	if !known {
		return nil, fault.Newf("Nothing can go to %s, because that is on a disk that is not in use here.", to)
	}
	if reason := look.refusal(disk); reason != "" {
		return nil, fault.Newf("Nothing can go to %s. %s", to, reason)
	}
	item := movingItem{
		App: part.app, Volume: part.volume, Folder: part.folder, Labels: part.labels, From: part.path, To: to, Place: place, Before: part.place(),
		FromDisk: part.disk, ToDisk: disk, FromWhole: part.whole, ToWhole: look.table.At(to) == to, Key: change.NewID(),
		FromTop: topOf(look.table, part.disk, part.path), ToTop: topOf(look.table, disk, to),
	}
	item.Staged, item.Old = hidden(item.ToTop, newData, item.Key), hidden(item.FromTop, oldFiles, item.Key)
	m.move.Items = append(m.move.Items, item)
	return &m.move.Items[len(m.move.Items)-1], nil
}

func (m *mover) save(ctx context.Context) error {
	return errors.Join(m.Store.SaveFact(ctx, factMove, m.key, m.move), m.Store.Sync(ctx))
}

func (m *mover) guard(switched bool) func(context.Context) (*nodekeepv1.Change, error) {
	return func(context.Context) (*nodekeepv1.Change, error) { return m.repair(switched), nil }
}

func (m *mover) repair(switched bool) *nodekeepv1.Change {
	repair := &nodekeepv1.MoveData{Apps: m.move.names(), Repairs: m.key, Switched: switched}
	if switched { // Until then, the old place has all that counts.
		for _, item := range m.move.Items {
			if item.Volume != "" {
				repair.Volumes = append(repair.Volumes, item.Volume)
			}
			repair.Folders = append(repair.Folders, item.From, item.To)
		}
	}
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_MoveData{MoveData: repair}}
}

// steps copy the data, and let the apps go on with the copy.
func (m *mover) steps(target string) []change.Step {
	titles := text.List(m.move.titles())
	return append([]change.Step{{
		// No backup looks at the data from here on, so all others can go on.
		Title: "Copy the data while " + titles + " " + verb(m.move.Apps, "runs", "run"), Do: m.copyRunning, UndoTimeout: backup.CopyTimeout, Guard: m.guard(false), Frees: []string{backupLock},
		Undo: m.giveUpCopies,
	}, {
		Title: "Stop " + titles + ", and copy the rest", Do: m.copyStopped, Guard: m.guard(false),
		Undo: m.startAgain,
	}, {
		Title: "Compare every file", Do: m.compare, Guard: m.guard(false),
	}}, m.lastStep(target))
}

func (m *mover) lastStep(target string) change.Step {
	return change.Step{
		Title: "Start " + text.List(m.move.titles()) + " with the data on " + target + ", and test " + verb(m.move.Apps, "it", "them"),
		Guard: m.guard(true), Do: m.switchOver, Undo: m.switchBack, UndoTimeout: backup.CopyTimeout, Settles: true,
	}
}

// stepsToOld let the apps go on with an old copy.
func (m *mover) stepsToOld() []change.Step {
	titles := text.List(m.move.titles())
	return []change.Step{{
		Title: "Stop " + titles, Guard: m.guard(false),
		Do: func(ctx context.Context, run *change.Run) error {
			if err := m.save(ctx); err != nil {
				return err
			}
			return m.stop(ctx, run)
		},
		Undo: func(ctx context.Context, run *change.Run) error {
			return errors.Join(m.startAgain(ctx, run), m.giveUpCopies(ctx, run))
		},
	}, {
		Title: "Start " + titles + " with the old data", Guard: m.guard(true), Settles: true,
		Do: func(ctx context.Context, run *change.Run) error {
			ctx = context.WithoutCancel(ctx)
			if err := m.settleNow(ctx, run); err != nil {
				return err
			}
			// There is nothing else to go back to.
			return errors.Join(m.start(ctx, run.Warn), m.finish(ctx))
		},
		Undo: func(context.Context, *change.Run) error {
			if !m.move.Switched {
				return nil
			}
			return errors.New("the old data is not in its place yet")
		},
	}}
}

// reserveOf is how much of a file system stays free when files come to it. A full disk stops the apps,
// and on the disk of the system also Nodekeep.
func reserveOf(total uint64) uint64 { return min(total/20, 2<<30) }

// mirrorOf returns the copy of an item.
func (m *mover) mirrorOf(item movingItem) mirror.Mirror {
	path := m.System.Path
	copied := mirror.Mirror{From: path(item.From), To: path(item.Staged), FromTop: path(item.FromTop), ToTop: path(item.ToTop), Read: m.System.Read}
	if item.Base != "" {
		copied.Base, copied.Trusted = path(item.BasePath), item.Trusted.Add(-clockSlack)
	}
	if !m.passed.IsZero() {
		copied.Trusted = m.passed.Add(-clockSlack)
	}
	if item.FromWhole || item.ToWhole {
		copied.Except = diskRoots
	}
	return copied
}

func (m *mover) checkSpace(ctx context.Context, run *change.Run) error {
	table, err := m.System.MountTable()
	if err != nil {
		return err
	}
	kept, err := m.oldData(ctx)
	if err != nil {
		return err
	}
	needs, mounts, names := map[string]uint64{}, map[string]string{}, map[string]string{}
	var total uint64
	for i, item := range m.move.Items {
		if item.Place != "" && !m.isFree(item) {
			return fault.Newf("There is something at %s already.", item.To)
		}
		if err := m.straight(item.ToTop, item.To); err != nil {
			return err
		}
		if err := m.System.MakeVolumesFolder(item.ToTop, newData); err != nil {
			return err
		}
		if _, err := os.Lstat(m.System.Path(item.BasePath)); item.Base != "" && err != nil {
			m.move.Items[i].Base, m.move.Items[i].BasePath = "", ""
			delete(kept, item.Base)
		}
		var size mirror.Size
		if err := mirror.Quietly(func() (err error) {
			size, err = mirror.Measure(ctx, m.System.Path(item.From), m.mirrorOf(item).Except)
			return err
		}); err != nil {
			return unreadable(err)
		}
		if size.Shared > 0 {
			run.Warn(text.Count(size.Shared, "file", "files") + " of " + item.From + " also " + verb(make([]int, size.Shared), "has a name", "have names") + " outside of it. The copy is a file of its own.")
		}
		m.move.Items[i].Size, m.move.Items[i].Files = size.Bytes, size.Files
		total += size.Bytes
		to := m.near(item.To)
		shared := table.Shared(to)
		mounts[shared], names[shared] = table.At(to), diskTitle(item.ToDisk)
		needs[shared] += size.Bytes - min(size.Bytes, kept[item.Base].Size)
	}
	for shared, need := range needs {
		space, err := m.System.Measure(mounts[shared])
		if err != nil {
			return err
		}
		free, reserve := space.Total-space.Used, reserveOf(space.Total)
		if free < need+reserve {
			return fault.Newf("There is not enough space on %s: %s are free, the data needs %s, and %s have to stay free.", names[shared], text.Size(free), text.Size(need), text.Size(reserve))
		}
	}
	run.Log(text.Size(total) + " to move, and there is enough space.")
	return m.save(ctx) // From now on, no backup takes the data of these apps.
}

// isFree reports whether nothing is in the way in the new place.
func (m *mover) isFree(item movingItem) bool {
	path := m.System.Path(item.To)
	if !item.ToWhole {
		_, err := os.Lstat(path)
		return errors.Is(err, fs.ErrNotExist)
	}
	entries, err := os.ReadDir(path)
	return err == nil && !slices.ContainsFunc(entries, func(entry os.DirEntry) bool { return !slices.Contains(diskRoots, entry.Name()) })
}

// near returns the path itself, or the folder around it for one that does not exist yet.
func (m *mover) near(path string) string {
	for path != "/" && path != "." {
		if _, err := os.Lstat(m.System.Path(path)); err == nil {
			return path
		}
		path = filepath.Dir(path)
	}
	return path
}

func (m *mover) copyRunning(ctx context.Context, run *change.Run) error {
	for pass := 1; pass <= maxPasses; pass++ {
		began := time.Now()
		if pass > 1 {
			run.Log("Copy what has changed meanwhile")
		}
		if err := mirror.Quietly(func() error { return m.copyAll(ctx, run, true) }); err != nil {
			return err
		}
		m.passed = began
		if time.Since(began) < longPass {
			break
		}
	}
	return nil
}

func (m *mover) copyStopped(ctx context.Context, run *change.Run) error {
	if err := m.stop(ctx, run); err != nil {
		return err
	}
	return m.copyAll(ctx, run, false)
}

// copyAll copies what is new. live tells that the apps run meanwhile. Otherwise, a comparison comes
// next.
func (m *mover) copyAll(ctx context.Context, run *change.Run, live bool) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	tell := m.teller(ctx, run, "copied", stop)
	var written uint64
	for _, item := range m.move.Items {
		copied := m.mirrorOf(item)
		copied.Live, copied.Compared, copied.Progress = live, !live, tell
		size, err := copied.Sync(ctx)
		if written += size; err != nil {
			return unreadable(cmp.Or(context.Cause(ctx), err))
		}
	}
	run.Log(text.Size(written) + " copied")
	return nil
}

func (m *mover) compare(ctx context.Context, run *change.Run) error {
	files := 0
	tell := m.teller(ctx, run, "compared", nil)
	for _, item := range m.move.Items {
		compared := m.mirrorOf(item)
		compared.Progress = tell
		if err := compared.Compare(ctx); err != nil {
			var other *mirror.DifferentError
			if errors.As(err, &other) {
				return fault.Newf("The copy of %s has %s. The data stays where it is.", other.File, other.What)
			}
			return unreadable(err)
		}
		if err := mirror.Flush(m.System.Path(item.Staged)); err != nil {
			return err
		}
		files += item.Files
	}
	run.Log("All files and folders are the same, about " + strconv.Itoa(files) + " of them.")
	return nil
}

// teller returns what a copy tells its progress to. It says now and then how long the rest takes at
// the speed so far, and stops the copy before a disk is full. stop may be nil.
func (m *mover) teller(ctx context.Context, run *change.Run, done string, stop context.CancelCauseFunc) func(uint64) {
	var total, so uint64
	table, _ := m.System.MountTable()
	mounts := map[string]string{}
	for _, item := range m.move.Items {
		total += item.Size
		mounts[table.At(m.near(item.To))] = diskTitle(item.ToDisk)
	}
	began, told := time.Now(), time.Now()
	return func(bytes uint64) {
		so += bytes
		if time.Since(told) < progressPause || ctx.Err() != nil {
			return
		}
		told = time.Now()
		run.Log(progressOf(so, total, told.Sub(began), done))
		for mount, title := range mounts {
			space, err := m.System.Measure(mount)
			if err == nil && stop != nil && space.Total-space.Used < reserveOf(space.Total)/2 {
				stop(fault.Newf("There is hardly any space left on %s, because something else has filled it.", title))
			}
		}
	}
}

// progressOf says how far a copy is, such as "120 GB of 571 GB copied, about 1 hour left".
func progressOf(so, total uint64, took time.Duration, done string) string {
	if so == 0 || so >= total { // Something has grown meanwhile.
		return text.Size(so) + " " + done
	}
	left := time.Duration(float64(took) * (float64(total)/float64(so) - 1))
	return text.Size(so) + " of " + text.Size(total) + " " + done + ", about " + text.Duration(max(left, time.Minute)) + " left"
}

// unreadable says which files the disk cannot read.
func unreadable(err error) error {
	var broken *mirror.UnreadableError
	if !errors.As(err, &broken) {
		return err
	}
	files := strings.Join(broken.Files, ", ")
	if broken.More {
		files += ", and maybe more"
	}
	return fault.Newf("The disk cannot read %s: %s. The data stays where it is. Delete what you do not need of that, or restore it from a backup, and move the data again.", verb(broken.Files, "this file", "these files"), files)
}

// stop stops all that uses the data, and notes what ran.
func (m *mover) stop(ctx context.Context, run *change.Run) error {
	for i, app := range m.move.Apps {
		containers, err := m.containersOf(ctx, app.Name)
		if err != nil {
			return err
		}
		all := namesOf(containers)
		containers = slices.DeleteFunc(containers, func(c docker.Container) bool { return !active(c) })
		m.move.Apps[i].Running, m.move.Apps[i].Sick = namesOf(containers), brokenOf(containers)
		for _, item := range m.move.Items {
			if !item.Exact || item.App != app.Name {
				continue
			}
			// They stand still because the disk is missing, and nobody has stopped them.
			fact, err := store.OptionalFact[waiting](ctx, m.Store, factWaiting, item.FromDisk)
			if err != nil {
				return err
			}
			for _, name := range fact.Containers {
				if slices.Contains(all, name) && !slices.Contains(m.move.Apps[i].Running, name) {
					m.move.Apps[i].Running = append(m.move.Apps[i].Running, name)
				}
			}
		}
	}
	if err := m.save(ctx); err != nil {
		return err
	}
	for _, app := range m.move.Apps {
		if err := m.stopAll(ctx, run, app.Name); err != nil {
			return err
		}
	}
	return nil
}

// start starts what ran before, and waits until it works. What did not work before, and all with
// warn, only leads to a warning.
func (m *mover) start(ctx context.Context, warn func(string)) error {
	var problems []error
	for _, app := range m.move.Apps {
		var well []string
		for _, name := range app.Running {
			if !slices.Contains(app.Sick, name) {
				well = append(well, name)
			}
		}
		err := m.startNamed(ctx, app.Name, well)
		if err != nil && warn != nil && docker.IsUnhealthy(err) {
			warn(app.Title + " does not work. " + text.Sentence(err.Error()))
			err = nil
		}
		problems = append(problems, err)
		if err := m.startNamed(ctx, app.Name, app.Sick); !docker.IsUnhealthy(err) {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// startAgain starts the apps with the data in the old place, unless that has happened already.
func (m *mover) startAgain(ctx context.Context, run *change.Run) error {
	if m.move.Switched {
		return nil
	}
	return m.start(ctx, run.Warn)
}

// giveUpCopies removes the copies that no app uses. What does not work now comes later.
func (m *mover) giveUpCopies(ctx context.Context, run *change.Run) error {
	if m.move.Switched {
		return nil
	}
	if err := m.discard(ctx); err != nil {
		slog.Warn("cannot delete copies that are not complete", "error", err)
		run.Warn("The copy that is not complete is still there. Nodekeep deletes it later.")
	}
	return nil
}

func (m *mover) discard(ctx context.Context) error {
	used, err := m.usedDisks(ctx)
	if err != nil {
		return err
	}
	for _, item := range m.move.Items {
		if item.Exact {
			continue
		}
		if err := m.works(ctx, used, item.ToDisk); err != nil {
			return err
		}
		if err := m.atTop(item.ToTop, func(top diskTop) error { return top.remove(item.Staged) }); err != nil {
			return err
		}
	}
	return m.Store.RemoveFact(ctx, factMove, m.key)
}

// works returns an error if a disk does not work. The one with the system has no name, and works.
func (s *service) works(ctx context.Context, used map[string]usedDisk, name string) error {
	disk, ok := used[name]
	if !ok && name == "" {
		return nil
	} else if !ok {
		return fault.Newf("There is no disk named %s.", name)
	}
	if trouble := s.troubleOf(ctx, name, disk); trouble != nil {
		return fault.Newf("The data is on the disk %s, which %s. %s", name, trouble.state, trouble.advice)
	}
	return nil
}

// switchOver makes the new places count, and starts the apps there.
func (m *mover) switchOver(ctx context.Context, run *change.Run) error {
	ctx = context.WithoutCancel(ctx) // Whoever cancels the run now gets the old state back afterwards.
	if err := m.settleNow(ctx, run); err != nil {
		return err
	}
	if err := m.startNew(ctx, nil); err != nil {
		return err
	}
	return m.finish(ctx)
}

// startNew starts the apps with the data in the new places.
func (m *mover) startNew(ctx context.Context, warn func(string)) error {
	m.move.Started = true
	if err := m.save(ctx); err != nil {
		return err
	}
	return m.start(ctx, warn)
}

func (m *mover) settleNow(ctx context.Context, run *change.Run) error {
	for _, item := range m.move.Items {
		if _, err := os.Lstat(m.System.Path(item.Staged)); err != nil {
			return err
		}
	}
	m.move.Switched, m.move.At = true, time.Now()
	if err := m.save(ctx); err != nil {
		return err
	}
	return m.settle(ctx, run)
}

// switchBack lets the apps go on in the old places, with what they have stored since.
func (m *mover) switchBack(ctx context.Context, run *change.Run) error {
	if !m.move.Switched {
		return nil
	}
	if m.move.Started && !m.turned {
		if err := m.stopApps(ctx, run); err != nil {
			return err
		}
		if err := m.bringBack(ctx); err != nil {
			slog.Error("cannot bring back what apps have stored in the new place", "error", err)
			run.Warn("What " + text.List(m.move.titles()) + " " + verb(m.move.Apps, "has", "have") + " stored since " + text.When(m.move.At) + " did not come back: " + text.Sentence(err.Error()) + " It is still on " + diskTitle(m.move.Items[0].ToDisk) + ". The page Storage shows where.")
			for i := range m.move.Items {
				m.move.Items[i].Exact = true
			}
		}
	}
	return m.goBack(ctx, run)
}

// goBack lets the apps go on with what is there for the old places.
func (m *mover) goBack(ctx context.Context, run *change.Run) error {
	if !m.turned {
		m.move, m.turned = m.move.reversed(), true
	}
	if err := m.save(ctx); err != nil {
		return err
	}
	if err := m.stopApps(ctx, run); err != nil {
		return err
	}
	if err := m.settle(ctx, run); err != nil {
		return err
	}
	return errors.Join(m.start(ctx, run.Warn), m.finish(ctx))
}

func (m *mover) stopApps(ctx context.Context, run *change.Run) error {
	for _, app := range m.move.Apps {
		if err := m.stopAll(ctx, run, app.Name); err != nil {
			return err
		}
	}
	return nil
}

// bringBack makes copies of the data in the new places for the way back. They take all that has not
// changed from the originals, which stay as they are until the copies are complete.
func (m *mover) bringBack(ctx context.Context) error {
	for i, item := range m.move.Items {
		m.move.Items[i].Back = hidden(item.FromTop, newData, item.Key)
	}
	err := m.save(ctx)
	for _, item := range m.move.Items {
		if err != nil {
			break
		}
		if err = m.System.MakeVolumesFolder(item.FromTop, newData); err != nil {
			break
		}
		path := m.System.Path
		copied := mirror.Mirror{
			From: path(item.To), To: path(item.Back), Base: path(item.Old), FromTop: path(item.ToTop), ToTop: path(item.FromTop),
			Trusted: m.move.At.Add(-clockSlack), Read: m.System.Read,
		}
		if item.FromWhole || item.ToWhole {
			copied.Except = diskRoots
		}
		if _, err = copied.Sync(ctx); err == nil {
			err = mirror.Flush(copied.To)
		}
	}
	if err != nil {
		return errors.Join(unreadable(err), m.removeBacks())
	}
	return nil
}

// removeBacks deletes copies for a way back that nobody goes.
func (m *mover) removeBacks() error {
	var problems []error
	for i, item := range m.move.Items {
		if item.Back == "" {
			continue
		}
		problems = append(problems, m.atTop(item.FromTop, func(top diskTop) error { return top.remove(item.Back) }))
		m.move.Items[i].Back = ""
	}
	return errors.Join(problems...)
}

// reversed returns the move that takes this one back, however far it has come.
func (m dataMove) reversed() dataMove {
	back := dataMove{Apps: m.Apps, Switched: true, At: m.At, Drops: slices.Clone(m.Drops)}
	for _, item := range m.Items {
		other := item
		other.From, other.To, other.Place, other.Before = item.To, item.From, item.Before, item.Place
		other.FromWhole, other.ToWhole, other.FromDisk, other.ToDisk = item.ToWhole, item.FromWhole, item.ToDisk, item.FromDisk
		other.FromTop, other.ToTop = item.ToTop, item.FromTop
		other.Staged, other.Old, other.Base, other.BasePath, other.Back = item.Old, item.Staged, "", "", ""
		switch {
		case item.Exact:
			// What it leaves behind stays, so it does not belong to what is on its way.
			other.Old = hidden(item.ToTop, oldFiles, item.Key)
		case item.Back != "":
			// The original has its own key already.
			other.Staged, other.Key = item.Back, change.NewID()
			back.Drops = append(back.Drops, item.Key, other.Key)
		default:
			back.Drops = append(back.Drops, item.Key)
		}
		back.Items = append(back.Items, other)
	}
	return back
}

// settle brings everything to its new place, however far an earlier attempt has come. The apps stand
// still meanwhile, and their containers are new afterwards.
func (m *mover) settle(ctx context.Context, run *change.Run) error {
	defer m.uploads.forget()
	for _, app := range m.move.Apps {
		var items []movingItem
		for _, item := range m.move.Items {
			if item.App == app.Name {
				items = append(items, item)
			}
		}
		if err := m.settleApp(ctx, run, app.Name, items); err != nil {
			return err
		}
	}
	return nil
}

func (m *mover) settleApp(ctx context.Context, run *change.Run, name string, items []movingItem) error {
	app, _, err := m.loadApp(ctx, name)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Place != "" {
			if err := m.place(item); err != nil {
				return err
			}
		}
	}
	if err := m.say(ctx, name, items); err != nil {
		return err
	}
	if err := m.keep(ctx, items); err != nil {
		return err
	}
	interim, wrong := map[string]string{}, []movingItem{}
	for _, item := range items {
		if item.Volume == "" {
			continue
		}
		ready, err := m.showsPlace(ctx, item)
		if err != nil {
			return err
		}
		if !ready {
			wrong, interim[item.Volume] = append(wrong, item), cmp.Or(item.Place, item.Staged)
		}
	}
	// Docker neither renames a volume nor changes it. Without containers that need it, another one can
	// get its name. And without containers that know the old folders, Docker does not make these again
	// after a restart of the node, when they have gone.
	if len(wrong) == 0 {
		interim = nil
	}
	if err := m.Apps.Recreate(ctx, name, app, interim, run.Log); err != nil {
		return err
	}
	for _, item := range wrong {
		if err := m.replaceVolume(ctx, item); err != nil {
			return err
		}
	}
	for _, item := range items {
		if item.Volume == "" || item.Before != "" {
			if err := m.putAway(ctx, item); err != nil {
				return err
			}
		}
	}
	if len(wrong) == 0 {
		return nil
	}
	return m.Apps.Recreate(ctx, name, app, nil, run.Log)
}

// place brings the copy to where it stays.
func (m *mover) place(item movingItem) error {
	if item.Staged == item.To { // It has never left its place.
		return nil
	}
	if err := m.straight(item.ToTop, item.To); err != nil {
		return err
	}
	return m.atTop(item.ToTop, func(top diskTop) error {
		if item.ToWhole {
			return top.moveEntries(item.Staged, item.To)
		}
		to := top.relative(item.To)
		if _, err := top.root.Lstat(top.relative(item.Staged)); errors.Is(err, fs.ErrNotExist) {
			if _, err := top.root.Lstat(to); err != nil {
				return fault.Newf("The data is not at %s: %w", item.To, err)
			}
			return nil
		} else if err != nil {
			return err
		}
		if err := top.root.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		// Docker makes an empty folder for a new volume, and where a container needs one.
		if err := top.removeEmpty(item.To); err != nil {
			return fault.Newf("Something else is at %s: %w", item.To, err)
		}
		return top.move(item.Staged, item.To)
	})
}

// say notes where the data of an app is, also in what its backups leave out.
func (m *mover) say(ctx context.Context, name string, items []movingItem) error {
	placement, err := m.Apps.Placement(ctx, name)
	if err != nil {
		return err
	}
	now := placement
	// A folder in another one can go with it. So the outer ones come first.
	for _, item := range slices.SortedFunc(slices.Values(items), func(a, b movingItem) int { return cmp.Compare(len(a.Folder), len(b.Folder)) }) {
		now = now.With(item.Volume, item.Folder, item.Place)
	}
	if !now.Equal(placement) {
		if err := m.Apps.SavePlacement(ctx, m.actor, name, now); err != nil {
			return err
		}
	}
	skipped, err := m.Backups.Skipped(ctx, name)
	if err != nil {
		return err
	}
	changed := false
	for i, part := range skipped {
		for _, item := range items {
			if item.Volume == "" && part == item.From {
				skipped[i], changed = item.To, true
			}
		}
	}
	if changed {
		return m.Backups.Skip(ctx, m.actor, name, skipped)
	}
	return nil
}

// showsPlace reports whether Docker has a volume as it should be.
func (m *mover) showsPlace(ctx context.Context, item movingItem) (bool, error) {
	volume, err := m.Docker.Volume(ctx, item.Volume)
	if errors.Is(err, docker.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if item.Place != "" {
		return volume.Device == item.Place, nil
	}
	_, missing := os.Lstat(item.Staged)
	return !volume.Moved() && errors.Is(missing, fs.ErrNotExist), nil
}

// replaceVolume makes a volume again that shows the new place.
func (m *mover) replaceVolume(ctx context.Context, item movingItem) error {
	containers, err := m.Docker.List(ctx)
	if err != nil {
		return err
	}
	if users := usersOf(item.Volume, containers); len(users) > 0 {
		return fault.Newf("%s uses the volume %s. Remove the container, or stop using the volume.", users[0].Name, item.Volume)
	}
	if item.Before == "" { // Docker would delete the files with the volume.
		if err := m.putAway(ctx, item); err != nil {
			return err
		}
	}
	if err := m.Docker.RemoveVolume(ctx, item.Volume); err != nil && !errors.Is(err, docker.ErrNotFound) {
		return err
	}
	if err := m.Docker.EnsureVolume(ctx, item.Volume, item.Place, item.Labels); err != nil {
		return err
	}
	if item.Place == "" {
		return m.place(item)
	}
	return nil
}

// putAway keeps what was in the old place. If its disk does not let anybody change it any more, it
// stays there.
func (m *mover) putAway(ctx context.Context, item movingItem) error {
	stays := func(reason error) error {
		slog.Warn("the old copy of moved data stays where it was", "path", item.From, "error", reason)
		kept, err := store.OptionalFact[oldCopy](ctx, m.Store, factOldData, item.Key)
		if err != nil || kept.App == "" {
			return err
		}
		kept.Path, kept.Rest, kept.Whole = item.From, item.Old, item.FromWhole
		return m.Store.SaveFact(ctx, factOldData, item.Key, kept)
	}
	if item.FromDisk != "" {
		used, err := m.usedDisks(ctx)
		if err != nil {
			return err
		}
		if m.troubleOf(ctx, item.FromDisk, used[item.FromDisk]) != nil {
			return stays(errors.New("the disk does not work"))
		}
	}
	err := m.System.MakeVolumesFolder(item.FromTop, oldFiles)
	if err == nil {
		err = m.atTop(item.FromTop, func(top diskTop) error {
			if item.FromWhole {
				return top.moveEntries(item.From, item.Old)
			}
			if _, there := top.root.Lstat(top.relative(item.Old)); there == nil {
				// It is there already. A container can have got an empty folder in the place since.
				_ = top.removeEmpty(item.From)
				return nil
			}
			if err := top.move(item.From, item.Old); err != nil {
				return err
			}
			if item.Exact {
				_ = top.removeEmpty(item.Old) // Nobody needs an empty folder.
			}
			return nil
		})
	}
	for _, broken := range []error{syscall.EROFS, syscall.EIO, syscall.ENOTCONN, syscall.ENODEV} {
		// Docker deletes what it keeps itself together with the volume.
		if errors.Is(err, broken) && (item.Volume == "" || item.Before != "") {
			return stays(err)
		}
	}
	return err
}

// finish ends a move once the apps work with the data in the new place.
func (m *mover) finish(ctx context.Context) error {
	// All disks must have what has changed before the store forgets how to go on.
	for _, item := range m.move.Items {
		for _, path := range []string{item.From, item.To} {
			if path = m.System.Path(m.near(path)); mirror.Flush(path) != nil {
				slog.Warn("cannot bring everything to a disk", "path", path)
			}
		}
	}
	drops := slices.Clone(m.move.Drops)
	for _, item := range m.move.Items {
		if item.Base != "" {
			drops = append(drops, item.Base)
		}
	}
	if err := m.removeBacks(); err != nil {
		slog.Warn("cannot delete copies for a way back", "error", err)
	}
	for _, key := range unique(drops) {
		if err := m.dropOld(ctx, key); err != nil {
			slog.Warn("cannot delete an old copy of moved data", "key", key, "error", err)
		}
	}
	if m.appSizes.mu.TryLock() { // They say on which disk the data is. If somebody measures it now, they are old soon.
		m.appSizes.at = time.Time{}
		m.appSizes.mu.Unlock()
	}
	m.forgetContents()
	return errors.Join(m.Store.RemoveFact(ctx, factMove, m.key), m.Store.Sync(ctx))
}

func (s *service) planRepairMove(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	key := c.GetMoveData().GetRepairs()
	owed := s.owedAs(func(item change.Owed) bool { return item.Change.GetMoveData().GetRepairs() == key })
	if owed == nil {
		return nil, change.Nothing("Nothing has to be repaired.")
	}
	m := &mover{service: s, actor: user.Actor(), key: key}
	var err error
	if m.move, err = store.Fact[dataMove](ctx, s.Store, factMove, key); errors.Is(err, store.ErrNotFound) {
		return nil, change.ErrNothing // It had not begun, or it was complete.
	} else if err != nil {
		return nil, err
	}
	titles := text.List(m.move.titles())
	plan := &change.Plan{Title: "Repair " + titles, Kind: "move_data", Subject: m.move.Apps[0].Name, Repairs: owed, Topics: dataTopics, Locks: m.locks()}
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range m.move.Items {
		disk := item.FromDisk
		if m.move.Switched {
			disk = item.ToDisk
		}
		if err := s.works(ctx, used, disk); err != nil {
			if m.move.Switched && !item.Exact && user.Subject != change.Recoverer {
				return m.planGiveUp(ctx, plan, disk, used)
			}
			return nil, err
		}
	}
	if !m.move.Switched {
		plan.Summary = titles + " " + verb(m.move.Apps, "is", "are") + " as before. The data has not moved."
		plan.Steps = []change.Step{{Title: "Start " + titles + " with the data in the old place", Guard: m.guard(false), Do: func(ctx context.Context, run *change.Run) error {
			return errors.Join(m.startAgain(ctx, run), m.giveUpCopies(ctx, run))
		}}}
		return plan, nil
	}
	plan.Completes, plan.Undo = true, m.move.back()
	plan.Summary = titles + " " + verb(m.move.Apps, "works", "work") + " with the data in the new place."
	plan.Steps = []change.Step{{Title: "Start " + titles + " with the data in the new place", Guard: m.guard(true), Do: func(ctx context.Context, run *change.Run) error {
		if err := m.followOld(ctx, run); err != nil {
			return err
		}
		if err := m.settle(ctx, run); err != nil {
			return err
		}
		return errors.Join(m.startNew(ctx, run.Warn), m.finish(ctx))
	}}}
	return plan, nil
}

// dataTopics are what is different after a move.
var dataTopics = []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE, nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_DOCKER, nodekeepv1.Topic_TOPIC_BACKUPS, nodekeepv1.Topic_TOPIC_FILES}

// planGiveUp plans to go on with the data in the old places, because the disk with the copies does
// not come back.
func (m *mover) planGiveUp(ctx context.Context, plan *change.Plan, disk string, used map[string]usedDisk) (*change.Plan, error) {
	for i, item := range m.move.Items {
		if err := m.works(ctx, used, item.FromDisk); err != nil {
			return nil, err
		}
		m.move.Items[i].Exact = m.move.Started
	}
	titles := text.List(m.move.titles())
	plan.Final, plan.Title = true, "Start "+titles+" with the data in the old place"
	plan.Warnings = []string{"The disk " + disk + " does not work. If " + titles + " " + verb(m.move.Apps, "has", "have") + " stored anything on it since " + text.When(m.move.At) + ", that is only there."}
	plan.Summary = titles + " " + verb(m.move.Apps, "works", "work") + " with the data in the old place."
	plan.Steps = []change.Step{{Title: plan.Title, Guard: m.guard(true), Do: m.goBack}}
	return plan, nil
}

// followOld stops the apps. Docker can have started their old containers after a restart of the
// node, and then the copy misses what they have stored since.
func (m *mover) followOld(ctx context.Context, run *change.Run) error {
	volumes, err := m.Docker.Volumes(ctx)
	if err != nil {
		return err
	}
	ran := map[string]bool{} // by the key of the item
	for _, app := range m.move.Apps {
		containers, err := m.containersOf(ctx, app.Name)
		if err != nil {
			return err
		}
		containers = slices.DeleteFunc(containers, func(c docker.Container) bool { return !active(c) })
		for _, item := range m.move.Items {
			ran[item.Key] = ran[item.Key] || slices.ContainsFunc(containers, func(c docker.Container) bool {
				if item.App != app.Name {
					return false
				}
				if item.Volume == "" {
					return slices.Contains(c.Folders, item.From)
				}
				return slices.Contains(c.Volumes, item.Volume) && slices.ContainsFunc(volumes, func(v docker.Volume) bool {
					return v.Name == item.Volume && cmp.Or(v.Device, v.Folder) == item.From
				})
			})
		}
		if err := m.stopAll(ctx, run, app.Name); err != nil {
			return err
		}
	}
	for _, item := range m.move.Items {
		if !ran[item.Key] || item.Exact {
			continue
		}
		// What is in the old place after the original has gone is only what Docker has made there.
		if _, err := os.Lstat(m.System.Path(item.Old)); err == nil {
			continue
		}
		copied := m.mirrorOf(item)
		copied.Trusted = m.move.At.Add(-clockSlack)
		if item.Place != "" { // A part of it can be in its place already.
			if err := m.place(item); err != nil {
				return err
			}
			copied.To = m.System.Path(item.To)
		}
		if _, err := copied.Sync(ctx); err != nil {
			return unreadable(err)
		}
	}
	return nil
}

// locks returns those that a change of all of it needs, besides that for the backups.
func (m *mover) locks() []string {
	var locks []string
	for _, app := range m.move.Apps {
		locks = append(locks, workloadLock(app.Name))
	}
	for _, item := range m.move.Items {
		if item.Volume != "" {
			locks = append(locks, volumeLock(item.Volume))
		}
		locks = append(locks, dataLock(item.From), dataLock(item.To))
		for _, disk := range []string{item.FromDisk, item.ToDisk} {
			if disk != "" {
				locks = append(locks, diskLock(disk))
			}
		}
	}
	return unique(locks)
}
