package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"go.yaml.in/yaml/v3"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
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
)

// release is the newest one that Nodekeep has found.
type release struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

func (s *service) registerRelease() { s.Changes.Handle("update_nodekeep", s.planUpdate) }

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
	s.Events.Publish(nodekeepv1.Topic_TOPIC_SETTINGS)
	return s.Store.SaveFact(ctx, factRelease, "newest", release{newest, time.Now()})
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

func (s *service) planUpdate(_ context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	version := c.GetUpdateNodekeep().GetVersion()
	plan := &change.Plan{
		Title: "Update Nodekeep to " + version, Locks: networkLocks(), Exclusive: true,
		Topics:  []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SETTINGS, nodekeepv1.Topic_TOPIC_SECURITY},
		Summary: "Nodekeep " + version + " runs.",
	}
	follow := change.Step{Title: "Bring the platform to this version", Disconnects: true, Do: func(ctx context.Context, run *change.Run) error {
		for _, service := range platform.Services {
			run.Log("Start " + service.Title)
			if err := s.Platform.Deploy(ctx, service.Name, run.Log); err != nil {
				return err
			}
		}
		return nil
	}}
	if version == "" {
		// Whoever has replaced the agent has agreed to it.
		plan.Title, plan.Summary, plan.Agreed = "Bring the platform to Nodekeep "+s.Version.Version, "The platform fits the version of Nodekeep.", true
		plan.OnFailure = "What is done stays. Update Nodekeep again."
		plan.Steps = []change.Step{follow}
		return plan, nil
	}
	if user.Subject == change.Recoverer {
		// The new version makes this plan again, to go on with the run. Without power, the old
		// one can come back instead.
		if version != s.Version.Version {
			return nil, fault.New("Nodekeep has not been replaced.")
		}
	} else {
		if version == s.Version.Version {
			return nil, change.Nothing("Nodekeep has this version already.")
		}
		if !update.Newer(version, s.Version.Version) {
			return nil, fault.New("Nodekeep can only be updated to a newer version.")
		}
	}
	follow.Undo = func(ctx context.Context, _ *change.Run) error { return s.Updater.GoBack(ctx) }
	plan.Differences = differences([3]string{"Nodekeep", s.Version.Version, version})
	plan.Downtime = "This page is not reachable for about a minute. Your apps go on, except for a moment without new connections."
	plan.OnFailure = "Nodekeep goes back to version " + s.Version.Version + " by itself."
	plan.Steps = []change.Step{
		{Title: "Download Nodekeep " + version + ", and check it", Do: func(ctx context.Context, run *change.Run) error {
			return s.Updater.Download(ctx, version, run.Log)
		}},
		{
			Title: "Start the new version", Restarts: true, Disconnects: true,
			Unchanged: "Nodekeep " + version + " does not work on this node, so version " + s.Version.Version + " is back. The log of the node says more.",
			Do:        func(ctx context.Context, _ *change.Run) error { return s.Updater.Swap(ctx) },
		},
		follow,
	}
	return plan, nil
}

// followVersion brings the platform to the version of the agent, if somebody has replaced
// only the agent. That is also so after an update that has gone back.
func (s *service) followVersion(ctx context.Context) error {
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
		_, err = s.Changes.Perform(ctx, change.Recoverer, &nodekeepv1.Change{Change: &nodekeepv1.Change_UpdateNodekeep{UpdateNodekeep: &nodekeepv1.UpdateNodekeep{}}})
	}
	if busy(err) {
		return nil
	}
	s.followed = true
	return err
}

// exported are the kinds of documents that the user has made, with their names in the export.
var exported = [][2]string{
	{"settings", platform.KindSettings}, {"apps", platform.KindApp}, {"addresses", platform.KindRoute}, {"services", platform.KindService},
	{"secret_access", platform.KindAccess}, {"firewall", kindFirewall}, {"hardening", kindHardening}, {"accepted_risks", kindAccepted},
	{"backups", backup.Kind}, {"jobs", kindJob}, {"playbooks", kindPlaybook}, {"messages", messages.Kind},
}

// ExportSettings returns what the documents say. None of them has a secret.
func (s *service) ExportSettings(ctx context.Context, _ *connect.Request[nodekeepv1.ExportSettingsRequest]) (*connect.Response[nodekeepv1.ExportSettingsResponse], error) {
	name, _ := s.Host.Name()
	root := &yaml.Node{Kind: yaml.MappingNode, HeadComment: "The settings of " + name + ", without secrets. Nodekeep " + s.Version.Version + " has made this file."}
	add := func(title string, value any) error {
		node := &yaml.Node{}
		if err := node.Encode(value); err != nil {
			return err
		}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: title}, node)
		return nil
	}
	for _, kind := range exported {
		documents, err := s.Store.Documents(ctx, kind[1])
		if err != nil {
			return nil, err
		}
		items := map[string]any{}
		for _, document := range documents {
			var content any
			if err := json.Unmarshal([]byte(document.Content), &content); err != nil {
				return nil, err
			}
			items[document.Name] = content
		}
		if len(items) > 0 {
			if err := add(kind[0], items); err != nil {
				return nil, err
			}
		}
	}
	people, err := s.Platform.People.Users(ctx)
	if err != nil {
		return nil, err
	}
	accounts := map[string]any{}
	for _, person := range people {
		groups := []string{}
		for _, group := range person.Groups {
			groups = append(groups, group.Name)
		}
		slices.Sort(groups)
		accounts[person.Username] = map[string]any{"name": person.DisplayName, "email": person.Email, "groups": groups, "blocked": person.Disabled}
	}
	if err := add("people", accounts); err != nil {
		return nil, err
	}
	var content strings.Builder
	encoder := yaml.NewEncoder(&content)
	encoder.SetIndent(2)
	if err := errors.Join(encoder.Encode(root), encoder.Close()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.ExportSettingsResponse{Content: content.String()}), nil
}
