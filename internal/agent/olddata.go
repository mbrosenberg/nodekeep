package agent

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/mirror"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// factOldData is an oldCopy, by its key.
const factOldData = "old-data"

// oldCopy is what is left of data in the place that it has moved away from.
type oldCopy struct {
	App   string `json:"app"`
	Title string `json:"title"`
	// Volume, Folder and Place say what the app would have to use to go on with it, like those of a
	// movingItem.
	Volume string `json:"volume,omitempty"`
	Folder string `json:"folder,omitempty"`
	Place  string `json:"place,omitempty"`
	// Path is where the files are, and Disk the name of the disk. Whole tells that Path is a whole
	// disk. Rest is where a part of them can be if the disk has failed on the way.
	Path  string `json:"path"`
	Rest  string `json:"rest,omitempty"`
	Disk  string `json:"disk,omitempty"`
	Whole bool   `json:"whole,omitempty"`
	// At is when the app has stopped using it.
	At   time.Time `json:"at"`
	Size uint64    `json:"size"`
	// Only tells that it has data that nothing else has.
	Only bool `json:"only,omitempty"`
}

// stayed reports whether the copy is where others can have files too.
func (o oldCopy) stayed() bool { return !ownPlace(o.Path) }

type oldCopies map[string]oldCopy

func (s *service) oldData(ctx context.Context) (oldCopies, error) {
	return store.Facts[oldCopy](ctx, s.Store, factOldData)
}

// oldOf returns the newest copy that is left in the new place of an item. The key is empty without
// one.
func (s *service) oldOf(kept oldCopies, item movingItem) (key string, found oldCopy) {
	for other, old := range kept {
		if old.App == item.App && old.Volume == item.Volume && old.Folder == item.Folder && old.Place == item.Place && old.At.After(found.At) && s.complete(old) {
			key, found = other, old
		}
	}
	return key, found
}

// complete reports whether an app can go on with an old copy.
func (s *service) complete(old oldCopy) bool {
	_, err := os.Lstat(s.System.Path(old.Path))
	return err == nil && !old.Only
}

// hasFiles reports whether data of an app is in a folder.
func (s *service) hasFiles(path string) bool {
	entries, err := os.ReadDir(s.System.Path(path))
	return err == nil && slices.ContainsFunc(entries, func(entry os.DirEntry) bool { return !slices.Contains(diskRoots, entry.Name()) })
}

// keep notes what is left in the old places.
func (m *mover) keep(ctx context.Context, items []movingItem) error {
	for _, item := range items {
		if item.Exact && !m.leaves(ctx, item) {
			continue
		}
		i := slices.IndexFunc(m.move.Apps, func(app movingApp) bool { return app.Name == item.App })
		old := oldCopy{
			App: item.App, Title: m.move.Apps[i].Title, Volume: item.Volume, Folder: item.Folder, Place: item.Before,
			Path: item.Old, Disk: item.FromDisk, At: m.move.At, Size: item.Size, Only: item.Exact,
		}
		if err := m.Store.SaveFact(ctx, factOldData, item.Key, old); err != nil {
			return err
		}
	}
	return m.Store.Sync(ctx)
}

// leaves reports whether something is in the old place of an item, or can be there because its disk
// does not work.
func (m *mover) leaves(ctx context.Context, item movingItem) bool {
	used, err := m.usedDisks(ctx)
	if err != nil || m.works(ctx, used, item.FromDisk) != nil {
		return true
	}
	return m.hasFiles(item.From) || m.hasFiles(item.Old)
}

// othersIn reports whether an old copy that could not leave its place belongs to others now.
func (h holdings) othersIn(old oldCopy) bool {
	inside := func(path string) bool { return path != "" && host.Within(path, old.Path) && !ownPlace(path) }
	return old.stayed() && (slices.ContainsFunc(h.users, func(user folderUser) bool { return inside(user.folder) }) ||
		slices.ContainsFunc(h.places.all(), func(target *backup.Target) bool {
			place, _ := backupFolder(*target, h.disks)
			return inside(place)
		}))
}

