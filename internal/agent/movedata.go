package agent

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// systemFolder is where the folders of apps are on the disk with the system.
const systemFolder = "/srv"

// appPart is a volume or a folder of an app that can go to another disk.
type appPart struct {
	app string
	// volume is the name of the volume, and folder what the compose.yaml calls a folder. One of them
	// is empty.
	volume, folder string
	// path is where the files are now. A volume is placed if that is not where Docker keeps it.
	path   string
	placed bool
	labels map[string]string // of the volume
	// disk is the name of the disk in use, or empty for that with the system. whole tells that the
	// folder is the whole disk.
	disk     string
	whole    bool
	database bool
}

func (p appPart) title() string {
	if p.volume != "" {
		return "the volume " + p.volume
	}
	return "the folder " + p.path
}

// is reports whether a part is what an undo names.
func (p appPart) is(moved *nodekeepv1.MovedData) bool {
	return p.app == moved.GetApp() && p.volume == moved.GetVolume() && p.folder == moved.GetFolder()
}

// place is what the placement of the app says about the part.
func (p appPart) place() string {
	if p.volume != "" && !p.placed {
		return ""
	}
	return p.path
}

// dataLook is which data of the apps is where, at one moment.
type dataLook struct {
	holdings
	table system.MountTable
	rows  []diskRow
	// definitions are those of the apps that can be read.
	definitions map[string]apps.Definition
	trouble     map[string]*diskTrouble // by the name of the disk
	// parts can go to another disk, and stays says what cannot, both by the name of the app. lost
	// are the parts on a disk that does not work right now.
	parts, lost map[string][]appPart
	stays       map[string][]staying
}

// staying is what does not go with an app.
type staying struct {
	text string
	disk string // the name of the disk in use on which it is, or empty
}

