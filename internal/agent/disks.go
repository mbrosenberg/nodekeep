package agent

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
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
	// factWaiting is a waiting, by the name of the disk.
	factWaiting = "waiting"
	// diskPause is how long Nodekeep waits before it tries again to mount a disk, or to start what
	// needs it. A container that does not stop keeps the disk away from all others, so that has a
	// shorter pause.
	diskPause = 10 * time.Minute
	stopPause = time.Minute
	// lookPause is how often it looks who needs a disk that stays away.
	lookPause = time.Minute
)

// diskLock keeps two runs from changing the same disk at once.
func diskLock(name string) string { return "disk/" + name }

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

// waiting are the containers that stand still because a disk does not work.
type waiting struct {
	Containers []string `json:"containers"`
	// NotWith is the UUID of a disk with which they must not start, because it has taken the place
	// of the one with their files.
	NotWith string `json:"not_with,omitempty"`
}

// diskWatch is what the agent remembers between two looks at the disks.
type diskWatch struct {
	// states are those of the last look. looked is when the agent has looked the last time who
	// needs a disk, and free tells that nobody has used it then. All of them are by the name of
	// the disk.
	states map[string]system.DiskState
	looked map[string]time.Time
	free   map[string]bool
	// pauses are until when it leaves something alone. started are the containers that it has
	// started since their disk is back.
	pauses  map[string]time.Time
	started map[string]bool

	mu sync.Mutex
	// broken are the disks that the node could not mount. The pages read it too.
	broken map[string]bool
}

// rests reports whether something has been tried a short while ago. If not, it counts as tried
// now.
func (w *diskWatch) rests(what string, pause time.Duration) bool {
	if time.Now().Before(w.pauses[what]) {
		return true
	}
	w.pauses[what] = time.Now().Add(pause)
	return false
}

func (w *diskWatch) setBroken(name string, broken bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.broken == nil {
		w.broken = map[string]bool{}
	}
	w.broken[name] = broken
}

func (w *diskWatch) isBroken(name string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.broken[name]
}

func (s *service) registerDisks() {
	s.Apps.Backups, s.Apps.Volumes = s.backupFolders, s.volumesFolders
	s.Changes.Handle("use_disk", s.planUseDisk)
	s.Changes.Handle("remove_disk", s.planRemoveDisk)
}

func (s *service) usedDisks(ctx context.Context) (map[string]usedDisk, error) {
	return store.LoadAll[usedDisk](ctx, s.Store, kindDisk)
}

// diskTrouble is why a disk in use does not work.
type diskTrouble struct {
	// state ends a sentence about the disk, such as "is missing".
	state, reason, advice string
	// broken tells that the node could not mount it.
	broken bool
}

// troubleOf returns nil if a disk works.
func (s *service) troubleOf(ctx context.Context, name string, disk usedDisk) *diskTrouble {
	switch s.System.DiskState(ctx, disk.placed(name)) {
	case system.DiskMissing:
		return &diskTrouble{state: "is missing", reason: "It is not connected.", advice: "Connect it again."}
	case system.DiskChecking:
		const reason = "The node checks its file system, which can take hours."
		return &diskTrouble{state: "is not ready yet", reason: reason, advice: reason}
	case system.DiskConnected:
		if s.diskWatch.isBroken(name) {
			const reason = "The node cannot mount it. Its file system may be damaged."
			return &diskTrouble{state: "does not work", reason: reason, advice: reason + " Fix it on the page Storage.", broken: true}
		}
		const reason = "The node mounts it as soon as nothing uses its folder any more."
		return &diskTrouble{state: "is not ready yet", reason: reason, advice: reason}
	case system.DiskMounted:
	}
	return nil
}

// holdings is who has files where on the node, at one moment.
type holdings struct {
	apps    map[string]apps.App
	volumes []docker.Volume
	users   []folderUser
	disks   map[string]usedDisk
	places  backupPlaces // without what opens them
	// placements say where Nodekeep has brought the data of apps.
	placements map[string]apps.Placement
}

func (s *service) holdings(ctx context.Context) (h holdings, err error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return h, err
	}
	if h.volumes, err = s.Docker.Volumes(ctx); err != nil {
		return h, err
	}
	if h.apps, err = s.Apps.All(ctx); err != nil {
		return h, err
	}
	if h.disks, err = s.usedDisks(ctx); err != nil {
		return h, err
	}
	if h.placements, err = s.Apps.Placements(ctx); err != nil {
		return h, err
	}
	h.users = folderUsers(containers, h.volumes, h.apps)
	h.places, err = s.backupTargets(ctx)
	return h, err
}

