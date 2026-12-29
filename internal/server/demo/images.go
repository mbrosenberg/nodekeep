package demo

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// newerTags are the latest tags that the synthetic registry has, by image. An
// image that is not listed has no newer one.
var newerTags = map[string]string{
	"demo/budget":  "1.4.3",
	"demo/docs":    "1.8.1",
	"demo/photos":  "2.5.0",
	"demo/traefik": "3.8.3",
}

// localImage is built on the host, so no registry knows it.
const localImage = "demo/nodekeep"

// registryAgo is how long ago the registry was asked when the demo starts.
const registryAgo = 11 * time.Minute

// ImageUpdates implements telemetry.Source.
func (s *Source) ImageUpdates(context.Context) (telemetry.ImageUpdateList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	checked := s.started.Add(-registryAgo).UTC().Truncate(time.Second)
	list := telemetry.ImageUpdateList{Enabled: true, DockerAvailable: true, Updates: []telemetry.ImageUpdate{}, ObservedAt: time.Now().UTC()}
	for _, c := range s.live {
		scope, _ := telemetry.Class(c.stack, c.name())
		update := telemetry.ImageUpdate{
			Image: c.reference(), Stack: c.stack, Service: c.service, ContainerNames: []string{c.name()}, Scope: scope,
			CurrentTag: c.version, Status: telemetry.ImageCurrent, CheckedAt: &checked, Managed: true,
		}
		switch tag, known := newerTags[c.image]; {
		case c.image == localImage:
			update.Status, update.Message = telemetry.ImageFailed, "The registry does not know the image "+c.image+"."
		case known && tag != c.version:
			update.Status, update.AvailableTag, update.UpdateAvailable = telemetry.ImageAvailable, &tag, true
		}
		list.Updates = append(list.Updates, update)
	}
	slices.SortFunc(list.Updates, func(a, b telemetry.ImageUpdate) int {
		return cmp.Or(strings.Compare(a.Stack, b.Stack), strings.Compare(a.Service, b.Service), strings.Compare(a.Image, b.Image))
	})
	return list, nil
}

// ImageUpdate implements telemetry.Source.
func (s *Source) ImageUpdate(_ context.Context, stack, service, tag string) (telemetry.ImageChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change := telemetry.ImageChange{Stack: stack, Service: service, Path: composePath(stack), CommitSHA: s.head.sha, HasRemote: true}
	found := false
	// The services of a stack, in the order of its Compose file.
	position := 0
	for _, live := range s.live {
		if live.stack != stack {
			continue
		}
		found = true
		if live.service == service {
			desired := live.desired()
			if desired.version == tag {
				return telemetry.ImageChange{}, &telemetry.ConflictError{Reason: "The service has this tag already."}
			}
			// Each service takes six lines, and names its image in its second one.
			change.Line = 3 + 6*position
			change.CurrentImage, change.ProposedImage = desired.reference(), desired.image+":"+tag
			return change, nil
		}
		position++
	}
	if !found {
		return telemetry.ImageChange{}, telemetry.ErrNoStack
	}
	return telemetry.ImageChange{}, telemetry.ErrNoService
}

// StartImageUpdate implements operations.Executor.
func (s *Source) StartImageUpdate(ctx context.Context, stack, service, tag, reviewed, actor string) (runs.Run, error) {
	change, err := s.ImageUpdate(ctx, stack, service, tag)
	if err != nil {
		return runs.Run{}, err
	}
	if reviewed != "" && reviewed != change.CommitSHA {
		return runs.Run{}, moved(reviewed, change.CommitSHA)
	}
	run := runs.Run{Kind: runs.KindImageUpdate, Target: stack, Actor: actor, CommitSHA: change.CommitSHA}
	return s.startResult(run, func(_ string, step func(format string, args ...any)) runs.Result {
		step("Changing the image of %s from %s to %s in %s", service, change.CurrentImage, change.ProposedImage, change.Path)
		head := s.commit(stack, service, tag)
		step("Committed the change as %.7s", head.sha)
		step("Publishing %.7s to origin/%s", head.sha, branch)
		step("Applying %s at commit %.7s", stack, head.sha)
		s.apply(stack, step)
		return runs.Result{Summary: fmt.Sprintf("Updated %s/%s to %s at %.7s", stack, service, tag, head.sha), CommitSHA: head.sha}
	})
}

// commit records another tag for the image of a service in the repository, and
// returns the commit that does so.
func (s *Source) commit(stack, service, tag string) commit {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.live {
		if live := &s.live[i]; live.stack == stack && live.service == service {
			// What the repository has changed already stays, such as a memory limit.
			desired := *live.desired()
			desired.version, desired.update, desired.broken = tag, nil, false
			live.update = &desired
		}
	}
	s.head = s.head.next(fmt.Sprintf("Update %s/%s to %s", stack, service, tag))
	return s.head
}