// lookAtData finds out which data can go to another disk. read asks the disks how they are.
func (s *service) lookAtData(ctx context.Context, read bool) (*dataLook, error) {
	h, err := s.holdings(ctx)
	if err != nil {
		return nil, err
	}
	look := &dataLook{holdings: h, definitions: map[string]apps.Definition{}, trouble: map[string]*diskTrouble{}, parts: map[string][]appPart{}, lost: map[string][]appPart{}, stays: map[string][]staying{}}
	if look.table, err = s.System.MountTable(); err != nil {
		return nil, err
	}
	if look.rows, err = s.disks(ctx, h, read); err != nil {
		return nil, err
	}
	for name, disk := range h.disks {
		look.trouble[name] = s.troubleOf(ctx, name, disk)
	}
	for name, app := range h.apps {
		definition, err := s.Apps.Definition(ctx, name, app)
		if ctx.Err() != nil {
			return nil, err
		}
		if err != nil {
			look.stays[name] = []staying{{text: "Nodekeep cannot read its compose.yaml right now. " + text.Sentence(err.Error())}}
			continue
		}
		look.definitions[name] = definition
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	for name := range look.definitions {
		s.lookAtVolumes(look, name, containers)
		s.lookAtFolders(look, name)
	}
	return look, nil
}

// diskOf returns the disk of a folder. known is false if that is neither one in use nor that with
// the system.
func (l *dataLook) diskOf(folder string) (name string, known bool) {
	for name := range l.disks {
		if host.Within(folder, system.DiskFolder(name)) {
			return name, true
		}
	}
	row := slices.IndexFunc(l.rows, func(row diskRow) bool { return row.system })
	return "", row >= 0 && slices.ContainsFunc(l.rows[row].GetMounts(), func(mount *nodekeepv1.DiskMount) bool { return l.table.Same(folder, mount.GetPath()) })
}

// add notes a part that can move if its disk works.
func (l *dataLook) add(part appPart) {
	name, known := l.diskOf(part.path)
	part.disk = name
	switch trouble := l.trouble[name]; {
	case !known:
		l.stay(part.app, part.title(), part.path, "is on a disk that is not in use here")
	case trouble != nil:
		l.lost[part.app] = append(l.lost[part.app], part)
		l.stay(part.app, part.title(), part.path, "is on the disk "+name+", which "+trouble.state)
	default:
		part.whole = l.table.At(part.path) == part.path
		l.parts[part.app] = append(l.parts[part.app], part)
	}
}

func (l *dataLook) stay(app, what, path, why string) {
	disk, _ := l.diskOf(path)
	l.stays[app] = append(l.stays[app], staying{text.Capitalize(what) + " " + why + ".", disk})
}

// whatStays says what does not go with an app.
func (l *dataLook) whatStays(app string) []string {
	var sentences []string
	for _, stays := range l.stays[app] {
		sentences = append(sentences, stays.text)
	}
	return sentences
}

// databaseIn reports whether a container with a database uses a part.
func (l *dataLook) databaseIn(app string, uses func(docker.Container) bool) bool {
	return slices.ContainsFunc(l.users, func(user folderUser) bool {
		return user.container.Stack == app && uses(user.container) && apps.IsDatabase(user.container.Image)
	})
}

// foreign returns the first container that is no service of an app, or nothing.
func foreign(app string, definition apps.Definition, containers []docker.Container) string {
	for _, container := range containers {
		if container.Stack != app || definition.Service(container.Service) == nil {
			return container.Name
		}
	}
	return ""
}

func (s *service) lookAtVolumes(look *dataLook, app string, containers []docker.Container) {
	definition := look.definitions[app]
	for _, volume := range definition.Volumes {
		i := slices.IndexFunc(look.volumes, func(v docker.Volume) bool { return v.Name == volume.Name })
		if i < 0 {
			continue // It has no files yet.
		}
		found, what := look.volumes[i], "the volume "+volume.Name
		users := usersOf(volume.Name, containers)
		part := appPart{
			app: app, volume: volume.Name, path: cmp.Or(volume.Folder, found.Folder), placed: volume.Folder != "",
			labels:   map[string]string{"com.docker.compose.project": app, "com.docker.compose.volume": volume.Key},
			database: look.databaseIn(app, func(c docker.Container) bool { return slices.Contains(c.Volumes, volume.Name) }),
		}
		other := foreign(app, definition, users)
		for name, definition := range look.definitions {
			if name != app && slices.ContainsFunc(definition.Volumes, func(v apps.Volume) bool { return v.Name == volume.Name }) {
				other = look.apps[name].Title
			}
		}
		switch {
		case volume.External:
			look.stay(app, what, part.path, "is older than the app, and not its own")
		case volume.Placed:
			look.stay(app, what, part.path, "is where compose.yaml says")
		case found.Folder == "":
			look.stay(app, what, part.path, "has its files somewhere else already")
		case other != "":
			look.stay(app, what, part.path, "stays, because "+other+" uses it too")
		case !part.placed && look.table.At(part.path) != look.table.At(dockerFolder(part.path)):
			look.stay(app, what, part.path, "stays, because Docker has a disk of its own for volumes")
		default:
			look.add(part)
		}
	}
}

// dockerFolder returns the folder of Docker for a volume that Docker keeps.
func dockerFolder(kept string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(kept))) // Such as /var/lib/docker/volumes/photos_data/_data.
}

func (s *service) lookAtFolders(look *dataLook, app string) {
	definition := look.definitions[app]
	var gone, left []string // folders that move, and that stay
	for _, folder := range definition.Folders {
		if folder.ReadOnly && folder.System {
			continue // Such as the time zone.
		}
		within := func(outer string) bool { return host.Within(folder.Path, outer) }
		if slices.ContainsFunc(gone, within) {
			continue // It goes with the folder around it.
		}
		what := "the folder " + folder.Path
		stay := func(why string) {
			left = append(left, folder.Path)
			look.stay(app, what, folder.Path, why)
		}
		part := appPart{app: app, folder: definition.Placement.Named(folder.Path), path: folder.Path}
		part.database = look.databaseIn(app, func(c docker.Container) bool { return slices.Contains(c.Folders, folder.Path) })
		if name, _ := look.diskOf(folder.Path); look.trouble[name] != nil {
			look.add(part)
			left = append(left, folder.Path)
			continue
		}
		info, err := os.Stat(s.System.Path(folder.Path))
		switch {
		case folder.System:
			stay("belongs to the system")
		case folder.Path == systemFolder || !host.Within(folder.Path, systemFolder):
			stay("stays, because it is not below " + systemFolder)
		case slices.ContainsFunc(left, within):
			stay("is in another folder that stays")
		case !slices.Contains(definition.Paths, folder.Path):
			stay("stays, because a link leads to it")
		case os.IsNotExist(err):
			left = append(left, folder.Path) // It has no files yet.
		case err != nil || !info.IsDir():
			stay("is a single file")
		case look.table.Inside(folder.Path) != "":
			stay("stays, because another disk is in it")
		case look.sharedWith(app, folder.Path) != "":
			stay("stays, because " + look.sharedWith(app, folder.Path) + " uses it too")
		case look.hasBackups(folder.Path):
			stay("stays, because the backups are there")
		default:
			gone = append(gone, folder.Path)
			look.add(part)
		}
	}
}