// reserved returns the disks that nobody may use or erase, as the settings say, each with the
// reason.
func (h holdings) reserved() map[string]string {
	reserved := map[string]string{}
	for _, volume := range h.volumes {
		if volume.Device != "" {
			reserved[volume.Device] = "The volume " + volume.Name + " of Docker is on it."
		}
	}
	for _, target := range h.places.all() {
		if target.Folder != nil && target.Folder.Disk != "" {
			reserved[target.Folder.Disk] = "The backups go to it."
		}
	}
	for name, disk := range h.disks {
		reserved[disk.UUID] = "It is the disk " + name + " already."
	}
	return reserved
}

// reservedDisks returns them as they are now.
func (s *service) reservedDisks(ctx context.Context) (map[string]string, error) {
	h, err := s.holdings(ctx)
	return h.reserved(), err
}

// backupFolder returns where on the node a place of the backups is, and the name of the disk in
// use that it is on. Both can be empty.
func backupFolder(target backup.Target, used map[string]usedDisk) (folder, disk string) {
	if target.Folder == nil {
		return "", ""
	}
	for name, one := range used {
		if one.UUID == target.Folder.Disk {
			return path.Join(system.DiskFolder(name), target.Folder.Path), name
		}
		if target.Folder.Disk == "" && host.Within(target.Folder.Path, system.DiskFolder(name)) {
			return target.Folder.Path, name
		}
	}
	if target.Folder.Disk != "" { // The node mounts it only for a backup.
		return "", ""
	}
	return target.Folder.Path, ""
}

// backupFolders returns the folders of the node with the backups. Those on a disk in use are
// closed for the apps.
func (s *service) backupFolders(ctx context.Context) ([]apps.BackupFolder, error) {
	places, err := s.backupTargets(ctx)
	if err != nil {
		return nil, err
	}
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, err
	}
	var folders []apps.BackupFolder
	for _, target := range places.all() {
		if folder, disk := backupFolder(*target, used); folder != "" {
			folders = append(folders, apps.BackupFolder{Path: folder, Closed: disk != ""})
		}
	}
	return folders, nil
}

// volumesFolders returns the folders for moved volumes on all disks for apps, also of volumes that
// are on their way, or removed.
func (s *service) volumesFolders(ctx context.Context) ([]apps.VolumesFolder, error) {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, err
	}
	placements, err := s.Apps.Placements(ctx)
	if err != nil {
		return nil, err
	}
	moves, err := store.Facts[dataMove](ctx, s.Store, factMove)
	if err != nil {
		return nil, err
	}
	things, err := s.kept(ctx)
	if err != nil {
		return nil, err
	}
	kept := func(disk string) apps.VolumesFolder {
		folder := apps.VolumesFolder{Path: path.Join(folderOf(disk), host.VolumesFolder)}
		for name, placement := range placements {
			for _, place := range placement.Volumes {
				if host.Within(place, folder.Path) {
					folder.Apps = append(folder.Apps, name)
				}
			}
		}
		for _, move := range moves {
			for _, item := range move.Items {
				if item.Volume != "" && (host.Within(item.From, folder.Path) || host.Within(item.Staged, folder.Path)) {
					folder.Apps = append(folder.Apps, item.App)
				}
			}
		}
		for _, thing := range things {
			for _, app := range thing.ownersIn(folder.Path) {
				if app == "" {
					folder.Removed = true
				} else {
					folder.Apps = append(folder.Apps, app)
				}
			}
		}
		slices.Sort(folder.Apps)
		folder.Apps = slices.Compact(folder.Apps)
		return folder
	}
	folders := []apps.VolumesFolder{kept("")}
	for _, name := range slices.Sorted(maps.Keys(used)) {
		folders = append(folders, kept(name))
	}
	return folders, nil
}

// withApps reports whether a place of the backups is on the same disk as the data of an app.
func (s *service) withApps(ctx context.Context, target backup.Target) (bool, error) {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return false, err
	}
	_, disk := backupFolder(target, used)
	if disk == "" { // This works without Docker, which can be what somebody wants to repair.
		return target.WithApps(), nil
	}
	h, err := s.holdings(ctx)
	return h.hasAppsOn(disk), err
}

