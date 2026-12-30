package agent

import (
	"context"
	"errors"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// findUpstream looks for a newer Compose file in the repository of an app.
func (s *service) findUpstream(ctx context.Context, name string, run *change.Run) error {
	app, _, err := s.Apps.Load(ctx, name)
	if errors.Is(err, store.ErrNotFound) || err == nil && app.Source.Repository == "" {
		return nil
	}
	if err != nil {
		return err
	}
	known, err := store.OptionalFact[apps.Upstream](ctx, s.Store, factUpstream, name)
	if err != nil {
		return err
	}
	found, err := s.Apps.LookUpstream(ctx, app, known)
	if err != nil {
		return err
	}
	if item := found.Change(app); item != nil {
		run.Log("The Compose file of " + app.Title + " has changed in " + item.Source.Repository)
	}
	return s.Store.SaveFact(ctx, factUpstream, name, found)
}

// changedSources returns the names of the apps whose repository has a newer Compose file.
func (s *service) changedSources(ctx context.Context) (map[string]bool, error) {
	upstreams, err := store.Facts[apps.Upstream](ctx, s.Store, factUpstream)
	if err != nil || len(upstreams) == 0 {
		return nil, err
	}
	known, err := s.Apps.All(ctx)
	changed := map[string]bool{}
	for name, app := range known {
		changed[name] = upstreams[name].Changed(app)
	}
	return changed, err
}

// sourceChange returns what is new in the repository of an app, or nil.
func (s *service) sourceChange(ctx context.Context, name string, app apps.App) (*apps.SourceChange, error) {
	upstream, err := store.OptionalFact[apps.Upstream](ctx, s.Store, factUpstream, name)
	return upstream.Change(app), err
}