// overlap reports whether one folder is in the other. The volumes of others on a disk are not a part
// of a folder that is the whole disk.
func overlap(one, other string) bool {
	return host.Within(one, other) || host.Within(other, one) && !host.Within(other, filepath.Join(one, system.VolumesFolder))
}

// sharedWith returns who else has something in a folder of an app, or nothing.
func (l *dataLook) sharedWith(app, folder string) string {
	for _, user := range l.users {
		if (user.app != app || l.definitions[app].Service(user.container.Service) == nil) && overlap(folder, user.folder) {
			return user.title
		}
	}
	for name, definition := range l.definitions { // It can have no container right now.
		if name != app && slices.ContainsFunc(definition.Paths, func(path string) bool { return overlap(folder, path) }) {
			return l.apps[name].Title
		}
	}
	return ""
}

func (l *dataLook) hasBackups(folder string) bool {
	return slices.ContainsFunc(l.places.all(), func(target *backup.Target) bool {
		place, _ := backupFolder(*target, l.disks)
		return place != "" && overlap(folder, place)
	})
}

// diskTitle is what a text calls a disk.
func diskTitle(name string) string {
	if name == "" {
		return "the disk of the system"
	}
	return "the disk " + name
}

func displayTitle(name string) string {
	if name == "" {
		return "System"
	}
	return titleOf(name)
}

// refusal says why no data can go to a disk, or nothing.
func (l *dataLook) refusal(name string) string {
	if name == "" {
		return ""
	}
	disk, ok := l.disks[name]
	switch trouble := l.trouble[name]; {
	case !ok:
		return "There is no disk named " + name + "."
	case trouble != nil:
		return trouble.reason
	case disk.FileSystem == "exfat":
		return "Its file system exFAT knows neither owners nor rights, and most apps need both."
	}
	return ""
}

// destination returns where a part goes on another disk.
func (s *service) destination(look *dataLook, part appPart, disk string, taken []string) string {
	free := func(path string) bool {
		if _, err := os.Lstat(s.System.Path(path)); err == nil {
			return false
		}
		return !slices.ContainsFunc(taken, func(other string) bool { return host.Within(path, other) || host.Within(other, path) }) && look.sharedWith(part.app, path) == ""
	}
	top := systemFolder
	if disk != "" {
		top = system.DiskFolder(disk)
	}
	if part.volume != "" {
		return freePath(filepath.Join(top, system.VolumesFolder, part.volume), free)
	}
	// It goes home if there is a place for it.
	if home, known := look.diskOf(part.folder); known && home == disk && free(part.folder) {
		return part.folder
	}
	name := filepath.Base(part.path)
	if !part.whole {
		from := systemFolder
		if part.disk != "" {
			from = system.DiskFolder(part.disk)
		}
		name, _ = filepath.Rel(from, part.path)
	}
	return freePath(filepath.Join(top, name), free)
}

// freePath returns a path, or the first one of "path-2", "path-3" and so on that is free.
func freePath(path string, free func(string) bool) string {
	found := path
	for number := 2; !free(found); number++ {
		found = fmt.Sprintf("%s-%d", path, number)
	}
	return found
}

func (s *service) registerMoves() {
	s.Changes.HandleRepair("move_data", s.planMoveData, func(c *nodekeepv1.Change) change.Scope {
		if c.GetMoveData().GetRepairs() == "" {
			return change.Scope{}
		}
		switched := c.GetMoveData().GetSwitched()
		scope := change.Scope{Holds: true, Unsafe: switched, Firm: switched}
		for _, app := range c.GetMoveData().GetApps() {
			scope.Locks = append(scope.Locks, workloadLock(app))
		}
		return scope
	})
}

