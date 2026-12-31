package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/outgoing"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// maxDestinations bounds what an app with a limit can connect to.
	maxDestinations = 100
	// dnsPort is that of DNS servers. Every app reaches one.
	dnsPort = 53
)

// joining are the networks of others that apps are about to join, by app. The firewall has to
// know them before the containers are there.
type joining struct {
	mu       sync.Mutex
	networks map[string][]string
}

func (j *joining) of(app string) []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.networks[app]
}

// set reports whether something is new.
func (j *joining) set(app string, networks []string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if slices.Equal(j.networks[app], networks) {
		return false
	}
	if j.networks == nil {
		j.networks = map[string][]string{}
	}
	j.networks[app] = networks
	return true
}

func (s *service) registerOutgoing() {
	s.Changes.Handle("set_outgoing", s.planSetOutgoing)
	s.Firewall.Limits, s.Firewall.Addresses = s.limits, s.Names.Addresses
	s.Names.Open, s.Names.Local = s.Firewall.Open, s.Platform.OwnServer
	s.Apps.Joins = func(ctx context.Context, name string, networks []string) error {
		limit, _, err := s.Platform.Outgoing(ctx, name)
		if !s.joining.set(name, networks) || limit == nil || err != nil {
			return err
		}
		return s.HoldFirewall(ctx)
	}
}

// dockerNetworks is who uses the networks of Docker.
type dockerNetworks struct {
	networks   []docker.Network
	containers []docker.Container
	// users are the apps in each network, by its ID. An empty name stands for others.
	users map[string][]string
}

// dockerNetworks finds out which of these apps use which network.
func (s *service) dockerNetworks(ctx context.Context, isApp func(string) bool) (dockerNetworks, error) {
	d := dockerNetworks{users: map[string][]string{}}
	var err error
	if d.containers, err = s.Docker.List(ctx); err != nil {
		return d, err
	}
	if d.networks, err = s.Docker.Networks(ctx); err != nil {
		return d, err
	}
	for _, network := range d.networks {
		var users []string
		use := func(name string) {
			if !isApp(name) {
				name = ""
			}
			if !slices.Contains(users, name) {
				users = append(users, name)
			}
		}
		if platform.OwnsNetwork(network.Name) {
			// Only Traefik or OpenBao is there with the app, and both send nothing through it.
			for _, own := range []string{platform.Network(""), platform.VaultNetwork("")} {
				if app, ok := strings.CutSuffix(network.Name, own); ok && isApp(app) {
					use(app)
				}
			}
			d.users[network.ID] = users
			continue
		}
		if isApp(network.Project) {
			use(network.Project)
		}
		for _, container := range d.containers {
			if slices.ContainsFunc(container.Networks, func(a docker.Attachment) bool { return a.NetworkID == network.ID }) {
				use(container.Stack)
			}
		}
		d.users[network.ID] = users
	}
	return d, nil
}

// free returns the containers of an app that have no network of their own, but use that of the
// node, or the common one of Docker. The firewall cannot tell them apart from others there.
func (d dockerNetworks) free(app string) []string {
	outside := map[string]bool{}
	for _, network := range d.networks {
		outside[network.ID] = network.Interface == "" && network.Name != "none" || network.Name == "bridge"
	}
	is := func(c docker.Container) bool {
		return c.HostNetwork || slices.ContainsFunc(c.Networks, func(a docker.Attachment) bool { return outside[a.NetworkID] })
	}
	var names []string
	for _, container := range d.containers {
		if container.Stack != app {
			continue
		}
		other := slices.IndexFunc(d.containers, func(c docker.Container) bool { return container.NetworkOf != "" && c.ID == container.NetworkOf })
		if is(container) || other >= 0 && is(d.containers[other]) {
			names = append(names, container.Name)
		}
	}
	return names
}

// connected reports whether the container with a name is in a network.
func (d dockerNetworks) connected(name string, network docker.Network) bool {
	return slices.ContainsFunc(d.containers, func(c docker.Container) bool {
		return c.Name == name && slices.ContainsFunc(c.Networks, func(a docker.Attachment) bool { return a.NetworkID == network.ID })
	})
}

