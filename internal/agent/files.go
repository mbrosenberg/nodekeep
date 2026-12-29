package agent

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/volume"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// copyLifetime is how long the copy of a changed file is kept.
const copyLifetime = 30 * 24 * time.Hour

var validRunID = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

func (s *service) copyOf(run string) string { return filepath.Join(s.Platform.Dir, "copies", run) }

// openVolume opens the files of a volume.
func (s *service) openVolume(ctx context.Context, name string) (volume.Volume, []docker.Container, error) {
	found, users, err := s.findVolume(ctx, name)
	if err != nil {
		return volume.Volume{}, nil, err
	}
	if found.Folder == "" {
		return volume.Volume{}, nil, fault.New("The files of this volume are not on this node.")
	}
	files, err := volume.Open(found.Folder)
	return files, users, err
}

func (s *service) ListVolumeFiles(ctx context.Context, req *connect.Request[nodekeepv1.ListVolumeFilesRequest]) (*connect.Response[nodekeepv1.ListVolumeFilesResponse], error) {
	files, users, err := s.openVolume(ctx, req.Msg.GetVolume())
	if err != nil {
		return nil, err
	}
	defer files.Close()
	list, more, err := files.List(req.Msg.GetPath())
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListVolumeFilesResponse{More: more, Containers: namesOf(users)}
	for _, file := range list {
		response.Files = append(response.Files, &nodekeepv1.VolumeFile{
			Name: file.Name, Folder: file.Folder, SizeBytes: uint64(max(0, file.Size)), ChangeTime: timestamppb.New(file.Changed),
		})
	}
	return connect.NewResponse(response), nil
}

func (s *service) registerFiles() {
	s.Changes.Handle("show_file", s.planShowFile)
	s.Changes.Handle("change_file", s.planChangeFile)
}

func (s *service) planShowFile(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	target := &nodekeepv1.VolumePath{Volume: c.GetShowFile().GetVolume(), Path: c.GetShowFile().GetPath()}
	files, _, err := s.openVolume(ctx, target.GetVolume())
	if err != nil {
		return nil, err
	}
	defer files.Close()
	if exists, err := files.Exists(target.GetPath()); err != nil {
		return nil, err
	} else if !exists {
		return nil, fault.New("There is no such file.")
	}
	name := path.Base(target.GetPath())
	return &change.Plan{Title: "Show " + name + " of " + target.GetVolume(), Summary: "The file was shown once.", Steps: []change.Step{{Title: "Read the file", Do: func(ctx context.Context, run *change.Run) error {
		files, _, err := s.openVolume(ctx, target.GetVolume())
		if err != nil {
			return err
		}
		defer files.Close()
		text, err := files.Text(target.GetPath())
		if err != nil {
			return err
		}
		run.SetResult(change.Result{Label: name, Value: text, Hint: "It disappears after 15 minutes.", File: target})
		return nil
	}}}}, nil
}

func (s *service) planChangeFile(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetChangeFile()
	files, users, err := s.openVolume(ctx, request.GetVolume())
	if err != nil {
		return nil, err
	}
	defer files.Close()
	exists, err := files.Exists(request.GetPath())
	if err != nil {
		return nil, err
	}
	name := strings.Trim(path.Clean("/"+request.GetPath()), "/")
	plan := &change.Plan{Locks: []string{volumeLock(request.GetVolume())}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_DOCKER}}
	for _, user := range users {
		if user.State == "running" {
			plan.Warnings = append(plan.Warnings, user.Name+" may read the file only when it starts again.")
		}
	}

	var write func(volume.Volume) error
	switch to := request.GetTo().(type) {
	case *nodekeepv1.ChangeFile_Content:
		plan.Title, plan.Summary = "Save "+name+" in "+request.GetVolume(), name+" is saved."
		write = func(files volume.Volume) error { return files.Write(name, bytes.NewReader(to.Content)) }
	case *nodekeepv1.ChangeFile_CopyRunId:
		plan.Title, plan.Summary = "Bring back "+name+" in "+request.GetVolume(), name+" is as it was before."
		if !validRunID.MatchString(to.CopyRunId) {
			return nil, fault.New("There is no such copy.")
		}
		kept := s.copyOf(to.CopyRunId)
		if _, err := os.Stat(kept); errors.Is(err, fs.ErrNotExist) {
			return nil, fault.New("The copy of this file was kept for 30 days, and is gone.")
		}
		write = func(files volume.Volume) error {
			content, err := os.Open(kept) //nolint:gosec // The ID has no path in it.
			if err != nil {
				return err
			}
			defer content.Close()
			return files.Write(name, content)
		}
	case *nodekeepv1.ChangeFile_Remove:
		if !exists {
			return nil, fault.New("There is no such file.")
		}
		plan.Title, plan.Summary = "Remove "+name+" from "+request.GetVolume(), name+" is removed."
		write = func(files volume.Volume) error { return files.Remove(name) }
	default:
		return nil, fault.New("The request does not say what to do with the file.")
	}
	if exists {
		plan.Steps = append(plan.Steps, change.Step{Title: "Keep a copy for 30 days", Do: func(ctx context.Context, run *change.Run) error {
			return s.withVolume(ctx, request.GetVolume(), func(files volume.Volume) error { return s.keep(files, name, run) })
		}})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: plan.Title, Do: func(ctx context.Context, run *change.Run) error {
		if err := s.withVolume(ctx, request.GetVolume(), write); err != nil {
			return err
		}
		undo := &nodekeepv1.ChangeFile{Volume: request.GetVolume(), Path: name, To: &nodekeepv1.ChangeFile_Remove{Remove: true}}
		if exists {
			undo.To = &nodekeepv1.ChangeFile_CopyRunId{CopyRunId: run.ID()}
		}
		run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeFile{ChangeFile: undo}})
		return nil
	}})
	return plan, nil
}

func (s *service) withVolume(ctx context.Context, name string, do func(volume.Volume) error) error {
	files, _, err := s.openVolume(ctx, name)
	if err != nil {
		return err
	}
	defer files.Close()
	return do(files)
}

// keep copies a file for the undo of a run, and removes copies that are too old.
func (s *service) keep(files volume.Volume, name string, run *change.Run) error {
	dir := filepath.Dir(s.copyOf(run.ID()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > copyLifetime {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				slog.Warn("an old copy of a file cannot be removed", "error", err)
			}
		}
	}
	return files.Copy(name, s.copyOf(run.ID()))
}
