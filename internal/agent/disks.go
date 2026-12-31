package agent

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	disksLock = "disks"
	// kindDisk is a usedDisk, by its name.
	kindDisk = "disk"
	// factWaiting has the names of the containers that stand still because a disk is missing, by
	// the name of the disk.
	factWaiting = "waiting"
	// diskPause is how long Nodekeep waits before it tries again what has not worked.
	diskPause = 10 * time.Minute
)

// usedDisk is a disk that Nodekeep has put into use.
type usedDisk struct {
	UUID       string `json:"uuid"`
	FileSystem string `json:"file_system"`
	// Title and Model are what the page shows while the disk is missing.
	Title string `json:"title"`
	Model string `json:"model,omitempty"`
	Size  uint64 `json:"size"`
}

func (d usedDisk) placed(name string) system.PlacedDisk {
	return system.PlacedDisk{Name: name, UUID: d.UUID, FileSystem: d.FileSystem}
}

// diskWatch is what the agent remembers between two looks at the disks. Only HoldDisks uses it.
type diskWatch struct {
	// states are those of the last look, and pauses are until when it leaves something alone.
	states map[string]system.DiskState
	pauses map[string]time.Time
	// started are the containers that it has started since their disk is back.
	started map[string]bool
}

// rests reports whether something has been tried a short while ago. If not, it counts as tried
// now.
func (w *diskWatch) rests(what string) bool {
	if time.Now().Before(w.pauses[what]) {
		return true
	}
	w.pauses[what] = time.Now().Add(diskPause)
	return false
}

func (s *service) registerDisks() {
	s.Changes.Handle("use_disk", s.planUseDisk)
	s.Changes.Handle("remove_disk", s.planRemoveDisk)
}

func (s *service) usedDisks(ctx context.Context) (map[string]usedDisk, error) {
	return store.LoadAll[usedDisk](ctx, s.Store, kindDisk)
}

// missingDisks returns the names of the disks that the node should have, but does not.
func (s *service) missingDisks(ctx context.Context) ([]string, error) {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Sorted(maps.Keys(used)), func(name string) bool {
		return s.System.DiskState(used[name].placed(name)) == system.DiskMounted
	}), nil
}

// reservedDisks returns the disks that nobody may use or erase, as the settings say, each with
// the reason.
func (s *service) reservedDisks(ctx context.Context) (map[string]string, error) {
	reserved := map[string]string{}
	volumes, err := s.Docker.Volumes(ctx)
	if err != nil {
		return nil, err
	}
	for _, volume := range volumes {
		if volume.Device != "" {
			reserved[volume.Device] = "The volume " + volume.Name + " of Docker is on it."
		}
	}
	places, err := s.backupPlaces(ctx)
	if err != nil {
		return nil, err
	}
	for _, place := range places.disks() {
		reserved[place] = "The backups go to it."
	}
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, err
	}
	for name, disk := range used {
		reserved[disk.UUID] = "It is the disk " + name + " already."
	}
	return reserved, nil
}

// disks returns the UUIDs of the disks with backups.
func (p backupPlaces) disks() []string {
	var disks []string
	for _, target := range []*backup.Target{p.first, p.second} {
		if target != nil && target.Folder != nil && target.Folder.Disk != "" {
			disks = append(disks, target.Folder.Disk)
		}
	}
	return disks
}

// folderUser is somebody who has files in a folder of the node.
type folderUser struct {
	// app is empty for what belongs to no app.
	app, title, folder string
	container          docker.Container
	// volume is the name of the volume that is at the folder, or empty.
	volume string
	// reads tells that it does not change anything there.
	reads bool
}

