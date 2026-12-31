package agent

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/mirror"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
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
	// disk.
	Path  string `json:"path"`
	Disk  string `json:"disk,omitempty"`
	Whole bool   `json:"whole,omitempty"`
	// At is when the app has stopped using it. After Until, it goes. That is zero for data that
	// nothing else has.
	At    time.Time `json:"at"`
	Until time.Time `json:"until,omitzero"`
	Size  uint64    `json:"size"`
	// Mixed tells that newer files are in it too.
	Mixed bool `json:"mixed,omitempty"`
}

type oldCopies map[string]oldCopy

func (s *service) oldData(ctx context.Context) (oldCopies, error) {
	return store.Facts[oldCopy](ctx, s.Store, factOldData)
}

// of returns the newest copy that is left in the new place of an item. The key is empty without one.
func (o oldCopies) of(item movingItem) (key string, found oldCopy) {
	for other, old := range o {
		if old.App == item.App && old.Volume == item.Volume && old.Folder == item.Folder && old.Place == item.Place && !old.Until.IsZero() && old.At.After(found.At) {
			key, found = other, old
		}
	}
	return key, found
}

// keep notes what is left in the old places.
func (m *mover) keep(ctx context.Context, items []movingItem) error {
	for _, item := range items {
		i := slices.IndexFunc(m.move.Apps, func(app movingApp) bool { return app.Name == item.App })
		old := oldCopy{
			App: item.App, Title: m.move.Apps[i].Title, Volume: item.Volume, Folder: item.Folder, Place: item.Before,
			Path: item.Old, Disk: item.FromDisk, At: m.move.At, Until: m.move.At.Add(keepOld), Size: item.Size,
		}
		if item.Exact {
			old.Until = time.Time{}
		}
		if err := m.Store.SaveFact(ctx, factOldData, item.Key, old); err != nil {
			return err
		}
	}
	return m.Store.Sync(ctx)
}

// dropOld deletes an old copy.
func (s *service) dropOld(ctx context.Context, key string) error {
	old, err := store.Fact[oldCopy](ctx, s.Store, factOldData, key)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.HasSuffix(filepath.Dir(old.Path), "/"+oldFiles) { // It could not leave its place, where others can have files since.
		h, err := s.holdings(ctx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(h.users, func(user folderUser) bool { return overlap(old.Path, user.folder) }) {
			return s.Store.RemoveFact(ctx, factOldData, key)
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
	to := s.System.Path(filepath.Join(topOf(table, disk, path), garbage, change.NewID()))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if whole {
		err = moveEntries(s.System.Path(path), to)
	} else {
		err = renameIfThere(s.System.Path(path), to)
	}
	if err != nil {
		return err
	}
	if err := gone(); err != nil {
		return err
	}
	return mirror.Quietly(func() error { return os.RemoveAll(to) })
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

// TidyMoves deletes the old copies of moved data whose time is over, and what interrupted moves have
// left behind.
func (s *service) TidyMoves(ctx context.Context) error {
	moves, err := store.Facts[dataMove](ctx, s.Store, factMove)
	if err != nil {
		return err
	}
	kept, err := s.oldData(ctx)
	if err != nil {
		return err
	}
	used, err := s.usedDisks(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for key, move := range moves {
		m := &mover{service: s, key: key, move: move}
		owed := s.owedAs(func(item change.Owed) bool { return item.Change.GetMoveData().GetRepairs() == key })
		if move.Switched || owed != nil || s.Changes.Locked(m.locks()...) || slices.ContainsFunc(move.Items, func(item movingItem) bool { return s.works(ctx, used, item.ToDisk) != nil }) {
			continue
		}
		problems = append(problems, m.discard(ctx))
	}
	for key, old := range kept {
		if !old.Until.IsZero() && time.Now().After(old.Until) && s.reachable(ctx, used, old) {
			slog.Info("delete the old copy of moved data", "app", old.App, "path", old.Path)
			problems = append(problems, s.dropOld(ctx, key))
		}
	}
	tops := []string{systemFolder}
	for name := range used {
		if s.works(ctx, used, name) == nil {
			tops = append(tops, system.DiskFolder(name))
		}
	}
	volumes, err := s.Docker.Volumes(ctx)
	if err == nil {
		if i := slices.IndexFunc(volumes, func(v docker.Volume) bool { return v.Kept != "" }); i >= 0 {
			tops = append(tops, dockerFolder(volumes[i].Kept))
		}
	}
	problems = append(problems, err)
	for _, top := range tops {
		problems = append(problems, os.RemoveAll(s.System.Path(filepath.Join(top, system.VolumesFolder, garbage))))
	}
	return errors.Join(problems...)
}

// oldRests are the old copies that can go right now. Those that nothing else has come one by one.
func (s *service) oldRests(use storageUse) []rest {
	remove := func(keys []string) func(context.Context, *change.Run) error {
		return func(ctx context.Context, run *change.Run) error {
			for _, key := range keys {
				if s.Changes.Locked(workloadLock(use.old[key].App)) {
					run.Warn("The old data of " + use.old[key].Title + " stays, because another run needs it.")
				} else if err := s.dropOld(ctx, key); err != nil {
					return err
				}
			}
			return nil
		}
	}
	all, copies := rest{title: "Old copies of moved data"}, []string{}
	var rests []rest
	for _, key := range slices.Sorted(maps.Keys(use.old)) {
		if old := use.old[key]; old.Until.IsZero() {
			rests = append(rests, rest{"What " + old.Title + " has stored last at " + old.Path + ", and nowhere else", old.Size, remove([]string{key})})
		} else {
			all.size, copies = all.size+old.Size, append(copies, key)
		}
	}
	all.remove = remove(copies)
	return append(rests, all)
}

// reachable reports whether an old copy can go right now.
func (s *service) reachable(ctx context.Context, used map[string]usedDisk, old oldCopy) bool {
	return s.works(ctx, used, old.Disk) == nil && !s.Changes.Locked(workloadLock(old.App))
}