// running returns the containers of an app that run.
func (d dockerNetworks) running(app string) []docker.Container {
	return slices.DeleteFunc(inState(d.containers, true), func(c docker.Container) bool { return c.Stack != app })
}

// shared returns the networks in which an app is together with others.
func (d dockerNetworks) shared(app string) []string {
	var names []string
	for _, network := range d.networks {
		if users := d.users[network.ID]; len(users) > 1 && slices.Contains(users, app) && network.Name != "bridge" {
			names = append(names, network.Name)
		}
	}
	return names
}

// atHome returns the networks of an app that do not lead through the node, but directly into the
// home network, such as one with the driver macvlan.
func (d dockerNetworks) atHome(app string) []docker.Network {
	return slices.DeleteFunc(slices.Clone(d.networks), func(network docker.Network) bool {
		return network.Interface != "" || network.Name == "host" || network.Name == "none" || !slices.Contains(d.users[network.ID], app)
	})
}

// limits returns what the firewall has to know about the apps with a limit.
func (s *service) limits(ctx context.Context) (firewall.Limits, error) {
	settings, err := s.Platform.Settings(ctx)
	if errors.Is(err, platform.ErrNoSettings) {
		return firewall.Limits{}, nil
	} else if err != nil {
		return firewall.Limits{}, err
	}
	limits := firewall.Limits{Node: settings.Address, Port: s.Names.Port(), Relay: s.relay.address(), Apps: map[string][]firewall.Destination{}}
	all, err := s.Platform.AllOutgoing(ctx)
	if err != nil || len(all) == 0 {
		return limits, err
	}
	for name, limit := range all {
		limits.Apps[name] = limit.To
	}
	limited := func(name string) bool { _, ok := all[name]; return ok }
	d, err := s.dockerNetworks(ctx, limited)
	if err != nil {
		return limits, err
	}
	for _, item := range d.networks {
		if item.Interface == "" {
			continue
		}
		users := d.users[item.ID]
		for name := range all {
			if slices.Contains(s.joining.of(name), item.Name) && !slices.Contains(users, name) {
				users = append(users, name)
			}
		}
		network := firewall.Network{Interface: item.Interface}
		// The common network of Docker is also that of programs which build images.
		if i := slices.IndexFunc(users, limited); i >= 0 && item.Name != "bridge" {
			network.App, network.Shared = users[i], len(users) > 1
		}
		if network.Shared {
			network.Members = members(item.ID, d.containers, limited)
		}
		limits.Networks = append(limits.Networks, network)
	}
	return limits, nil
}

// members returns who is in a network that several apps share.
func members(network string, containers []docker.Container, limited func(string) bool) []firewall.Member {
	var members []firewall.Member
	for _, container := range containers {
		for _, attachment := range container.Networks {
			if attachment.NetworkID != network || attachment.MAC == "" {
				continue
			}
			for _, address := range attachment.Addresses {
				member := firewall.Member{MAC: attachment.MAC, Address: address}
				if limited(container.Stack) {
					member.App = container.Stack
				}
				members = append(members, member)
			}
		}
	}
	return members
}

// changeFirewall lets the agent answer the DNS questions of apps for as long as one has a
// limit. The rules have to know where, so it begins before do loads them. Without an answer,
// these apps reach no name.
func (s *service) changeFirewall(ctx context.Context, on bool, do func() error) error {
	var problems []error
	if on {
		limits, err := s.Platform.AllOutgoing(ctx)
		if err != nil {
			return err
		}
		if len(limits) > 0 {
			problems = append(problems, s.Names.Serve(true))
		}
	}
	problems = append(problems, do())
	if !s.Firewall.Limiting() {
		problems = append(problems, s.Names.Serve(false))
	}
	return errors.Join(problems...)
}