func (h holdings) hasAppsOn(disk string) bool {
	return slices.ContainsFunc(h.users, func(user folderUser) bool { return user.app != "" && user.isOn(disk) })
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

// isOn reports whether the folder is on a disk that Nodekeep has put into use.
func (u folderUser) isOn(disk string) bool { return host.Within(u.folder, system.DiskFolder(disk)) }

// folderUsers returns who uses which folders of the node, through a folder or a volume.
func folderUsers(containers []docker.Container, volumes []docker.Volume, all map[string]apps.App) []folderUser {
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
		folder := cmp.Or(volume.Device, volume.Folder)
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
	return users
}

func stacksOf(containers []docker.Container) []string {
	var stacks []string
	for _, container := range containers {
		stacks = append(stacks, container.Stack)
	}
	return stacks
}

// checkBackupFolder refuses a place for backups that an app can change: whoever takes over the app
// could delete them, or lead them somewhere else. That is so only on a disk in use, where the user
// can choose another folder right away. Elsewhere, it returns a warning.
func (s *service) checkBackupFolder(ctx context.Context, target backup.Target) (warning string, err error) {
	if target.Folder == nil {
		return "", nil
	}
	h, err := s.holdings(ctx)
	if err != nil {
		return "", err
	}
	folder, disk := backupFolder(target, h.disks)
	if folder == "" {
		return "", nil
	}
	for _, user := range h.users {
		// Whoever has all of the node can change everything, wherever it is.
		if user.reads || user.folder == "/" || !host.Within(user.folder, folder) && !host.Within(folder, user.folder) {
			continue
		}
		if disk != "" {
			return "", fault.Newf("%s can change files in %s. Choose a folder for the backups that no app uses.", text.Capitalize(user.title), user.folder)
		}
		warning = text.Capitalize(user.title) + " can change files in " + user.folder + ", so also the backups."
	}
	return warning, nil
}

// checkDisksOf refuses what an app is to become if it needs a disk that does not work. It warns if
// the app starts to put its files on the disk that has the only backups.
func (s *service) checkDisksOf(ctx context.Context, definition apps.Definition) (warnings []string, err error) {
	h, err := s.holdings(ctx)
	if err != nil {
		return nil, err
	}
	needs := func(disk string) bool {
		return slices.ContainsFunc(definition.Paths, func(path string) bool { return host.Within(path, system.DiskFolder(disk)) })
	}
	for _, disk := range slices.Sorted(maps.Keys(h.disks)) {
		if !needs(disk) {
			continue
		}
		if trouble := s.troubleOf(ctx, disk, h.disks[disk]); trouble != nil {
			return nil, fault.Newf("The app needs the disk %s, which %s. %s", disk, trouble.state, trouble.advice)
		}
	}
	places, known, on := h.places.all(), true, ""
	for _, target := range places {
		_, disk := backupFolder(*target, h.disks)
		if disk == "" || !needs(disk) {
			return nil, nil
		}
		known, on = known && h.hasAppsOn(disk), disk
	}
	if len(places) == 0 || known { // The page about the backups says it as long as it is so.
		return nil, nil
	}
	return []string{"The backups are only on the disk " + on + ", where the files of the app go too. If the disk breaks, both are gone."}, nil
}

// titlesOn returns the titles of what has files on a disk.
func (h holdings) titlesOn(disk string) []string {
	var titles []string
	for _, user := range h.users {
		if user.isOn(disk) {
			titles = append(titles, user.title)
		}
	}
	slices.Sort(titles)
	return slices.Compact(titles)
}

// usersOfDisk returns the titles of all that needs a disk, also of apps that have no container
// right now, and get one with their next start.
func (s *service) usersOfDisk(ctx context.Context, h holdings, disk string) []string {
	titles := h.titlesOn(disk)
	for _, name := range slices.Sorted(maps.Keys(h.apps)) {
		if app := h.apps[name]; !slices.Contains(titles, app.Title) && s.needsFolder(ctx, name, app, system.DiskFolder(disk)) {
			titles = append(titles, app.Title)
		}
	}
	return titles
}

// needsFolder reports whether the Compose file of an app gives it a folder of the node, or
// something in it.
func (s *service) needsFolder(ctx context.Context, name string, app apps.App, folder string) bool {
	definition, err := s.Apps.Definition(ctx, name, app)
	if err != nil { // For example because OpenBao does not answer.
		placement, err := s.Apps.Placement(ctx, name)
		return err != nil || placement.On(folder) || namesFolder(app.Compose, folder)
	}
	return slices.ContainsFunc(definition.Paths, func(path string) bool { return host.Within(path, folder) })
}

// namesFolder reports whether a Compose file that nobody can read names a folder of the node, or
// something in it. The folder of a container comes after a colon.
func namesFolder(compose, folder string) bool {
	named := regexp.MustCompile(`(^|[\s"'=,\[])` + regexp.QuoteMeta(folder) + `($|[\s"',:/\]])`)
	for line := range strings.Lines(compose) {
		if code, _, _ := strings.Cut(line, "#"); named.MatchString(strings.TrimSpace(code)) {
			return true
		}
	}
	return false
}

func diskPlan(title, name string) *change.Plan {
	return &change.Plan{Title: title, Subject: name, Locks: []string{disksLock, diskLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE, nodekeepv1.Topic_TOPIC_WORKLOADS}}
}

func (s *service) planUseDisk(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := strings.ToLower(strings.TrimSpace(c.GetUseDisk().GetName()))
	if err := system.CheckDiskName(name); err != nil {
		return nil, err
	}
	h, err := s.holdings(ctx)
	if err != nil {
		return nil, err
	}
	old, inUse := h.disks[name]
	if keep := c.GetUseDisk().GetKeep(); inUse && keep == old.UUID {
		return s.planRepairDisk(ctx, name, old)
	}
	free := func(ctx context.Context) error {
		used, err := s.usedDisks(ctx)
		if err != nil {
			return err
		}
		now, taken := used[name]
		if taken && (now != old || s.System.DiskState(ctx, now.placed(name)) != system.DiskMissing) {
			return fault.Newf("There is a disk with the name %s already. Choose another name.", name)
		}
		if taken { // The new disk takes its place.
			return nil
		}
		return s.System.CheckDiskFolder(name)
	}
	if err := free(ctx); err != nil {
		return nil, err
	}
	reserved := h.reserved()
	plan := diskPlan("", name)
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
		plan.Final = true
		plan.Title = "Erase the " + text.Uncapitalize(disk.Title) + ", and use it as " + name
		plan.Differences = differences([3]string{"Content", contentOf(disk.Parts), "Empty, " + kind}, [3]string{"Folder", "", system.DiskFolder(name)})
		plan.Warnings = []string{"This is the " + describeDisk(disk) + ".", "On it now: " + contentOf(disk.Parts) + ". Everything on it is gone then, and nobody can bring it back."}
		if err := s.addTools(ctx, plan, tools); err != nil {
			return nil, err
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
		plan.Title = "Use the " + text.Uncapitalize(disk.Title) + " as " + name
		plan.Differences = differences([3]string{"Folder", "", system.DiskFolder(name)})
		plan.Lines = []string{"Disk: " + describeDisk(disk), "On it: " + contentOf([]system.Part{part})}
		if part.FileSystem == "exfat" {
			plan.Warnings = []string{"The file system exfat knows no owners. Everything on this disk belongs to root, so an app that runs as another user can only read it."}
		}
		if !inUse {
			plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveDisk{RemoveDisk: &nodekeepv1.RemoveDisk{Name: name}}}
		}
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
	if inUse {
		plan.Warnings = append(plan.Warnings, h.warnOfReplacement(name)...)
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Mount it at " + system.DiskFolder(name), Do: func(ctx context.Context, run *change.Run) error {
		err := s.takeDisk(ctx, user, name, used, old)
		if errors.Is(err, system.ErrChecking) {
			run.Warn(system.ErrChecking.Error() + " After that, the disk is ready by itself.")
			return nil
		}
		return err
	}})
	plan.Expect(func(ctx context.Context) error { return errors.Join(free(ctx), there(ctx)) })
	return plan, nil
}

