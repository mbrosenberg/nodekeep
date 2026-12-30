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
		// Without this, what is known would be forgotten if GitHub does not answer for long.
		return errors.Join(err, s.Store.SaveFact(ctx, factUpstream, name, known))
	}
	if found.Changed(app) {
		run.Log("The Compose file of " + app.Title + " has changed in " + app.Source.Repository)
	}
	return s.Store.SaveFact(ctx, factUpstream, name, found)
}

// rememberUpstream looks at the repository of a new app, so that later scans know what is new
// there. An app that had the name before can have left something else.
func (s *service) rememberUpstream(name string) change.Step {
	return change.Step{Title: "Remember the Compose file of the repository", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
		err := s.Store.RemoveFact(ctx, factUpstream, name)
		if err == nil {
			err = s.findUpstream(ctx, name, run)
		}
		if err != nil { // The app works. The next scan looks again.
			run.Warn(err.Error())
		}
		return nil
	}}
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
