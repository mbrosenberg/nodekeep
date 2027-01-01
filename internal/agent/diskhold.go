package agent

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// HoldDisks mounts the disks in use that are there again, and keeps everything out of the
// folders of those that are missing.
func (s *service) HoldDisks(ctx context.Context) error {
	used, err := s.usedDisks(ctx)
	if err != nil || len(used) == 0 || s.Changes.Locked(disksLock) {
		return err
	}
	watch := &s.diskWatch
	if watch.states == nil {
		watch.states, watch.looked, watch.free = map[string]system.DiskState{}, map[string]time.Time{}, map[string]bool{}
		watch.pauses, watch.started = map[string]time.Time{}, map[string]bool{}
	}
	round := diskRound{service: s}
	var problems []error
	for _, name := range slices.Sorted(maps.Keys(used)) {
		if !s.Changes.Locked(diskLock(name)) {
			problems = append(problems, round.hold(ctx, name, used[name]))
		}
	}
	return errors.Join(problems...)
}

// diskRound is one look at all disks. It asks Docker once for all of them.
type diskRound struct {
	*service
	users   []folderUser
	loaded  bool
	details map[string]docker.Detail // by the ID of the container
}

func (r *diskRound) hold(ctx context.Context, name string, used usedDisk) error {
	watch, disk, mount := &r.diskWatch, used.placed(name), "mount "+name
	state, broken := r.System.DiskState(ctx, disk), r.diskWatch.isBroken(name)
	before, known := watch.states[name]
	if known && before != state {
		// Whatever has not worked before may work now, and what has started may stand still.
		clear(watch.pauses)
		clear(watch.started)
		delete(watch.looked, name)
	}
	var problems []error
	if state != system.DiskMounted {
		due := state == system.DiskConnected && !time.Now().Before(watch.pauses[mount])
		if due || !watch.free[name] || time.Since(watch.looked[name]) >= lookPause {
			// Those that Docker could not start have to start later too.
			free, err := r.stopUsers(ctx, name)
			problems = append(problems, err)
			watch.free[name], watch.looked[name] = free && err == nil, time.Now()
		}
		// Once the disk is mounted, nothing tells any more who has waited for it. And whoever still
		// runs would keep on using the old mount.
		if due && watch.free[name] && !watch.rests(mount, diskPause) {
			err := r.System.Mount(ctx, disk)
			broken = errors.Is(err, system.ErrDamaged)
			switch {
			case err == nil:
				slog.Info("a disk is back", "disk", name)
				state = system.DiskMounted
			case errors.Is(err, system.ErrChecking):
				state = system.DiskChecking
			default:
				problems = append(problems, err)
			}
		} else {
			problems = append(problems, r.System.Guard(ctx, disk))
		}
	}
	if state == system.DiskMounted {
		broken = false
		problems = append(problems, r.releaseUsers(ctx, name, used))
	}
	if known && before != state || broken != watch.isBroken(name) {
		watch.setBroken(name, broken)
		r.Events.Publish(nodekeepv1.Topic_TOPIC_NODE)
		r.Events.Publish(nodekeepv1.Topic_TOPIC_WORKLOADS)
	}
	watch.states[name] = state
	return errors.Join(problems...)
}

func (r *diskRound) load(ctx context.Context) error {
	if r.loaded {
		return nil
	}
	containers, err := r.Docker.List(ctx)
	if err != nil {
		return err
	}
	volumes, err := r.Docker.Volumes(ctx)
	if err != nil {
		return err
	}
	all, err := r.Apps.All(ctx)
	if err != nil {
		return err
	}
	r.users, r.loaded = folderUsers(containers, volumes, all), true
	return nil
}

func (r *diskRound) inspect(ctx context.Context, id string) (docker.Detail, error) {
	if detail, ok := r.details[id]; ok {
		return detail, nil
	}
	detail, err := r.Docker.Inspect(ctx, id)
	if err == nil {
		if r.details == nil {
			r.details = map[string]docker.Detail{}
		}
		r.details[id] = detail
	}
	return detail, err
}