func (s *service) planMoveData(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	wanted := c.GetMoveData()
	if wanted.GetRepairs() != "" {
		return s.planRepairMove(ctx, user, c)
	}
	look, err := s.lookAtData(ctx, false)
	if err != nil {
		return nil, err
	}
	if len(wanted.GetBack()) > 0 {
		return s.planMoveBack(ctx, user, look, wanted.GetBack())
	}
	if len(wanted.GetApps()) == 0 {
		return nil, fault.New("Choose at least one app.")
	}
	if reason := look.refusal(wanted.GetDisk()); reason != "" {
		return nil, fault.Newf("Nothing can go to %s. %s", diskTitle(wanted.GetDisk()), reason)
	}
	m := s.newMover(user)
	var warnings, taken []string
	there := false
	for _, name := range unique(wanted.GetApps()) {
		if _, _, err := s.loadApp(ctx, name); err != nil {
			return nil, err
		}
		for _, part := range look.parts[name] {
			if part.disk == wanted.GetDisk() {
				there = true
				continue
			}
			to, place := look.keptAt(part.volume), ""
			if part.volume == "" || wanted.GetDisk() != "" {
				to = s.destination(look, part, wanted.GetDisk(), taken)
				place = to
			}
			taken = append(taken, to)
			if _, err := m.add(look, part, to, place); err != nil {
				return nil, err
			}
			if part.folder != "" {
				warnings = append(warnings, "Programs of the node, such as a file share, find "+part.path+" at "+to+" then.")
			}
		}
		warnings = append(warnings, look.whatStays(name)...)
	}
	if len(m.move.Items) == 0 {
		if !there && len(warnings) == 0 {
			return nil, change.Nothing("There is no data to move.")
		}
		if there {
			return nil, change.Nothing(strings.Join(append([]string{"The data is on " + diskTitle(wanted.GetDisk()) + " already."}, warnings...), " "))
		}
		return nil, fault.New("Nothing of it can move. " + strings.Join(warnings, " "))
	}
	return s.planMove(ctx, look, m, warnings, true)
}

// keptAt returns where Docker keeps the files of a volume if nobody has brought them somewhere else.
func (l *dataLook) keptAt(volume string) string {
	i := slices.IndexFunc(l.volumes, func(v docker.Volume) bool { return v.Name == volume })
	if i < 0 {
		return ""
	}
	return l.volumes[i].Kept
}

// planMoveBack plans to bring data back to where it was. What was written since goes with it.
func (s *service) planMoveBack(ctx context.Context, user store.User, look *dataLook, back []*nodekeepv1.MovedData) (*change.Plan, error) {
	kept, err := s.oldData(ctx)
	if err != nil {
		return nil, err
	}
	m := s.newMover(user)
	lost := ""
	for _, moved := range back {
		if _, _, err := s.loadApp(ctx, moved.GetApp()); err != nil {
			return nil, err
		}
		here := look.parts[moved.GetApp()]
		parts := slices.Concat(here, look.lost[moved.GetApp()])
		i := slices.IndexFunc(parts, func(part appPart) bool { return part.is(moved) })
		if i < 0 {
			return nil, fault.Newf("Nodekeep cannot bring %s of %s back. %s", cmp.Or(moved.GetVolume(), moved.GetFolder()), look.apps[moved.GetApp()].Title, cmp.Or(strings.Join(look.whatStays(moved.GetApp()), " "), "The app does not use it any more."))
		}
		part, away, place := parts[i], i >= len(here), moved.GetPlace()
		if part.place() == place {
			continue // It is there already.
		}
		if inside := place != systemFolder && host.Within(place, systemFolder) && filepath.Clean(place) == place; !inside && (part.volume == "" || place != "") {
			return nil, fault.Newf("%s is no place for the data of an app.", cmp.Or(place, "This"))
		}
		to := cmp.Or(place, look.keptAt(part.volume))
		if other := look.sharedWith(part.app, to); other != "" {
			return nil, fault.Newf("%s uses %s now, so nothing can go back to it.", text.Capitalize(other), to)
		}
		item, err := m.add(look, part, to, place)
		if err != nil {
			return nil, err
		}
		switch key, old := kept.of(*item); {
		case away && (key == "" || old.Mixed):
			return nil, fault.Newf("The disk %s does not work, and there is no complete old copy of the data. Connect the disk.", part.disk)
		case away:
			lost = part.disk
			item.Staged, item.Exact, item.Size, m.since = old.Path, true, old.Size, old.At
			m.move.Drops = append(m.move.Drops, key)
		case key != "":
			item.Base, item.Trusted = key, old.At
		}
	}
	if len(m.move.Items) == 0 {
		return nil, change.Nothing("The data is where it was already.")
	}
	if lost == "" {
		return s.planMove(ctx, look, m, nil, false)
	}
	if slices.ContainsFunc(m.move.Items, func(item movingItem) bool { return !item.Exact }) {
		return nil, fault.Newf("Only a part of the data is on the disk %s, which does not work. Connect the disk.", lost)
	}
	return s.planSwitchToOld(ctx, look, m, lost)
}

