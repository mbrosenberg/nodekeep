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

	"google.golang.org/protobuf/types/known/timestamppb"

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
	// namesInRecord is how many bytes of names one entry of the history has.
	namesInRecord = 8 << 10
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
	base, folder := path.Base(name), path.Dir(name)
	if err := cmp.Or(files.CheckName(base), p.mayPut(name)); err != nil {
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
		return s.withPlace(ctx, target, func(p *place) error {
			if err := p.mayPut(name); err != nil {
				return err
			}
			return p.Mkdir(name)
		})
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

// recordNames adds to the history what somebody has done with files, with all of their names if there
// are several. An entry has only so much space, so many names need more than one.
func (s *service) recordNames(ctx context.Context, record store.AuditRecord, names []string) error {
	record.Outcome = store.OutcomeSuccess
	if len(names) == 1 {
		return s.Store.AppendAudit(ctx, record)
	}
	before := record.Detail
	for len(names) > 0 {
		size, number := 0, 0
		for number < len(names) && (number == 0 || size+len(names[number]) < namesInRecord) {
			size += len(names[number]) + len(", ")
			number++
		}
		record.Detail = strings.TrimSpace(before + " " + strings.Join(names[:number], ", "))
		if err := s.Store.AppendAudit(ctx, record); err != nil {
			return err
		}
		names = names[number:]
	}
	return nil
}

// logNames tells what a run is about if its title only has the number.
func logNames(run *change.Run, names []string) {
	if len(names) > 1 {
		run.LogAll(names)
	}
}

// mayTake refuses things in a folder that must not go away.
func (s *service) mayTake(ctx context.Context, p *place, folder string, names []string) error {
	uploads, err := s.uploadsOf(ctx, p)
	if err != nil {
		return err
	}
	for _, name := range names {
		name = path.Join(folder, name)
		if err := p.apart(name); err != nil {
			return err
		}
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
	// back is set if it takes back another move. undo is what takes back this one.
	back *nodekeepv1.MoveBack
	undo *nodekeepv1.MoveBack
}

func (m *moving) target(name string) string { return cmp.Or(m.newName, name) }

// source and destination are where something is before and after.
func (m *moving) source(name string) string      { return path.Join(m.from.GetPath(), name) }
func (m *moving) destination(name string) string { return path.Join(m.to.GetPath(), m.target(name)) }

// owners returns whose something is afterwards.
func (m *moving) owners(name string) files.Owners {
	switch {
	case m.back == nil:
		return files.FitOwners
	case slices.Contains(m.back.GetGiven(), m.target(name)):
		return files.BackOwners
	}
	return files.KeepOwners
}

// note keeps for the undo that files have got another owner.
func (m *moving) note(name string, given bool) {
	if given {
		m.undo.Given = append(m.undo.Given, name)
	}
}

// open opens both places, and checks that the files may move.
func (m *moving) open(ctx context.Context, do func(from, to *place) error) error {
	h, err := m.s.holdings(ctx)
	if err != nil {
		return err
	}
	from, _, err := m.s.openPlaceOf(ctx, h, m.from)
	if err != nil {
		return err
	}
	defer from.close()
	to, _, err := m.s.openPlaceOf(ctx, h, m.to)
	if err != nil {
		return err
	}
	defer to.close()
	if err := m.check(ctx, from, to); err != nil {
		return err
	}
	return do(from, to)
}

func (m *moving) check(ctx context.Context, from, to *place) error {
	if err := m.s.mayTake(ctx, from, m.from.GetPath(), m.names); err != nil {
		return err
	}
	if entry, exists, err := to.Find(m.to.GetPath()); err != nil {
		return err
	} else if !exists || entry.Kind != files.Folder {
		return fault.Missing("There is no folder %s.", to.name(m.to.GetPath()))
	}
	for _, name := range m.names {
		if host.Within(path.Join(to.folder, m.to.GetPath()), path.Join(from.folder, m.source(name))) {
			return fault.Newf("%s cannot go into itself.", name)
		}
		if err := cmp.Or(to.apart(m.destination(name)), to.mayPut(m.destination(name))); err != nil {
			return err
		}
		if m.back != nil { // Without a time, it is from before any data could move.
			if err := m.s.mayComeBack(ctx, to, m.destination(name), m.back.GetTime().AsTime()); err != nil {
				return err
			}
		}
		if _, exists, err := to.Find(m.destination(name)); err != nil {
			return err
		} else if exists {
			return fault.Newf("%s has something with the name %s already.", to.name(m.to.GetPath()), m.target(name))
		}
	}
	return nil
}

func (s *service) planMoveFiles(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetMoveFiles()
	m := &moving{s: s, names: request.GetNames(), newName: request.GetName(), back: request.GetBack(), undo: &nodekeepv1.MoveBack{Time: timestamppb.Now()}}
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
	h, err := s.holdings(ctx)
	if err != nil {
		return nil, err
	}
	from, folder, err := s.openPlaceOf(ctx, h, request.GetFrom())
	if err != nil {
		return nil, err
	}
	defer from.close()
	to, target, err := s.openPlaceOf(ctx, h, request.GetTo())
	if err != nil {
		return nil, err
	}
	defer to.close()
	m.from, m.to = from.path(folder), to.path(target)
	stays := path.Join(from.folder, folder) == path.Join(to.folder, target)
	if stays && m.target(m.names[0]) == m.names[0] {
		return nil, fault.New("It is there already.")
	}
	if err := m.check(ctx, from, to); err != nil {
		return nil, err
	}
	oneStep, err := from.OneStep(folder, to.Place, target)
	if err != nil {
		return nil, err
	}

	var locks []string
	for _, name := range m.names {
		locks = append(locks, slices.Concat(from.locks(m.source(name)), to.locks(m.destination(name)))...)
	}
	plan := changeFiles("Move "+titleOfNames(m.names)+" to "+to.name(target), text.Capitalize(titleOfNames(m.names))+" moved.", locks...)
	if len(m.names) == 1 {
		plan.Summary = m.names[0] + " is in " + to.name(target) + "."
	}
	if stays {
		plan.Title, plan.Summary = "Rename "+m.names[0]+" to "+m.newName, "It has its new name."
	}
	undo := &nodekeepv1.MoveFiles{From: m.to, Names: m.names, To: m.from, Back: m.undo}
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
	return change.Step{Title: title, Do: func(ctx context.Context, run *change.Run) error {
		logNames(run, m.names)
		return m.open(ctx, func(from, to *place) error {
			for _, name := range m.names {
				// It counts from the beginning: the file can be there although something after that fails.
				done = append(done, name)
				given, err := from.Move(ctx, m.source(name), to.Place, m.destination(name), m.owners(name))
				m.note(name, given)
				if err != nil {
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
					if _, exists, err := from.Find(m.source(name)); err != nil || exists {
						problems = append(problems, err)
						continue
					}
					owners := files.KeepOwners
					if slices.Contains(m.undo.GetGiven(), name) {
						owners = files.BackOwners
					}
					_, err := to.Move(ctx, m.destination(name), from.Place, m.source(name), owners)
					problems = append(problems, err)
				}
				return errors.Join(problems...)
			})
		})
	}}
}

// leftover is what a move to another disk leaves behind if the power fails.
type leftover struct {
	// Drafts are the copies at To, as long as they have no name.
	To     location `json:"to"`
	Drafts []string `json:"drafts"`
	// Names are the old files at From. Once the copies have their names, the old files go away, except
	// for what somebody has changed after Until.
	From  location    `json:"from"`
	Names []string    `json:"names"`
	Until []time.Time `json:"until"`
	// Undo and Summary are those of the run, which has them again when the old files are gone.
	Undo    string `json:"undo,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// factLeftover is a leftover, by the ID of its run.
const factLeftover = "file_draft"

// copy moves files to another disk: it copies all of them, checks that nobody has changed them
// meanwhile, and only then removes them from the old one. Until that begins, a failure leaves
// everything as it was.
func (m *moving) copy() []change.Step {
	left := leftover{To: locationOf(m.to), From: locationOf(m.from), Names: m.names}
	var shown []string
	return []change.Step{{Title: "Copy to the other disk", UndoTimeout: cleanTimeout, Undo: func(ctx context.Context, run *change.Run) error {
		if err := m.s.removeDrafts(ctx, left.To, left.Drafts...); err != nil {
			return err
		}
		return m.s.Store.RemoveFact(ctx, factLeftover, run.ID())
	}, Do: func(ctx context.Context, run *change.Run) error {
		return m.open(ctx, func(from, to *place) error {
			amounts := make([]files.Amount, len(m.names))
			var all int64
			for i, name := range m.names {
				amount, err := from.Measure(ctx, m.source(name), true)
				if err != nil {
					return err
				}
				amounts[i], all = amount, all+amount.Bytes
				left.Until = append(left.Until, amount.Changed)
				left.Drafts = append(left.Drafts, files.DraftOf(run.ID()+"/"+name))
			}
			if err := m.s.hasSpace(to, m.to.GetPath(), uint64(all)); err != nil { //nolint:gosec // It is never negative.
				return err
			}
			if err := m.s.Store.SaveFact(ctx, factLeftover, run.ID(), left); err != nil {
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
				return m.s.hasSpace(to, m.to.GetPath(), 0)
			}
			for i, name := range m.names {
				run.Logf("%s, %s", name, text.Size(uint64(amounts[i].Bytes))) //nolint:gosec // It is never negative.
				given, err := from.CopyTo(ctx, m.source(name), to.Place, m.to.GetPath(), left.Drafts[i], m.owners(name), progress)
				if err != nil {
					return err
				}
				m.note(name, given)
			}
			if err := to.Flush(); err != nil {
				return err
			}
			for i, name := range m.names {
				now, err := from.Measure(ctx, m.source(name), true)
				if err != nil {
					return err
				}
				if now != amounts[i] {
					return fault.Newf("Somebody has changed %s during the copy. Stop the app that uses it, and try again.", name)
				}
			}
			return nil
		})
	}}, {Title: "Put it into its folder", UndoTimeout: cleanTimeout, Settles: true, Do: func(ctx context.Context, _ *change.Run) error {
		return m.open(ctx, func(_, to *place) error {
			for i, name := range m.names {
				if err := to.Reveal(m.to.GetPath(), left.Drafts[i], m.target(name)); err != nil {
					return err
				}
				shown = append(shown, name)
			}
			return nil
		})
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return m.s.withPlace(ctx, m.to, func(to *place) error {
			var problems []error
			for _, name := range shown {
				problems = append(problems, to.Remove(ctx, m.destination(name)))
			}
			return errors.Join(problems...)
		})
	}}, {Title: "Remove it from the old disk", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
		// To stop in the middle would leave a part of it in both folders.
		ctx = context.WithoutCancel(ctx)
		err := m.s.removeOld(ctx, left)
		if err != nil {
			run.SetUndo(nil) // Some of the files are in the old folder too.
		}
		return errors.Join(err, m.s.Store.RemoveFact(ctx, factLeftover, run.ID()))
	}}}
}

// removeOld removes files that are on another disk by now.
func (s *service) removeOld(ctx context.Context, left leftover) error {
	p, gone, err := s.openLeft(ctx, left.From)
	if gone || err != nil {
		return err
	}
	defer p.Close()
	all := 0
	for i, name := range left.Names {
		kept, err := p.RemoveOld(ctx, path.Join(left.From.Path, name), left.Until[i])
		if err != nil {
			return fault.Newf("Everything is on the other disk, but the files in the old folder cannot be removed. %w", err)
		}
		all += kept
	}
	if all > 0 {
		return fault.Newf("Everything is on the other disk, but the old folder still has %s that somebody has changed after the copy.", text.Count(all, "file", "files"))
	}
	return nil
}

// endMove ends a move to another disk that the end of the agent has interrupted. Either its copies go
// away, or the old files.
func (s *service) endMove(ctx context.Context, id string) error {
	run, err := s.Store.Run(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	left, err := store.Fact[leftover](ctx, s.Store, factLeftover, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil // The run has ended just now.
	}
	if err != nil {
		return err
	}
	if run.Status != store.RunSucceeded {
		if err := s.removeDrafts(ctx, left.To, left.Drafts...); err != nil {
			return err
		}
		return s.Store.RemoveFact(ctx, factLeftover, id)
	}
	tell := func(undo, summary string) error {
		run.Undo, run.Summary = undo, summary
		err := s.Store.UpdateRun(ctx, run)
		s.Events.Publish(nodekeepv1.Topic_TOPIC_RUNS, nodekeepv1.Topic_TOPIC_FILES)
		return err
	}
	if left.Summary == "" {
		left.Undo, left.Summary = run.Undo, run.Summary
		if err := s.Store.SaveFact(ctx, factLeftover, id, left); err != nil {
			return err
		}
	}
	if run.Undo != "" { // Nobody can undo the move while the old files are still there.
		if err := tell("", left.Summary+" The old files are not removed yet."); err != nil {
			return err
		}
	}
	err = s.removeOld(ctx, left)
	known, last := (*fault.Error)(nil), &run.Steps[len(run.Steps)-1]
	switch {
	case err == nil:
		last.Status = store.StepDone
		err = tell(left.Undo, left.Summary)
	case errors.As(err, &known) && !errors.Is(err, errAway) && ctx.Err() == nil:
		last.Status = store.StepFailed
		err = tell("", left.Summary+" "+text.Sentence(known.Error()))
	default:
		return err // It can work later.
	}
	return errors.Join(err, s.Store.RemoveFact(ctx, factLeftover, id))
}

// endMovesIn ends the interrupted moves whose files are in a folder, before the folder itself goes to
// another disk. Those of a disk that is away have nothing to end there.
func (s *service) endMovesIn(ctx context.Context, folder string) error {
	leftovers, err := store.Facts[leftover](ctx, s.Store, factLeftover)
	if err != nil {
		return err
	}
	for id, left := range leftovers {
		if s.Changes.Running(id) != nil || !host.Within(left.To.folder(), folder) && !host.Within(left.From.folder(), folder) {
			continue
		}
		if err := s.endMove(ctx, id); err != nil && !errors.Is(err, errAway) {
			return err
		}
	}
	return nil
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
	plan.Steps = []change.Step{{Title: plan.Title, Do: func(ctx context.Context, run *change.Run) error {
		logNames(run, names)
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
