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
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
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

// openWarnings warns of an address at which Nodekeep does not ask for a sign-in.
func openWarnings(route platform.Route) []string {
	switch {
	case route.Device != nil && route.Open() && route.Internet:
		return []string{"Danger: everyone on the internet can open " + route.Title() + ", and nobody asks for a sign-in. Whoever finds a gap in it is in your home network."}
	case route.Open() && route.Internet:
		return []string{"Everyone on the internet can open it. Only the app itself protects its data."}
	case route.LeavesSignIn():
		return []string{"Nodekeep does not ask for a sign-in there. Only the app itself protects its data."}
	}
	return nil
}

// lostAddresses warns if an app gets a Compose file without an address of today that its file has
// now. An older file can have the one from before.
func lostAddresses(routes []platform.Route, before, after string) []string {
	var warnings []string
	for _, route := range routes {
		if strings.Contains(before, route.Host) && !strings.Contains(after, route.Host) {
			warnings = append(warnings, "Its compose.yaml does not have the address "+route.Host+" any more. If the app needs to know its address, change it there.")
		}
	}
	return warnings
}

func routeToProto(route platform.Route) *nodekeepv1.Route {
	return &nodekeepv1.Route{
		Device: homeDeviceToProto(route.Device),
		Host:   route.Host, App: route.App, Container: route.Container, Port: int32(route.Port), Https: route.Scheme == "https", //nolint:gosec // A port.
		Access: accessNames[route.Access], Groups: route.Groups, Internet: route.Internet, AppSignsIn: route.LeavesSignIn(),
	}
}

// describeAccess says who can open an address.
func describeAccess(route platform.Route) string {
	who := "Everyone, without a sign-in"
	if route.Access != platform.AccessPublic {
		who = describeSignOn([]platform.Route{route})
	}
	if route.LeavesSignIn() {
		who += ", after a sign-in at the app"
	}
	if route.Internet {
		return who + ", from the internet too"
	}
	return who + ", at home"
}

// readRoute reads an address of a request, without a look at whether it can be.
func readRoute(app string, wanted *nodekeepv1.Route) platform.Route {
	route := platform.Route{
		Host: wanted.GetHost(), App: app, Container: wanted.GetContainer(), Port: int(wanted.GetPort()),
		Groups: slices.Clone(wanted.GetGroups()), Internet: wanted.GetInternet(),
	}
	if wanted.GetDevice() != nil {
		route.App, route.Container, route.Device = "", "", readDevice(wanted.GetDevice())
	}
	if wanted.GetHttps() {
		route.Scheme = "https"
	}
	for name, access := range accessNames {
		if access == wanted.GetAccess() {
			route.Access = name
		}
	}
	return route
}

// checkRoute reads an address of a request, and checks it. old is the host that it has today, if it
// is not new.
func (s *service) checkRoute(ctx context.Context, app, old string, wanted *nodekeepv1.Route) (platform.Route, error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return platform.Route{}, err
	}
	signOn, _, err := s.Platform.SignOn(ctx, app)
	if err != nil {
		return platform.Route{}, err
	}
	route := readRoute(app, wanted)
	// Nobody would see this choice without a single sign-on, and a later one would open the address.
	route.SignOn, route.AppSignsIn = signOn != nil, wanted.GetAppSignsIn() && signOn != nil
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return platform.Route{}, err
	}
	routes = append(slices.DeleteFunc(routes, func(r platform.Route) bool { return r.Host == old }), route)
	if err := platform.CheckNetwork(&settings, routes); err != nil {
		return platform.Route{}, err
	}
	route = routes[len(routes)-1]
	return route, s.checkGroups(ctx, route)
}

// checkGroups checks that the groups of an address exist. Otherwise, a later group with the
// same name could open it.
func (s *service) checkGroups(ctx context.Context, route platform.Route) error {
	if route.Access != platform.AccessGroups {
		return nil
	}
	groups, err := s.Platform.People.Groups(ctx)
	if err != nil {
		return err
	}
	_, err = directory{groups: groups}.ids(route.Groups)
	return err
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
		return errors.Join(s.replaceRoute(ctx, user, after, before), s.refreshNetwork(ctx))
	}}
}

// refreshStep tells the platform about all addresses. An undo of an earlier step
// has to do that too.
func (s *service) refreshStep() change.Step {
	return change.Step{Title: "Tell Traefik, CoreDNS, Pocket ID, and the firewall", Do: func(ctx context.Context, _ *change.Run) error { return s.refreshNetwork(ctx) }}
}

// joinStep brings a container that runs already into the network in which Traefik reaches
// its app. Others join it when they start.
func (s *service) joinStep(route platform.Route) change.Step {
	return change.Step{Title: "Connect " + route.Container + " with Traefik", Do: func(ctx context.Context, _ *change.Run) error {
		networks, err := s.Docker.NetworksOf(ctx, route.Container)
		if errors.Is(err, docker.ErrNotFound) {
			return nil
		}
		if network := platform.Network(route.App); err == nil && !slices.Contains(networks, network) {
			err = s.Docker.Join(ctx, network, route.Container, platform.Alias(route.Container))
		}
		return err
	}}
}

