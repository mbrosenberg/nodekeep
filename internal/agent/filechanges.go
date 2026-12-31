package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/files"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// maxMoved bounds how many files one change can have.
	maxMoved = 5000
	// measureTimeout is how long a plan looks at how much somebody wants to remove.
	measureTimeout = 3 * time.Second
	// tellEvery is how often a run says how far it is.
	tellEvery = 5 * time.Second
	// checkEvery is after how many bytes a copy looks whether the disk still has space.
	checkEvery = 64 << 20
	// cleanTimeout bounds how long it takes to remove what a copy has begun.
	cleanTimeout = 30 * time.Minute
)

// changeFiles is the plan of a change of files.
func changeFiles(title, summary string, locks ...string) *change.Plan {
	slices.Sort(locks)
	return &change.Plan{Title: title, Summary: summary, Locks: slices.Compact(locks), Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FILES}}
}

func (s *service) planAddFolder(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	p, name, err := s.openPlace(ctx, c.GetAddFolder().GetFolder())
	if err != nil {
		return nil, err
	}
	defer p.close()
	base, folder := path.Base(name), strings.TrimPrefix(path.Dir(name), ".")
	if err := cmp.Or(files.CheckName(base), p.locked(folder, false)); err != nil {
		return nil, err
	}
	if _, exists, err := p.Find(name); err != nil {
		return nil, err
	} else if exists {
		return nil, fault.Newf("%s has something with the name %s already.", p.name(folder), base)
	}
	target := p.path(name)
	plan := changeFiles("Add the folder "+base+" to "+p.name(folder), "The folder is there.", p.locks(name)...)
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveFiles{RemoveFiles: &nodekeepv1.RemoveFiles{From: p.path(folder), Names: []string{base}, Empty: true}}}
	plan.Steps = []change.Step{{Title: "Add the folder", Do: func(ctx context.Context, _ *change.Run) error {
		return s.withPlace(ctx, target, func(p *place) error { return p.Mkdir(name) })
	}}}
	return plan, nil
}

// checkNames refuses names that are not those of things in one folder.
func checkNames(names []string) error {
	if len(names) == 0 {
		return fault.New("Choose a file first.")
	}
	if len(names) > maxMoved {
		return fault.Newf("These are too many at once. Choose at most %d.", maxMoved)
	}
	seen := map[string]bool{}
	for _, name := range names {
		if clean, err := files.Clean(name); err != nil || clean != name || name == "" || strings.Contains(name, "/") || seen[name] {
			return fault.Newf("%q is not the name of a file here.", name)
		}
		seen[name] = true
	}
	return nil
}

// titleOfNames names one thing, or says how many there are.
func titleOfNames(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return fmt.Sprintf("%d files and folders", len(names))
}

// mayTake refuses things in a folder that must not go away.
func (s *service) mayTake(ctx context.Context, p *place, folder string, names []string) error {
	uploads, err := s.uploadsOf(ctx, p)
	if err != nil {
		return err
	}
	for _, name := range names {
		if folder == "" && slices.Contains(p.hidden, name) {
			return fault.Newf("%s is a disk of its own.", titleOf(name))
		}
		name = path.Join(folder, name)
		entry, exists, err := p.Find(name)
		if err != nil {
			return err
		} else if !exists {
			return fault.Missing("%s is not there any more.", path.Base(name))
		}
		// Nothing goes away with a link, and one that leads off its disk has to go.
		if err := p.locked(name, entry.Kind != files.Link); err != nil {
			return err
		}
		for _, u := range uploads {
			if host.Within("/"+u.Path, "/"+name) {
				return fault.Newf("Somebody adds a file to %s right now. Wait for it, or cancel it.", path.Base(name))
			}
		}
	}
	return nil
}

// moving is a change of the place of some files.
type moving struct {
	s        *service
	from, to *nodekeepv1.FilePath
	// names are what moves. newName is for a single one, or empty.
	names   []string
	newName string
}

func (m *moving) target(name string) string { return cmp.Or(m.newName, name) }

// open opens both places, and checks that the files may move.
func (m *moving) open(ctx context.Context, do func(from, to *place) error) error {
	return m.s.withPlace(ctx, m.from, func(from *place) error {
		return m.s.withPlace(ctx, m.to, func(to *place) error {
			if err := m.s.mayTake(ctx, from, m.from.GetPath(), m.names); err != nil {
				return err
			}
			if err := to.locked(m.to.GetPath(), false); err != nil {
				return err
			}
			if entry, exists, err := to.Find(m.to.GetPath()); err != nil {
				return err
			} else if !exists || entry.Kind != files.Folder {
				return fault.Missing("There is no folder %s.", to.name(m.to.GetPath()))
			}
			for _, name := range m.names {
				if host.Within(path.Join(to.folder, m.to.GetPath()), path.Join(from.folder, m.from.GetPath(), name)) {
					return fault.Newf("%s cannot go into itself.", name)
				}
				if m.to.GetPath() == "" && slices.Contains(to.hidden, m.target(name)) {
					return fault.Newf("%s is the name of a disk.", m.target(name))
				}
				if _, exists, err := to.Find(path.Join(m.to.GetPath(), m.target(name))); err != nil {
					return err
				} else if exists {
					return fault.Newf("%s has something with the name %s already.", to.name(m.to.GetPath()), m.target(name))
				}
			}
			return do(from, to)
		})
	})
}

