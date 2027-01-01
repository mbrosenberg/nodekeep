package agent

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// diskRow is a row on the page about the storage: a disk, or a part of it with its own name.
type diskRow struct {
	*nodekeepv1.Disk
	system bool
	// speed is about how many bytes it reads or writes in a second.
	speed uint64
}

// disks returns the disks of the node, with what they are for. read asks them how they are. Without
// it, that stays empty. At the end of the list are those that are missing.
func (s *service) disks(ctx context.Context, h holdings, read bool) ([]diskRow, error) {
	var asked []system.Disk
	var known []knownDisk
	var err error
	if read {
		if asked, known, err = s.readDisks(ctx, true); err != nil {
			return nil, err
		}
	}
	found, err := s.System.Layout(ctx, h.reserved())
	if err != nil {
		return nil, err
	}
	table, err := s.System.MountTable()
	if err != nil {
		return nil, err
	}
	on := map[string]int{} // the disk of each file system: the last one, because what is combined comes after its disks
	for i, disk := range found {
		for uuid := range disk.Systems {
			on[uuid] = i
		}
	}
	named := make([][]string, len(found)) // the names of the disks in use on each of them
	var missing []string
	for _, name := range slices.Sorted(maps.Keys(h.disks)) {
		if i, ok := on[h.disks[name].UUID]; ok {
			named[i] = append(named[i], name)
		} else {
			missing = append(missing, name)
		}
	}
	free, err := s.freeForBackups(ctx, h)
	if err != nil {
		return nil, err
	}
	data := copies{holdings: h}
	if data.old, err = s.oldData(ctx); err != nil {
		return nil, err
	}
	var rows []diskRow
	for i, disk := range found {
		var answer knownDisk
		if at := slices.IndexFunc(known, func(d knownDisk) bool { return d.ID != "" && d.ID == disk.ID }); at >= 0 {
			answer, disk.Temperature = known[at], asked[at].Temperature
		}
		for _, name := range named[i] {
			folder, used := system.DiskFolder(name), h.disks[name]
			part := disk
			part.Mounts, part.Parts, part.Fingerprint, part.Problem = nil, nil, "", ""
			disk.Mounts = slices.DeleteFunc(slices.Clone(disk.Mounts), func(m system.Mount) bool {
				own := table.Same(folder, m.Path)
				if own {
					part.Mounts = []system.Mount{{Path: folder, Used: m.Used, Total: m.Total}}
				}
				return own
			})
			item := diskToProto(part, answer)
			if len(named[i]) > 1 || len(found[i].Mounts) > 1 { // It is only a part of the disk.
				item.SizeBytes = disk.Systems[used.UUID]
			}
			item.Name, item.DisplayName, item.Uses, item.HasData = name, titleOf(name), s.usesOf(h, table, item), h.hasAppsOn(name)
			item.WaysBack = s.waysBack(ctx, data, name)
			if trouble := s.troubleOf(ctx, name, used); trouble != nil {
				item.Blocked, item.Uses, item.Mounts, item.HasData = trouble.reason, s.usesOfLost(ctx, h, name), nil, len(s.usersOfDisk(ctx, h, name)) > 0
				if trouble.broken {
					item.Repair = used.UUID
				}
			}
			rows = append(rows, diskRow{Disk: item, speed: disk.Speed})
		}
		var backups []*nodekeepv1.DiskMount // where backups go to that is not mounted right now
		for uuid, space := range free {
			if size, ok := disk.Systems[uuid]; ok && on[uuid] == i {
				mount := &nodekeepv1.DiskMount{TotalBytes: size}
				if space != nil {
					mount.UsedBytes = size - min(size, *space)
				}
				backups = append(backups, mount)
			}
		}
		if len(named[i]) > 0 && len(disk.Mounts) == 0 && len(backups) == 0 {
			continue
		}
		item := diskToProto(disk, answer)
		item.Uses = s.usesOf(h, table, item)
		if len(backups) > 0 {
			item.Uses = unique(append(item.Uses, "Backups"))
			if len(item.GetMounts()) == 0 {
				item.Mounts = backups
			}
		}
		if len(item.GetUses()) > 0 {
			item.Blocked = ""
		}
		if disk.System() {
			// Nearly everything is there, so the names would say nothing.
			_, release := s.Host.Name()
			item.HasData = slices.ContainsFunc(h.users, func(user folderUser) bool { return user.app != "" && !user.reads && table.Same(user.folder, "/") })
			item.Uses = append(strings.Fields(release)[:min(1, len(strings.Fields(release)))], usesOfSystem(len(h.apps), slices.Contains(item.GetUses(), "Backups"))...)
		}
		item.DisplayName = cmp.Or(displayName(item, disk), disk.Title)
		rows = append(rows, diskRow{Disk: item, system: disk.System(), speed: disk.Speed})
	}
	for _, name := range missing {
		disk := h.disks[name]
		rows = append(rows, diskRow{Disk: &nodekeepv1.Disk{
			Title: disk.Title, Model: disk.Model, SizeBytes: disk.Size, Name: name, DisplayName: titleOf(name), Uses: s.usesOfLost(ctx, h, name), Missing: true, Blocked: "It is not connected.",
			HasData: len(s.usersOfDisk(ctx, h, name)) > 0, WaysBack: s.waysBack(ctx, data, name),
		}})
	}
	return rows, nil
}