// addTools adds a step that installs the packages that are not there yet.
func (s *service) addTools(ctx context.Context, plan *change.Plan, tools []string) error {
	missing, err := s.Packages.Missing(ctx, tools)
	if err != nil || len(missing) == 0 {
		return err
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Install " + strings.Join(missing, " and "), Do: func(ctx context.Context, run *change.Run) error {
		return s.Packages.Install(ctx, run.Log, missing...)
	}})
	return nil
}

// warnOfReplacement says what it means that another disk takes the place of a missing one.
func (h holdings) warnOfReplacement(name string) []string {
	old := h.disks[name]
	warnings := []string{"It takes the place of the missing disk " + name + ", the " + strings.TrimSpace(text.Uncapitalize(old.Title)+" "+old.Model) + " with " + text.Size(old.Size) + "."}
	if titles := h.titlesOn(name); len(titles) > 0 {
		warnings = append(warnings, "What needs its files stays stopped: "+text.List(titles)+". Restore the backups next. If the new disk has the files already, start it. If Nodekeep still has an old copy from before a move, the page Storage offers it.")
	}
	for _, target := range h.places.all() {
		if target.Folder != nil && target.Folder.Disk == old.UUID {
			warnings = append(warnings, "Backups went to the missing disk too. Choose another place for them.")
		}
	}
	return warnings
}

