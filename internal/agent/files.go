package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/volume"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// copyLifetime is how long the copy of a changed file is kept.
	copyLifetime = 30 * 24 * time.Hour
	// maxCopy bounds a file of which a copy is kept.
	maxCopy = 100 << 20
)

var validCopyID = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

func copiesIn(stateDir string) string { return filepath.Join(stateDir, "copies") }

func (s *service) copies() string { return copiesIn(s.Platform.Dir) }

// openVolume opens the files of a volume.
func (s *service) openVolume(ctx context.Context, name string) (volume.Volume, error) {
	found, err := s.findVolume(ctx, name)
	if err != nil {
		return volume.Volume{}, err
	}
	if found.Folder == "" {
		return volume.Volume{}, fault.New("The files of this volume are not on this node.")
	}
	return volume.Open(found.Folder)
}

func (s *service) ListVolumeFiles(ctx context.Context, req *connect.Request[nodekeepv1.ListVolumeFilesRequest]) (*connect.Response[nodekeepv1.ListVolumeFilesResponse], error) {
	files, err := s.openVolume(ctx, req.Msg.GetVolume())
	if err != nil {
		return nil, err
	}
	defer files.Close()
	list, more, err := files.List(req.Msg.GetPath())
	if err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListVolumeFilesResponse{More: more, Containers: namesOf(usersOf(req.Msg.GetVolume(), containers))}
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
	target := c.GetShowFile()
	files, err := s.openVolume(ctx, target.GetVolume())
	if err != nil {
		return nil, err
	}
	defer files.Close()
	if _, exists, err := files.Size(target.GetPath()); err != nil {
		return nil, err
	} else if !exists {
		return nil, fault.Missing("There is no such file.")
	}
	name := path.Base(target.GetPath())
	return &change.Plan{Title: "Show " + name + " of " + target.GetVolume(), Summary: "The file was shown once.", Steps: []change.Step{{Title: "Read the file", Do: func(ctx context.Context, run *change.Run) error {
		return s.withVolume(ctx, target.GetVolume(), func(files volume.Volume) error {
			text, err := files.Text(target.GetPath())
			if err != nil {
				return err
			}
			run.SetResult(change.Result{Label: name, Value: text, Hint: "It disappears after 15 minutes.", File: target, Version: versionOf(text)})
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
func sameFile(files volume.Volume, name, version string) error {
	if version == "" {
		return nil
	}
	text, err := files.Text(name)
	if err == nil && versionOf(text) != version {
		err = fault.New("The file has changed in the meantime. Open it again.")
	}
	return err
}

func (s *service) planChangeFile(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetChangeFile()
	files, err := s.openVolume(ctx, request.GetVolume())
	if err != nil {
		return nil, err
	}
	defer files.Close()
	size, exists, err := files.Size(request.GetPath())
	if err != nil {
		return nil, err
	}
	if err := sameFile(files, request.GetPath(), request.GetVersion()); err != nil {
		return nil, err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	name := strings.Trim(path.Clean("/"+request.GetPath()), "/")
	plan := &change.Plan{Locks: []string{volumeLock(request.GetVolume())}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_DOCKER}}
	for _, user := range inState(usersOf(request.GetVolume(), containers), true) {
		plan.Warnings = append(plan.Warnings, user.Name+" may read the file only when it starts again.")
	}

	var write func(volume.Volume) error
	switch to := request.GetTo().(type) {
	case *nodekeepv1.ChangeFile_Content:
		plan.Title, plan.Summary = "Save "+name+" in "+request.GetVolume(), name+" is saved."
		write = func(files volume.Volume) error { return files.Write(name, bytes.NewReader(to.Content), nil) }
	case *nodekeepv1.ChangeFile_CopyRunId:
		plan.Title, plan.Summary = "Bring back "+name+" in "+request.GetVolume(), name+" is as it was before."
		if !validCopyID.MatchString(to.CopyRunId) {
			return nil, fault.Missing("There is no such copy.")
		}
		kept := filepath.Join(s.copies(), to.CopyRunId)
		if _, err := os.Stat(kept); errors.Is(err, fs.ErrNotExist) {
			return nil, fault.New("The copy of this file was kept for 30 days, and is gone.")
		}
		write = func(files volume.Volume) error {
			content, err := os.Open(kept) //nolint:gosec // The ID has no path in it.
			if err != nil {
				return err
			}
			defer content.Close()
			info, err := content.Stat()
			if err != nil {
				return err
			}
			return files.Write(name, content, info)
		}
	case *nodekeepv1.ChangeFile_Remove:
		if !exists {
			return nil, fault.Missing("There is no such file.")
		}
		plan.Title, plan.Summary = "Remove "+name+" from "+request.GetVolume(), name+" is removed."
		write = func(files volume.Volume) error { return files.Remove(name) }
	default:
		return nil, fault.New("The request does not say what to do with the file.")
	}
	keep := exists && size <= maxCopy
	if exists && !keep {
		plan.Final = true
		plan.Warnings = append(plan.Warnings, "The file is too large to keep a copy of it. Only a backup can bring it back.")
	}
	if keep {
		plan.Steps = append(plan.Steps, change.Step{Title: "Keep a copy for 30 days", Do: func(ctx context.Context, run *change.Run) error {
			return s.withVolume(ctx, request.GetVolume(), func(files volume.Volume) error { return s.keep(files, name, run) })
		}})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: plan.Title, Do: func(ctx context.Context, run *change.Run) error {
		if err := s.withVolume(ctx, request.GetVolume(), func(files volume.Volume) error {
			// Without a copy of a file that is new since the plan, nothing could bring it back.
			if _, now, err := files.Size(name); err != nil {
				return err
			} else if now != exists {
				return fault.New("The file has changed in the meantime. Make the change again.")
			}
			if err := sameFile(files, name, request.GetVersion()); err != nil {
				return err
			}
			return write(files)
		}); err != nil {
			return err
		}
		if exists && !keep {
			return nil
		}
		undo := &nodekeepv1.ChangeFile{Volume: request.GetVolume(), Path: name, To: &nodekeepv1.ChangeFile_Remove{Remove: true}}
		if keep {
			undo.To = &nodekeepv1.ChangeFile_CopyRunId{CopyRunId: run.ID()}
		}
		run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeFile{ChangeFile: undo}})
		return nil
	}})
	return plan, nil
}

func (s *service) withVolume(ctx context.Context, name string, do func(volume.Volume) error) error {
	files, err := s.openVolume(ctx, name)
	if err != nil {
		return err
	}
	defer files.Close()
	return do(files)
}

// keep copies a file for the undo of a run.
func (s *service) keep(files volume.Volume, name string, run *change.Run) error {
	if err := os.MkdirAll(s.copies(), 0o700); err != nil {
		return err
	}
	return files.Copy(name, filepath.Join(s.copies(), run.ID()))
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