// folderUsers returns who uses which folders of the node, through a folder or a volume.
func (s *service) folderUsers(ctx context.Context) ([]folderUser, error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	volumes, err := s.Docker.Volumes(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	var users []folderUser
	for _, container := range containers {
		user := folderUser{title: container.Name, container: container}
		if app, ok := all[container.Stack]; ok {
			user.app, user.title = container.Stack, app.Title
		} else if service, ok := platform.Find(container.Stack); ok {
			user.title = service.Title
		}
		for _, folder := range container.Folders {
			user.folder = folder
			users = append(users, user)
		}
		user.reads = true
		for _, folder := range container.ReadFolders {
			user.folder = folder
			users = append(users, user)
		}
	}
	for _, volume := range volumes {
		folder := cmp.Or(volume.Folder, volume.Device)
		if folder == "" {
			continue
		}
		used := usersOf(volume.Name, containers)
		user := folderUser{title: "the volume " + volume.Name, folder: folder, volume: volume.Name}
		if owner := volumeOwner(all, volume, used); owner != "" {
			user.title = owner
		}
		for _, project := range append([]string{volume.Project}, stacksOf(used)...) {
			if _, ok := all[project]; ok && user.app == "" {
				user.app = project
			}
		}
		if len(used) == 0 {
			users = append(users, user)
		}
		for _, container := range used {
			user.container = container
			users = append(users, user)
		}
	}
	return users, nil
}

func stacksOf(containers []docker.Container) []string {
	var stacks []string
	for _, container := range containers {
		stacks = append(stacks, container.Stack)
	}
	return stacks
}

// usersOfDisk returns the titles of what has files on a disk that Nodekeep has put into use.
func (s *service) usersOfDisk(ctx context.Context, name string) ([]string, error) {
	users, err := s.folderUsers(ctx)
	if err != nil {
		return nil, err
	}
	folder := system.DiskFolder(name)
	var titles []string
	for _, user := range users {
		if host.Within(user.folder, folder) {
			titles = append(titles, user.title)
		}
	}
	// An app can have no container right now, and get one with its next start.
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	for _, app := range all {
		if namesFolder(app.Compose, folder) {
			titles = append(titles, app.Title)
		}
	}
	slices.Sort(titles)
	return slices.Compact(titles), nil
}

// namesFolder reports whether a Compose file names a folder, or something in it.
func namesFolder(compose, folder string) bool {
	named := regexp.MustCompile(regexp.QuoteMeta(folder) + `($|[^a-z0-9-])`)
	for line := range strings.Lines(compose) {
		if code, _, _ := strings.Cut(line, "#"); named.MatchString(strings.TrimSpace(code)) {
			return true
		}
	}
	return false
}

func diskPlan(title string) *change.Plan {
	return &change.Plan{Title: title, Locks: []string{disksLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE, nodekeepv1.Topic_TOPIC_WORKLOADS}}
}

func (s *service) planUseDisk(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := strings.ToLower(strings.TrimSpace(c.GetUseDisk().GetName()))
	if err := system.CheckDiskName(name); err != nil {
		return nil, err
	}
	free := func(ctx context.Context) error {
		used, err := s.usedDisks(ctx)
		if err != nil {
			return err
		}
		if _, ok := used[name]; ok {
			return fault.Newf("There is a disk with the name %s already. Choose another name.", name)
		}
		return s.System.CheckDiskFolder(name)
	}
	if err := free(ctx); err != nil {
		return nil, err
	}
	reserved, err := s.reservedDisks(ctx)
	if err != nil {
		return nil, err
	}
	plan := diskPlan("")
	plan.Subject = name
	plan.Summary = "The disk is at " + system.DiskFolder(name) + ", also after each restart of the node."
	var used usedDisk
	there := func(context.Context) error { return nil } // The step that erases a disk looks itself.
	switch content := c.GetUseDisk().GetContent().(type) {
	case *nodekeepv1.UseDisk_Erase:
		disk, err := s.System.FindDisk(ctx, content.Erase.GetId(), reserved)
		if err != nil {
			return nil, err
		}
		kind := content.Erase.GetFileSystem()
		tools, ok := system.FileSystemTools[kind]
		if !ok {
			return nil, fault.New("Choose ext4, btrfs, or xfs.")
		}
		used = usedDisk{FileSystem: kind, Title: disk.Title, Model: disk.Model, Size: disk.Size}
		plan.Title, plan.Final = "Erase the "+inSentence(disk.Title)+", and use it as "+name, true
		plan.Differences = differences([3]string{"Content", contentOf(disk.Parts), "Empty, " + kind}, [3]string{"Folder", "", system.DiskFolder(name)})
		plan.Warnings = []string{"This is the " + describeDisk(disk) + ".", "On it now: " + contentOf(disk.Parts) + ". Everything on it is gone then, and nobody can bring it back."}
		missing, err := s.Packages.Missing(ctx, tools)
		if err != nil {
			return nil, err
		}
		if len(missing) > 0 {
			plan.Steps = append(plan.Steps, change.Step{Title: "Install " + strings.Join(missing, " and "), Do: func(ctx context.Context, run *change.Run) error {
				return s.Packages.Install(ctx, run.Log, missing...)
			}})
		}
		plan.Steps = append(plan.Steps, change.Step{Title: "Erase the disk", Do: func(ctx context.Context, run *change.Run) error {
			// Somebody may have chosen it for backups since the plan.
			reserved, err := s.reservedDisks(ctx)
			if err != nil {
				return err
			}
			used.UUID, err = s.System.Erase(ctx, content.Erase.GetId(), reserved, kind, name, run.Log)
			return err
		}})
	case *nodekeepv1.UseDisk_Keep:
		disk, part, err := s.System.FindPart(ctx, content.Keep, reserved)
		if err != nil {
			return nil, err
		}
		used = usedDisk{UUID: part.UUID, FileSystem: part.FileSystem, Title: disk.Title, Model: disk.Model, Size: part.Size}
		plan.Title = "Use the " + inSentence(disk.Title) + " as " + name
		plan.Differences = differences([3]string{"Folder", "", system.DiskFolder(name)})
		plan.Lines = []string{"Disk: " + describeDisk(disk), "On it: " + contentOf([]system.Part{part})}
		if part.FileSystem == "exfat" {
			plan.Warnings = []string{"The file system exfat knows no owners. Everything on this disk belongs to root, so an app that runs as another user can only read it."}
		}
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveDisk{RemoveDisk: &nodekeepv1.RemoveDisk{Name: name}}}
		there = func(ctx context.Context) error {
			reserved, err := s.reservedDisks(ctx)
			if err == nil {
				_, _, err = s.System.FindPart(ctx, content.Keep, reserved)
			}
			return err
		}
	default:
		return nil, fault.New("Choose whether to erase the disk, or to keep what is on it.")
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Mount it at " + system.DiskFolder(name), Do: func(ctx context.Context, _ *change.Run) error {
		// With this, a disk is in use, also if the agent ends right now. HoldDisks does the rest then.
		if err := store.Save(ctx, s.Store, user.Actor(), kindDisk, name, used); err != nil {
			return err
		}
		if err := s.System.Mount(ctx, used.placed(name)); err != nil {
			return errors.Join(err, s.forgetDisk(context.WithoutCancel(ctx), user, name, used))
		}
		return nil
	}})
	plan.Expect(func(ctx context.Context) error { return errors.Join(free(ctx), there(ctx)) })
	return plan, nil
}

