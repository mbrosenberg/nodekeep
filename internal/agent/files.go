package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/files"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// copyLifetime is how long the copy of a changed file is kept.
	copyLifetime = 30 * 24 * time.Hour
	// maxCopy bounds a file of which a copy is kept.
	maxCopy = 100 << 20
	// maxListed bounds how much of a folder one answer has.
	maxListed = 10_000
)

var validCopyID = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

func copiesIn(stateDir string) string { return filepath.Join(stateDir, "copies") }

func (s *service) copies() string { return copiesIn(s.Platform.Dir) }

func (s *service) registerFiles() {
	s.Changes.Handle("show_file", s.planShowFile)
	s.Changes.Handle("change_file", s.planChangeFile)
	s.Changes.Handle("add_folder", s.planAddFolder)
	s.Changes.Handle("move_files", s.planMoveFiles)
	s.Changes.Handle("remove_files", s.planRemoveFiles)
}

// location is a folder of a place, as the agent stores it.
type location struct {
	Volume string `json:"volume,omitempty"`
	Folder string `json:"folder,omitempty"`
	Path   string `json:"path,omitempty"`
}

func locationOf(at *nodekeepv1.FilePath) location {
	return location{at.GetVolume(), at.GetFolder(), at.GetPath()}
}

// folder returns the path on the node, or a relative one in a volume.
func (l location) folder() string { return path.Join(l.Folder, l.Path) }

func (l location) filePath() *nodekeepv1.FilePath {
	return &nodekeepv1.FilePath{Volume: l.Volume, Folder: l.Folder, Path: l.Path}
}

// place is a disk, a volume, or a folder of an app, which somebody has opened.
type place struct {
	files.Place
	// volume is its name, or empty.
	volume string
	// folder is where it is on the node, and title what the user calls it.
	folder, title string
	// hidden are names in it that belong to another place.
	hidden []string
	// moves is dataMoves of the service.
	moves func(path string, around bool) bool
	holdings
}

func (p *place) close() { _ = p.Close() }

// path returns how the contract writes a path in the place.
func (p *place) path(name string) *nodekeepv1.FilePath {
	if p.volume != "" {
		return &nodekeepv1.FilePath{Volume: p.volume, Path: name}
	}
	return &nodekeepv1.FilePath{Folder: p.folder, Path: name}
}

// name returns what the user calls something in it, such as "Archive/films".
func (p *place) name(name string) string { return path.Join(p.title, name) }

// locks returns those that a run needs for what it changes. A volume can be removed, or come back
// from a backup, as a whole.
func (p *place) locks(names ...string) []string {
	var locks []string
	for _, name := range names {
		locks = append(locks, fileLock(path.Join(p.folder, name)))
	}
	if p.volume != "" {
		locks = append(locks, volumeLock(p.volume))
	}
	return locks
}

// apart refuses a path to another place that is in the folder of this one: a disk in use, which is only
// there together with the disk, or the volumes that Nodekeep has brought here.
func (p *place) apart(name string) error {
	first, _, _ := strings.Cut(name, "/")
	switch {
	case !slices.Contains(p.hidden, first):
		return nil
	case first == host.VolumesFolder:
		return fault.New("The volumes of apps are here. Each of them is a place of its own.")
	}
	return fault.Newf("%s is a disk of its own.", titleOf(first))
}

// openPlace opens the place that a path is in, and returns the rest of the path. It looks each time
// whether that is allowed: an app can lose a folder, and a disk can be gone.
func (s *service) openPlace(ctx context.Context, target *nodekeepv1.FilePath) (*place, string, error) {
	h, err := s.holdings(ctx)
	if err != nil {
		return nil, "", err
	}
	return s.openPlaceOf(ctx, h, target)
}