// FollowNetworks tells Traefik about each new network, whose containers are not at home, and brings
// the firewall in line as soon as an app with a limit is in another network, or Traefik has another
// address for its visits to apps in the network of the node. Until then, a new network is closed.
func (s *service) FollowNetworks(ctx context.Context) error {
	setUp := func() bool {
		_, err := s.Platform.Settings(ctx)
		return !errors.Is(err, platform.ErrNoSettings)
	}
	err := s.Docker.FollowNetworks(ctx, func() {
		if err := s.Platform.HoldHome(ctx); err != nil && ctx.Err() == nil {
			slog.Error("cannot tell Traefik which networks are at home", "error", err)
		}
		if all, err := s.Platform.AllOutgoing(ctx); err == nil && len(all) == 0 && !s.visitsNode(ctx) {
			return
		}
		if err := s.HoldFirewall(ctx); err != nil && ctx.Err() == nil {
			slog.Error("cannot bring the firewall in line with the networks of Docker", "error", err)
		}
	})
	if !setUp() { // The node may not have Docker yet.
		return nil
	}
	return err
}

// visitsNode reports whether an address leads to an app that uses the network of the node. HoldHome
// has looked at the containers just before.
func (s *service) visitsNode(ctx context.Context) bool {
	routes, err := s.Platform.Routes(ctx)
	if err == nil {
		routes, err = s.Platform.Situate(ctx, routes, nil)
	}
	return err != nil || slices.ContainsFunc(routes, func(r platform.Route) bool { return r.OnNode })
}

// WatchOutgoing counts what the apps have connected to since the last time.
func (s *service) WatchOutgoing(ctx context.Context) error {
	s.outgoingRead.Lock()
	defer s.outgoingRead.Unlock()
	noticed, err := s.Firewall.Connections(ctx)
	if err != nil {
		return err
	}
	if len(noticed) == 0 {
		return s.Outgoing.Add(nil, nil)
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return err
	}
	isApp := func(name string) bool { _, ok := all[name]; return ok }
	d, err := s.dockerNetworks(ctx, isApp)
	if err != nil {
		return err
	}
	senders, owners := map[netip.Addr]string{}, map[string]string{}
	for _, container := range d.containers {
		for _, attachment := range container.Networks {
			for _, address := range attachment.Addresses {
				senders[address] = container.Stack
			}
		}
	}
	for _, network := range d.networks {
		if users := d.users[network.ID]; len(users) == 1 {
			owners[network.Interface] = users[0]
		}
	}
	return s.Outgoing.Add(noticed, func(c firewall.Connection) (string, []string) {
		app, ok := senders[c.Source]
		if !ok { // The container is gone already.
			app = owners[c.Interface]
		}
		if !isApp(app) {
			return "", nil
		}
		return app, s.Names.Of(c.Interface, c.Address)
	})
}

// permits reports whether an app with this limit may connect to something. A nil limit stands
// for everything.
func permits(limit *platform.Outgoing, entry outgoing.Entry) bool {
	address, err := netip.ParseAddr(entry.Address)
	return limit == nil || entry.Port == dnsPort || err == nil && slices.ContainsFunc(limit.To, func(d firewall.Destination) bool {
		return d.Covers(entry.Names, address, entry.Port, entry.Protocol)
	})
}