// takeDisk puts a disk into use. If there is an old one with the name, it takes its place.
func (s *service) takeDisk(ctx context.Context, user store.User, name string, disk, old usedDisk) error {
	replaces := old != usedDisk{}
	if replaces {
		// Whatever has its files on the old disk must not start with this one, also if the agent ends
		// right now.
		if err := s.keepStopped(ctx, name, disk.UUID); err != nil {
			return err
		}
	}
	// With this, a disk is in use, also if the agent ends right now. HoldDisks does the rest then.
	err := store.Save(ctx, s.Store, user.Actor(), kindDisk, name, disk)
	if err == nil && replaces {
		err = s.System.Unmount(ctx, old.placed(name))
	}
	if err == nil {
		err = s.System.Mount(ctx, disk.placed(name))
	}
	if err == nil || errors.Is(err, system.ErrChecking) {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	if !replaces {
		return errors.Join(err, s.forgetDisk(ctx, user, name, disk))
	}
	return errors.Join(err, s.System.Unmount(ctx, disk.placed(name)), store.Save(ctx, s.Store, user.Actor(), kindDisk, name, old), s.keepStopped(ctx, name, ""), s.System.Guard(ctx, old.placed(name)))
}

// keepStopped notes that nothing starts by itself with a disk that takes the place of another one.
func (s *service) keepStopped(ctx context.Context, name, uuid string) error {
	fact, err := store.OptionalFact[waiting](ctx, s.Store, factWaiting, name)
	if err != nil {
		return err
	}
	fact.NotWith = uuid
	return s.Store.SaveFact(ctx, factWaiting, name, fact)
}

// planRepairDisk plans to repair a disk in use that the node cannot mount.
func (s *service) planRepairDisk(ctx context.Context, name string, disk usedDisk) (*change.Plan, error) {
	broken := func(ctx context.Context) error {
		switch s.System.DiskState(ctx, disk.placed(name)) {
		case system.DiskMissing:
			return fault.Newf("The disk %s is not connected.", name)
		case system.DiskChecking:
			return system.ErrChecking
		case system.DiskMounted:
			return change.Nothing("The disk " + name + " works.")
		case system.DiskConnected:
		}
		if !s.diskWatch.isBroken(name) {
			return fault.Newf("The disk %s is not ready yet. The node mounts it as soon as nothing uses its folder any more.", name)
		}
		return nil
	}
	if err := broken(ctx); err != nil {
		return nil, err
	}
	plan := diskPlan("Fix the disk "+name, name)
	plan.Locks = []string{diskLock(name)} // The other disks need not wait for hours.
	plan.Summary = "The disk " + name + " works again."
	plan.Warnings = []string{"What is damaged can get lost, or end up in the folder lost+found. If this disk has the only copy of something, copy the whole disk first.", "This can take hours on a large disk."}
	if err := s.addTools(ctx, plan, system.RepairTools(disk.FileSystem)); err != nil {
		return nil, err
	}
	plan.Steps = append(plan.Steps,
		change.Step{Title: "Repair its file system", Check: broken, Do: func(ctx context.Context, _ *change.Run) error { return s.System.Repair(ctx, disk.placed(name)) }},
		change.Step{Title: "Mount it at " + system.DiskFolder(name), Do: func(ctx context.Context, _ *change.Run) error { return s.System.Mount(ctx, disk.placed(name)) }},
	)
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
	about := strings.TrimSpace(text.Uncapitalize(disk.Title)+" "+disk.Model) + ", " + text.Size(disk.Size)
	if disk.Serial != "" {
		return about + ", with the serial number " + disk.Serial
	}
	return about + ", which has no serial number"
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
		h, err := s.holdings(ctx)
		if err != nil {
			return usedDisk{}, err
		}
		disk, ok := h.disks[name]
		if !ok {
			return disk, fault.Missing("There is no disk named %s.", name)
		}
		if titles := s.usersOfDisk(ctx, h, name); len(titles) > 0 {
			first := "Move the data to another disk first"
			if trouble := s.troubleOf(ctx, name, disk); trouble != nil { // Nothing can move from there.
				first = trouble.advice + " Or use another disk in its place"
			}
			return disk, fault.Newf("%s %s this disk. %s, or take its folder out of the compose.yaml.", text.List(titles), verb(titles, "uses", "use"), first)
		}
		for _, target := range h.places.all() {
			if _, on := backupFolder(*target, h.disks); on == name {
				return disk, fault.New("The backups go to this disk. Choose another place for them first.")
			}
		}
		return disk, nil
	}
	disk, err := unused(ctx)
	if err != nil {
		return nil, err
	}
	plan := diskPlan("Remove the disk "+name, name)
	plan.Summary = "The node does not use the disk any more. Its files stay on it."
	plan.Differences = differences([3]string{"Folder", system.DiskFolder(name), ""})
	things, err := s.kept(ctx)
	if err != nil {
		return nil, err
	}
	var titles []string
	for _, thing := range things {
		if slices.ContainsFunc(thing.moves(), func(move keptMove) bool { return move.Disk == name }) {
			titles = append(titles, thing.Title)
		}
	}
	if slices.Sort(titles); len(titles) > 0 {
		plan.Warnings = []string{text.List(titles) + " " + verb(titles, "is", "are") + " removed, and kept on this disk for now. To bring that back, use the disk again within the 7 days."}
	}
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

// adoptDisks mounts the disks of another node, before an app looks for its files there.
func (s *service) adoptDisks(ctx context.Context, run *change.Run) error {
	used, err := s.usedDisks(ctx)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(used)) {
		disk := used[name].placed(name)
		err := s.System.Mount(ctx, disk)
		if err == nil {
			run.Log(disk.Folder())
			continue
		}
		run.Warn("The disk " + name + " is not here yet, and what needs it does not start. " + text.Sentence(err.Error()))
		if err := s.System.Guard(ctx, disk); err != nil && ctx.Err() == nil {
			slog.Error("cannot keep everything out of the folder of a missing disk", "disk", name, "error", err)
		}
		// One that the node still checks, or that is damaged, has the data. Only without the disk, the
		// data can go somewhere else.
		if s.System.DiskState(ctx, disk) != system.DiskMissing {
			continue
		}
		if err := s.bringHome(ctx, run, name); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.forgetGone(ctx) // Old copies on the disk of the other node are not here.
}

// checkPlaces returns an error if the data of an app has moved to a disk that does not work.
func (s *service) checkPlaces(ctx context.Context, name string) error {
	placement, err := s.Apps.Placement(ctx, name)
	if err != nil {
		return err
	}
	used, err := s.usedDisks(ctx)
	if err != nil {
		return err
	}
	for _, disk := range slices.Sorted(maps.Keys(used)) {
		if placement.On(system.DiskFolder(disk)) {
			if err := s.works(ctx, used, disk); err != nil {
				return err
			}
		}
	}
	return nil
}

// bringHome lets apps have their data where their compose.yaml says, because the disk is not here to
// which Nodekeep had moved it. The backup brings the files there.
func (s *service) bringHome(ctx context.Context, run *change.Run, disk string) error {
	placements, err := s.Apps.Placements(ctx)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(placements)) {
		if !placements[name].On(system.DiskFolder(disk)) {
			continue
		}
		run.Warn("The data of " + titleOf(name) + " was on the disk " + disk + ". It goes back to where its compose.yaml says.")
		if err := s.Apps.SavePlacement(ctx, change.Recoverer, name, placements[name].Without(system.DiskFolder(disk))); err != nil {
			return err
		}
	}
	return nil
}