// appsOf returns the names and the titles of the apps of a move.
func (l *dataLook) appsOf(items []movingItem) (names, titles []string) {
	for _, item := range items {
		if !slices.Contains(names, item.App) {
			names, titles = append(names, item.App), append(titles, l.apps[item.App].Title)
		}
	}
	return names, titles
}

// basePlan has what a move and a switch to the old copies have in common.
func (s *service) basePlan(ctx context.Context, look *dataLook, m *mover) (*change.Plan, error) {
	names, titles := look.appsOf(m.move.Items)
	versions := map[string]int{}
	for i, name := range names {
		_, version, err := s.loadApp(ctx, name)
		if err != nil {
			return nil, err
		}
		versions[name] = version
		m.move.Apps = append(m.move.Apps, movingApp{Name: name, Title: titles[i]})
	}
	plan := &change.Plan{Subject: names[0], Topics: dataTopics, Locks: m.locks()}
	for _, item := range m.move.Items {
		plan.Lines = append(plan.Lines, text.Capitalize(item.title())+": from "+item.From+" to "+item.To)
	}
	slices.Sort(plan.Lines)
	places := map[string]apps.Placement{}
	for _, name := range names {
		places[name] = look.definitions[name].Placement
	}
	m.expect = func(ctx context.Context) error {
		for _, name := range names {
			if err := s.sameApp(ctx, name, versions[name]); err != nil {
				return err
			}
			if now, err := s.Apps.Placement(ctx, name); err != nil {
				return err
			} else if !now.Equal(places[name]) {
				return fault.New("The data has moved in the meantime. Make the change again.")
			}
		}
		return nil
	}
	return plan, nil
}

// planMove plans to copy the data, and to switch to the copy. save tells that a backup comes before.
func (s *service) planMove(ctx context.Context, look *dataLook, m *mover, warnings []string, save bool) (*change.Plan, error) {
	plan, err := s.basePlan(ctx, look, m)
	if err != nil {
		return nil, err
	}
	titles := m.move.titles()
	items := m.move.Items
	target := items[0].ToDisk
	plan.Title = "Move the data of " + text.List(titles) + " to " + displayTitle(target)
	for _, app := range m.move.Apps {
		var from, to []string
		for _, item := range items {
			if item.App == app.Name {
				from, to = append(from, displayTitle(item.FromDisk)), append(to, displayTitle(item.ToDisk))
			}
		}
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Data of " + app.Title, Before: text.List(unique(from)), After: text.List(unique(to))})
	}
	plan.Downtime = text.List(titles) + " " + verb(titles, "does", "do") + " not answer while Nodekeep copies the last changes and compares every file."
	plan.Summary = "The data of " + text.List(titles) + " is on " + diskTitle(target) + ". The old copy stays for 7 days."
	plan.Warnings = append(plan.Warnings, look.warnAbout(items)...)
	if slices.ContainsFunc(items, func(item movingItem) bool { return item.Base != "" }) {
		plan.Lines = append(plan.Lines, "What was written since the move goes back too.")
	}
	plan.Lines = append(plan.Lines, "No other backup begins until this has ended.")
	plan.Steps = append(plan.Steps, change.Step{Title: "Check the space", Do: m.checkSpace})
	if save {
		for _, app := range m.move.Apps {
			if err := s.backupFirst(ctx, app.Name, app.Title, plan); err != nil {
				return nil, err
			}
		}
	}
	plan.Warnings = append(plan.Warnings, warnings...)
	plan.Steps = append(plan.Steps, m.steps(displayTitle(target))...)
	plan.Undo = m.move.back()
	plan.Expect(m.expect)
	return plan, nil
}

// planSwitchToOld plans to go on with the old copies, because the disk with the data is gone.
func (s *service) planSwitchToOld(ctx context.Context, look *dataLook, m *mover, disk string) (*change.Plan, error) {
	plan, err := s.basePlan(ctx, look, m)
	if err != nil {
		return nil, err
	}
	titles := m.move.titles()
	plan.Title, plan.Final = "Go on with the old data of "+text.List(titles), true
	plan.Warnings = []string{"The disk " + disk + " is missing. What " + text.List(titles) + " " + verb(titles, "has", "have") + " stored since " + text.When(m.since) + " is only there, and Nodekeep does not bring it back."}
	plan.Summary = text.List(titles) + " " + verb(titles, "works", "work") + " with the data from " + text.When(m.since) + "."
	plan.Steps = m.stepsToOld()
	plan.Expect(m.expect)
	return plan, nil
}