func (s *service) GetOutgoing(ctx context.Context, req *connect.Request[nodekeepv1.GetOutgoingRequest]) (*connect.Response[nodekeepv1.GetOutgoingResponse], error) {
	name := req.Msg.GetApp()
	if _, _, err := s.loadApp(ctx, name); err != nil {
		return nil, err
	}
	limit, _, err := s.Platform.Outgoing(ctx, name)
	if err != nil {
		return nil, err
	}
	config, _, err := store.Optional[firewallConfig](ctx, s.Store, kindFirewall, nodeTarget)
	if err != nil {
		return nil, err
	}
	if err := s.WatchOutgoing(ctx); err != nil {
		slog.Warn("cannot find out what apps connect to", "error", err)
	}
	entries, err := s.Outgoing.Of(name)
	if err != nil {
		return nil, err
	}
	d, err := s.dockerNetworks(ctx, func(other string) bool { return other == name })
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetOutgoingResponse{Outgoing: outgoingToProto(limit), FirewallOn: config.On, FreeContainers: d.free(name)}
	for _, entry := range entries { // The latest come first.
		item := &nodekeepv1.OutgoingConnection{
			Names: entry.Names, Address: entry.Address, Port: uint32(entry.Port), Protocol: protocolNames[entry.Protocol],
			LastTime: timestamppb.New(entry.Last), Allowed: permits(limit, entry),
		}
		i := slices.IndexFunc(response.GetConnections(), func(other *nodekeepv1.OutgoingConnection) bool {
			same := item.Address == other.Address || len(item.Names) > 0 && slices.Equal(item.Names, other.Names)
			return same && item.Port == other.Port && item.Protocol == other.Protocol
		})
		if i >= 0 {
			item = response.Connections[i]
			item.Names = outgoing.Union(item.GetNames(), entry.Names)
		} else {
			response.Connections = append(response.Connections, item)
		}
		if entry.Refused {
			item.Refused = entry.Times
		} else {
			item.Connections = entry.Times
		}
	}
	return connect.NewResponse(response), nil
}

func outgoingToProto(limit *platform.Outgoing) *nodekeepv1.Outgoing {
	if limit == nil {
		return &nodekeepv1.Outgoing{Mode: nodekeepv1.OutgoingMode_OUTGOING_MODE_EVERYTHING}
	}
	item := &nodekeepv1.Outgoing{Mode: nodekeepv1.OutgoingMode_OUTGOING_MODE_NOTHING}
	for _, destination := range limit.To {
		item.Mode = nodekeepv1.OutgoingMode_OUTGOING_MODE_ONLY
		item.Destinations = append(item.Destinations, &nodekeepv1.Destination{To: destination.To, Ports: firewall.PortsText(destination.Ports), Protocol: protocolNames[destination.Protocol]})
	}
	return item
}

// readOutgoing returns a limit as the user wants it, or nil for none.
func readOutgoing(wanted *nodekeepv1.Outgoing) (*platform.Outgoing, error) {
	limit := &platform.Outgoing{To: []firewall.Destination{}}
	switch wanted.GetMode() {
	case nodekeepv1.OutgoingMode_OUTGOING_MODE_EVERYTHING:
		return nil, nil
	case nodekeepv1.OutgoingMode_OUTGOING_MODE_NOTHING:
		return limit, nil
	case nodekeepv1.OutgoingMode_OUTGOING_MODE_ONLY:
	default:
		return nil, fault.New("Choose what the app may connect to.")
	}
	for _, item := range wanted.GetDestinations() {
		destination, err := firewall.ParseDestination(item.GetTo(), item.GetPorts(), protocolOf(item.GetProtocol()))
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(limit.To, func(other firewall.Destination) bool { return reflect.DeepEqual(other, destination) }) {
			limit.To = append(limit.To, destination)
		}
	}
	switch {
	case len(limit.To) == 0:
		return nil, fault.New("Enter what the app may connect to, or choose that it is nothing.")
	case len(limit.To) > maxDestinations:
		return nil, fault.Newf("There can be %d destinations. A name such as *.example.com, or a network, stands for several.", maxDestinations)
	}
	return limit, nil
}

// describeOutgoing says in a line what an app may connect to.
func describeOutgoing(limit *platform.Outgoing) string {
	switch {
	case limit == nil:
		return "Everything"
	case len(limit.To) == 0:
		return "Nothing outside"
	}
	var lines []string
	for _, destination := range limit.To {
		lines = append(lines, destination.To+describePorts(firewall.PortsText(destination.Ports), destination.Protocol))
	}
	return strings.Join(lines, ", ")
}

func describePorts(ports, protocol string) string {
	words := ""
	if ports != "" {
		words = " port " + ports
	}
	if protocol != "" {
		words += " " + strings.ToUpper(protocol)
	}
	return words
}