// dropOld deletes an old copy. If it belongs to others now, it only forgets it.
func (s *service) dropOld(ctx context.Context, key string) error {
	old, err := store.Fact[oldCopy](ctx, s.Store, factOldData, key)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	h, err := s.holdings(ctx)
	if err != nil {
		return err
	}
	if h.othersIn(old) {
		return s.Store.RemoveFact(ctx, factOldData, key)
	}
	if old.Rest != "" {
		if err := s.throwAway(ctx, old.Disk, old.Rest, false, func() error { return nil }); err != nil {
			return err
		}
	}
	return s.throwAway(ctx, old.Disk, old.Path, old.Whole, func() error { return s.Store.RemoveFact(ctx, factOldData, key) })
}

// throwAway deletes a folder on a disk. gone is called once nothing finds it any more: if the power
// fails after that, the rest goes later.
func (s *service) throwAway(ctx context.Context, disk, path string, whole bool, gone func() error) error {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return err
	}
	if err := s.works(ctx, used, disk); err != nil {
		return err
	}
	table, err := s.System.MountTable()
	if err != nil {
		return err
	}
	return s.throwAwayAt(topOf(table, disk, path), path, whole, gone)
}

// throwAwayAt is throwAway for a folder on the file system with the given top.
func (s *service) throwAwayAt(at, path string, whole bool, gone func() error) error {
	if err := s.System.MakeVolumesFolder(at, garbage); err != nil {
		return err
	}
	return s.atTop(at, func(top diskTop) (err error) {
		to := hidden(at, garbage, change.NewID())
		if whole {
			err = top.moveEntries(path, to)
		} else {
			err = top.move(path, to)
		}
		if err != nil {
			return err
		}
		if err := gone(); err != nil {
			return err
		}
		return mirror.Quietly(func() error { return top.remove(to) })
	})
}

// diskAt returns the name of the disk in use that a folder is on, or nothing.
func diskAt(used map[string]usedDisk, folder string) string {
	for name := range used {
		if host.Within(folder, system.DiskFolder(name)) {
			return name
		}
	}
	return ""
}

// deleteMoved deletes what the volumes of an app have where Nodekeep has brought them, and their old
// copies. Docker leaves these files. Without names, that is all of them.
func (s *service) deleteMoved(ctx context.Context, actor, app string, run *change.Run, volumes ...string) error {
	placement, err := s.Apps.Placement(ctx, app)
	if err != nil {
		return err
	}
	used, err := s.usedDisks(ctx)
	if err != nil {
		return err
	}
	chosen := func(volume string) bool {
		return volume != "" && (len(volumes) == 0 || slices.Contains(volumes, volume))
	}
	for _, volume := range slices.Sorted(maps.Keys(placement.Volumes)) {
		if !chosen(volume) {
			continue
		}
		folder := placement.Volumes[volume]
		forget := func() error { return s.Apps.SavePlacement(ctx, actor, app, placement.With(volume, "", "")) }
		if err := s.works(ctx, used, diskAt(used, folder)); err != nil {
			run.Warn("The files of the volume " + volume + " stay at " + folder + ". " + text.Sentence(err.Error()))
			if err := forget(); err != nil {
				return err
			}
		} else if err := s.throwAway(ctx, diskAt(used, folder), folder, false, forget); err != nil {
			return err
		}
		placement = placement.With(volume, "", "")
	}
	kept, err := s.oldData(ctx)
	if err != nil {
		return err
	}
	for key, old := range kept {
		if old.App == app && chosen(old.Volume) {
			if err := s.dropOld(ctx, key); err != nil {
				run.Warn("An old copy of the volume " + old.Volume + " is still at " + old.Path + ". " + text.Sentence(err.Error()))
			}
		}
	}
	return nil
}

// copies is what tells whether apps can do without their old copies.
type copies struct {
	holdings
	old oldCopies
}

func (s *service) movedData(ctx context.Context) (m copies, err error) {
	if m.holdings, err = s.holdings(ctx); err != nil {
		return m, err
	}
	m.old, err = s.oldData(ctx)
	return m, err
}

// loose reports whether an old copy is of no use after a while: the app has its data in another
// place, and nothing is only in the copy.
func (s *service) loose(ctx context.Context, m copies, old oldCopy) bool {
	return !old.Only && !old.stayed() && s.stands(ctx, m, old)
}

