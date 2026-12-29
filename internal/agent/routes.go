package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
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

// checkRoute reads an address of a request. old is the host that it has today, if it is not
// new.
func (s *service) checkRoute(ctx context.Context, app, old string, wanted *nodekeepv1.Route) (platform.Route, error) {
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
		return platform.Route{}, err
	}
	if route.Host == old {
		return route, nil
	}
	if slices.ContainsFunc(settings.Records, func(r platform.Record) bool { return r.Name == route.Host }) {
		return platform.Route{}, fault.Newf("%s is a name of its own already. Remove it under DNS first.", route.Host)
	}
	if other, _, err := store.Load[platform.Route](ctx, s.Store, platform.KindRoute, route.Host); err == nil {
		return platform.Route{}, fault.Newf("%s leads to %s already.", route.Host, other.Container)
	} else if !errors.Is(err, store.ErrNotFound) {
		return platform.Route{}, err
	}
	return route, nil
}

// replaceRoute stores an address in the place of another one. Each of them can be missing.
func (s *service) replaceRoute(ctx context.Context, user store.User, before, after *platform.Route) error {
	if before != nil && (after == nil || after.Host != before.Host) {
		if err := store.Remove(ctx, s.Store, user.Actor(), platform.KindRoute, before.Host); err != nil {
			return err
		}
	}
	if after == nil {
		return nil
	}
	return store.Save(ctx, s.Store, user.Actor(), platform.KindRoute, after.Host, *after)
}

// routeStep is replaceRoute as a step. refreshStep brings it into effect.
func (s *service) routeStep(title string, user store.User, before, after *platform.Route) change.Step {
	return change.Step{Title: title, Do: func(ctx context.Context, _ *change.Run) error {
		return s.replaceRoute(ctx, user, before, after)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.replaceRoute(ctx, user, after, before), s.Platform.Refresh(ctx))
	}}
}

// refreshStep tells Traefik and CoreDNS about all addresses. An undo of an earlier step
// has to do that too.
func (s *service) refreshStep() change.Step {
	return change.Step{Title: "Tell Traefik and CoreDNS", Do: func(ctx context.Context, _ *change.Run) error { return s.Platform.Refresh(ctx) }}
}

func (s *service) loadRoute(ctx context.Context, host string) (platform.Route, error) {
	route, _, err := store.Load[platform.Route](ctx, s.Store, platform.KindRoute, host)
	if errors.Is(err, store.ErrNotFound) {
		return route, fault.Newf("There is no address %s.", host)
	}
	return route, err
}

func (s *service) planSetRoute(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetRoute()
	var before *platform.Route
	name := request.GetRoute().GetApp()
	if request.GetHost() != "" {
		route, err := s.loadRoute(ctx, request.GetHost())
		if err != nil {
			return nil, err
		}
		before, name = &route, route.App
	}
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	after, err := s.checkRoute(ctx, name, request.GetHost(), request.GetRoute())
	if err != nil {
		return nil, err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, err
	}
	_, definition, err := s.Apps.Define(ctx, name, app.Compose, values)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(definition.Services, func(service apps.Service) bool { return service.Container == after.Container }) {
		return nil, fault.Newf("%s has no container named %s.", app.Title, after.Container)
	}
	return s.planRoute(user, app.Title, before, &after)
}

func (s *service) planRemoveRoute(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	route, err := s.loadRoute(ctx, c.GetRemoveRoute().GetHost())
	if err != nil {
		return nil, err
	}
	return s.planRoute(user, "", &route, nil)
}

// planRoute plans an address in the place of another one. Each of them can be missing.
func (s *service) planRoute(user store.User, app string, before, after *platform.Route) (*change.Plan, error) {
	plan := &change.Plan{Locks: []string{networkLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NETWORK, nodekeepv1.Topic_TOPIC_WORKLOADS}}
	words := func(route *platform.Route) (host, target, access string) {
		if route == nil {
			return "", "", ""
		}
		return route.Host, fmt.Sprintf("%s, port %d", route.Container, route.Port), describeAccess(*route)
	}
	oldHost, oldTarget, oldAccess := words(before)
	host, target, access := words(after)
	for _, item := range [][3]string{{"Address", oldHost, host}, {"Leads to", oldTarget, target}, {"Who can open it", oldAccess, access}} {
		if item[1] != item[2] {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: item[0], Before: item[1], After: item[2]})
		}
	}
	switch {
	case after == nil:
		plan.Title, plan.Summary, plan.Downtime = "Remove "+oldHost, oldHost+" leads nowhere now.", oldHost+" leads nowhere."
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetRoute{SetRoute: &nodekeepv1.SetRoute{Route: routeToProto(*before)}}}
	case before == nil:
		plan.Title, plan.Summary = "Add "+host, host+" leads to "+app+"."
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveRoute{RemoveRoute: &nodekeepv1.RemoveRoute{Host: host}}}
	default:
		if reflect.DeepEqual(before, after) {
			return nil, fault.New("Nothing would change.")
		}
		plan.Title, plan.Summary = "Change "+oldHost, host+" leads to "+app+"."
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetRoute{SetRoute: &nodekeepv1.SetRoute{Host: host, Route: routeToProto(*before)}}}
	}
	if after != nil && after.Internet && after.Access == platform.AccessPublic {
		plan.Warnings = append(plan.Warnings, "Everyone on the internet can open it. Only the app itself protects its data.")
	}
	plan.Steps = guarded([]change.Step{s.routeStep("Save the addresses", user, before, after), s.refreshStep()}, func(ctx context.Context) error {
		if before != nil {
			now, err := s.loadRoute(ctx, oldHost)
			if err == nil && !reflect.DeepEqual(now, *before) {
				err = errNetworkChanged
			}
			if err != nil || after == nil || host == oldHost {
				return err
			}
		}
		_, err := s.checkRoute(ctx, after.App, "", routeToProto(*after))
		return err
	})
	return plan, nil
}