func (s *service) planMoveFiles(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetMoveFiles()
	m := &moving{s: s, names: request.GetNames(), newName: request.GetName()}
	if err := checkNames(m.names); err != nil {
		return nil, err
	}
	if m.newName != "" {
		if len(m.names) > 1 {
			return nil, fault.New("Only one file at a time can get another name.")
		}
		if err := files.CheckName(m.newName); err != nil {
			return nil, err
		}
	}
	from, folder, err := s.openPlace(ctx, request.GetFrom())
	if err != nil {
		return nil, err
	}
	defer from.close()
	to, target, err := s.openPlace(ctx, request.GetTo())
	if err != nil {
		return nil, err
	}
	defer to.close()
	m.from, m.to = from.path(folder), to.path(target)
	stays := path.Join(from.folder, folder) == path.Join(to.folder, target)
	if stays && m.target(m.names[0]) == m.names[0] {
		return nil, fault.New("It is there already.")
	}
	oneStep := false
	if err := m.open(ctx, func(from, to *place) (err error) {
		oneStep, err = from.OneStep(folder, to.Place, target)
		return err
	}); err != nil {
		return nil, err
	}

	var locks []string
	for _, name := range m.names {
		locks = append(locks, slices.Concat(from.locks(path.Join(folder, name)), to.locks(path.Join(target, m.target(name))))...)
	}
	plan := changeFiles("Move "+titleOfNames(m.names)+" to "+to.name(target), text.Capitalize(titleOfNames(m.names))+" moved.", locks...)
	if len(m.names) == 1 {
		plan.Summary = m.names[0] + " is in " + to.name(target) + "."
	}
	if stays {
		plan.Title, plan.Summary = "Rename "+m.names[0]+" to "+m.newName, "It has its new name."
	}
	undo := &nodekeepv1.MoveFiles{From: m.to, Names: m.names, To: m.from}
	if m.newName != "" {
		undo.Names, undo.Name = []string{m.newName}, m.names[0]
	}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_MoveFiles{MoveFiles: undo}}
	if oneStep {
		plan.Steps = []change.Step{m.rename(plan.Title)}
	} else {
		plan.Steps = m.copy()
	}
	return plan, nil
}

// rename moves files on the same disk.
func (m *moving) rename(title string) change.Step {
	var done []string
	return change.Step{Title: title, Do: func(ctx context.Context, _ *change.Run) error {
		return m.open(ctx, func(from, to *place) error {
			for _, name := range m.names {
				// It counts from the beginning: the file can be there although something after that fails.
				done = append(done, name)
				if err := from.Move(ctx, path.Join(m.from.GetPath(), name), to.Place, path.Join(m.to.GetPath(), m.target(name))); err != nil {
					return err
				}
			}
			return nil
		})
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return m.s.withPlace(ctx, m.from, func(from *place) error {
			return m.s.withPlace(ctx, m.to, func(to *place) error {
				var problems []error
				for _, name := range slices.Backward(done) {
					before, after := path.Join(m.from.GetPath(), name), path.Join(m.to.GetPath(), m.target(name))
					if _, exists, err := from.Find(before); err != nil || exists {
						problems = append(problems, err)
						continue
					}
					problems = append(problems, to.Move(ctx, after, from.Place, before))
				}
				return errors.Join(problems...)
			})
		})
	}}
}

// leftover is the draft of a copy, so that somebody removes it if the power fails.
type leftover struct {
	Volume, Folder, Path string
	Drafts               []string
}

// factLeftover is a leftover, by the ID of its run.
const factLeftover = "file_draft"