func (s *service) openPlaceOf(ctx context.Context, h holdings, target *nodekeepv1.FilePath) (*place, string, error) {
	name, err := files.Clean(target.GetPath())
	if err != nil {
		return nil, "", err
	}
	p := &place{volume: target.GetVolume(), folder: target.GetFolder(), moves: s.dataMoves, holdings: h}
	if p.volume != "" {
		i := slices.IndexFunc(h.volumes, func(v docker.Volume) bool { return v.Name == p.volume })
		if i < 0 {
			return nil, "", fault.Missing("There is no volume named %s.", p.volume)
		}
		if h.volumes[i].Folder == "" {
			return nil, "", fault.New("This volume has no files of its own on this node.")
		}
		p.folder, p.title = cmp.Or(h.volumes[i].Device, h.volumes[i].Folder), p.volume
		p.Place, err = s.openVolume(h.volumes[i])
	} else {
		if p.title, err = s.titleOfFolder(h, p.folder); err != nil {
			return nil, "", err
		}
		if host.Within(p.folder, systemFolder) {
			p.hidden = []string{host.VolumesFolder}
		}
		if p.folder == systemFolder {
			p.hidden = slices.AppendSeq(p.hidden, maps.Keys(h.disks))
		}
		if err := p.apart(name); err != nil {
			return nil, "", err
		}
		p.Place, err = files.Open(s.rootOf(p.folder), p.folder)
	}
	// Without its disk, the folder is another one, or not there. So this looks after the folder is open.
	if disk := diskAt(h.disks, p.folder); disk != "" {
		if trouble := s.troubleOf(ctx, disk, h.disks[disk]); trouble != nil {
			if err == nil {
				p.close()
			}
			return nil, "", fault.Newf("The disk %s %s. %s", titleOf(disk), trouble.state, trouble.advice)
		}
	}
	if err != nil {
		return nil, "", err
	}
	return p, name, nil
}

// openVolume opens the folder of a volume, which Docker or Nodekeep has made.
func (s *service) openVolume(volume docker.Volume) (files.Place, error) {
	if volume.Moved() {
		return files.Open(s.rootOf(volume.Device), volume.Device)
	}
	return files.OpenVolume(volume.Folder)
}

// rootOf returns where the folders of the node are. Nodekeep has its own somewhere else in tests.
func (s *service) rootOf(folder string) string {
	if host.Within(folder, s.Platform.Dir) {
		return "/"
	}
	return cmp.Or(s.System.Root, "/")
}

// titleOfFolder returns what the user calls a folder of the node. It refuses all but the disks in use,
// /srv, and the folders of the apps.
func (s *service) titleOfFolder(h holdings, folder string) (string, error) {
	if folder == systemFolder {
		return "System", nil
	}
	for disk := range h.disks {
		if folder == system.DiskFolder(disk) {
			return titleOf(disk), nil
		}
	}
	for _, user := range h.users {
		// A folder on a disk in use is a part of this disk, and has no second address.
		if user.app != "" && !h.hasOwnFolder(user.volume) && user.folder == folder && !host.Within(folder, systemFolder) && !s.notForFiles(folder) {
			return s.titleInApp(user), nil
		}
	}
	return "", fault.Missing("No app uses the folder %s, and it is not on a disk in use.", folder)
}

// hasOwnFolder reports whether Docker has made the folder of a volume. Another volume can show a folder
// of the node, which then counts as this folder.
func (h holdings) hasOwnFolder(volume string) bool {
	return slices.ContainsFunc(h.volumes, func(v docker.Volume) bool { return v.Name == volume && v.Folder != "" })
}

// titleInApp names the folder of an app: by its path, or by its name if it is in the folder that
// the app has at Nodekeep.
func (s *service) titleInApp(user folderUser) string {
	if own := filepath.Join(s.Platform.Compose.Dir, user.app); host.Within(user.folder, own) {
		return user.app + strings.TrimPrefix(user.folder, own)
	}
	return user.folder
}

