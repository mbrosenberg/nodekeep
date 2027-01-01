package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/files"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// keptFiles are files and folders that were in one folder.
type keptFiles struct {
	// From is this folder, and Names are paths below it.
	From  location `json:"from"`
	Names []string `json:"names,omitempty"`
	// Listed tells that each of the names is a fact of its own, because an upload adds one after the other.
	Listed bool `json:"listed,omitempty"`
	// Folder is where From was on the node, also for a volume.
	Folder string `json:"folder"`
	// Disk, Top and To are those of a keptMove.
	Disk string `json:"disk,omitempty"`
	Top  string `json:"top"`
	To   string `json:"to"`
}

// keptOld is an old copy of moved data.
type keptOld struct {
	Key   string     `json:"key"`
	Copy  oldCopy    `json:"copy"`
	Files []keptMove `json:"files,omitempty"`
}

func (k keptFiles) move() keptMove { return keptMove{Disk: k.Disk, Top: k.Top, To: k.To} }

func (k keptFiles) locks() []string {
	var locks []string
	for _, name := range k.Names {
		locks = append(locks, fileLock(path.Join(k.Folder, name)))
	}
	if k.From.Volume != "" {
		locks = append(locks, volumeLock(k.From.Volume))
	}
	return locks
}

// at returns where a file waits, as a path below Top. Its own name can have folders in it.
func (k keptFiles) at(name string) string {
	relative, _ := filepath.Rel(k.Top, k.To)
	return path.Join(relative, shortHash(name))
}

func shortHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}

// explainMove says in simple words why a folder cannot go to another place on its disk.
func explainMove(folder string, err error) error {
	switch {
	case errors.Is(err, syscall.EXDEV):
		return fault.Newf("A part of %s is on another file system, so Nodekeep cannot set it aside.", folder)
	case errors.Is(err, syscall.EBUSY):
		return fault.Newf("Something is mounted in %s. Unmount it first.", folder)
	case errors.Is(err, syscall.EROFS):
		return fault.Newf("Nobody can write to the disk of %s right now.", folder)
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return fault.Newf("The disk of %s is full.", folder)
	}
	return err
}

// aside returns where files of a place go when somebody removes them. ok is false if they would have to
// be copied for that, because no folder for it is on their file system.
func (s *service) aside(p *place, folder string, names []string, id string) (kept *keptFiles, ok bool, err error) {
	table, err := s.System.MountTable()
	if err != nil {
		return nil, false, err
	}
	docker, at := "", path.Join(p.folder, folder)
	if v := p.ownVolume(); v != nil && !v.Moved() {
		docker = dockerFolder(v.Folder)
	}
	disk := diskAt(p.disks, p.folder)
	top := topFor(table, at, []string{docker, folderOf(disk), systemFolder, s.Platform.Dir})
	kept = &keptFiles{From: locationOf(p.path(folder)), Names: names, Folder: at, Disk: disk, Top: top, To: hidden(top, keptData, id)}
	room, err := s.openRoom(*kept)
	if err != nil {
		return kept, false, nil //nolint:nilerr // Without this folder, nothing can go there.
	}
	defer room.Close()
	ok, err = p.OneStep(folder, room, "")
	return kept, ok, err
}

// ownVolume returns the volume that the place is, or nil.
func (p *place) ownVolume() *docker.Volume {
	i := slices.IndexFunc(p.volumes, func(v docker.Volume) bool { return p.volume != "" && v.Name == p.volume })
	if i < 0 {
		return nil
	}
	return &p.volumes[i]
}

// openRoom opens the top of the file system where files wait. Only Nodekeep chooses it.
func (s *service) openRoom(kept keptFiles) (files.Place, error) {
	return files.OpenVolume(s.System.Path(kept.Top))
}