func verb[T any](items []T, one, several string) string {
	if len(items) == 1 {
		return one
	}
	return several
}

// warnAbout returns what the user should know about the disks to which data goes.
func (l *dataLook) warnAbout(items []movingItem) []string {
	var warnings []string
	for _, item := range items {
		if item.ToDisk == "" {
			continue
		}
		if place := l.places; slices.ContainsFunc(place.all(), func(target *backup.Target) bool {
			_, disk := backupFolder(*target, l.disks)
			return disk == item.ToDisk
		}) {
			warnings = append(warnings, "Backups are on the disk "+item.ToDisk+" too. If it breaks, both are gone.")
		}
		for _, user := range l.users {
			if user.app != item.App && !user.reads && host.Within(item.To, user.folder) {
				warnings = append(warnings, text.Capitalize(user.title)+" has all of "+user.folder+", so it can change this data too.")
			}
		}
	}
	return unique(warnings)
}

// speedOf returns about how much a disk reads or writes in a second.
func speedOf(title string) uint64 {
	switch {
	case strings.Contains(title, "NVMe"):
		return 500 << 20
	case strings.Contains(title, "SSD"):
		return 300 << 20
	case strings.Contains(title, "SD card"):
		return 40 << 20
	}
	return 100 << 20
}

func (s *service) GetMoveOptions(ctx context.Context, req *connect.Request[nodekeepv1.GetMoveOptionsRequest]) (*connect.Response[nodekeepv1.GetMoveOptionsResponse], error) {
	look, err := s.lookAtData(ctx, true)
	if err != nil {
		return nil, err
	}
	var volumes map[string]uint64
	if req.Msg.GetSizes() {
		if volumes, err = s.sizesOfVolumes(ctx); err != nil {
			return nil, err
		}
	}
	response := &nodekeepv1.GetMoveOptionsResponse{Backups: len(look.places.all()) > 0}
	for name, app := range look.apps {
		item := &nodekeepv1.MovableApp{Name: name, Title: app.Title}
		for _, stays := range look.stays[name] {
			item.Stays = append(item.Stays, &nodekeepv1.StayingPart{Text: stays.text, Disk: stays.disk})
		}
		for _, part := range look.parts[name] {
			movable := &nodekeepv1.MovablePart{Disk: part.disk, Database: part.database}
			if req.Msg.GetSizes() {
				size, ok := volumes[part.volume]
				if !ok {
					size, err = s.sizeOf(ctx, part.path)
				}
				if err == nil {
					movable.SizeBytes = &size
				} else if ctx.Err() != nil {
					return nil, err
				}
			}
			item.Parts = append(item.Parts, movable)
		}
		if len(item.GetParts())+len(item.GetStays()) > 0 {
			response.Apps = append(response.Apps, item)
		}
	}
	slices.SortFunc(response.Apps, func(a, b *nodekeepv1.MovableApp) int { return strings.Compare(a.GetTitle(), b.GetTitle()) })
	for _, row := range look.rows {
		if row.GetName() == "" && !row.system {
			continue
		}
		target := &nodekeepv1.MoveTarget{
			Name: row.GetName(), DisplayName: displayTitle(row.GetName()), Title: row.GetTitle(), Health: row.GetHealth(), Blocked: look.refusal(row.GetName()), BytesPerSecond: speedOf(row.GetTitle()),
		}
		if at := look.table.At(cmp.Or(folderOf(row.GetName()), systemFolder)); at != "" && target.GetBlocked() == "" {
			space, err := s.System.Space(at)
			if err != nil {
				return nil, err
			}
			target.UsedBytes, target.TotalBytes = space.Used, space.Total
			target.FreeBytes = space.Total - space.Used - min(space.Total-space.Used, reserveOf(space.Total))
		}
		response.Targets = append(response.Targets, target)
	}
	return connect.NewResponse(response), nil
}

// folderOf returns where a disk in use is, and nothing for that with the system.
func folderOf(disk string) string {
	if disk == "" {
		return ""
	}
	return system.DiskFolder(disk)
}