// notForFiles reports whether nobody may work in a folder, although an app has it. It belongs to the
// system, to Nodekeep, or to a person, or has something of them in it.
func (s *service) notForFiles(folder string) bool {
	if s.ofNode(folder) || apps.OfNode(folder) {
		return true
	}
	if !host.Within(folder, s.Platform.Compose.Dir) {
		return false
	}
	// The folder of the app itself has its Compose file and its secrets.
	name, err := filepath.Rel(s.Platform.Compose.Dir, folder)
	return err != nil || !strings.Contains(name, "/")
}

// usersAt returns who has something of a path. above are those whose folder has it, and inside those
// whose folder is this one, or in it.
func (p *place) usersAt(name string) (above, inside []folderUser) {
	at := path.Join(p.folder, name)
	for _, user := range p.users {
		if host.Within(at, user.folder) {
			above = append(above, user)
		}
		if host.Within(user.folder, at) {
			inside = append(inside, user)
		}
	}
	return above, inside
}

// databaseOf returns the first one that is a database and runs, or nil.
func databaseOf(users []folderUser) *folderUser {
	for _, user := range users {
		if active(user.container) && apps.IsDatabase(user.container.Image) {
			return &user
		}
	}
	return nil
}

var errMoves = fault.Of(connect.CodeUnavailable, "The data of an app is on its way to another disk, and this belongs to it. Try it again afterwards.")

// locked returns why nobody can change something at a path, or nil. whole tells that it goes away, or
// to another place, with everything in it.
func (p *place) locked(name string, whole bool) error {
	users, inside := p.usersAt(name)
	if whole {
		users = slices.Concat(users, inside)
	}
	if user := databaseOf(users); user != nil {
		return fault.Newf("The database %s of %s runs and has its files here. Every change from outside could damage it. Stop %s first.", apps.DatabaseTitle(user.container.Image), user.title, user.container.Name)
	}
	at := path.Join(p.folder, name)
	if p.moves(at, whole) {
		return errMoves
	}
	for _, target := range p.places.all() {
		if folder, _ := backupFolder(*target, p.disks); folder != "" && (host.Within(at, folder) || whole && host.Within(folder, at)) {
			return fault.New("The backups are here, and only Nodekeep may change them.")
		}
	}
	if whole && len(inside) > 0 {
		return p.usedBy(inside[0])
	}
	return nil
}

// usedBy says that a folder has to stay because somebody uses it, and what helps.
func (p *place) usedBy(user folderUser) error {
	advice := "Give it another folder in its Compose file first."
	if user.app != "" && user.volume == "" && host.Within(user.folder, systemFolder) {
		advice = "Use Move data under Storage, Disks, to bring it to another disk."
		if !p.placements[user.app].On(user.folder) { // Otherwise, the Compose file does not name this folder.
			advice += " For another folder on the same one, change its Compose file first."
		}
	}
	return fault.Newf("%s uses the folder %s. %s", text.Capitalize(user.title), user.folder, advice)
}

// mayPut returns why nobody can put something at a path, or nil. Data of an app that is on its way to
// exactly this path is not there yet.
func (p *place) mayPut(name string) error {
	if p.moves(path.Join(p.folder, name), true) {
		return errMoves
	}
	return p.locked(name, false)
}

