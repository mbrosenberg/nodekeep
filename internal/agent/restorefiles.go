package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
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
		item := &nodekeepv1.BackupFile{Name: file.Name, Folder: file.Folder, SizeBytes: file.Size, Kind: file.Kind}
		if file.Kind != "" {
			item.Restorable = restorable(file.Name, true)
		} else if within {
			_, err := backup.CleanPath(file.Name)
			item.Restorable = err == nil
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
		return slices.ContainsFunc(app.Folders, func(f apps.Folder) bool { return f.Path == app.Placement.Now(place.Named) && !f.ReadOnly && !f.System })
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
	// Each of them is in the history, however many there are. What cannot be recorded must not
	// happen.
	record := func(what string) error {
		return s.Store.AppendAudit(ctx, store.AuditRecord{
			Actor: callerFrom(ctx).Actor(), Action: "download", Target: "Download " + what + " from the backup of " + saved.Item + " from " + text.When(saved.At), Outcome: store.OutcomeSuccess,
		})
	}
	to := bufio.NewWriterSize(pieces{stream}, downloadPiece)
	if err := s.Backups.Download(ctx, saved.ID, file.GetPart(), file.GetPath(), record, to); err != nil {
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
	if place.Kind == backup.KindFolder {
		folder := definition.Placement.Now(place.Named)
		return restoreTarget{name: folder, folder: folder}, nil
	}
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

// ready checks that nothing is in the way of files that come back. Those of a container
// outside of the app must not change under it. It could also lead Nodekeep out of the folder
// with a link, while restic is at work.
func (s *service) ready(ctx context.Context, app string, target restoreTarget, name string) error {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	place := filepath.Join(target.folder, name)
	others := slices.DeleteFunc(containers, func(c docker.Container) bool {
		return c.Stack == app || !active(c) || !slices.Contains(c.Volumes, target.name) && !slices.ContainsFunc(c.Folders, func(folder string) bool {
			if resolved, err := filepath.EvalSymlinks(folder); err == nil {
				folder = resolved
			}
			return host.Within(folder, place) || host.Within(place, folder)
		})
	})
	if len(others) > 0 {
		return fault.Newf("%s also uses %s. Stop it first.", strings.Join(namesOf(others), ", "), target.name)
	}
	if name != "" {
		_, err = backup.FirstNew(target.folder, name)
	}
	return err
}

// startAll starts containers. One that shares the network of another one starts only after it.
func (s *service) startAll(ctx context.Context, containers []docker.Container) error {
	for len(containers) > 0 {
		var left []docker.Container
		var problems []error
		for _, container := range containers {
			if err := s.Docker.Start(ctx, container.ID); err != nil {
				left, problems = append(left, container), append(problems, fmt.Errorf("%s: %w", container.Name, err))
			}
		}
		if len(left) == len(containers) {
			return errors.Join(problems...)
		}
		containers = left
	}
	return nil
}

// brokenOf returns the names of those containers that run, but do not work.
func brokenOf(containers []docker.Container) []string {
	return namesOf(slices.DeleteFunc(slices.Clone(containers), func(c docker.Container) bool { return c.State != "restarting" && c.Health != "unhealthy" }))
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
	// What the backup does not have stays in a folder of the node, because other apps can have
	// files there too.
	more := place.Kind == backup.KindFolder && name == "" && exists
	if info, err := os.Stat(target.folder); err == nil && !info.IsDir() {
		more = false // An app can also use a single file.
	}
	check := func(ctx context.Context) error { return s.ready(ctx, record.Name, target, name) }
	if err := check(ctx); err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	containers = slices.DeleteFunc(containers, func(c docker.Container) bool { return c.Stack != record.Name })
	broken := brokenOf(containers)

	title := path.Join(target.name, name)
	plan := backupPlan("Restore " + title + " from " + text.When(saved.At))
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_DOCKER)
	plan.Locks = append(plan.Locks, workloadLock(record.Name))
	if place.Kind == backup.KindVolume {
		plan.Locks = append(plan.Locks, volumeLock(target.name))
	}
	plan.Subject = record.Name
	if len(inState(containers, true)) > 0 {
		plan.Downtime = app.Title + " is not reachable until its files are back."
	}
	plan.Summary = title + " is as it was on " + text.When(saved.At) + "."
	switch {
	case more:
		plan.Summary = "The files of " + title + " are back from " + text.When(saved.At) + "."
		plan.Warnings = []string{
			"What " + app.Title + " has changed in these files since then is gone afterwards. Nodekeep backs it up first.",
			"Files that the backup does not have stay there, because other apps can have some in this folder. That is also so for an undo.",
		}
	case exists:
		plan.Warnings = []string{"What " + app.Title + " has changed there since then is gone afterwards. Nodekeep backs it up first."}
	default:
		plan.Summary = title + " is gone, because it was not there on " + text.When(saved.At) + "."
		plan.Warnings = []string{"It was not there on " + text.When(saved.At) + ", so it is removed. Nodekeep backs it up first."}
	}

	// before is what to bring back for an undo, and had tells whether it was there.
	var before string
	var had bool
	var safety backup.Place
	var safetyID string
	var stopped []docker.Container
	var begun time.Time
	repairer := s.repairer(record.Name)
	guard := func(replaced bool, startedWith string) func(context.Context) (*nodekeepv1.Change, error) {
		return repairer.guard(func(repair *nodekeepv1.RepairWorkload) {
			if repair.Create = false; replaced {
				repair.Data, repair.More, repair.StartedWith = &nodekeepv1.BackupPath{Id: safetyID, Part: target.name, Path: before}, more, startedWith
			}
		})
	}
	plan.Steps = []change.Step{{Title: "Back up " + app.Title + " as it is now", Check: func(ctx context.Context) error {
		if more {
			return nil
		}
		return backup.CheckRemoval(ctx, filepath.Join(target.folder, name))
	}, Do: func(ctx context.Context, run *change.Run) error {
		// Whoever takes it back also has to remove the folders that are new.
		if before = name; name != "" {
			if before, err = backup.FirstNew(target.folder, name); err != nil {
				return err
			}
		}
		if safetyID, err = s.Backups.Save(ctx, record.Name, true, run, target.name); err != nil {
			return err
		}
		if _, safety, had, err = s.Backups.Find(ctx, safetyID, target.name, before); err != nil {
			return err
		}
		run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreFiles{RestoreFiles: &nodekeepv1.RestoreFiles{
			What: &nodekeepv1.BackupPath{Id: safetyID, Part: target.name, Path: before},
		}}})
		return s.readBackupsStep().Do(ctx, run)
	}}, {Title: "Stop " + app.Title, Guard: guard(false, ""), Do: func(ctx context.Context, run *change.Run) error {
		containers, err := s.Docker.List(ctx)
		if err != nil {
			return err
		}
		broken = append(broken, brokenOf(containers)...)
		for _, container := range inState(containers, true) {
			if container.Stack != record.Name {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			stopped = append(stopped, container)
			// Docker goes on if somebody cancels the run now. The container would then stop after
			// Undo has found that it runs.
			if err := s.stop(container)(context.WithoutCancel(ctx), run); err != nil {
				return err
			}
		}
		return nil
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return s.startAll(ctx, stopped)
	}}, {Title: "Bring back " + title, Check: check, Guard: guard(true, ""), Do: func(ctx context.Context, run *change.Run) error {
		begun = time.Now()
		return s.Backups.Restore(ctx, saved.ID, []backup.Copy{{From: place.Path, To: target.folder, Path: name, Gone: !exists, More: more}}, run)
	}, UndoTimeout: backup.CopyTimeout, Undo: func(ctx context.Context, run *change.Run) error {
		err := s.Backups.Restore(ctx, safetyID, []backup.Copy{{From: safety.Path, To: target.folder, Path: before, Gone: !had, More: more}}, run)
		if err != nil && backup.Untouched(begun, target.folder) {
			run.Log("Nothing of the data has changed.")
			return nil
		}
		return err
	}}, {Title: "Start " + app.Title + ", and test it", Guard: guard(true, saved.ID), Settles: true, Do: func(ctx context.Context, run *change.Run) error {
		if err := s.startAll(ctx, stopped); err != nil {
			return err
		}
		for _, container := range stopped {
			err := s.Docker.WaitHealthy(ctx, container.ID)
			if err != nil && ctx.Err() == nil && slices.Contains(broken, container.Name) {
				// Several files can be damaged, and they come back one after the other.
				run.Warn(container.Name + " still does not work, as before. " + text.Sentence(err.Error()))
				continue
			}
			if err != nil {
				return err
			}
		}
		return nil
	}, Undo: func(ctx context.Context, run *change.Run) error {
		var problems []error
		for _, container := range stopped {
			problems = append(problems, s.stop(container)(ctx, run))
		}
		return errors.Join(problems...)
	}}}
	plan.Expect(func(ctx context.Context) error {
		if err := check(ctx); err != nil {
			return err
		}
		return s.sameApp(ctx, record.Name, version)
	})
	return plan, nil
}
