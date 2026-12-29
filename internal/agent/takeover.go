package agent

import (
	"cmp"
	"context"
	"slices"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
)

// takeOver is an app that replaces containers that nobody manages.
type takeOver struct {
	draft      apps.Draft
	values     map[string]string
	containers []docker.Container
}

func (t takeOver) has(container docker.Container) bool {
	return slices.ContainsFunc(t.containers, func(c docker.Container) bool { return c.ID == container.ID })
}

// takeOver describes the app that does the same as a container and the others of its
// project.
func (s *service) takeOver(ctx context.Context, name string) (takeOver, error) {
	containers, err := s.unmanaged(ctx, name)
	if err != nil {
		return takeOver{}, err
	}
	blueprints := make([]docker.Blueprint, 0, len(containers))
	for _, container := range containers {
		blueprint, err := s.Docker.Blueprint(ctx, container)
		if err != nil {
			return takeOver{}, err
		}
		blueprints = append(blueprints, blueprint)
	}
	draft, values, err := s.Apps.FromContainers(ctx, cmp.Or(containers[0].Stack, name), blueprints)
	return takeOver{draft, values, containers}, err
}

// addMissing adds the values whose names are not there yet.
func addMissing(values, more map[string]string) {
	for name, value := range more {
		if _, ok := values[name]; !ok {
			values[name] = value
		}
	}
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
			if container.State == "running" {
				run.Log("Start " + container.Name)
				failed = cmp.Or(failed, s.Docker.Start(ctx, container.ID))
			}
		}
		return failed
	}}
}

func (s *service) removeOldStep(containers []docker.Container) change.Step {
	return change.Step{Title: "Remove the containers from before", Do: func(ctx context.Context, run *change.Run) error {
		for _, container := range containers {
			// The app works already, so this must not take it back.
			if err := s.Docker.Remove(ctx, container.ID); err != nil {
				run.Warn("Nodekeep cannot remove " + aside(container.Name) + ". Remove it under Docker.")
			}
		}
		return nil
	}}
}