// closingDestinations says what an app has connected to, but cannot any more with a limit.
func closingDestinations(title string, before, after *platform.Outgoing, entries []outgoing.Entry) []string {
	var closed []string
	for _, entry := range entries {
		if entry.Refused || !permits(before, entry) || permits(after, entry) {
			continue
		}
		port := ""
		if entry.Port != 0 {
			port = fmt.Sprint(entry.Port)
		}
		closed = append(closed, title+" does not reach "+cmp.Or(strings.Join(entry.Names, " or "), entry.Address)+describePorts(port, entry.Protocol)+" any more. It has connected there in the last 30 days.")
	}
	slices.Sort(closed)
	closed = slices.Compact(closed)
	if len(closed) > maxClosing {
		closed = append(closed[:maxClosing], text.Count(len(closed)-maxClosing, "more destination closes", "more destinations close")+".")
	}
	return closed
}

func (s *service) planSetOutgoing(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetSetOutgoing().GetApp()
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	before, saved, err := s.Platform.Outgoing(ctx, name)
	if err != nil {
		return nil, err
	}
	after, err := readOutgoing(c.GetSetOutgoing().GetOutgoing())
	if err != nil {
		return nil, err
	}
	if reflect.DeepEqual(before, after) {
		return nil, change.ErrNothing
	}
	d, err := s.dockerNetworks(ctx, func(other string) bool { return other == name })
	if err != nil {
		return nil, err
	}
	entries, err := s.Outgoing.Of(name)
	if err != nil {
		return nil, err
	}
	state, _, err := store.Optional[firewallConfig](ctx, s.Store, kindFirewall, nodeTarget)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Limit what " + app.Title + " connects to", Summary: "Nodekeep refuses whatever else " + app.Title + " tries to connect to.",
		Differences: differences([3]string{"It may connect to", describeOutgoing(before), describeOutgoing(after)}),
		Warnings:    closingDestinations(app.Title, before, after, entries),
		Locks:       []string{networkLock, workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FIREWALL, nodekeepv1.Topic_TOPIC_WORKLOADS},
		Undo: &nodekeepv1.Change{Change: &nodekeepv1.Change_SetOutgoing{SetOutgoing: &nodekeepv1.SetOutgoing{App: name, Outgoing: outgoingToProto(before)}}},
	}
	if after == nil {
		plan.Title, plan.Summary = "Let "+app.Title+" connect to everything", app.Title+" may connect to everything."
	} else {
		if ok, err := s.Platform.ChoosesGateway(ctx); err != nil {
			return nil, err
		} else if !ok {
			return nil, fault.New("This needs Docker 28 and Docker Compose 2.33.1. Update the packages of the node first.")
		}
		if err := s.planGateway(ctx, plan); err != nil {
			return nil, err
		}
		free, all := d.free(name), slices.DeleteFunc(slices.Clone(d.containers), func(c docker.Container) bool { return c.Stack != name })
		home := d.atHome(name)
		if len(free) > 0 && len(free) == len(all) {
			if len(home) > 0 {
				return nil, fault.Newf("Nodekeep cannot limit %s, because its network %s is directly in the home network.", app.Title, home[0].Name)
			}
			return nil, fault.Newf("Nodekeep cannot limit %s, because it has no network of its own. Remove network_mode from its Compose file first.", app.Title)
		}
		for _, network := range home {
			plan.Warnings = append(plan.Warnings, "The network "+network.Name+" is directly in the home network. Containers there still connect to everything.")
			free = slices.DeleteFunc(free, func(container string) bool { return d.connected(container, network) })
		}
		for _, container := range free {
			plan.Warnings = append(plan.Warnings, container+" has no network of its own. It still connects to everything.")
		}
		for _, network := range d.shared(name) {
			plan.Warnings = append(plan.Warnings, app.Title+" shares the network "+network+" with others. It still reaches them, and they connect to what they want.")
		}
		if !state.On {
			plan.Warnings = append(plan.Warnings, "The firewall is off. The limit holds as soon as you turn it on.")
		}
	}

	// Docker asks for the names, unless the app asks Nodekeep itself. That needs new containers.
	// An app that is stopped gets them when it starts.
	restarts := before.Named() != after.Named() && len(d.running(name)) > 0
	put := func(ctx context.Context, limit *platform.Outgoing) error {
		if err := s.Platform.SaveOutgoing(ctx, user.Actor(), name, limit); err != nil {
			return err
		}
		return s.HoldFirewall(ctx)
	}
	deploy := func(ctx context.Context, run *change.Run) error { return s.Apps.Deploy(ctx, name, app, run.Log) }
	load := change.Step{Title: "Load the rules", Do: func(ctx context.Context, _ *change.Run) error {
		return put(ctx, after)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		err := put(ctx, before)
		if restarts {
			err = errors.Join(err, deploy(ctx, run))
		}
		return err
	}}
	if !state.On {
		load.Title = "Save the limit"
	}
	first := len(plan.Steps)
	plan.Steps = append(plan.Steps, load)
	if restarts {
		plan.Downtime = cmp.Or(plan.Downtime, app.Title+" is not reachable for a few seconds.")
		plan.Steps = append(plan.Steps, change.Step{Title: "Start " + app.Title + " again, and test it", Do: deploy})
		plan.Whole = true
		version := int32(saved) //nolint:gosec // It counts up from one.
		guardAll(plan.Steps[first:], s.repairer(name).guard(func(repair *nodekeepv1.RepairWorkload) { repair.Outgoing = &version }))
	}
	plan.Expect(func(ctx context.Context) error {
		return errors.Join(s.sameApp(ctx, name, version), s.unchanged(platform.KindOutgoing, name, saved, "What "+app.Title+" may connect to")(ctx))
	})
	return plan, nil
}

