package agent

import (
	"context"
	"errors"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// findUpstream looks for a newer Compose file in the repository of an app. Without a repository, it
// only keeps what is known of the one before, because an undo can lead back there.
func (s *service) findUpstream(ctx context.Context, name string, run *change.Run) error {
	app, _, err := s.Apps.Load(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	known, err := s.upstreamOf(ctx, name)
	if err != nil {
		return err
	}
	if app.Source.Repository == "" {
		if known.From.Repository == "" {
			return nil
		}
		return s.Store.SaveFact(ctx, factUpstream, name, known)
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

// rememberUpstream looks at the repository of an app, so that later scans know what is new there. An
// app that had the name of a new one before can have left something else.
func (s *service) rememberUpstream(name string, isNew bool) change.Step {
	return change.Step{Title: "Remember the Compose file of the repository", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
		var err error
		if isNew {
			err = s.Store.RemoveFact(ctx, factUpstream, name)
		}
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

// upstreamOf returns what the last look at the repository of an app has found.
func (s *service) upstreamOf(ctx context.Context, name string) (apps.Upstream, error) {
	return store.OptionalFact[apps.Upstream](ctx, s.Store, factUpstream, name)
}

// sourceChange returns what is new in the repository of an app, or nil.
func (s *service) sourceChange(ctx context.Context, name string, app apps.App) (*apps.SourceChange, error) {
	upstream, err := s.upstreamOf(ctx, name)
	return upstream.Change(app), err
}