// usesOf returns what has its files on a disk that is mounted.
func (s *service) usesOf(h holdings, table system.MountTable, disk *nodekeepv1.Disk) []string {
	has := func(folder string) bool {
		return slices.ContainsFunc(disk.GetMounts(), func(mount *nodekeepv1.DiskMount) bool { return table.Same(folder, mount.GetPath()) })
	}
	var uses []string
	for _, user := range h.users {
		if has(user.folder) {
			uses = append(uses, user.title)
		}
	}
	for _, target := range h.places.all() {
		if folder, _ := backupFolder(*target, h.disks); folder != "" && has(folder) {
			uses = append(uses, "Backups")
		}
	}
	return unique(uses)
}

// usesOfLost returns what needs a disk in use that is not mounted.
func (s *service) usesOfLost(ctx context.Context, h holdings, name string) []string {
	uses := s.usersOfDisk(ctx, h, name)
	for _, target := range h.places.all() {
		if _, disk := backupFolder(*target, h.disks); disk == name {
			uses = append(uses, "Backups")
		}
	}
	return unique(uses)
}

// freeForBackups returns the file systems that the node only mounts for a backup, by their UUIDs,
// with how much space was left on each the last time, or nil if nobody knows.
func (s *service) freeForBackups(ctx context.Context, h holdings) (map[string]*uint64, error) {
	free := map[string]*uint64{}
	apart := func(target *backup.Target) bool {
		if target == nil || target.Folder == nil || target.Folder.Disk == "" {
			return false
		}
		_, disk := backupFolder(*target, h.disks)
		return disk == ""
	}
	if first := h.places.first; apart(first) {
		status, err := s.Backups.Status(ctx)
		if err != nil {
			return nil, err
		}
		free[first.Folder.Disk] = status.Free
	}
	if second := h.places.second; apart(second) {
		status, err := s.Backups.SecondStatus(ctx)
		if err != nil {
			return nil, err
		}
		free[second.Folder.Disk] = status.Free
	}
	return free, nil
}

func usesOfSystem(apps int, backups bool) []string {
	var uses []string
	if apps > 0 {
		uses = append(uses, text.Count(apps, "app", "apps"))
	}
	if backups {
		uses = append(uses, "Backups")
	}
	return uses
}

// displayName returns what the page calls a disk. It is empty if nobody has a name for it.
func displayName(item *nodekeepv1.Disk, disk system.Disk) string {
	switch {
	case item.GetName() != "":
		return titleOf(item.GetName())
	case disk.System():
		return "System"
	case slices.Equal(item.GetUses(), []string{"Backups"}):
		return "Backup"
	case len(disk.Mounts) > 0:
		return text.Capitalize(filepath.Base(disk.Mounts[0].Path))
	case item.GetId() != "" || len(item.GetParts()) > 0:
		return "New disk"
	}
	return ""
}

// appSizes remembers for a while how much space the apps take, because that means to look at
// all their files.
type appSizes struct {
	mu    sync.Mutex
	sizes []*nodekeepv1.AppSize
	at    time.Time
}

// sizeTimeout is how long it may take to look at all files in one folder.
const sizeTimeout = 30 * time.Minute