// askingApps returns the apps that ask the node for the addresses of names, because they may
// only connect to some.
func (s *service) askingApps(ctx context.Context) ([]string, error) {
	limits, err := s.Platform.AllOutgoing(ctx)
	maps.DeleteFunc(limits, func(_ string, limit platform.Outgoing) bool { return !limit.Named() })
	return slices.Sorted(maps.Keys(limits)), err
}

// startAsking starts these apps again after something has changed about the names, if they run.
// One that does not work must not take the whole change back, or keep the others from starting.
// Each of them may take as long as a step that goes back. interrupted is the app whose start was
// interrupted, or empty: that one starts also if none of its containers runs.
func (s *service) startAsking(ctx context.Context, run *change.Run, names []string, interrupted string, start func(ctx context.Context, name string, app apps.App, containers []docker.Container) error) error {
	all, err := s.Apps.All(ctx)
	if err != nil {
		return err
	}
	d, err := s.dockerNetworks(ctx, func(string) bool { return false })
	if err != nil {
		return err
	}
	for _, name := range names {
		app, ok := all[name]
		containers := d.running(name)
		if !ok || len(containers) == 0 && name != interrupted {
			continue
		}
		err := s.waits(name)
		if err == nil {
			ctx, cancel := context.WithTimeout(ctx, change.UndoTimeout)
			err = start(ctx, name, app, containers)
			cancel()
		}
		if err != nil {
			run.Warn(app.Title + " does not start again. " + text.Sentence(err.Error()))
		}
	}
	return ctx.Err()
}

// deployAskingStep brings these apps to another address of the node, which they ask. If the agent
// ends during it, it comes again with the repair of the network.
func (s *service) deployAskingStep(names []string) change.Step {
	return change.Step{Title: "Start the apps that may only connect to some names", Do: func(ctx context.Context, run *change.Run) error {
		return s.eachStart(ctx, startNames, func(interrupted string, begin func(string) error) error {
			return s.startAsking(ctx, run, names, interrupted, func(ctx context.Context, name string, app apps.App, _ []docker.Container) error {
				if err := begin(name); err != nil {
					return err
				}
				return s.Apps.Deploy(ctx, name, app, run.Log)
			})
		})
	}}
}