// changing reports whether a run starts, stops, or replaces a container right now.
func (s *service) changing(container docker.Container) bool {
	return s.Changes.Locked(append(containerLocks([]docker.Container{container}), workloadLock(container.Stack))...)
}

// stopUsers stops the containers with files on a disk that is not mounted, and notes them together
// with those that Docker could not start without it. free tells that none of them runs any more.
func (r *diskRound) stopUsers(ctx context.Context, name string) (free bool, err error) {
	if err := r.load(ctx); err != nil {
		return false, err
	}
	fact, err := store.OptionalFact[waiting](ctx, r.Store, factWaiting, name)
	if err != nil {
		return false, err
	}
	free = true
	known, seen, running := len(fact.Containers), map[string]bool{}, map[string][]string{} // by app
	for _, user := range r.users {
		container := user.container
		if container.ID == "" || !user.isOn(name) || seen[container.Name] {
			continue
		}
		seen[container.Name] = true
		noted := slices.Contains(fact.Containers, container.Name)
		switch {
		case r.changing(container): // It has its turn later.
			free = false
			continue
		case runs(container):
			free, running[user.app] = false, append(running[user.app], container.Name)
		case noted:
		default:
			if detail, err := r.inspect(ctx, container.ID); err != nil {
				return false, err
			} else if detail.Error == "" {
				continue // Somebody has stopped it, or it has done its job.
			}
		}
		if !noted {
			fact.Containers = append(fact.Containers, container.Name)
		}
	}
	if len(fact.Containers) > known { // Before they stop, so that no interruption can lose them.
		if err := r.Store.SaveFact(ctx, factWaiting, name, fact); err != nil {
			return false, err
		}
	}
	return free, r.controlUsers(ctx, running, false)
}

// releaseUsers starts what stands still because of a disk that is there again. It forgets each
// container as soon as Docker has started it. Whether it then works is not a question of the disk.
func (r *diskRound) releaseUsers(ctx context.Context, name string, disk usedDisk) error {
	fact, err := store.OptionalFact[waiting](ctx, r.Store, factWaiting, name)
	if err != nil || len(fact.Containers) == 0 && fact.NotWith == "" {
		return err
	}
	if fact.NotWith == disk.UUID { // It has taken the place of the one that they need.
		return r.Store.RemoveFact(ctx, factWaiting, name)
	}
	if err := r.load(ctx); err != nil {
		return err
	}
	known, seen := len(fact.Containers), map[string]bool{}
	var problems []error
	var left []string
	stopped := map[string][]string{} // by app
	for _, user := range r.users {
		container := user.container
		if !slices.Contains(fact.Containers, container.Name) || seen[container.Name] {
			continue
		}
		seen[container.Name] = true
		if r.changing(container) { // Such as one that still stops.
			left = append(left, container.Name)
			continue
		}
		if runs(container) {
			continue
		}
		if r.diskWatch.started[container.Name] {
			detail, err := r.inspect(ctx, container.ID)
			if err == nil && detail.Error == "" {
				continue
			}
			problems = append(problems, err)
		}
		left = append(left, container.Name)
		if len(r.linksOf(container.ID, r.users, map[string]usedDisk{name: disk})) == 0 {
			stopped[user.app] = append(stopped[user.app], container.Name)
		}
	}
	if len(left) == 0 {
		return errors.Join(append(problems, r.Store.RemoveFact(ctx, factWaiting, name))...)
	}
	if len(left) < known {
		problems = append(problems, r.Store.SaveFact(ctx, factWaiting, name, waiting{Containers: left}))
	}
	return errors.Join(append(problems, r.controlUsers(ctx, stopped, true))...)
}