func (s *service) loadRoute(ctx context.Context, host string) (platform.Route, error) {
	route, err := s.Platform.Route(ctx, host)
	if errors.Is(err, store.ErrNotFound) {
		return route, fault.Missing("There is no address %s.", host)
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
	device := request.GetRoute().GetDevice() != nil
	if before != nil && (before.Device != nil) != device {
		return nil, fault.Newf("%s leads to %s. Remove it first to use the name for something else.", before.Host, map[bool]string{true: "an app", false: "a device"}[device])
	}
	if device {
		return s.planSetDevice(ctx, user, before, request)
	}
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	after, err := s.checkRoute(ctx, name, request.GetHost(), request.GetRoute())
	if err != nil {
		return nil, err
	}
	definition, err := s.Apps.Definition(ctx, name, app)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(definition.Services, func(service apps.Service) bool { return service.Container == after.Container })
	if i < 0 {
		return nil, fault.Newf("%s has no container named %s.", app.Title, after.Container)
	}
	if err := s.checkTarget(ctx, definition.Services[i], after.Port); err != nil {
		return nil, err
	}
	plan, err := s.planRoute(user, app.Title, before, &after)
	if err != nil {
		return nil, err
	}
	plan.Locks = append(plan.Locks, workloadLock(name))
	if before != nil && before.Host != after.Host && strings.Contains(app.Compose, before.Host) {
		plan.Warnings = append(plan.Warnings, app.Title+" still has the address "+before.Host+" in its compose.yaml. Change it there too.")
	}
	if definition.Services[i].Joins() && (before == nil || before.Container != after.Container) {
		plan.Steps = append(plan.Steps, s.joinStep(after))
	}
	plan.Expect(func(ctx context.Context) error {
		return errors.Join(s.sameApp(ctx, name, version), s.sameSettings(ctx, settings))
	})
	return plan, nil
}

func (s *service) planRemoveRoute(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	route, err := s.loadRoute(ctx, c.GetRemoveRoute().GetHost())
	if err != nil {
		return nil, err
	}
	plan, err := s.planRoute(user, "", &route, nil)
	if err == nil {
		plan.About = []store.Subject{change.Subject(aboutRoute, route.Host)}
		if route.App != "" {
			plan.About = append(plan.About, change.Subject(aboutWorkload, route.App))
		}
	}
	return plan, err
}

// planRoute plans an address in the place of another one. Each of them can be missing.
func (s *service) planRoute(user store.User, app string, before, after *platform.Route) (*change.Plan, error) {
	plan := &change.Plan{Locks: []string{networkLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NETWORK, nodekeepv1.Topic_TOPIC_WORKLOADS}}
	words := func(route *platform.Route) (host, target, access string) {
		if route == nil {
			return "", "", ""
		}
		target = fmt.Sprintf("%s, port %d", route.Target(), route.Port)
		if route.Scheme == "https" {
			target += ", with HTTPS"
		}
		return route.Host, target, describeAccess(*route)
	}
	oldHost, oldTarget, oldAccess := words(before)
	host, target, access := words(after)
	plan.Differences = differences([3]string{"Address", oldHost, host}, [3]string{"Leads to", oldTarget, target}, [3]string{"Who can open it", oldAccess, access})
	plan.Differences = append(plan.Differences, deviceDifferences(before, after)...)
	switch {
	case after == nil:
		plan.Title, plan.Summary, plan.Downtime = "Remove "+oldHost, oldHost+" leads nowhere now.", oldHost+" leads nowhere."
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetRoute{SetRoute: &nodekeepv1.SetRoute{Route: routeToProto(*before)}}}
	case before == nil:
		plan.Title, plan.Summary = "Add "+host, host+" leads to "+app+"."
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveRoute{RemoveRoute: &nodekeepv1.RemoveRoute{Host: host}}}
	default:
		if reflect.DeepEqual(before, after) {
			return nil, change.ErrNothing
		}
		plan.Title, plan.Summary = "Change "+oldHost, host+" leads to "+app+"."
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetRoute{SetRoute: &nodekeepv1.SetRoute{Host: host, Route: routeToProto(*before)}}}
	}
	if after != nil {
		plan.Warnings = append(plan.Warnings, openWarnings(*after)...)
	}
	plan.Steps = []change.Step{s.routeStep("Save the addresses", user, before, after), s.refreshStep()}
	plan.Expect(func(ctx context.Context) error {
		if before != nil {
			now, err := s.loadRoute(ctx, oldHost)
			if err == nil && !reflect.DeepEqual(now, *before) {
				err = errNetworkChanged
			}
			if err != nil || after == nil {
				return err
			}
			if host == oldHost {
				return s.checkGroups(ctx, *after)
			}
		}
		_, err := s.checkRoute(ctx, after.App, "", routeToProto(*after))
		return err
	})
	return plan, nil
}