// copy moves files to another disk: it copies all of them, checks that nobody has changed them
// meanwhile, and only then removes them from the old one. Until that begins, a failure leaves
// everything as it was.
func (m *moving) copy() []change.Step {
	drafts := make([]string, len(m.names))
	amounts := make([]files.Amount, len(m.names))
	var shown []string
	clean := func(ctx context.Context, run *change.Run) error {
		if err := m.s.withPlace(ctx, m.to, func(to *place) error {
			var problems []error
			for _, draft := range drafts {
				if draft != "" {
					problems = append(problems, to.RemoveDraft(ctx, m.to.GetPath(), draft))
				}
			}
			return errors.Join(problems...)
		}); err != nil {
			return err
		}
		return m.s.Store.RemoveFact(ctx, factLeftover, run.ID())
	}
	return []change.Step{{Title: "Copy to the other disk", UndoTimeout: cleanTimeout, Undo: clean, Do: func(ctx context.Context, run *change.Run) error {
		return m.open(ctx, func(from, to *place) error {
			var all int64
			for i, name := range m.names {
				amount, err := from.Measure(ctx, path.Join(m.from.GetPath(), name), true)
				if err != nil {
					return err
				}
				amounts[i], all = amount, all+amount.Bytes
				drafts[i] = files.DraftOf(run.ID() + "/" + name)
			}
			if err := m.s.hasSpace(to, uint64(all)); err != nil { //nolint:gosec // It is never negative.
				return err
			}
			if err := m.s.Store.SaveFact(ctx, factLeftover, run.ID(), leftover{m.to.GetVolume(), m.to.GetFolder(), m.to.GetPath(), drafts}); err != nil {
				return err
			}
			var done, checked int64
			told := time.Now()
			progress := func(n int64) error {
				done += n
				if time.Since(told) > tellEvery {
					told = time.Now()
					run.Logf("%s of %s", text.Size(uint64(done)), text.Size(uint64(all))) //nolint:gosec // They are never negative.
				}
				if done-checked < checkEvery {
					return nil
				}
				checked = done
				return m.s.hasSpace(to, 0)
			}
			for i, name := range m.names {
				run.Logf("%s, %s", name, text.Size(uint64(amounts[i].Bytes))) //nolint:gosec // It is never negative.
				if err := from.CopyTo(ctx, path.Join(m.from.GetPath(), name), to.Place, m.to.GetPath(), drafts[i], progress); err != nil {
					return err
				}
			}
			for i, name := range m.names {
				now, err := from.Measure(ctx, path.Join(m.from.GetPath(), name), true)
				if err != nil {
					return err
				}
				if now != amounts[i] {
					return fault.Newf("Somebody has changed %s during the copy. Stop the app that uses it, and try again.", name)
				}
			}
			return nil
		})
	}}, {Title: "Put it into its folder", UndoTimeout: cleanTimeout, Settles: true, Do: func(ctx context.Context, run *change.Run) error {
		return m.open(ctx, func(_, to *place) error {
			for i, name := range m.names {
				if err := to.Reveal(m.to.GetPath(), drafts[i], m.target(name)); err != nil {
					return err
				}
				shown = append(shown, name)
			}
			return m.s.Store.RemoveFact(ctx, factLeftover, run.ID())
		})
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return m.s.withPlace(ctx, m.to, func(to *place) error {
			var problems []error
			for _, name := range shown {
				problems = append(problems, to.Remove(ctx, path.Join(m.to.GetPath(), m.target(name))))
			}
			return errors.Join(problems...)
		})
	}}, {Title: "Remove it from the old disk", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
		err := m.s.withPlace(ctx, m.from, func(from *place) error {
			for _, name := range m.names {
				// To stop in the middle would leave a part of it in both folders.
				if err := from.Remove(context.WithoutCancel(ctx), path.Join(m.from.GetPath(), name)); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			run.SetUndo(nil) // Some of the files are in the old folder too.
			err = fault.Newf("Everything is on the other disk, but the files in the old folder cannot be removed. %w", err)
		}
		return err
	}}}
}

func (s *service) planRemoveFiles(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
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
	remove := func(ctx context.Context, p *place, name string) error { return p.Remove(ctx, name) }
	if request.GetEmpty() {
		remove = func(_ context.Context, p *place, name string) error { return p.RemoveEmpty(name) }
	} else {
		plan.Final = true
		plan.Warnings = []string{amountOf(ctx, p, paths)}
	}
	plan.Steps = []change.Step{{Title: plan.Title, Do: func(ctx context.Context, _ *change.Run) error {
		return s.withPlace(ctx, from, func(p *place) error {
			if err := s.mayTake(ctx, p, folder, names); err != nil {
				return err
			}
			for _, name := range paths {
				if err := remove(ctx, p, name); err != nil {
					return err
				}
			}
			return nil
		})
	}}}
	return plan, nil
}

// amountOf says how much is deleted. It does not wait long for a number.
func amountOf(ctx context.Context, p *place, names []string) string {
	ctx, cancel := context.WithTimeout(ctx, measureTimeout)
	defer cancel()
	var number int
	var bytes int64
	for _, name := range names {
		amount, err := p.Measure(ctx, name, false)
		if err != nil {
			return "All files in it are deleted. Only a backup can bring them back."
		}
		number, bytes = number+amount.Files, bytes+amount.Bytes
	}
	size := text.Size(uint64(bytes)) //nolint:gosec // It is never negative.
	switch number {
	case 0:
		return "There is no file in it."
	case 1:
		return "One file is deleted, with " + size + ". Only a backup can bring it back."
	default:
		return fmt.Sprintf("%d files are deleted, with %s. Only a backup can bring them back.", number, size)
	}
}