// forgetDisk takes a disk out of use.
func (s *service) forgetDisk(ctx context.Context, user store.User, name string, disk usedDisk) error {
	if err := s.System.Unmount(ctx, disk.placed(name)); err != nil {
		return err
	}
	return errors.Join(store.Remove(ctx, s.Store, user.Actor(), kindDisk, name), s.Store.RemoveFact(ctx, factWaiting, name))
}

// describeDisk says which disk a plan means, so that nobody takes it for another one.
func describeDisk(disk system.Disk) string {
	about := strings.TrimSpace(inSentence(disk.Title)+" "+disk.Model) + ", " + text.Size(disk.Size)
	if disk.Serial != "" {
		return about + ", with the serial number " + disk.Serial
	}
	return about + ", which has no serial number"
}

// inSentence makes "Hard disk" small. "USB disk" and "SSD" stay as they are.
func inSentence(title string) string {
	if len(title) > 1 && title[1] >= 'a' {
		return strings.ToLower(title[:1]) + title[1:]
	}
	return title
}

// contentOf describes what is on a disk.
func contentOf(parts []system.Part) string {
	if len(parts) == 0 {
		return "nothing that Nodekeep knows"
	}
	var list []string
	for _, part := range parts {
		item := cmp.Or(part.FileSystem, "a partition that Nodekeep does not know")
		if part.Label != "" {
			item += " “" + part.Label + "”"
		}
		if part.Used != nil {
			item += " with " + text.Size(*part.Used) + " of files"
		} else {
			item += ", " + text.Size(part.Size)
		}
		list = append(list, item)
	}
	return strings.Join(list, ", ")
}

