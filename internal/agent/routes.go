package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

var accessNames = map[string]nodekeepv1.Access{
	platform.AccessGroups:   nodekeepv1.Access_ACCESS_GROUPS,
	platform.AccessEveryone: nodekeepv1.Access_ACCESS_EVERYONE,
	platform.AccessPublic:   nodekeepv1.Access_ACCESS_PUBLIC,
}

func routeToProto(route platform.Route) *nodekeepv1.Route {
	return &nodekeepv1.Route{
		Host: route.Host, App: route.App, Container: route.Container, Port: int32(route.Port), Https: route.Scheme == "https", //nolint:gosec // A port.
		Access: accessNames[route.Access], Groups: route.Groups, Internet: route.Internet,
	}
}

// describeAccess says who can open an address.
func describeAccess(route platform.Route) string {
	who := "Everyone, without a sign-in"
	switch route.Access {
	case platform.AccessGroups:
		who = strings.Join(route.Groups, ", ")
	case platform.AccessEveryone:
		who = "Everyone who has an account"
	}
	if route.Internet {
		return who + ", from the internet too"
	}
	return who + ", at home"
}

// checkRoute reads an address of a request. replaces is the address that it takes the
// place of, or empty for a new one.
func (s *service) checkRoute(ctx context.Context, app string, wanted *nodekeepv1.Route, replaces string) (platform.Route, error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return platform.Route{}, err
	}
	route := platform.Route{
		Host: wanted.GetHost(), App: app, Container: wanted.GetContainer(), Port: int(wanted.GetPort()),
		Groups: slices.Clone(wanted.GetGroups()), Internet: wanted.GetInternet(),
	}
	if wanted.GetHttps() {
		route.Scheme = "https"
	}
	for name, access := range accessNames {
		if access == wanted.GetAccess() {
			route.Access = name
		}
	}
	if err := route.Check(settings); err != nil {
		return platform.Route{}, say(err)
	}
	if route.Host == replaces {
		return route, nil
	}
	if other, _, err := store.Load[platform.Route](ctx, s.Store, platform.KindRoute, route.Host); err == nil {
		return platform.Route{}, change.Refusef("%s leads to %s already.", route.Host, other.Container)
	} else if !errors.Is(err, store.ErrNotFound) {
		return platform.Route{}, err
	}
	return route, nil
}

// saveRouteStep stores an address. refreshStep brings it into effect.
func (s *service) saveRouteStep(user store.User, route platform.Route) change.Step {
	return change.Step{Title: "Save the address", Do: func(ctx context.Context, _ *change.Run) error {
		return store.Save(ctx, s.Store, user.Actor(), platform.KindRoute, route.Host, route)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(store.Remove(ctx, s.Store, user.Actor(), platform.KindRoute, route.Host), s.Platform.Refresh(ctx))
	}}
}

// refreshStep tells Traefik and CoreDNS about all addresses. An undo of an earlier step
// has to do that too.
func (s *service) refreshStep() change.Step {
	return change.Step{Title: "Tell Traefik and CoreDNS", Do: func(ctx context.Context, _ *change.Run) error { return s.Platform.Refresh(ctx) }}
}