func (s *service) planRemoveFiles(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetRemoveFiles()
	names := request.GetNames()
	if err := checkNames(names); err != nil {
		return nil, err
	}
	p, folder, err := s.openPlace(ctx, request.GetFrom())
	if err != nil {
		return nil, err
	}
	defer p.close()
	if err := s.mayTake(ctx, p, folder, names); err != nil {
		return nil, err
	}
	from := p.path(folder)
	var paths []string
	for _, name := range names {
		paths = append(paths, path.Join(folder, name))
	}
	plan := changeFiles("Remove "+titleOfNames(names)+" from "+p.name(folder), text.Capitalize(titleOfNames(names))+" removed.", p.locks(paths...)...)
	if len(names) == 1 {
		plan.Summary = names[0] + " is removed."
	}
	// each does something with all of the files, if they may still go.
	each := func(ctx context.Context, run *change.Run, do func(p *place, name string) error) error {
		logNames(run, names)
		return s.withPlace(ctx, from, func(p *place) error {
			if err := s.mayTake(ctx, p, folder, names); err != nil {
				return err
			}
			for _, name := range names {
				if err := do(p, name); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if request.GetEmpty() {
		plan.Steps = []change.Step{{Title: plan.Title, Do: func(ctx context.Context, run *change.Run) error {
			return each(ctx, run, func(p *place, name string) error { return p.RemoveEmpty(path.Join(folder, name)) })
		}}}
		return plan, nil
	}
	id := change.NewID()
	kept, ok, err := s.aside(p, folder, names, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		plan.Final = true
		plan.Warnings = []string{"Nodekeep cannot keep them, because they are on a file system of their own.", amountOf(ctx, p, paths)}
		plan.Steps = []change.Step{{Title: plan.Title, Do: func(ctx context.Context, run *change.Run) error {
			return each(ctx, run, func(p *place, name string) error { return p.Remove(ctx, path.Join(folder, name)) })
		}}}
		return plan, nil
	}
	thing := &keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_FILES, Title: titleOfNames(names), Place: p.name(folder), Files: kept}
	plan.Undo, plan.Locks = restoreKept(id), append(plan.Locks, keptLock(id))
	plan.Topics = thing.topics()
	plan.Steps = []change.Step{s.keptStep(user, plan.Title, id, thing, nil, func(ctx context.Context, run *change.Run) error {
		if err := s.makeAside(kept.Top, id); err != nil {
			return explainMove(p.name(folder), err)
		}
		room, err := s.openRoom(*kept)
		if err != nil {
			return err
		}
		defer room.Close()
		if err := each(ctx, run, func(p *place, name string) error {
			if path.Join(p.folder, folder) != kept.Folder { // The volume is somewhere else since the plan.
				return errMoves
			}
			_, err := p.Move(ctx, path.Join(folder, name), room, kept.at(name), files.KeepOwners)
			return err
		}); err != nil {
			return err
		}
		if err := room.Flush(); err != nil {
			return err
		}
		return s.isKept(ctx, id, thing)
	})}
	return plan, nil
}

// freeForFiles returns why removed files cannot come back to their folder, or nil.
func (s *service) freeForFiles(ctx context.Context, h holdings, id string, thing keptThing) error {
	p, folder, err := s.openPlaceOf(ctx, h, thing.Files.From.filePath())
	if err != nil {
		return err
	}
	defer p.close()
	room, err := s.openRoom(*thing.Files)
	if err != nil {
		return err
	}
	defer room.Close()
	return s.freeInPlace(ctx, p, folder, room, id, thing)
}

func (s *service) freeInPlace(ctx context.Context, p *place, folder string, room files.Place, id string, thing keptThing) error {
	if err := p.hasFolder(folder); err != nil {
		return err
	}
	for _, name := range thing.Files.Names {
		if _, waits, err := room.Find(thing.Files.at(name)); err != nil {
			return err
		} else if !waits {
			continue // It is back since the last attempt.
		}
		target := path.Join(folder, name)
		if err := p.apart(target); err != nil {
			return err
		}
		if err := p.mayPut(target); err != nil {
			return err
		}
		if err := s.mayComeBack(ctx, p, target, thing.At); err != nil {
			return err
		}
		if _, exists, err := p.Find(target); err != nil {
			return err
		} else if exists {
			return taken("%s has something with the name %s already.", p.name(path.Join(folder, path.Dir(name))), path.Base(name))
		}
	}
	return nil
}

// returnFiles brings files back to their folder. If the volume that they were in is on another disk by
// now, it copies them there.
func (s *service) returnFiles(ctx context.Context, id string, thing keptThing, run *change.Run) error {
	return s.withPlace(ctx, thing.Files.From.filePath(), func(p *place) error {
		folder := thing.Files.From.Path
		room, err := s.openRoom(*thing.Files)
		if err != nil {
			return err
		}
		defer room.Close()
		if err := s.freeInPlace(ctx, p, folder, room, id, thing); err != nil {
			return err
		}
		logNames(run, thing.Files.Names)
		for _, name := range thing.Files.Names {
			if _, waits, err := room.Find(thing.Files.at(name)); err != nil {
				return err
			} else if !waits {
				// Another attempt has brought it back, or an upload did not come so far as to replace it.
				if _, exists, err := p.Find(path.Join(folder, name)); err != nil {
					return err
				} else if !exists {
					run.Warn(name + " is not there any more.")
				}
				continue
			}
			if err := s.returnFile(ctx, p, room, id, thing.Files.at(name), path.Join(folder, name)); err != nil {
				return err
			}
		}
		return p.Flush()
	})
}

// returnFile brings one file or folder from where it waits to target.
func (s *service) returnFile(ctx context.Context, p *place, room files.Place, id, from, target string) error {
	folder := path.Dir(target)
	if near, err := room.OneStep("", p.Place, folder); err != nil {
		return err
	} else if near {
		_, err := room.Move(ctx, from, p.Place, target, files.KeepOwners)
		return err
	}
	draft := files.DraftOf(id + "/" + target)
	if err := p.RemoveDraft(ctx, folder, draft); err != nil { // An attempt before can have left it.
		return err
	}
	amount, err := room.Measure(ctx, from, true)
	if err != nil {
		return err
	}
	if err := s.hasSpace(p, folder, uint64(amount.Bytes)); err != nil { //nolint:gosec // It is never negative.
		return err
	}
	var checked int64
	if _, err := room.CopyTo(ctx, from, p.Place, folder, draft, files.KeepOwners, func(n int64) error {
		if checked += n; checked < checkEvery {
			return nil
		}
		checked = 0
		return s.hasSpace(p, folder, 0)
	}); err != nil {
		return errors.Join(err, p.RemoveDraft(context.WithoutCancel(ctx), folder, draft))
	}
	if err := p.Flush(); err != nil {
		return err
	}
	if err := p.Reveal(folder, draft, path.Base(target)); err != nil {
		return err
	}
	return room.Remove(ctx, from)
}

// keepReplaced sets a file aside before an upload takes its place. All files that one upload replaces
// belong together. Until the new one is there, the old one also stays in its place.
func (s *service) keepReplaced(ctx context.Context, p *place, folder string, u upload) error {
	s.keeping.Lock()
	defer s.keeping.Unlock()
	id := shortHash(u.Group + "\x00" + p.folder + "\x00" + folder)
	thing, err := store.Fact[keptThing](ctx, s.Store, factKept, id)
	if errors.Is(err, store.ErrNotFound) {
		kept, ok, err := s.aside(p, folder, nil, id)
		if err != nil || !ok {
			return err
		}
		kept.Listed = true
		thing = keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_FILES, Place: p.name(folder), Actor: u.Actor, Files: kept}
	} else if err != nil {
		return err
	}
	if thing.State != "" {
		return fault.Of(connect.CodeAborted, "Nodekeep brings back or deletes what this upload has replaced. Add the file again afterwards.")
	}
	if err := s.makeAside(thing.Files.Top, id); err != nil {
		return explainMove(p.name(folder), err)
	}
	room, err := s.openRoom(*thing.Files)
	if err != nil {
		return err
	}
	defer room.Close()
	at := thing.Files.at(u.Name)
	if _, waits, err := room.Find(at); err != nil || waits { // The same upload has replaced it before.
		return err
	}
	thing.Counted, thing.At = false, time.Now()
	thing.Until = thing.At.Add(keepRemoved)
	if err := errors.Join(s.storeKept(ctx, id, thing), s.Store.SaveFact(ctx, factKeptName, id+"/"+shortHash(u.Name), u.Name), s.Store.Sync(ctx)); err != nil {
		return err
	}
	return p.Link(path.Join(folder, u.Name), room, at)
}

// lookAtOld returns how one old copy of moved data goes aside.
func (s *service) lookAtOld(ctx context.Context, id, key string) (*keptOld, error) {
	old, err := store.Fact[oldCopy](ctx, s.Store, factOldData, key)
	if err != nil {
		return nil, err
	}
	kept := &keptOld{Key: key, Copy: old}
	for name, from := range map[string]string{"copy": old.Path, "rest": old.Rest} {
		if from == "" {
			continue
		}
		move, err := s.newMove(ctx, id, name, from, dockerFor(from))
		if err != nil {
			return nil, err
		}
		if move != nil {
			move.Whole = name == "copy" && old.Whole
			kept.Files = append(kept.Files, *move)
		}
	}
	return kept, nil
}

// dockerFor returns the folder of Docker that a folder with an old copy may be in, or nothing.
func dockerFor(folder string) string {
	if top, _, ok := strings.Cut(folder, "/"+host.VolumesFolder+"/"); ok {
		return top
	}
	if path.Base(folder) == "_data" {
		return dockerFolder(folder)
	}
	return ""
}

// oldAside sets one old copy aside.
func (s *service) oldAside(ctx context.Context, id string, old keptOld) error {
	for _, move := range old.Files {
		if err := s.moveAway(ctx, id, move); err != nil {
			return err
		}
	}
	return s.Store.RemoveFact(ctx, factOldData, old.Key)
}

func (s *service) returnOld(ctx context.Context, old keptOld) error {
	for _, move := range old.Files {
		if err := s.moveBack(ctx, move); err != nil {
			return err
		}
	}
	return s.Store.SaveFact(ctx, factOldData, old.Key, old.Copy)
}
