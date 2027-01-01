package agent

import (
	"context"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// answers remembers how the addresses of apps and devices have answered the last time.
type answers struct {
	mu   sync.Mutex
	last map[string]answer // by host
}

type answer struct {
	app string // empty for a device
	// place is where the address led. It can lead somewhere else by now.
	place string
	at    time.Time
	// problem says why there is no page. It is empty if there is one.
	problem string
	// again tells that it was the same the time before. An app that has just started needs a
	// moment, and a backup pauses its containers.
	again bool
	// took is how long the last page took. Nobody knows it for one that has not had any.
	took time.Duration
}

// lasting is the problem if it is more than one of a moment.
func (a answer) lasting() string {
	if !a.again {
		return ""
	}
	return a.problem
}

// of returns the last answer of an address. It is empty if nobody has asked yet where it leads now.
func (a *answers) of(route platform.Route) answer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return lastOf(a.last, route)
}

// lastOf returns the last answer of the place to which an address leads now, or an empty one.
func lastOf(last map[string]answer, route platform.Route) answer {
	if last := last[route.Host]; last.place == route.Place() {
		return last
	}
	return answer{}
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

// checkDevice looks at a device. One that had a page the last time is not asked for it again, because
// that would keep its disks awake.
func (s *service) checkDevice(ctx context.Context, route platform.Route, home []netip.Prefix, hadPage bool) error {
	if err := s.Platform.WatchDevice(ctx, route, home); err != nil || hadPage {
		return err
	}
	return s.Platform.Ask(ctx, route)
}

// checkAnswers asks each address of an app that runs, at its container. Traefik would only
// answer with the sign-in. One that has just answered is left alone for a while. It looks at each
// device, because Traefik cannot compare the certificates of all of them.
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
	if routes, err = s.Platform.Situate(ctx, routes, containers); err != nil {
		return err
	}
	if err := s.Platform.ForgetCertificates(ctx, routes); err != nil {
		return err
	}
	routes = slices.DeleteFunc(routes, func(route platform.Route) bool {
		return route.Device == nil && (s.Changes.Locked(workloadLock(route.App)) || !slices.ContainsFunc(containers, func(c docker.Container) bool { return c.Name == route.Container && c.Works() }))
	})
	devices := slices.ContainsFunc(routes, func(route platform.Route) bool { return route.Device != nil })
	var home []netip.Prefix
	if devices {
		if home, err = s.Platform.Home(ctx); err != nil {
			return err
		}
	}
	s.answers.mu.Lock()
	before := s.answers.last
	s.answers.mu.Unlock()
	found := make([]answer, len(routes))
	slots := make(chan struct{}, askAtOnce)
	var jobs sync.WaitGroup
	for i, route := range routes {
		last := lastOf(before, route)
		hadPage := last.place != "" && last.problem == ""
		if hadPage && time.Since(last.at) < s.HoldTime && route.Device == nil {
			found[i] = last
			continue
		}
		jobs.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			found[i] = answer{app: route.App, place: route.Place(), at: time.Now()}
			var err error
			asked := time.Now()
			if route.Device != nil {
				err = s.checkDevice(ctx, route, home, hadPage)
			} else {
				err = s.Platform.Ask(ctx, route)
			}
			if err != nil {
				found[i].problem, found[i].again = sentenceOf(err), last.problem != ""
			} else if found[i].took = last.took; !hadPage || route.Device == nil {
				found[i].took = time.Since(asked)
			}
		})
	}
	jobs.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	last, news := map[string]answer{}, false
	for i, route := range routes {
		last[route.Host] = found[i]
		then := lastOf(before, route)
		news = news || found[i].problem != then.problem || found[i].took > 0 && then.took == 0 || found[i].again != then.again
	}
	if devices { // One can have another certificate than a minute ago.
		if err := s.Platform.HoldHome(ctx); err != nil {
			return err
		}
	}
	if news {
		defer s.Events.Publish(nodekeepv1.Topic_TOPIC_NETWORK)
	}
	s.answers.mu.Lock()
	defer s.answers.mu.Unlock()
	s.answers.last = last
	return nil
}
