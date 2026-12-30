package agent

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/update"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// factRelease is the newest release of Nodekeep.
	factRelease = "release"
	// followAfter is when the agent looks whether the platform has its version. Before that,
	// whoever has replaced the agent may do so.
	followAfter = time.Minute
	followTitle = "Bring the platform to this version"
)

var versionTopics = []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SETTINGS, nodekeepv1.Topic_TOPIC_SECURITY}

// release is the newest one that Nodekeep has found.
type release struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

func (s *service) registerRelease() {
	s.Changes.Handle("update_nodekeep", s.planUpdate)
	s.Changes.Handle("follow_version", s.planFollow)
}

func followChange(version, backTo string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_FollowVersion{FollowVersion: &nodekeepv1.FollowVersion{Version: version, BackTo: backTo}}}
}

// findRelease looks for a new version of Nodekeep.
func (s *service) findRelease(ctx context.Context, run *change.Run) error {
	newest, err := s.Updater.Newest(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		run.Warn(err.Error())
		return nil
	}
	err = s.Store.SaveFact(ctx, factRelease, "newest", release{newest, time.Now()})
	s.Events.Publish(nodekeepv1.Topic_TOPIC_SETTINGS)
	return err
}

// newerRelease returns the newest release. Its version is empty if it is not newer than the
// one that runs.
func (s *service) newerRelease(ctx context.Context) (release, error) {
	found, err := store.OptionalFact[release](ctx, s.Store, factRelease, "newest")
	if !update.Newer(found.Version, s.Version.Version) {
		found.Version = ""
	}
	return found, err
}

func (s *service) GetRelease(ctx context.Context, _ *connect.Request[nodekeepv1.GetReleaseRequest]) (*connect.Response[nodekeepv1.GetReleaseResponse], error) {
	found, err := s.newerRelease(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetReleaseResponse{Version: s.Version.Version, Newer: found.Version}
	if found.Version != "" {
		response.NotesUrl = s.Updater.Notes(found.Version)
	}
	if !found.At.IsZero() {
		response.CheckTime = timestamppb.New(found.At)
	}
	return connect.NewResponse(response), nil
}

func (s *service) planUpdate(_ context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	now, version := s.Version.Version, c.GetUpdateNodekeep().GetVersion()
	if version == now {
		return nil, change.Nothing("Nodekeep has this version already.")
	}
	if !update.Newer(version, now) {
		return nil, fault.New("Nodekeep can only be updated to a newer version.")
	}
	return &change.Plan{
		Title: "Update Nodekeep to " + version, Locks: networkLocks(), Exclusive: true, Topics: versionTopics,
		Differences: differences([3]string{"Nodekeep", now, version}),
		Downtime:    "This page is not reachable for about a minute. Your apps go on, except for a moment without new connections.",
		OnFailure:   "Nodekeep goes back to version " + now + " by itself.",
		Steps: []change.Step{
			{Title: "Download Nodekeep " + version + ", and check it", Do: func(ctx context.Context, run *change.Run) error {
				return s.Updater.Download(ctx, version, run.Log)
			}},
			{
				Title: "Start the new version", Restarts: true, Disconnects: true, Then: followChange(version, now),
				Unchanged: "Nodekeep " + version + " does not work on this node, so version " + now + " is back. The log of the node says more.",
				Do:        func(ctx context.Context, _ *change.Run) error { return s.Updater.Swap(ctx) },
			},
			{Title: followTitle}, // The new version does it.
		},
	}, nil
}

// planFollow plans what the new version does after an update, or after somebody has replaced
// the agent.
func (s *service) planFollow(_ context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request, now := c.GetFollowVersion(), s.Version.Version
	// Without power, the old version can come back.
	if wanted := request.GetVersion(); wanted != "" && wanted != now {
		return nil, fault.New("Nodekeep has not been replaced.")
	}
	step := change.Step{Title: followTitle, Disconnects: true, Do: func(ctx context.Context, run *change.Run) error {
		for _, service := range platform.Services {
			run.Log("Start " + service.Title)
			if err := s.Platform.Deploy(ctx, service.Name, run.Log); err != nil {
				return err
			}
		}
		return nil
	}}
	plan := &change.Plan{
		Title: "Bring the platform to Nodekeep " + now, Locks: networkLocks(), Exclusive: true, Topics: versionTopics,
		Summary: "Nodekeep " + now + " runs.", OnFailure: "What is done stays. Update Nodekeep again.",
	}
	if before := request.GetBackTo(); before != "" {
		step.Undo = func(ctx context.Context, _ *change.Run) error { return s.Updater.GoBack(ctx) }
		plan.OnFailure = "Nodekeep goes back to version " + before + " by itself."
	}
	plan.Steps = []change.Step{step}
	return plan, nil
}

// FollowVersion brings the platform to the version of the agent, if somebody has replaced
// only the agent. That is also so after an update that has gone back.
func (s *service) FollowVersion(ctx context.Context) error {
	if s.followed || time.Since(s.started) < followAfter || s.Changes.Locked(networkLocks()...) {
		return nil
	}
	service, _ := platform.Find(platform.Nodekeep)
	container, err := s.Docker.Named(ctx, service.Container)
	if errors.Is(err, docker.ErrNotFound) {
		return nil // The setup is not complete.
	}
	if err != nil {
		return err
	}
	// The list has no name for an image that was built once more since.
	detail, err := s.Docker.Inspect(ctx, container.ID)
	if err != nil {
		return err
	}
	if detail.Image == s.Platform.ServerImage() {
		err = s.Updater.CleanUp()
	} else {
		err = s.Changes.Repair(ctx, followChange("", ""))
	}
	if busy(err) {
		return nil
	}
	s.followed = true
	return err
}