// restartAsking lets these apps forget the addresses that they know. While the firewall was off,
// nobody has opened them.
func (s *service) restartAsking(ctx context.Context, run *change.Run, names []string) error {
	return s.startAsking(ctx, run, names, "", func(ctx context.Context, name string, _ apps.App, containers []docker.Container) error {
		if err := run.Guard(repairChange(&nodekeepv1.RepairWorkload{Workload: name, Running: namesOf(containers)})); err != nil {
			return err
		}
		// One that uses the network of another has none any more after that has started again.
		slices.SortStableFunc(containers, func(a, b docker.Container) int {
			return cmp.Compare(min(len(a.NetworkOf), 1), min(len(b.NetworkOf), 1))
		})
		var problems []error
		for _, container := range containers {
			problems = append(problems, s.Docker.Restart(ctx, container.ID))
		}
		for _, container := range containers {
			problems = append(problems, s.Docker.WaitHealthy(ctx, container.ID))
		}
		return errors.Join(append(problems, run.Guard(nil))...)
	})
}

// limitStep limits an app that comes back from a backup, before it starts.
func (s *service) limitStep(user store.User, name string, limit *platform.Outgoing) change.Step {
	return change.Step{Title: "Limit what it connects to", Do: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.Platform.SaveOutgoing(ctx, user.Actor(), name, limit), s.HoldFirewall(ctx))
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.Platform.SaveOutgoing(ctx, user.Actor(), name, nil), s.HoldFirewall(ctx))
	}}
}

// planGateway adds the step that starts Traefik anew if it does not have the gateway yet that
// it needs next to an app with a limit. That is so if Docker was too old for it before.
func (s *service) planGateway(ctx context.Context, plan *change.Plan) error {
	if ok, err := s.Platform.ChoosesGateway(ctx); err != nil || !ok {
		return err
	}
	priority, err := s.Docker.GatewayPriority(ctx, platform.Traefik, platform.ControlNetwork)
	if errors.Is(err, docker.ErrNotFound) || err == nil && priority > 0 {
		return nil
	}
	if err != nil {
		return err
	}
	// It comes before all that the plan does to an app, because after an interruption one thing is
	// repaired.
	gateway := s.deployStep(platform.Traefik)
	gateway.Guard = startsService(platform.Traefik)
	plan.Steps = slices.Insert(plan.Steps, 0, gateway)
	plan.Downtime = "All apps and this page are not reachable for a few seconds."
	return nil
}

// forgetOutgoing forgets the limit of an app that is gone, and what it has connected to.
func (s *service) forgetOutgoing(ctx context.Context, user store.User, name string) error {
	return errors.Join(s.Platform.SaveOutgoing(ctx, user.Actor(), name, nil), s.HoldFirewall(ctx), s.Outgoing.Forget(name))
}

// planLimit adds the limit that an app had to the plan for its return.
func (s *service) planLimit(ctx context.Context, user store.User, plan *change.Plan, name, title string, limit *platform.Outgoing) error {
	if limit == nil {
		return nil
	}
	state, _, err := store.Optional[firewallConfig](ctx, s.Store, kindFirewall, nodeTarget)
	if err != nil {
		return err
	}
	if !state.On {
		plan.Warnings = append(plan.Warnings, title+" has a limit for what it connects to. It holds as soon as you turn the firewall on.")
	}
	plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "It may connect to", After: describeOutgoing(limit)})
	if err := s.planGateway(ctx, plan); err != nil {
		return err
	}
	plan.Steps = append(plan.Steps, s.limitStep(user, name, limit))
	return nil
}

// losingLimits says which apps connect to what they want without the firewall.
func (s *service) losingLimits(ctx context.Context) ([]string, error) {
	limits, err := s.Platform.AllOutgoing(ctx)
	if err != nil || len(limits) == 0 {
		return nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	var titles []string
	for _, name := range slices.Sorted(maps.Keys(limits)) {
		if app, ok := all[name]; ok {
			titles = append(titles, app.Title)
		}
	}
	if len(titles) == 0 {
		return nil, nil
	}
	return []string{"Nothing limits any more what these apps connect to: " + strings.Join(titles, ", ") + ". Their limits come back with the firewall."}, nil
}