// controlUsers starts or stops containers of apps, and of nobody. What another run is changing
// right now has its turn later.
func (s *service) controlUsers(ctx context.Context, containers map[string][]string, start bool) error {
	var problems []error
	control := func(target *nodekeepv1.WorkloadTarget, names []string) {
		wanted, tried, pause := &nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: target}}, "stop "+names[0], stopPause
		if start {
			wanted, tried, pause = &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: target}}, "start "+names[0], diskPause
		}
		if s.diskWatch.rests(tried, pause) {
			return
		}
		err := s.Changes.Repair(ctx, wanted)
		switch {
		case change.Busy(err):
			delete(s.diskWatch.pauses, tried)
			return
		case err == nil && start:
			for _, name := range names {
				s.diskWatch.started[name] = true
			}
		}
		problems = append(problems, err)
	}
	for _, app := range slices.Sorted(maps.Keys(containers)) {
		if app != "" {
			control(&nodekeepv1.WorkloadTarget{Workload: app, Containers: containers[app]}, containers[app])
			continue
		}
		for _, name := range containers[app] {
			control(&nodekeepv1.WorkloadTarget{Container: name}, []string{name})
		}
	}
	return errors.Join(problems...)
}

// offLink is a folder of a container that leads away from its disk.
type offLink struct{ folder, target string }

// linksOf returns those of a container. Whoever has had the disk can have replaced a folder.
func (s *service) linksOf(id string, users []folderUser, used map[string]usedDisk) []offLink {
	var links []offLink
	for _, user := range users {
		if user.container.ID != id {
			continue
		}
		for name, disk := range used {
			if !user.isOn(name) {
				continue
			}
			if target := s.System.OffDisk(disk.placed(name), user.folder); target != "" {
				links = append(links, offLink{user.folder, target})
			}
		}
	}
	return links
}

// blocksOf returns why containers cannot start because of a disk, by their IDs, and which of them
// wait for that to be over. all are the apps.
func (s *service) blocksOf(ctx context.Context, containers []docker.Container, all map[string]apps.App) (blocks map[string]*docker.Block, waits map[string]bool, err error) {
	used, err := s.usedDisks(ctx)
	if err != nil || len(used) == 0 {
		return nil, nil, err
	}
	volumes, err := s.Docker.Volumes(ctx)
	if err != nil {
		return nil, nil, err
	}
	users := folderUsers(containers, volumes, all)
	blocks, waits = map[string]*docker.Block{}, map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(used)) {
		fact, err := store.OptionalFact[waiting](ctx, s.Store, factWaiting, name)
		if err != nil {
			return nil, nil, err
		}
		trouble := s.troubleOf(ctx, name, used[name])
		for _, user := range users {
			id := user.container.ID
			if id == "" || !user.isOn(name) || blocks[id] != nil {
				continue
			}
			if trouble != nil {
				blocks[id] = &docker.Block{Disk: "the disk " + name + ", which " + trouble.state, Advice: trouble.advice}
			} else if links := s.linksOf(id, users, map[string]usedDisk{name: used[name]}); len(links) > 0 {
				advice := "Remove the link under Storage, Files, or choose the other folder in compose.yaml."
				if ownPlace(links[0].folder) { // Nobody has chosen this folder, and Files does not show it.
					advice = "Somebody has put a link in the place of the volume. Restore the volume from a backup."
				}
				blocks[id] = &docker.Block{Link: links[0].folder + " leads to " + links[0].target, Advice: "That is not on the disk. " + advice}
			}
			waits[id] = blocks[id] != nil && slices.Contains(fact.Containers, user.container.Name)
		}
	}
	return blocks, waits, nil
}

// checkDisks says why containers cannot start because of a disk.
func (s *service) checkDisks(ctx context.Context, containers []docker.Container) error {
	blocks, _, err := s.blocksOf(ctx, containers, nil)
	if err != nil {
		return err
	}
	for _, container := range containers {
		switch block := blocks[container.ID]; {
		case block == nil:
		case block.Disk != "":
			return fault.Newf("%s needs %s. %s", container.Name, block.Disk, block.Advice)
		default:
			return fault.Newf("%s must not start, because %s. %s", container.Name, block.Link, block.Advice)
		}
	}
	return nil
}
