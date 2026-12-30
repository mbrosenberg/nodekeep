package agent

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// draftTakeOver describes the app that does the same as a container and the others of its
// project. values are the secrets that it needs.
func (s *service) draftTakeOver(ctx context.Context, name string) (draft apps.Draft, values map[string]string, containers []docker.Container, err error) {
	if containers, err = s.project(ctx, name); err != nil {
		return apps.Draft{}, nil, nil, err
	}
	blueprints := make([]docker.Blueprint, 0, len(containers))
	for _, container := range containers {
		blueprint, err := s.Docker.Blueprint(ctx, container)
		if err != nil {
			return apps.Draft{}, nil, nil, err
		}
		blueprints = append(blueprints, blueprint)
	}
	draft, values, err = apps.FromContainers(cmp.Or(containers[0].Stack, name), blueprints)
	return draft, values, containers, err
}

// project returns a container that nobody manages, with all others of its Compose project.
func (s *service) project(ctx context.Context, name string) ([]docker.Container, error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	_, _, unmanaged, err := s.group(ctx, containers)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(unmanaged, func(c docker.Container) bool { return c.Name == name })
	if i < 0 {
		return nil, fault.Missing("There is no container named %s that nobody manages.", name)
	}
	found := unmanaged[i]
	if found.Stack == "" {
		return []docker.Container{found}, nil
	}
	return slices.DeleteFunc(unmanaged, func(c docker.Container) bool { return c.Stack != found.Stack }), nil
}

// aside is the name of a container while another takes its place.
func aside(name string) string { return name + "-before" }

// setAsideStep stops containers, and frees their names.
func (s *service) setAsideStep(containers []docker.Container) change.Step {
	return change.Step{Title: "Stop the containers from before", Do: func(ctx context.Context, _ *change.Run) error {
		for _, container := range containers {
			if err := s.Docker.Stop(ctx, container.ID); err != nil {
				return err
			}
			if err := s.Docker.Rename(ctx, container.ID, aside(container.Name)); err != nil {
				return err
			}
		}
		return nil
	}, Undo: func(ctx context.Context, run *change.Run) error {
		var failed error
		for _, container := range containers {
			now, err := s.Docker.Named(ctx, container.Name)
			if err != nil || now.ID != container.ID {
				if err := s.Docker.Rename(ctx, container.ID, container.Name); err != nil {
					failed = cmp.Or(failed, err)
					continue
				}
			}
			if runs(container) {
				run.Log("Start " + container.Name)
				failed = cmp.Or(failed, s.Docker.Start(ctx, container.ID))
			}
		}
		return failed
	}}
}

const removeOldTitle = "Remove the containers from before"

func (s *service) removeOldStep(containers []docker.Container) change.Step {
	return change.Step{Title: removeOldTitle, Do: func(ctx context.Context, run *change.Run) error {
		s.removeOld(ctx, run, namesOf(containers))
		return nil
	}}
}

// removeOld removes the containers whose place an app has taken. It works already, so nothing
// here must take it back.
func (s *service) removeOld(ctx context.Context, run *change.Run, names []string) {
	for _, name := range names {
		old, err := s.Docker.Named(ctx, aside(name))
		if err == nil {
			err = s.Docker.Remove(ctx, old.ID)
		}
		if err != nil && !errors.Is(err, docker.ErrNotFound) {
			run.Warn("Nodekeep cannot remove " + aside(name) + ". Remove it under Docker.")
		}
	}
}

// bringOldBack gives containers their names back, and starts those in running.
func (s *service) bringOldBack(ctx context.Context, names, running []string) error {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	var start []docker.Container
	for _, name := range names {
		i := slices.IndexFunc(containers, func(c docker.Container) bool { return c.Name == aside(name) })
		if i >= 0 {
			if err := s.Docker.Rename(ctx, containers[i].ID, name); err != nil {
				return err
			}
		} else if i = slices.IndexFunc(containers, func(c docker.Container) bool { return c.Name == name }); i < 0 {
			continue // Somebody has removed it.
		}
		if slices.Contains(running, name) && !runs(containers[i]) {
			start = append(start, containers[i])
		}
	}
	return s.startAll(ctx, start)
}