// stands reports whether the data is there with which the app works now. Without its disk, or with
// an empty one in its place, the old copy can be all that is left.
func (s *service) stands(ctx context.Context, m copies, old oldCopy) bool {
	if _, ok := m.apps[old.App]; !ok {
		return true
	}
	place := m.placements[old.App].Now(old.Folder)
	if old.Volume != "" {
		place = m.placements[old.App].Volumes[old.Volume]
		if i := slices.IndexFunc(m.volumes, func(v docker.Volume) bool { return v.Name == old.Volume }); place == "" && i >= 0 {
			place = m.volumes[i].Kept
		}
	}
	if place == "" || s.works(ctx, m.disks, diskAt(m.disks, place)) != nil {
		return false
	}
	return s.hasFiles(place) || !s.hasFiles(old.Path)
}

// reachable reports whether an old copy can go right now.
func (s *service) reachable(ctx context.Context, m copies, old oldCopy) bool {
	return s.works(ctx, m.disks, old.Disk) == nil && !s.Changes.Locked(workloadLock(old.App)) && s.owed(old.App) == nil
}

// forgetGone forgets the old copies that are not there any more, and those that belong to others now.
func (s *service) forgetGone(ctx context.Context) error {
	m, err := s.movedData(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for key, old := range m.old {
		there := func(path string) bool {
			_, err := os.Lstat(s.System.Path(path))
			return path != "" && !errors.Is(err, fs.ErrNotExist)
		}
		if s.reachable(ctx, m, old) && (m.othersIn(old) || !there(old.Path) && !there(old.Rest)) {
			problems = append(problems, s.Store.RemoveFact(ctx, factOldData, key))
		}
	}
	return errors.Join(problems...)
}

// TidyMoves deletes the old copies of moved data and the removed things whose time is over, and what
// interrupted moves have left behind.
func (s *service) TidyMoves(ctx context.Context) error {
	moves, err := store.Facts[dataMove](ctx, s.Store, factMove)
	if err != nil {
		return err
	}
	if err := s.forgetGone(ctx); err != nil {
		return err
	}
	m, err := s.movedData(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for key, move := range moves {
		m := &mover{service: s, key: key, move: move}
		owed := s.owedAs(func(item change.Owed) bool { return item.Change.GetMoveData().GetRepairs() == key })
		if move.Switched || owed != nil || s.Changes.Locked(m.locks()...) {
			continue
		}
		if err := m.discard(ctx); err != nil {
			slog.Warn("cannot delete copies that are not complete", "error", err) // Their disk may come back.
		}
	}
	for key, old := range m.old {
		if time.Since(old.At) > keepOld && s.reachable(ctx, m, old) && s.loose(ctx, m, old) {
			slog.Info("delete the old copy of moved data", "app", old.App, "path", old.Path)
			problems = append(problems, s.dropOld(ctx, key))
		}
	}
	tops, err := s.tops(ctx)
	if err != nil {
		return err
	}
	for _, top := range tops {
		err := s.atTop(top, func(at diskTop) error { return at.remove(filepath.Join(top, host.VolumesFolder, garbage)) })
		if !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, err)
		}
	}
	return errors.Join(append(problems, s.tidyKept(ctx))...)
}

// oldRest are the old copies that nobody needs, and that can go right now.
func (s *service) oldRest(olds oldCopies) rest {
	all := rest{title: "Old copies of moved data", kind: nodekeepv1.StorageUseKind_STORAGE_USE_KIND_OLD_DATA, remove: func(ctx context.Context, run *change.Run) (uint64, error) {
		var freed uint64
		m, err := s.movedData(ctx)
		if err != nil {
			return 0, err
		}
		for _, key := range slices.Sorted(maps.Keys(olds)) {
			old, ok := m.old[key]
			if ok && (!s.reachable(ctx, m, old) || !s.loose(ctx, m, old)) {
				run.Warn("The old data of " + old.Title + " stays, because something needs it now.")
			} else if err := s.dropOld(ctx, key); err != nil {
				return freed, err
			} else {
				freed += olds[key].Size
			}
		}
		return freed, nil
	}}
	for _, old := range olds {
		all.size += old.Size
	}
	return all
}