func (s *service) planRemoveDisk(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRemoveDisk().GetName()
	unused := func(ctx context.Context) (usedDisk, error) {
		disk, _, err := store.Load[usedDisk](ctx, s.Store, kindDisk, name)
		if errors.Is(err, store.ErrNotFound) {
			return disk, fault.Missing("There is no disk named %s.", name)
		} else if err != nil {
			return disk, err
		}
		titles, err := s.usersOfDisk(ctx, name)
		if err != nil {
			return disk, err
		}
		if len(titles) == 1 {
			return disk, fault.Newf("%s uses this disk. Take the folder out of its compose.yaml first, or remove it.", titles[0])
		} else if len(titles) > 1 {
			return disk, fault.Newf("%s use this disk. Take the folders out of their compose.yaml first, or remove them.", strings.Join(titles, " and "))
		}
		places, err := s.backupPlaces(ctx)
		if err != nil {
			return disk, err
		}
		inside := func(target *backup.Target) bool {
			return target != nil && target.Folder != nil && target.Folder.Disk == "" && host.Within(target.Folder.Path, system.DiskFolder(name))
		}
		if slices.Contains(places.disks(), disk.UUID) || inside(places.first) || inside(places.second) {
			return disk, fault.New("The backups go to this disk. Choose another place for them first.")
		}
		return disk, nil
	}
	disk, err := unused(ctx)
	if err != nil {
		return nil, err
	}
	plan := diskPlan("Remove the disk " + name)
	plan.Subject = name
	plan.Summary = "The node does not use the disk any more. Its files stay on it."
	plan.Differences = differences([3]string{"Folder", system.DiskFolder(name), ""})
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_UseDisk{UseDisk: &nodekeepv1.UseDisk{Name: name, Content: &nodekeepv1.UseDisk_Keep{Keep: disk.UUID}}}}
	plan.Steps = []change.Step{{Title: "Unmount it", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.forgetDisk(ctx, user, name, disk); err != nil {
			// It works as before then.
			return errors.Join(err, s.System.Mount(context.WithoutCancel(ctx), disk.placed(name)))
		}
		if s.System.StillUsed(disk.placed(name)) {
			run.Warn("A program or a container still has the disk open. Restart the node before you disconnect the disk.")
		}
		return nil
	}}}
	plan.Expect(func(ctx context.Context) error { _, err := unused(ctx); return err })
	return plan, nil
}

// HoldDisks mounts the disks in use that are there again, and keeps everything out of the
// folders of those that are missing.
func (s *service) HoldDisks(ctx context.Context) error {
	used, err := s.usedDisks(ctx)
	if err != nil || len(used) == 0 || s.Changes.Locked(disksLock) {
		return err
	}
	watch := &s.diskWatch
	if watch.states == nil {
		watch.states, watch.pauses, watch.started = map[string]system.DiskState{}, map[string]time.Time{}, map[string]bool{}
	}
	var problems []error
	for _, name := range slices.Sorted(maps.Keys(used)) {
		disk := used[name].placed(name)
		state, held := s.System.DiskState(disk), true
		if state != system.DiskMounted {
			// Those that Docker could not start have to start later too.
			err := s.holdUsers(ctx, name)
			problems, held = append(problems, err), err == nil
		}
		if before, known := watch.states[name]; known && before != state {
			// Whatever has not worked before may work now, and what has started may stand still.
			clear(watch.pauses)
			clear(watch.started)
		}
		switch state {
		case system.DiskMissing:
			problems = append(problems, s.System.Guard(ctx, disk))
		case system.DiskConnected:
			// Once the disk is mounted, nothing tells any more who has waited for it.
			if !held || watch.rests("mount "+name) {
				problems = append(problems, s.System.Guard(ctx, disk))
				break
			}
			if err := s.System.Mount(ctx, disk); err != nil {
				problems = append(problems, err)
				break
			}
			slog.Info("a disk is back", "disk", name)
			state = system.DiskMounted
		case system.DiskMounted:
		}
		if state == system.DiskMounted {
			problems = append(problems, s.releaseUsers(ctx, name))
		}
		if watch.states[name] != state {
			s.Events.Publish(nodekeepv1.Topic_TOPIC_NODE)
			s.Events.Publish(nodekeepv1.Topic_TOPIC_WORKLOADS)
		}
		watch.states[name] = state
	}
	return errors.Join(problems...)
}

// adoptDisks mounts the disks of another node, before an app looks for its files there.
func (s *service) adoptDisks(ctx context.Context, run *change.Run) error {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(used)) {
		if err := s.System.Mount(ctx, used[name].placed(name)); err != nil {
			run.Warn("The disk " + name + " is not here yet, and what needs it does not start. " + text.Sentence(err.Error()))
		} else {
			run.Log(system.DiskFolder(name))
		}
		if err := s.System.Guard(ctx, used[name].placed(name)); err != nil {
			return err
		}
	}
	return nil
}