func (s *service) ListFilePlaces(ctx context.Context, _ *connect.Request[nodekeepv1.ListFilePlacesRequest]) (*connect.Response[nodekeepv1.ListFilePlacesResponse], error) {
	h, err := s.holdings(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListFilePlacesResponse{}
	for name, disk := range h.disks {
		item := &nodekeepv1.FilePlace{Path: &nodekeepv1.FilePath{Folder: system.DiskFolder(name)}, Title: titleOf(name), SizeBytes: disk.Size}
		if trouble := s.troubleOf(ctx, name, disk); trouble != nil {
			item.Blocked = trouble.reason
		} else if space, err := s.System.Measure(system.DiskFolder(name)); err == nil {
			item.UsedBytes = space.Used
		}
		response.Disks = append(response.Disks, item)
	}
	slices.SortFunc(response.Disks, func(a, b *nodekeepv1.FilePlace) int { return cmp.Compare(a.GetTitle(), b.GetTitle()) })
	if _, err := os.Stat(filepath.Join(s.rootOf(systemFolder), systemFolder)); err == nil {
		own, err := s.System.Measure(systemFolder)
		if err != nil {
			return nil, err
		}
		response.Disks = append(response.Disks, &nodekeepv1.FilePlace{Path: &nodekeepv1.FilePath{Folder: systemFolder}, Title: "System", SizeBytes: own.Total, UsedBytes: own.Used})
	}
	for _, name := range slices.Sorted(maps.Keys(h.apps)) {
		app := &nodekeepv1.FileApp{Name: name, Title: h.apps[name].Title}
		for _, user := range h.users {
			if user.app != name {
				continue
			}
			item := s.placeOf(h, user)
			if item != nil && !slices.ContainsFunc(app.GetPlaces(), func(other *nodekeepv1.FilePlace) bool { return other.GetTitle() == item.GetTitle() }) {
				app.Places = append(app.Places, item)
			}
		}
		if len(app.GetPlaces()) > 0 {
			slices.SortFunc(app.Places, func(a, b *nodekeepv1.FilePlace) int { return cmp.Compare(a.GetTitle(), b.GetTitle()) })
			response.Apps = append(response.Apps, app)
		}
	}
	slices.SortFunc(response.Apps, func(a, b *nodekeepv1.FileApp) int { return cmp.Compare(a.GetTitle(), b.GetTitle()) })
	return connect.NewResponse(response), nil
}

// placeOf returns where the page shows the files of somebody, or nil if it does not. A folder on a
// disk in use is a part of this disk.
func (s *service) placeOf(h holdings, user folderUser) *nodekeepv1.FilePlace {
	if h.hasOwnFolder(user.volume) {
		return &nodekeepv1.FilePlace{Path: &nodekeepv1.FilePath{Volume: user.volume}, Title: user.volume}
	}
	for _, disk := range slices.Concat(slices.Sorted(maps.Keys(h.disks)), []string{""}) {
		top, title := systemFolder, "System"
		if disk != "" {
			top, title = system.DiskFolder(disk), titleOf(disk)
		}
		if host.Within(user.folder, top) {
			name := strings.Trim(strings.TrimPrefix(user.folder, top), "/")
			return &nodekeepv1.FilePlace{Path: &nodekeepv1.FilePath{Folder: top, Path: name}, Title: path.Join(title, name)}
		}
	}
	if s.notForFiles(user.folder) {
		return nil
	}
	opened, err := files.Open(s.rootOf(user.folder), user.folder)
	if err != nil {
		return nil // An app can also use a single file, and a folder that is not there yet.
	}
	defer opened.Close()
	return &nodekeepv1.FilePlace{Path: &nodekeepv1.FilePath{Folder: user.folder}, Title: s.titleInApp(user)}
}

var orders = map[nodekeepv1.FileOrder]files.Order{nodekeepv1.FileOrder_FILE_ORDER_SIZE: files.BySize, nodekeepv1.FileOrder_FILE_ORDER_TIME: files.ByTime}

var kinds = map[files.Kind]nodekeepv1.FileKind{
	files.File: nodekeepv1.FileKind_FILE_KIND_FILE, files.Folder: nodekeepv1.FileKind_FILE_KIND_FOLDER,
	files.Link: nodekeepv1.FileKind_FILE_KIND_LINK, files.Other: nodekeepv1.FileKind_FILE_KIND_OTHER,
}

func (s *service) ListFiles(ctx context.Context, req *connect.Request[nodekeepv1.ListFilesRequest]) (*connect.Response[nodekeepv1.ListFilesResponse], error) {
	p, folder, err := s.openPlace(ctx, req.Msg.GetFolder())
	if err != nil {
		return nil, err
	}
	defer p.close()
	query := files.Query{Order: orders[req.Msg.GetOrder()], Descending: req.Msg.GetDescending(), Search: req.Msg.GetSearch(), Limit: min(int(req.Msg.GetLimit()), maxListed)}
	if folder == "" {
		query.Hidden = p.hidden
	}
	list, total, err := p.List(ctx, folder, query)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListFilesResponse{Total: uint32(total), Title: p.title} //nolint:gosec // No folder has so many.
	for _, entry := range list {
		response.Files = append(response.Files, &nodekeepv1.FileEntry{
			Name: entry.Name, Kind: kinds[entry.Kind], SizeBytes: uint64(entry.Size), ChangeTime: timestamppb.New(entry.Changed), Text: entry.Text, //nolint:gosec // It is never negative.
		})
	}
	if err := p.locked(folder, false); err != nil {
		response.Locked = err.Error()
	}
	users, _ := p.usersAt(folder)
	if user := databaseOf(users); user != nil {
		response.Database = &nodekeepv1.RunningDatabase{Container: user.container.Name}
		stack := user.container.Stack
		_, isApp := p.apps[stack]
		if _, isService := platform.Find(stack); isApp || isService {
			response.Database.Workload = stack
		}
	}
	for _, user := range users {
		if user.container.ID == "" {
			continue // Nobody uses this volume.
		}
		title := text.Capitalize(user.title)
		if i := slices.IndexFunc(response.Users, func(other *nodekeepv1.FileUser) bool { return other.GetTitle() == title }); i < 0 {
			response.Users = append(response.Users, &nodekeepv1.FileUser{Title: title, Reads: user.reads})
		} else if !user.reads {
			response.Users[i].Reads = false
		}
	}
	response.Uploads, err = s.uploadsIn(ctx, p, folder)
	return connect.NewResponse(response), err
}

const (
	// countTime is how long an answer waits for the sizes of folders, and countAge how long they count
	// at least.
	countTime = 5 * time.Second
	countAge  = time.Minute
)

func (s *service) GetFolderSizes(ctx context.Context, req *connect.Request[nodekeepv1.GetFolderSizesRequest]) (*connect.Response[nodekeepv1.GetFolderSizesResponse], error) {
	p, folder, err := s.openPlace(ctx, req.Msg.GetFolder())
	if err != nil {
		return nil, err
	}
	at := func(name string) string { return path.Join(p.folder, folder, name) }
	response := &nodekeepv1.GetFolderSizesResponse{Sizes: map[string]uint64{}}
	var names []string
	for _, name := range req.Msg.GetNames()[:min(len(req.Msg.GetNames()), maxListed)] {
		if files.CheckName(name) != nil || folder == "" && slices.Contains(p.hidden, name) {
			continue
		}
		if size, ok := s.counted.get(at(name)); !ok {
			names = append(names, name)
		} else if size.err == nil {
			response.Sizes[name] = size.bytes
		}
	}
	counted := make(chan struct{})
	ctx, cancel := context.WithTimeout(ctx, countTime)
	defer cancel()
	// One folder can have so many files that nobody waits for it. The agent completes it for the next
	// request, but begins with no other one.
	go func() {
		defer close(counted)
		defer p.close()
		for _, name := range names {
			_, _ = s.counted.of(ctx, at(name), countAge, func(ctx context.Context) (uint64, error) {
				ctx, cancel := context.WithTimeout(ctx, sizeTimeout)
				defer cancel()
				amount, err := p.Measure(ctx, path.Join(folder, name), false)
				return uint64(amount.Bytes), err //nolint:gosec // It is never negative.
			})
		}
	}()
	select {
	case <-counted:
	case <-ctx.Done():
	}
	for _, name := range names {
		if size, ok := s.counted.get(at(name)); !ok {
			response.Counting = true
		} else if size.err == nil {
			response.Sizes[name] = size.bytes
		}
	}
	return connect.NewResponse(response), nil
}

func (s *service) planShowFile(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	p, name, err := s.openPlace(ctx, c.GetShowFile())
	if err != nil {
		return nil, err
	}
	defer p.close()
	if _, exists, err := p.Size(name); err != nil {
		return nil, err
	} else if !exists {
		return nil, fault.Missing("There is no such file.")
	}
	target := p.path(name)
	return &change.Plan{Title: "Show " + path.Base(name) + " of " + p.name(path.Dir(name)), Summary: "The file was shown once.", Steps: []change.Step{{Title: "Read the file", Do: func(ctx context.Context, run *change.Run) error {
		return s.withPlace(ctx, target, func(p *place) error {
			text, err := p.Text(name)
			if err != nil {
				return err
			}
			run.SetResult(change.Result{Label: path.Base(name), Value: text, Hint: "It disappears after 15 minutes.", File: target, Version: versionOf(text)})
			return nil
		})
	}}}}, nil
}

// versionOf returns what tells the content of a file from others.
func versionOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// sameFile checks that a file still has the content that a change is based on.
func sameFile(p *place, name, version string) error {
	if version == "" {
		return nil
	}
	text, err := p.Text(name)
	if err == nil && versionOf(text) != version {
		err = fault.New("The file has changed in the meantime. Open it again.")
	}
	return err
}

// mayComeBack returns why something that was at a path at an earlier moment must not come back to it,
// or nil. An app that has moved with its data would not find it there, and a disk that has to be empty
// for the way back would not be. A volume is the same place wherever its files are.
func (s *service) mayComeBack(ctx context.Context, p *place, name string, since time.Time) error {
	if p.volume != "" {
		return nil
	}
	at := path.Join(p.folder, name)
	for app, info := range p.apps {
		before, err := s.Apps.PlacementAt(ctx, app, since)
		if err != nil {
			return err
		}
		if now := before.Leads(at, p.placements[app]); now != at {
			return fault.Newf("The data of %s has moved to another disk since then. The place of %s is %s now.", info.Title, path.Base(name), path.Dir(now))
		}
	}
	return nil
}

// hasFolder returns an error if a folder is not there any more.
func (p *place) hasFolder(name string) error {
	entry, exists, err := p.Find(name)
	if err == nil && (!exists || entry.Kind != files.Folder) {
		err = fault.Newf("The folder %s is not there any more. Its files may be on another disk.", p.name(name))
	}
	return err
}

func (s *service) planChangeFile(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetChangeFile()
	p, name, err := s.openPlace(ctx, &nodekeepv1.FilePath{Volume: request.GetVolume(), Folder: request.GetFolder(), Path: request.GetPath()})
	if err != nil {
		return nil, err
	}
	defer p.close()
	if err := p.mayPut(name); err != nil {
		return nil, err
	}
	size, exists, err := p.Size(name)
	if err != nil {
		return nil, err
	}
	if err := sameFile(p, name, request.GetVersion()); err != nil {
		return nil, err
	}
	target := p.path(name)
	base, folder := path.Base(name), p.name(path.Dir(name))
	plan := &change.Plan{Locks: p.locks(name), Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FILES}}
	users, _ := p.usersAt(name)
	for _, user := range users {
		if warning := user.container.Name + " may read the file only when it starts again."; runs(user.container) && !slices.Contains(plan.Warnings, warning) {
			plan.Warnings = append(plan.Warnings, warning)
		}
	}

	var write func(context.Context, *place) error
	switch to := request.GetTo().(type) {
	case *nodekeepv1.ChangeFile_Content:
		plan.Title, plan.Summary = "Save "+base+" in "+folder, base+" is saved."
		write = func(_ context.Context, p *place) error { return p.Write(name, bytes.NewReader(to.Content), nil) }
	case *nodekeepv1.ChangeFile_CopyRunId:
		plan.Title, plan.Summary = "Bring back "+base+" in "+folder, base+" is as it was before."
		if !validCopyID.MatchString(to.CopyRunId) {
			return nil, fault.Missing("There is no such copy.")
		}
		kept := filepath.Join(s.copies(), to.CopyRunId)
		copied, err := os.Stat(kept)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fault.New("The copy of this file was kept for 30 days, and is gone.")
		}
		if err != nil {
			return nil, err
		}
		check := func(ctx context.Context, p *place) error {
			if err := s.mayComeBack(ctx, p, name, copied.ModTime()); err != nil {
				return err
			}
			return p.hasFolder(path.Dir(name))
		}
		if err := check(ctx, p); err != nil {
			return nil, err
		}
		write = func(ctx context.Context, p *place) error {
			if err := check(ctx, p); err != nil {
				return err
			}
			content, err := os.Open(kept) //nolint:gosec // The ID has no path in it.
			if err != nil {
				return err
			}
			defer content.Close()
			info, err := content.Stat()
			if err != nil {
				return err
			}
			return p.Write(name, content, info)
		}
	case *nodekeepv1.ChangeFile_Remove:
		if !exists {
			return nil, fault.Missing("There is no such file.")
		}
		if size > maxCopy {
			return s.planRemoveFiles(ctx, user, &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveFiles{RemoveFiles: &nodekeepv1.RemoveFiles{From: p.path(path.Dir(name)), Names: []string{base}}}})
		}
		plan.Title, plan.Summary = "Remove "+base+" from "+folder, base+" is removed."
		write = func(ctx context.Context, p *place) error { return p.Remove(ctx, name) }
	default:
		return nil, fault.New("The request does not say what to do with the file.")
	}
	if size > maxCopy {
		return nil, fault.Newf("%s has more than %s, which is too much to keep a copy of it. Remove it first, and add the new one then.", base, text.Size(maxCopy))
	}
	if exists {
		plan.Steps = append(plan.Steps, change.Step{Title: "Keep a copy for 30 days", Do: func(ctx context.Context, run *change.Run) error {
			return s.withPlace(ctx, target, func(p *place) error { return s.keep(p, name, run) })
		}})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: plan.Title, Do: func(ctx context.Context, run *change.Run) error {
		begun := false
		if err := s.withPlace(ctx, target, func(p *place) error {
			if err := p.mayPut(name); err != nil {
				return err
			}
			// Without a copy of a file that is new since the plan, nothing could bring it back.
			if _, now, err := p.Size(name); err != nil {
				return err
			} else if now != exists {
				return fault.New("The file has changed in the meantime. Make the change again.")
			}
			if err := sameFile(p, name, request.GetVersion()); err != nil {
				return err
			}
			begun = true
			return write(ctx, p)
		}); err != nil {
			if exists && !begun { // Nobody needs the copy of a file that is as it was.
				_ = os.Remove(filepath.Join(s.copies(), run.ID()))
			}
			return err
		}
		undo := &nodekeepv1.ChangeFile{Volume: target.GetVolume(), Folder: target.GetFolder(), Path: name, To: &nodekeepv1.ChangeFile_Remove{Remove: true}}
		if exists {
			undo.To = &nodekeepv1.ChangeFile_CopyRunId{CopyRunId: run.ID()}
		}
		run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeFile{ChangeFile: undo}})
		return nil
	}})
	return plan, nil
}

func (s *service) withPlace(ctx context.Context, target *nodekeepv1.FilePath, do func(*place) error) error {
	p, _, err := s.openPlace(ctx, target)
	if err != nil {
		return err
	}
	defer p.close()
	return do(p)
}

// keep copies a file for the undo of a run.
func (s *service) keep(p *place, name string, run *change.Run) error {
	if err := os.MkdirAll(s.copies(), 0o700); err != nil {
		return err
	}
	return p.Copy(name, filepath.Join(s.copies(), run.ID()), maxCopy)
}

// RemoveOldCopies removes the copies of changed files, and of packages, that are too old.
func RemoveOldCopies(stateDir string) error {
	entries, err := os.ReadDir(copiesIn(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		if info, infoErr := entry.Info(); infoErr == nil && time.Since(info.ModTime()) > copyLifetime {
			err = errors.Join(err, os.RemoveAll(filepath.Join(copiesIn(stateDir), entry.Name())))
		}
	}
	return err
}
