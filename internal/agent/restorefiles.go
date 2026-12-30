package agent

import (
	"bufio"
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// downloadPiece is how much of a file one message to the browser has.
const downloadPiece = 256 << 10

// appBackup finds a backup of an app.
func (s *service) appBackup(ctx context.Context, id string) (backup.Backup, error) {
	status, err := s.Backups.Status(ctx)
	if err != nil {
		return backup.Backup{}, err
	}
	saved, err := status.Find(id)
	if err == nil && saved.Item == backup.Node {
		err = fault.New("Nodekeep shows only the files of apps.")
	}
	return saved, err
}

func (s *service) ListBackupFiles(ctx context.Context, req *connect.Request[nodekeepv1.ListBackupFilesRequest]) (*connect.Response[nodekeepv1.ListBackupFilesResponse], error) {
	folder := req.Msg.GetFolder()
	saved, err := s.appBackup(ctx, folder.GetId())
	if err != nil {
		return nil, err
	}
	var record backup.Record
	var files []backup.File
	response := &nodekeepv1.ListBackupFilesResponse{}
	if folder.GetPart() == "" {
		record, files, err = s.Backups.PartsOf(ctx, saved.ID)
	} else {
		record, files, response.More, err = s.Backups.List(ctx, saved.ID, folder.GetPart(), folder.GetPath())
	}
	if err != nil {
		return nil, err
	}
	definition, err := s.definitionOf(ctx, record.Name)
	if err != nil {
		return nil, err
	}
	restorable := func(name string, whole bool) bool {
		place, err := record.Place(name)
		return err == nil && definition != nil && belongs(place, *definition, whole)
	}
	within := folder.GetPart() != "" && restorable(folder.GetPart(), false)
	for _, file := range files {
		item := &nodekeepv1.BackupFile{Name: file.Name, Folder: file.Folder, SizeBytes: file.Size, Kind: file.Kind, Restorable: within}
		if file.Kind != "" {
			item.Restorable = restorable(file.Name, true)
		}
		if !file.Changed.IsZero() {
			item.ChangeTime = timestamppb.New(file.Changed)
		}
		response.Files = append(response.Files, item)
	}
	return connect.NewResponse(response), nil
}

// definitionOf returns what an app has today, or nil if it is not there.
func (s *service) definitionOf(ctx context.Context, name string) (*apps.Definition, error) {
	app, _, err := s.Apps.Load(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	definition, err := s.Apps.Definition(ctx, name, app)
	return &definition, err
}

// belongs reports whether an app still has a part of a backup, so that it can come back. whole
// tells that it is about all of it.
func belongs(place backup.Place, app apps.Definition, whole bool) bool {
	switch place.Kind {
	case backup.KindVolume:
		return slices.ContainsFunc(app.Volumes, func(v apps.Volume) bool { return v.Key == place.Key })
	case backup.KindFolder:
		return slices.ContainsFunc(app.Folders, func(f apps.Folder) bool { return f.Path == place.Path && !f.ReadOnly && !f.System })
	case backup.KindOwn:
		return !whole // Its compose.yaml comes back with the app.
	}
	return false
}

func (s *service) DownloadBackup(ctx context.Context, req *connect.Request[nodekeepv1.DownloadBackupRequest], stream *connect.ServerStream[nodekeepv1.DownloadBackupResponse]) error {
	file := req.Msg.GetFile()
	saved, err := s.appBackup(ctx, file.GetId())
	if err != nil {
		return err
	}
	name, err := backup.CleanPath(file.GetPath())
	if err != nil {
		return err
	}
	s.record(ctx, callerFrom(ctx).User, "Download "+path.Join(file.GetPart(), name)+" from the backup of "+saved.Item+" from "+text.When(saved.At))
	to := bufio.NewWriterSize(pieces{stream}, downloadPiece)
	if err := s.Backups.Download(ctx, saved.ID, file.GetPart(), name, to); err != nil {
		return err
	}
	return to.Flush()
}

// pieces sends a file to the browser.
type pieces struct {
	stream *connect.ServerStream[nodekeepv1.DownloadBackupResponse]
}

func (p pieces) Write(data []byte) (int, error) {
	return len(data), p.stream.Send(&nodekeepv1.DownloadBackupResponse{Content: data})
}

// restoreTarget is where a part of a backup belongs on the node.
type restoreTarget struct {
	// name is that of the volume, or the path of the folder.
	name, folder string
}

func (s *service) targetOf(ctx context.Context, place backup.Place, definition apps.Definition) (restoreTarget, error) {
	if place.Kind != backup.KindVolume {
		return restoreTarget{name: place.Path, folder: place.Path}, nil
	}
	i := slices.IndexFunc(definition.Volumes, func(v apps.Volume) bool { return v.Key == place.Key })
	name := definition.Volumes[i].Name
	found, err := s.findVolume(ctx, name)
	if err == nil && found.Folder == "" {
		err = fault.Newf("The files of the volume %s are not on this node.", name)
	}
	return restoreTarget{name: name, folder: found.Folder}, err
}

// freeOfOthers checks that no container outside of an app uses a volume right now. Its files
// must not change under it.
func (s *service) freeOfOthers(ctx context.Context, app, volume string) error {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	if others := outside(app, volume, containers); len(others) > 0 {
		return fault.Newf("%s also uses the volume %s. Stop it first.", strings.Join(namesOf(others), ", "), volume)
	}
	return nil
}

func (s *service) planRestoreFiles(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	what := c.GetRestoreFiles().GetWhat()
	saved, err := s.appBackup(ctx, what.GetId())
	if err != nil {
		return nil, err
	}
	name, err := backup.CleanPath(what.GetPath())
	if err != nil {
		return nil, err
	}
	record, place, exists, err := s.Backups.Find(ctx, saved.ID, what.GetPart(), name)
	if err != nil {
		return nil, err
	}
	app, version, err := s.Apps.Load(ctx, record.Name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fault.Newf("%s is not there any more. Restore all of it.", record.App.Title)
	}
	if err != nil {
		return nil, err
	}
	definition, err := s.Apps.Definition(ctx, record.Name, app)
	if err != nil {
		return nil, err
	}
	if place.Kind == backup.KindDump {
		return nil, fault.New("Download the file. Only the database can read it.")
	}
	first, _, _ := strings.Cut(name, "/")
	if place.Kind == backup.KindOwn && (name == "" || apps.Written(first)) {
		return nil, fault.New("This belongs to the settings of the app. Restore all of it.")
	}
	if !belongs(place, definition, name == "") {
		return nil, fault.Newf("%s does not use %s any more.", app.Title, place.Name)
	}
	target, err := s.targetOf(ctx, place, definition)
	if err != nil {
		return nil, err
	}
	if name != "" { // A link in the way is an error now, not only after the app has stopped.
		if _, err := backup.FirstNew(target.folder, name); err != nil {
			return nil, err
		}
	}

	title := path.Join(target.name, name)
	plan := backupPlan("Restore " + title + " from " + text.When(saved.At))
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_DOCKER)
	plan.Locks = append(plan.Locks, workloadLock(record.Name))
	if place.Kind == backup.KindVolume {
		plan.Locks = append(plan.Locks, volumeLock(target.name))
	}
	plan.Subject = record.Name
	plan.Downtime = app.Title + " is not reachable until its files are back."
	plan.Summary = title + " is as it was on " + text.When(saved.At) + "."
	if exists {
		plan.Warnings = []string{"What " + app.Title + " has changed there since then is gone afterwards. Nodekeep backs it up first."}
	} else {
		plan.Warnings = []string{"It was not there on " + text.When(saved.At) + ", so it is removed. Nodekeep backs it up first."}
	}

	copyOf := func(from, name string) backup.Copy {
		// Other apps can have files in a folder of the node too.
		return backup.Copy{From: from, To: target.folder, Path: name, More: place.Kind == backup.KindFolder}
	}
	var safety backup.Record
	var safetyID, before string
	var stopped []docker.Container
	start := func(ctx context.Context, _ *change.Run) error {
		for _, container := range stopped {
			if err := s.Docker.Start(ctx, container.ID); err != nil {
				return err
			}
		}
		return nil
	}
	plan.Steps = []change.Step{{Title: "Back up " + app.Title + " as it is now", Do: func(ctx context.Context, run *change.Run) error {
		// Whoever takes it back also has to remove the folders that are new.
		if before = name; name != "" {
			if before, err = backup.FirstNew(target.folder, name); err != nil {
				return err
			}
		}
		if safetyID, err = s.Backups.Save(ctx, record.Name, true, run, target.name); err != nil {
			return err
		}
		if safety, err = s.Backups.Record(ctx, safetyID); err != nil {
			return err
		}
		run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreFiles{RestoreFiles: &nodekeepv1.RestoreFiles{
			What: &nodekeepv1.BackupPath{Id: safetyID, Part: target.name, Path: before},
		}}})
		return s.readBackupsStep().Do(ctx, run)
	}}, {Title: "Stop " + app.Title, Do: func(ctx context.Context, run *change.Run) error {
		containers, err := s.Docker.List(ctx)
		if err != nil {
			return err
		}
		for _, container := range inState(containers, true) {
			if container.Stack != record.Name {
				continue
			}
			stopped = append(stopped, container)
			if err := s.stop(container)(ctx, run); err != nil {
				return err
			}
		}
		return nil
	}, Undo: start}, {Title: "Bring back " + title, Do: func(ctx context.Context, run *change.Run) error {
		return s.Backups.Restore(ctx, saved.ID, []backup.Copy{copyOf(place.Path, name)}, run)
	}, UndoTimeout: backup.Timeout, Undo: func(ctx context.Context, run *change.Run) error {
		old, err := safety.Place(target.name)
		if err != nil {
			return err
		}
		return s.Backups.Restore(ctx, safetyID, []backup.Copy{copyOf(old.Path, before)}, run)
	}}, {Title: "Start " + app.Title + ", and test it", Do: func(ctx context.Context, run *change.Run) error {
		if err := start(ctx, run); err != nil {
			return err
		}
		for _, container := range stopped {
			if err := s.Docker.WaitHealthy(ctx, container.ID); err != nil {
				return err
			}
		}
		return nil
	}, Undo: func(ctx context.Context, run *change.Run) error {
		for _, container := range stopped {
			if err := s.stop(container)(ctx, run); err != nil {
				return err
			}
		}
		return nil
	}}}
	plan.Expect(func(ctx context.Context) error {
		if err := s.freeOfOthers(ctx, record.Name, target.name); err != nil {
			return err
		}
		return s.sameApp(ctx, record.Name, version)
	})
	return plan, s.freeOfOthers(ctx, record.Name, target.name)
}