// holdUsers stops the containers with files on a missing disk, and notes them together with
// those that Docker could not start without it.
func (s *service) holdUsers(ctx context.Context, name string) error {
	users, err := s.folderUsers(ctx)
	if err != nil {
		return err
	}
	waiting, err := store.OptionalFact[[]string](ctx, s.Store, factWaiting, name)
	if err != nil {
		return err
	}
	known := len(waiting)
	running := map[string][]string{} // by app
	for _, user := range users {
		container := user.container
		if container.ID == "" || !host.Within(user.folder, system.DiskFolder(name)) || slices.Contains(waiting, container.Name) && !runs(container) {
			continue
		}
		if runs(container) {
			if !slices.Contains(running[user.app], container.Name) {
				running[user.app] = append(running[user.app], container.Name)
			}
		} else if detail, err := s.Docker.Inspect(ctx, container.ID); err != nil || detail.Error == "" {
			continue // Somebody has stopped it, or it has done its job.
		}
		if !slices.Contains(waiting, container.Name) {
			waiting = append(waiting, container.Name)
		}
	}
	if len(waiting) > known { // Before they stop, so that no interruption can lose them.
		if err := s.Store.SaveFact(ctx, factWaiting, name, waiting); err != nil {
			return err
		}
	}
	return s.controlUsers(ctx, running, false)
}

// releaseUsers starts what stands still because of a disk that is there again.
func (s *service) releaseUsers(ctx context.Context, name string) error {
	waiting, err := store.OptionalFact[[]string](ctx, s.Store, factWaiting, name)
	if err != nil || len(waiting) == 0 {
		return err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return err
	}
	stopped, done := map[string][]string{}, true // by app
	for _, container := range containers {
		if !slices.Contains(waiting, container.Name) {
			continue
		}
		if s.Changes.Locked(containerLocks([]docker.Container{container})...) { // Such as one that still stops.
			done = false
			continue
		}
		// One that does not run although it was started has another problem, of which Docker knows.
		if runs(container) || s.diskWatch.started[container.Name] {
			continue
		}
		done = false
		app := container.Stack
		if _, ok := all[app]; !ok {
			app = ""
		}
		stopped[app] = append(stopped[app], container.Name)
	}
	if done {
		clear(s.diskWatch.started)
		return s.Store.RemoveFact(ctx, factWaiting, name)
	}
	return s.controlUsers(ctx, stopped, true)
}

// controlUsers starts or stops containers of apps, and of nobody. What another run is changing
// right now has its turn later.
func (s *service) controlUsers(ctx context.Context, containers map[string][]string, start bool) error {
	var problems []error
	control := func(target *nodekeepv1.WorkloadTarget, names []string) {
		wanted, pause := &nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: target}}, "stop "+names[0]
		if start {
			wanted, pause = &nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: target}}, "start "+names[0]
		}
		if s.diskWatch.rests(pause) {
			return
		}
		err := s.Changes.Repair(ctx, wanted)
		switch {
		case change.Busy(err):
			delete(s.diskWatch.pauses, pause)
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

// markMissing tells the containers that need a missing disk apart, and which of them wait for
// it.
func (s *service) markMissing(ctx context.Context, containers []docker.Container) error {
	names, err := s.missingDisks(ctx)
	if err != nil || len(names) == 0 {
		return err
	}
	volumes, err := s.Docker.Volumes(ctx)
	if err != nil {
		return err
	}
	devices := map[string]string{} // by volume
	for _, volume := range volumes {
		devices[volume.Name] = volume.Device
	}
	for _, name := range names {
		waiting, err := store.OptionalFact[[]string](ctx, s.Store, factWaiting, name)
		if err != nil {
			return err
		}
		for i, container := range containers {
			folders := slices.Concat(container.Folders, container.ReadFolders)
			for _, volume := range container.Volumes {
				folders = append(folders, devices[volume])
			}
			if slices.ContainsFunc(folders, func(folder string) bool { return folder != "" && host.Within(folder, system.DiskFolder(name)) }) {
				containers[i].MissingDisk = name
				containers[i].Failed = container.Failed || slices.Contains(waiting, container.Name)
			}
		}
	}
	return nil
}

// needsDisks says why containers cannot start, if they need a disk that is missing.
func needsDisks(containers []docker.Container) error {
	for _, container := range containers {
		if container.MissingDisk != "" {
			return fault.Newf("%s needs the disk %s, which is missing. Connect the disk first. Nodekeep then starts what waits for it.", container.Name, container.MissingDisk)
		}
	}
	return nil
}
