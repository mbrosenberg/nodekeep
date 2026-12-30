package agent

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
)

// answers remembers which addresses of apps did not answer the last time.
type answers struct {
	mu sync.Mutex
	// problems say why, by app.
	problems map[string]string
}

// problem says why an address of an app does not answer. It is empty if all of them do.
func (a *answers) problem(app string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.problems[app]
}

// checkAnswers asks each address of an app that runs, at its container. Traefik would only
// answer with the sign-in.
func (s *service) checkAnswers(ctx context.Context) error {
	routes, err := s.Platform.Routes(ctx)
	if err != nil || len(routes) == 0 {
		return err
	}
	containers, err := s.Docker.List(ctx)
	if errors.Is(err, docker.ErrUnavailable) {
		return nil // That is a problem of its own.
	}
	if err != nil {
		return err
	}
	routes = slices.DeleteFunc(routes, func(route platform.Route) bool {
		return s.Changes.Locked(workloadLock(route.App)) || !slices.ContainsFunc(containers, func(c docker.Container) bool { return c.Name == route.Container && c.Works() })
	})
	found := make([]string, len(routes))
	var jobs sync.WaitGroup
	for i, route := range routes {
		jobs.Go(func() {
			if err := s.Platform.Ask(ctx, route); err != nil {
				found[i] = sentenceOf(err)
			}
		})
	}
	jobs.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	problems := map[string]string{}
	for i, route := range routes {
		if found[i] != "" && problems[route.App] == "" {
			problems[route.App] = found[i]
		}
	}
	s.answers.mu.Lock()
	defer s.answers.mu.Unlock()
	s.answers.problems = problems
	return nil
}