func (s *service) GetAppSizes(ctx context.Context, _ *connect.Request[nodekeepv1.GetAppSizesRequest]) (*connect.Response[nodekeepv1.GetAppSizesResponse], error) {
	known := &s.appSizes
	known.mu.Lock()
	defer known.mu.Unlock()
	if time.Since(known.at) > volumeSizesAge {
		// It goes on if the user does not wait, so that it is there the next time.
		sizes, err := s.measureApps(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		known.sizes, known.at = sizes, time.Now()
	}
	return connect.NewResponse(&nodekeepv1.GetAppSizesResponse{Sizes: known.sizes}), nil
}

func (s *service) measureApps(ctx context.Context) ([]*nodekeepv1.AppSize, error) {
	h, err := s.holdings(ctx)
	if err != nil {
		return nil, err
	}
	volumes, err := s.sizesOfVolumes(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.disks(ctx, h, false)
	if err != nil {
		return nil, err
	}
	table, err := s.System.MountTable()
	if err != nil {
		return nil, err
	}
	users := h.users
	// Each file counts once: for who writes it, and for the first of them if there are several.
	slices.SortStableFunc(users, func(a, b folderUser) int {
		return cmp.Or(cmp.Compare(len(a.folder), len(b.folder)), cmp.Compare(boolean(a.reads), boolean(b.reads)), cmp.Compare(a.title, b.title))
	})
	var counted []string
	sizes := map[string]*nodekeepv1.AppSize{}
	databases := map[string]bool{} // folders in which a database is
	for _, user := range users {
		if apps.IsDatabase(user.container.Image) {
			databases[user.folder] = true
		}
	}
	for _, user := range users {
		at := slices.IndexFunc(rows, func(row diskRow) bool {
			return slices.ContainsFunc(row.GetMounts(), func(mount *nodekeepv1.DiskMount) bool { return table.Same(user.folder, mount.GetPath()) })
		})
		if slices.ContainsFunc(counted, func(folder string) bool { return host.Within(user.folder, folder) }) || at < 0 {
			continue
		}
		size, ok := volumes[user.volume]
		if !ok {
			if user.reads || s.ofNode(user.folder) {
				continue
			}
			if size, err = s.sizeOf(ctx, user.folder); err != nil {
				slog.Warn("cannot find out how large a folder is", "folder", user.folder, "error", err)
				continue
			}
		}
		counted = append(counted, user.folder)
		if size == 0 {
			continue
		}
		item := sizes[user.title]
		if item == nil {
			item = &nodekeepv1.AppSize{App: user.app, Title: text.Capitalize(user.title)}
			sizes[user.title] = item
		}
		if databases[user.folder] {
			item.DatabaseBytes += size
		} else {
			item.FilesBytes += size
		}
		if rows[at].system {
			item.SystemBytes += size
		}
		if name := rows[at].GetDisplayName(); !slices.Contains(item.GetDisks(), name) {
			item.Disks = append(item.Disks, name)
		}
	}
	return slices.SortedFunc(maps.Values(sizes), func(a, b *nodekeepv1.AppSize) int {
		return cmp.Or(cmp.Compare(b.GetFilesBytes()+b.GetDatabaseBytes(), a.GetFilesBytes()+a.GetDatabaseBytes()), cmp.Compare(a.GetTitle(), b.GetTitle()))
	}), nil
}

// ofNode reports whether a folder belongs to the operating system or to Nodekeep, or has both in
// it. What an app sees of that is not its data.
func (s *service) ofNode(folder string) bool {
	return slices.ContainsFunc(append(s.Platform.Protected(), host.SystemDirs...), func(own string) bool {
		inApp := own == s.Platform.Dir && host.Within(folder, s.Platform.Compose.Dir)
		return host.Within(own, folder) || host.Within(folder, own) && !inApp
	})
}

// sizeOf returns how much space a folder takes on its disk, without those on others.
func (s *service) sizeOf(ctx context.Context, folder string) (uint64, error) {
	output, err := s.Runner.Output(ctx, command.Command{Args: []string{"nice", "ionice", "--class", "idle", "du", "--summarize", "--one-file-system", "--block-size=1", "--", folder}, Timeout: sizeTimeout})
	if err != nil && len(output) == 0 { // Some files are gone in the meantime.
		return 0, err
	}
	size, _, _ := strings.Cut(string(output), "\t")
	return strconv.ParseUint(size, 10, 64)
}

// ownSize returns how much space Nodekeep and its services take. The folders of the apps are below
// the same one, and count for the apps. Those of removed apps count for what was removed.
func (s *service) ownSize(ctx context.Context) (uint64, error) {
	h, err := s.holdings(ctx)
	if err != nil {
		return 0, err
	}
	others := []string{filepath.Join(s.Platform.Dir, host.VolumesFolder)}
	for _, user := range h.users {
		if !user.reads && host.Within(user.folder, s.Platform.Compose.Dir) {
			others = append(others, user.folder)
		}
	}
	return system.SizeOf(s.Platform.Dir, others...), nil
}

// boolean orders what is not so before what is.
func boolean(value bool) int {
	if value {
		return 1
	}
	return 0
}
