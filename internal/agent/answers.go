package agent

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
)

// answers remembers how the addresses of apps have answered the last time.
type answers struct {
	mu   sync.Mutex
	last map[string]answer // by host
}

type answer struct {
	app string
	at  time.Time
	// problem says why there is no page. It is empty if there is one.
	problem string
	// again tells that it was the same the time before. An app that has just started needs a
	// moment, and a backup pauses its containers.
	again bool
}

// lasting is the problem if it is more than one of a moment.
func (a answer) lasting() string {
	if !a.again {
		return ""
	}
	return a.problem
}

// byHost says why an address does not answer. It is empty if it does.
func (a *answers) byHost(host string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last[host].lasting()
}

// byApp says why the first address of an app that does not answer does not. It is empty if
// all of them do.
func (a *answers) byApp(app string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, host := range slices.Sorted(maps.Keys(a.last)) {
		if last := a.last[host]; last.app == app && last.lasting() != "" {
			return last.lasting()
		}
	}
	return ""
}

// askAtOnce is how many apps have to make a page at the same time.
const askAtOnce = 4

// checkAnswers asks each address of an app that runs, at its container. Traefik would only
// answer with the sign-in. One that has just answered is left alone for a while.
func (s *service) checkAnswers(ctx context.Context) error {
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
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
	s.answers.mu.Lock()
	before := s.answers.last
	s.answers.mu.Unlock()
	found := make([]answer, len(routes))
	slots := make(chan struct{}, askAtOnce)
	var jobs sync.WaitGroup
	for i, route := range routes {
		last, ok := before[route.Host]
		if ok && last.problem == "" && time.Since(last.at) < s.HoldTime {
			found[i] = last
			continue
		}
		jobs.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			found[i] = answer{app: route.App, at: time.Now()}
			if err := s.Platform.Ask(ctx, route); err != nil {
				found[i].problem, found[i].again = sentenceOf(err), last.problem != ""
			}
		})
	}
	jobs.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	last := map[string]answer{}
	for i, route := range routes {
		last[route.Host] = found[i]
	}
	s.answers.mu.Lock()
	defer s.answers.mu.Unlock()
	s.answers.last = last
	return nil
}
