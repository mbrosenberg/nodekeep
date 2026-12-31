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

// disks returns the disks of the node, with what they are for. look reads them. At the end of
// the list are those that are missing, which are not among found.
func (s *service) disks(ctx context.Context, look func(context.Context, map[string]string) ([]system.Disk, error)) (list []*nodekeepv1.Disk, found []system.Disk, err error) {
	reserved, err := s.reservedDisks(ctx)
	if err != nil {
		return nil, nil, err
	}
	if found, err = look(ctx, reserved); err != nil {
		return nil, nil, err
	}
	used, err := s.usedDisks(ctx)
	if err != nil {
		return nil, nil, err
	}
	places, err := s.backupPlaces(ctx)
	if err != nil {
		return nil, nil, err
	}
	users, err := s.folderUsers(ctx)
	if err != nil {
		return nil, nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, nil, err
	}
	uses := make([][]string, len(found))
	for _, user := range users {
		if i := diskAt(found, user.folder); i >= 0 {
			uses[i] = append(uses[i], user.title)
		}
	}
	for _, place := range []*backup.Target{places.first, places.second} {
		if place == nil || place.Folder == nil {
			continue
		}
		i := diskAt(found, place.Folder.Path)
		if place.Folder.Disk != "" {
			i = slices.IndexFunc(found, func(d system.Disk) bool { return slices.Contains(d.UUIDs, place.Folder.Disk) })
		}
		if i >= 0 {
			uses[i] = append(uses[i], "Backups")
		}
	}
	for i, disk := range found {
		item := diskToProto(disk)
		broken := ""
		for name, one := range used {
			if !slices.Contains(disk.UUIDs, one.UUID) {
				continue
			}
			item.Name = name
			if s.System.DiskState(one.placed(name)) != system.DiskMounted {
				broken = "It is not mounted. If that stays so, its file system is damaged."
			} else if len(disk.Mounts) > 1 {
				// A disk can have others too, but this is the one with a name.
				slices.SortStableFunc(item.Mounts, func(a, b *nodekeepv1.DiskMount) int {
					return cmp.Compare(boolean(a.GetPath() != system.DiskFolder(name)), boolean(b.GetPath() != system.DiskFolder(name)))
				})
			}
			delete(used, name)
			break
		}
		slices.Sort(uses[i])
		item.Uses = slices.Compact(uses[i])
		if disk.System() {
			// Nearly everything is there, so the names would say nothing.
			_, release := s.Host.Name()
			item.Uses = append(strings.Fields(release)[:min(1, len(strings.Fields(release)))], usesOfSystem(len(all), slices.Contains(item.GetUses(), "Backups"))...)
		} else if len(item.GetUses()) > 0 {
			item.Blocked = ""
		}
		item.Blocked = cmp.Or(broken, item.GetBlocked())
		item.DisplayName = cmp.Or(displayName(item, disk), disk.Title)
		list = append(list, item)
	}
	for _, name := range slices.Sorted(maps.Keys(used)) { // They are not connected.
		titles, err := s.usersOfDisk(ctx, name)
		if err != nil {
			return nil, nil, err
		}
		list = append(list, &nodekeepv1.Disk{
			Title: used[name].Title, Model: used[name].Model, SizeBytes: used[name].Size, Name: name, DisplayName: titleOf(name), Uses: titles, Missing: true, Blocked: "It is not connected.",
		})
	}
	return list, found, nil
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

func diskToProto(disk system.Disk) *nodekeepv1.Disk {
	item := &nodekeepv1.Disk{
		Title: disk.Title, Model: disk.Model, SizeBytes: disk.Size, WornPercent: small(disk.Worn), TemperatureCelsius: small(disk.Temperature), Id: disk.ID, Blocked: disk.Problem,
	}
	if disk.Healthy != nil {
		item.Health = nodekeepv1.DiskHealth_DISK_HEALTH_FAILING
		if *disk.Healthy {
			item.Health = nodekeepv1.DiskHealth_DISK_HEALTH_GOOD
		}
	}
	for _, mount := range disk.Mounts {
		item.Mounts = append(item.Mounts, &nodekeepv1.DiskMount{Path: mount.Path, UsedBytes: mount.Used, TotalBytes: mount.Total})
	}
	for _, part := range disk.Parts {
		item.Parts = append(item.Parts, &nodekeepv1.DiskPart{Uuid: part.UUID, FileSystem: part.FileSystem, Label: part.Label, SizeBytes: part.Size, UsedBytes: part.Used})
	}
	return item
}

// diskAt returns the index of the disk with a folder of the node, or -1.
func diskAt(disks []system.Disk, folder string) int {
	found, length := -1, 0
	for i, disk := range disks {
		for _, mount := range disk.Mounts {
			if host.Within(folder, mount.Path) && len(mount.Path) > length {
				found, length = i, len(mount.Path)
			}
		}
	}
	return found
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
	users, err := s.folderUsers(ctx)
	if err != nil {
		return nil, err
	}
	volumes, err := s.Docker.VolumeSizes(ctx)
	if err != nil {
		return nil, err
	}
	disks, found, err := s.disks(ctx, s.System.Layout)
	if err != nil {
		return nil, err
	}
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
		at := diskAt(found, user.folder)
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
		if found[at].System() {
			item.SystemBytes += size
		}
		if name := disks[at].GetDisplayName(); !slices.Contains(item.GetDisks(), name) {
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

// boolean orders what is not so before what is.
func boolean(value bool) int {
	if value {
		return 1
	}
	return 0
}