// oldAlone returns the old copies that do not go together with the others, and why.
func (s *service) oldAlone(ctx context.Context) ([]*nodekeepv1.OldData, error) {
	m, err := s.movedData(ctx)
	if err != nil {
		return nil, err
	}
	var list []*nodekeepv1.OldData
	for key, old := range m.old {
		if !s.reachable(ctx, m, old) || s.loose(ctx, m, old) || m.othersIn(old) {
			continue
		}
		item := &nodekeepv1.OldData{Key: key, Title: old.Title, Path: old.Path, SizeBytes: old.Size, Time: timestamppb.New(old.At)}
		switch {
		case old.Only:
			item.Reason = "Nothing else has what " + old.Title + " has stored last there."
		case !s.stands(ctx, m, old):
			item.Reason = "The data that " + old.Title + " works with now is not there. So this can be the only copy."
		default:
			item.Reason = "The disk did not let Nodekeep move it aside, so it does not go by itself."
		}
		list = append(list, item)
	}
	slices.SortFunc(list, func(a, b *nodekeepv1.OldData) int {
		return cmp.Compare(a.GetTitle()+a.GetPath(), b.GetTitle()+b.GetPath())
	})
	return list, nil
}

// planRemoveOld plans to set one old copy aside that does not go by itself.
func (s *service) planRemoveOld(ctx context.Context, user store.User, key string) (*change.Plan, error) {
	find := func(ctx context.Context) (*nodekeepv1.OldData, error) {
		list, err := s.oldAlone(ctx)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(list, func(item *nodekeepv1.OldData) bool { return item.GetKey() == key })
		if i < 0 {
			return nil, fault.New("This old copy is not there any more, or another run needs it.")
		}
		return list[i], nil
	}
	old, err := find(ctx)
	if err != nil {
		return nil, err
	}
	plan := nodePlan("Remove the old data of " + old.GetTitle())
	plan.Warnings = []string{old.GetTitle() + " has used it until " + text.When(old.GetTime().AsTime()) + ". " + old.GetReason()}
	plan.Differences = differences([3]string{old.GetPath(), text.Size(old.GetSizeBytes()), "Removed"})
	plan.Summary = "The old data of " + old.GetTitle() + " is gone."
	id := change.NewID()
	thing := &keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_OLD_DATA, Title: "The old data of " + old.GetTitle(), Place: old.GetPath()}
	plan.Undo, plan.Locks = restoreKept(id), append(plan.Locks, keptLock(id))
	plan.Steps = []change.Step{s.keptStep(user, "Remove it", id, thing, func(ctx context.Context, _ *change.Run) (*keptSecrets, error) {
		var err error
		thing.Old, err = s.lookAtOld(ctx, id, key)
		return nil, err
	}, func(ctx context.Context, _ *change.Run) error {
		if err := s.oldAside(ctx, id, *thing.Old); err != nil {
			return err
		}
		return s.isKept(ctx, id, thing)
	})}
	plan.Expect(func(ctx context.Context) error { _, err := find(ctx); return err })
	return plan, nil
}

// waysBack returns the apps that miss their data on a disk, and have an old copy of it that works.
func (s *service) waysBack(ctx context.Context, m copies, disk string) []*nodekeepv1.WayBack {
	ways := map[string]*nodekeepv1.WayBack{}
	incomplete := map[string]bool{}
	for name, placement := range m.placements {
		app, ok := m.apps[name]
		if !ok {
			continue
		}
		add := func(volume, folder, now string) {
			if diskAt(m.disks, now) != disk {
				return
			}
			var newest oldCopy
			for _, old := range m.old {
				if old.App == name && old.Volume == volume && old.Folder == folder && old.At.After(newest.At) && s.complete(old) && s.works(ctx, m.disks, old.Disk) == nil && !s.stands(ctx, m, old) {
					newest = old
				}
			}
			if newest.App == "" {
				incomplete[name] = true
				return
			}
			way := ways[name]
			if way == nil {
				way = &nodekeepv1.WayBack{Title: app.Title}
				ways[name] = way
			}
			if way.Time == nil || newest.At.Before(way.GetTime().AsTime()) {
				way.Time = timestamppb.New(newest.At)
			}
			way.Back = append(way.Back, &nodekeepv1.MovedData{App: name, Volume: volume, Folder: folder, Place: newest.Place})
		}
		for _, volume := range slices.Sorted(maps.Keys(placement.Volumes)) {
			add(volume, "", placement.Volumes[volume])
		}
		for _, folder := range slices.Sorted(maps.Keys(placement.Folders)) {
			add("", folder, placement.Folders[folder])
		}
	}
	maps.DeleteFunc(ways, func(name string, _ *nodekeepv1.WayBack) bool { return incomplete[name] })
	return slices.SortedFunc(maps.Values(ways), func(a, b *nodekeepv1.WayBack) int { return cmp.Compare(a.GetTitle(), b.GetTitle()) })
}
