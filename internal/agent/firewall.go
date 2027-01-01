package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/sshd"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	kindFirewall = "firewall"
	// factTally is what the firewall has counted in the last day.
	factTally = "firewall-tally"
	// maxFirewallRules bounds the rules of the user.
	maxFirewallRules = 200
	// maxRefused is how many refused visitors a page shows, and how many attackers.
	maxRefused = 200
	// maxClosing is how many ports a plan names that nobody reaches afterwards.
	maxClosing = 10
	// shortTrials is how many trials of the firewall or the VPN fit into another one. Nobody
	// needs long to see whether a page still loads.
	shortTrials = 3
	// sshPortsLifetime is how long the ports of the SSH server are used if its files stay the
	// same.
	sshPortsLifetime = 15 * time.Minute
	// tallyInterval is how often the tally is written. More often would wear out an SD card.
	tallyInterval = time.Hour
)

// firewallConfig is what the user has decided. The rules that Nodekeep needs are not in it.
type firewallConfig struct {
	On    bool            `json:"on"`
	Rules []firewall.Rule `json:"rules,omitempty"`
	// SparesAttackers tells that nobody is blocked without a rule.
	SparesAttackers bool `json:"sparesAttackers,omitempty"`
}

// firewallState is what the firewall has to do: what the user has decided, and what Nodekeep
// needs.
type firewallState struct {
	firewallConfig
	needed []firewall.Rule
}

func (f firewallState) all() []firewall.Rule { return slices.Concat(f.needed, f.Rules) }

// effective returns the rules that hold. There are none if the firewall is off.
func (f firewallState) effective() []firewall.Rule {
	if !f.On {
		return nil
	}
	return f.all()
}

// reach says from where somebody can reach a port of the node.
func (f firewallState) reach(port uint16, protocol string) nodekeepv1.Reach {
	reach := nodekeepv1.Reach_REACH_CONTAINERS
	if !f.On {
		return nodekeepv1.Reach_REACH_HOME
	}
	for _, rule := range firewall.Admitting(f.all(), port, protocol) {
		reach = max(reach, reachOf(rule.Internet()))
	}
	return reach
}

func (s *service) registerFirewall() {
	s.Changes.Handle("set_firewall", s.planSetFirewall)
	s.Changes.Handle("save_firewall_rule", s.planSaveFirewallRule)
	s.Changes.Handle("remove_firewall_rule", s.planRemoveFirewallRule)
	s.Changes.Handle("set_attacker_blocking", s.planSetAttackerBlocking)
	s.Changes.Handle("unblock_attacker", s.planUnblockAttacker)
	s.Changes.Handle("block_attacker", s.planBlockAttacker)
}

// firewallState returns what the firewall has to do now, without rules that have ended.
func (s *service) firewallState(ctx context.Context) (firewallState, error) {
	config, _, err := store.Optional[firewallConfig](ctx, s.Store, kindFirewall, nodeTarget)
	if err != nil {
		return firewallState{}, err
	}
	config.Rules = slices.DeleteFunc(config.Rules, firewall.Rule.Ended)
	needed, err := s.neededRules(ctx)
	return firewallState{config, needed}, err
}

// neededRules returns the rules without which nobody could use Nodekeep.
func (s *service) neededRules(ctx context.Context) ([]firewall.Rule, error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	ssh, err := s.sshPorts(ctx)
	if err != nil {
		return nil, err
	}
	// Docker leads a container to Traefik past this rule, unless both are in the network that
	// Docker has chosen for the ports of Traefik.
	web := firewall.Rule{ID: "web", Title: "Nodekeep and your apps", Ports: []firewall.Range{{From: 80, To: 80}, {From: 443, To: 443}}, Protocol: "tcp", Source: firewall.Home, Inside: true}
	// Let's Encrypt visits the node from the internet for a certificate with this method.
	if settings.Certificate.Method == choices.CertificateHTTPS || settings.FacesInternet(routes) {
		web.Source = firewall.Everyone
	}
	rules := []firewall.Rule{web, {ID: "dns", Title: "Names at home", Ports: []firewall.Range{{From: 53, To: 53}}, Source: firewall.Home}}
	if len(ssh) > 0 {
		rules = append(rules, firewall.Rule{ID: "ssh", Title: "SSH", Ports: ssh, Protocol: "tcp", Source: firewall.Home, Limited: true})
	}
	visits, err := s.visitRules(ctx, routes)
	return append(rules, visits...), err
}

// visitRules let Traefik, and nobody else, go to the ports of apps that use the network of the node.
// There are none while Docker does not answer, because no container runs then.
func (s *service) visitRules(ctx context.Context, routes []platform.Route) ([]firewall.Rule, error) {
	containers, err := s.Docker.List(ctx)
	if errors.Is(err, docker.ErrUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if routes, err = s.Platform.Situate(ctx, routes, containers); err != nil || !slices.ContainsFunc(routes, func(r platform.Route) bool { return r.OnNode }) {
		return nil, err
	}
	var from []netip.Addr
	for _, container := range containers {
		if container.Name != platform.Traefik {
			continue
		}
		for _, network := range container.Networks {
			from = append(from, slices.DeleteFunc(slices.Clone(network.Addresses), netip.Addr.Is6)...)
		}
	}
	if len(from) == 0 { // Traefik starts at the moment, and FollowNetworks sees when it has an address.
		return nil, nil
	}
	slices.SortFunc(from, netip.Addr.Compare)
	from = slices.Compact(from)
	hosted, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	var rules []firewall.Rule
	for _, route := range routes {
		id, port := "visits"+strconv.Itoa(route.Port), uint16(route.Port) //nolint:gosec // A port.
		if !route.OnNode || slices.ContainsFunc(rules, func(rule firewall.Rule) bool { return rule.ID == id }) {
			continue
		}
		rules = append(rules, firewall.Rule{ID: id, Title: "Visitors of " + targetTitle(route, hosted), Ports: []firewall.Range{{From: port, To: port}}, Protocol: "tcp", Source: firewall.Containers, From: from})
	}
	return rules, nil
}

// sshPorts are the ports of the SSH server when its files were as stamp says.
type sshPorts struct {
	mu    sync.Mutex
	stamp string
	at    time.Time
	ports []firewall.Range
}

// sshPorts returns the ports on which people sign in to the console. There are none if the
// node has no SSH.
func (s *service) sshPorts(ctx context.Context) ([]firewall.Range, error) {
	root := s.Hardening.Root
	if _, err := os.Stat(filepath.Join(root, "/usr/sbin/sshd")); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	files, _ := filepath.Glob(filepath.Join(root, "/etc/ssh/sshd_config.d/*"))
	var stamp strings.Builder
	for _, file := range append(files, filepath.Join(root, "/etc/ssh/sshd_config")) {
		if info, err := os.Stat(file); err == nil {
			fmt.Fprintln(&stamp, file, info.Size(), info.ModTime().UnixNano())
		}
	}
	known := &s.knownSSHPorts
	known.mu.Lock()
	defer known.mu.Unlock()
	if known.stamp == stamp.String() && time.Since(known.at) < sshPortsLifetime {
		return known.ports, nil
	}
	settings, problem := sshd.Settings(ctx, s.Hardening.Runner)
	var numbers []string
	for _, address := range strings.Fields(settings["listenaddress"]) { // Each has a port, which may be its own.
		if _, port, err := net.SplitHostPort(address); err == nil {
			numbers = append(numbers, port)
		}
	}
	if problem != nil { // The files have a mistake, but a server that runs has read them before.
		listeners, err := s.Firewall.Listeners(ctx)
		if err != nil {
			return nil, err
		}
		for _, listener := range listeners {
			if listener.Program == "sshd" {
				numbers = append(numbers, strconv.Itoa(int(listener.Port)))
			}
		}
	}
	ports, err := firewall.ParsePorts(strings.Join(numbers, ","))
	if err == nil && problem == nil {
		known.stamp, known.at, known.ports = stamp.String(), time.Now(), ports
	}
	return ports, err
}

// HoldFirewall brings the firewall in line with the rules and the addresses of today.
func (s *service) HoldFirewall(ctx context.Context) error {
	s.firewallChange.Lock()
	defer s.firewallChange.Unlock()
	state, err := s.firewallState(ctx)
	if err != nil {
		return err
	}
	return s.changeFirewall(ctx, state.On, func() error { return s.Firewall.Hold(ctx, state.effective()) })
}

// refreshNetwork brings the settings and the addresses into effect.
func (s *service) refreshNetwork(ctx context.Context) error {
	err := errors.Join(s.Platform.Refresh(ctx), s.HoldFirewall(ctx))
	// Nothing at home needs the VPN, and the agent tries this again soon.
	if problem := s.holdVPN(ctx); problem != nil {
		slog.Warn("cannot lead the VPN to the address of the node", "error", problem)
	}
	return err
}

// firewallTally is the tally of the firewall in memory.
type firewallTally struct {
	mu sync.Mutex
	firewall.Tally
	loaded bool
	// saved is when the tally was written, and changed tells that the file lacks something.
	saved   time.Time
	changed bool
}

// count adds what read returns to the tally. Nobody else counts in between, because counters that
// are older than the tally would look as if they had begun anew.
func (s *service) count(ctx context.Context, read func(context.Context) (firewall.Counts, error)) (firewall.Tally, error) {
	tally := &s.tally
	tally.mu.Lock()
	defer tally.mu.Unlock()
	if !tally.loaded {
		stored, err := store.OptionalFact[firewall.Tally](ctx, s.Store, factTally, nodeTarget)
		if err != nil {
			return firewall.Tally{}, err
		}
		tally.Tally, tally.loaded, tally.saved = stored, true, time.Now()
	}
	counts, err := read(ctx)
	if err != nil {
		return firewall.Tally{}, err
	}
	next, changed := tally.Add(counts, time.Now())
	tally.Tally, tally.changed = next, tally.changed || changed
	return next, nil
}

// CountFirewall remembers what the firewall has counted since the last time.
func (s *service) CountFirewall(ctx context.Context) error {
	if _, err := s.count(ctx, s.Firewall.Counts); err != nil {
		return err
	}
	s.tally.mu.Lock()
	defer s.tally.mu.Unlock()
	if time.Since(s.tally.saved) < tallyInterval {
		return nil
	}
	return s.saveTally(ctx)
}

// SaveCounts writes what the firewall has counted, before the agent stops.
func (s *service) SaveCounts(ctx context.Context) error {
	s.tally.mu.Lock()
	defer s.tally.mu.Unlock()
	return s.saveTally(ctx)
}

// saveTally needs the lock of the tally.
func (s *service) saveTally(ctx context.Context) error {
	if !s.tally.changed {
		return nil
	}
	if err := s.Store.SaveFact(ctx, factTally, nodeTarget, s.tally.Tally); err != nil {
		return err
	}
	s.tally.changed, s.tally.saved = false, time.Now()
	return nil
}

func (s *service) GetFirewall(ctx context.Context, _ *connect.Request[nodekeepv1.GetFirewallRequest]) (*connect.Response[nodekeepv1.GetFirewallResponse], error) {
	state, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetFirewallResponse{On: state.On, BlocksAttackers: !state.SparesAttackers}
	rules := state.all()
	var (
		seen     firewall.Seen
		tally    firewall.Tally
		problems [3]error
		work     sync.WaitGroup
	)
	work.Go(func() {
		tally, problems[0] = s.count(ctx, func(ctx context.Context) (firewall.Counts, error) {
			var err error
			seen, err = s.Firewall.Seen(ctx)
			return seen.Counts, err
		})
	})
	work.Go(func() { response.Ports, problems[1] = s.openPorts(ctx, state) })
	if !state.On {
		work.Go(func() { response.Others, problems[2] = s.Firewall.Others(ctx) })
	}
	work.Wait()
	if err := errors.Join(problems[:]...); err != nil {
		return nil, err
	}
	now := time.Now()
	today := tally.Today(now)
	response.BlockedToday = today.Refused
	for _, hour := range tally.Day(now) {
		response.BlockedHours = append(response.BlockedHours, &nodekeepv1.BlockedHour{StartTime: timestamppb.New(hour.Start), Connections: hour.Refused})
	}
	for i, rule := range rules {
		item := ruleToProto(rule)
		item.Own, item.ConnectionsToday = i < len(state.needed), today.Connections[rule.ID]
		response.Rules = append(response.Rules, item)
	}
	for _, refused := range seen.Refused[:min(len(seen.Refused), maxRefused)] {
		response.Refused = append(response.Refused, &nodekeepv1.RefusedVisitor{
			Address: refused.Address, Port: uint32(refused.Port), Protocol: protocolNames[refused.Protocol], Attempts: refused.Attempts, LastTime: timestamppb.New(refused.Last),
		})
	}
	for _, attacker := range seen.Attackers[:min(len(seen.Attackers), maxRefused)] {
		kind, host, _ := strings.Cut(attacker.Reason, " ")
		response.Attackers = append(response.Attackers, &nodekeepv1.Attacker{
			Address: attacker.Address.String(), Kind: attackKinds[kind], Host: host, Attempts: attacker.Attempts, EndTime: timestamppb.New(attacker.Until),
		})
	}
	return connect.NewResponse(response), nil
}

// openPorts returns where containers and programs wait for other devices, and which rules
// let somebody reach them.
func (s *service) openPorts(ctx context.Context, state firewallState) ([]*nodekeepv1.OpenPort, error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	listeners, err := s.Firewall.Listeners(ctx)
	if err != nil {
		return nil, err
	}
	rules := state.all()
	var ports []*nodekeepv1.OpenPort
	add := func(owner string, container bool, port uint16, protocol string) {
		item := &nodekeepv1.OpenPort{Owner: owner, Container: container, Port: uint32(port), Protocol: protocolNames[protocol], Reach: state.reach(port, protocol)}
		for _, rule := range firewall.Admitting(rules, port, protocol) {
			item.AllowedBy = append(item.AllowedBy, rule.Title)
		}
		ports = append(ports, item)
	}
	for _, container := range containers {
		for _, port := range container.Ports {
			add(container.Name, true, port.Number, port.Protocol)
		}
	}
	for _, listener := range listeners {
		add(listener.Program, false, listener.Port, listener.Protocol)
	}
	slices.SortFunc(ports, func(a, b *nodekeepv1.OpenPort) int {
		return cmp.Or(cmp.Compare(a.GetPort(), b.GetPort()), cmp.Compare(a.GetProtocol(), b.GetProtocol()), strings.Compare(a.GetOwner(), b.GetOwner()))
	})
	return slices.CompactFunc(ports, func(a, b *nodekeepv1.OpenPort) bool {
		return a.GetPort() == b.GetPort() && a.GetProtocol() == b.GetProtocol() && a.GetOwner() == b.GetOwner()
	}), nil
}

var (
	protocolNames = map[string]nodekeepv1.PortProtocol{"tcp": nodekeepv1.PortProtocol_PORT_PROTOCOL_TCP, "udp": nodekeepv1.PortProtocol_PORT_PROTOCOL_UDP}
	sourceNames   = map[string]nodekeepv1.FirewallSource{
		firewall.Home: nodekeepv1.FirewallSource_FIREWALL_SOURCE_HOME, firewall.Everyone: nodekeepv1.FirewallSource_FIREWALL_SOURCE_EVERYONE, firewall.Containers: nodekeepv1.FirewallSource_FIREWALL_SOURCE_CONTAINERS,
	}
)

func ruleToProto(rule firewall.Rule) *nodekeepv1.FirewallRule {
	item := &nodekeepv1.FirewallRule{
		Id: rule.ID, Title: rule.Title, Block: rule.Block, Ports: firewall.PortsText(rule.Ports), Protocol: protocolNames[rule.Protocol], Source: sourceNames[rule.Source], Limited: rule.Limited,
	}
	if len(rule.From) > 0 {
		item.Source, item.Address = nodekeepv1.FirewallSource_FIREWALL_SOURCE_ADDRESS, "Traefik"
	}
	if item.GetSource() == nodekeepv1.FirewallSource_FIREWALL_SOURCE_UNSPECIFIED {
		item.Source, item.Address = nodekeepv1.FirewallSource_FIREWALL_SOURCE_ADDRESS, rule.Source
	}
	if !rule.Until.IsZero() {
		item.EndTime = timestamppb.New(rule.Until)
	}
	return item
}

// protocolOf returns the name of a protocol, or nothing for all of them.
func protocolOf(protocol nodekeepv1.PortProtocol) string {
	for name, known := range protocolNames {
		if known == protocol {
			return name
		}
	}
	return ""
}

// readRule returns a rule as the user wants it, if it can be.
func readRule(wanted *nodekeepv1.FirewallRule, needed []firewall.Rule) (firewall.Rule, error) {
	rule := firewall.Rule{ID: wanted.GetId(), Title: text.Clean(wanted.GetTitle()), Block: wanted.GetBlock(), Limited: wanted.GetLimited()}
	if rule.Title == "" {
		return rule, fault.New("Enter a name.")
	}
	var err error
	if rule.Ports, err = firewall.ParsePorts(wanted.GetPorts()); err != nil {
		return rule, err
	}
	rule.Protocol = protocolOf(wanted.GetProtocol())
	for name, source := range sourceNames {
		if source == wanted.GetSource() {
			rule.Source = name
		}
	}
	switch {
	case wanted.GetSource() == nodekeepv1.FirewallSource_FIREWALL_SOURCE_ADDRESS:
		if rule.Source, err = firewall.ParseSource(wanted.GetAddress()); err != nil {
			return rule, err
		}
	case rule.Source == "":
		return rule, fault.New("Choose who the rule is about.")
	}
	if wanted.GetEndTime() != nil {
		rule.Until = wanted.GetEndTime().AsTime()
	}
	return rule, rule.Check(needed)
}

func (s *service) planSetFirewall(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	before, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	after := before
	if after.On = c.GetSetFirewall().GetOn(); before.On == after.On {
		return nil, change.ErrNothing
	}
	limits, err := s.losingLimits(ctx)
	if err != nil {
		return nil, err
	}
	plan := &change.Plan{Title: "Turn the firewall off", Summary: "The firewall lets everyone in.", Warnings: append([]string{"Everyone who reaches the node reaches all of its ports."}, limits...)}
	var others []string
	if after.On {
		plan.Title, plan.Summary = "Turn the firewall on", "The firewall lets in what a rule allows, and nothing else."
		if plan.Warnings, err = s.closingPorts(ctx, after); err != nil {
			return nil, err
		}
		if others, err = s.Firewall.Others(ctx); err != nil {
			return nil, err
		}
	}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetFirewall{SetFirewall: &nodekeepv1.SetFirewall{On: before.On}}}
	if len(others) > 0 {
		plan.Undo = nil // Without them, the node would be more open than before.
	}
	if err := s.planFirewall(ctx, user, plan, before, after, after.On); err != nil {
		return nil, err
	}
	for _, other := range others {
		plan.Warnings = append(plan.Warnings, "Nodekeep turns "+other+" off. Its rules do not come along.")
		plan.Steps = append(plan.Steps, change.Step{Title: "Turn off " + other, Do: func(ctx context.Context, _ *change.Run) error {
			return s.Firewall.Turn(ctx, other, false)
		}, Undo: func(ctx context.Context, _ *change.Run) error { return s.Firewall.Turn(ctx, other, true) }})
	}
	return plan, nil
}

// closingPorts says what nobody reaches any more with the firewall.
func (s *service) closingPorts(ctx context.Context, state firewallState) ([]string, error) {
	ports, err := s.openPorts(ctx, state)
	if err != nil {
		return nil, err
	}
	var warnings []string
	for _, port := range ports {
		if len(port.GetAllowedBy()) == 0 {
			warnings = append(warnings, fmt.Sprintf("Nobody reaches port %d of %s any more, unless you allow it.", port.GetPort(), cmp.Or(port.GetOwner(), "a program")))
		}
	}
	if len(warnings) > maxClosing {
		warnings = append(warnings[:maxClosing], text.Count(len(warnings)-maxClosing, "more port closes", "more ports close")+".")
	}
	return warnings, nil
}

func (s *service) planSaveFirewallRule(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	before, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	rule, err := readRule(c.GetSaveFirewallRule().GetRule(), before.needed)
	if err != nil {
		return nil, err
	}
	after := before
	after.Rules = slices.Clone(before.Rules)
	plan := &change.Plan{Summary: "The rule holds."}
	if !before.On {
		plan.Summary = "The rule holds as soon as the firewall is on."
	}
	var old firewall.Rule
	if rule.ID == "" {
		if len(before.Rules) >= maxFirewallRules {
			return nil, fault.Newf("There can be %d rules.", maxFirewallRules)
		}
		rule.ID = change.NewID()
		after.Rules = append(after.Rules, rule)
		plan.Title = "Add the rule " + rule.Title
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveFirewallRule{RemoveFirewallRule: &nodekeepv1.RemoveFirewallRule{Id: rule.ID}}}
	} else {
		i, err := ruleIndex(before.Rules, rule.ID)
		if err != nil {
			return nil, err
		}
		old = before.Rules[i]
		if reflect.DeepEqual(old, rule) {
			return nil, change.ErrNothing
		}
		after.Rules[i] = rule
		plan.Title, plan.Undo = "Change the rule "+old.Title, saveRule(old)
	}
	plan.Differences = ruleDifferences(old, rule)
	if !rule.Block && rule.Source == firewall.Everyone {
		plan.Warnings = []string{"Everyone also means the internet, if your router leads these ports to the node."}
	}
	return plan, s.planFirewall(ctx, user, plan, before, after, before.On && rule.Block)
}

func (s *service) planRemoveFirewallRule(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	before, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	i, err := ruleIndex(before.Rules, c.GetRemoveFirewallRule().GetId())
	if err != nil {
		return nil, err
	}
	old, after := before.Rules[i], before
	after.Rules = slices.Delete(slices.Clone(before.Rules), i, i+1)
	old.ID = "" // The undo adds a new one.
	plan := &change.Plan{Title: "Remove the rule " + old.Title, Summary: "The rule is gone.", Differences: ruleDifferences(old, firewall.Rule{}), Undo: saveRule(old)}
	return plan, s.planFirewall(ctx, user, plan, before, after, false)
}

func saveRule(rule firewall.Rule) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveFirewallRule{SaveFirewallRule: &nodekeepv1.SaveFirewallRule{Rule: ruleToProto(rule)}}}
}

func ruleIndex(rules []firewall.Rule, id string) (int, error) {
	i := slices.IndexFunc(rules, func(rule firewall.Rule) bool { return rule.ID == id })
	if i < 0 {
		return 0, fault.Missing("There is no such rule any more.")
	}
	return i, nil
}

// planFirewall completes the plan for other rules. With trial, they go back by themselves
// unless the user still reaches the node.
func (s *service) planFirewall(ctx context.Context, user store.User, plan *change.Plan, before, after firewallState, trial bool) error {
	if after.On {
		// Rules that cannot become a script are refused before anything happens.
		if err := s.Firewall.Check(ctx, after.all()); err != nil {
			return err
		}
	}
	plan.Locks, plan.Topics = []string{networkLock}, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FIREWALL}

	put := func(ctx context.Context, state firewallState) error {
		s.firewallChange.Lock()
		defer s.firewallChange.Unlock()
		if err := store.Save(ctx, s.Store, user.Actor(), kindFirewall, nodeTarget, state.firewallConfig); err != nil {
			return err
		}
		if err := s.changeFirewall(ctx, state.On, func() error { return s.Firewall.Apply(ctx, state.effective()) }); err != nil {
			return err
		}
		return s.unblockTrusted(ctx, state)
	}
	save := change.Step{Title: "Load the rules", Do: func(ctx context.Context, _ *change.Run) error { return put(ctx, after) }, Undo: func(ctx context.Context, _ *change.Run) error { return put(ctx, before) }}
	if !after.On {
		save.Title = "Save the rules"
	}
	if trial {
		save.Title = "Keep the rules"
		var asking []string
		if !before.On {
			var err error
			if asking, err = s.askingApps(ctx); err != nil {
				return err
			}
			for _, app := range asking {
				plan.Locks = append(plan.Locks, workloadLock(app))
			}
			if len(asking) > 0 {
				plan.Downtime = "The apps that may only connect to some names start again."
			}
		}
		plan.Steps = append(plan.Steps, change.Step{
			Title: "Load the rules, and wait for you", Disconnects: true,
			Do: func(ctx context.Context, run *change.Run) error {
				err := s.changeFirewall(ctx, true, func() error { return s.Firewall.Try(ctx, after.all(), !before.On) })
				if err != nil || len(asking) == 0 {
					return err
				}
				return s.restartAsking(ctx, run, asking)
			},
			Undo: func(ctx context.Context, _ *change.Run) error {
				return errors.Join(s.Firewall.Reset(ctx), s.HoldFirewall(ctx))
			},
			Trial: &change.Trial{Question: "Do this page, your apps, and SSH still work?", Lifetime: s.Trial / shortTrials},
		})
	}
	plan.Steps = append(plan.Steps, save)
	plan.Expect(s.sameFirewall(before))
	return nil
}

// sameFirewall checks that nobody has changed the rules since the plan.
func (s *service) sameFirewall(before firewallState) func(context.Context) error {
	return func(ctx context.Context) error {
		now, err := s.firewallState(ctx)
		if err == nil && !reflect.DeepEqual(now, before) {
			err = errNetworkChanged
		}
		return err
	}
}

func ruleDifferences(before, after firewall.Rule) []*nodekeepv1.Difference {
	words := func(rule firewall.Rule) [6]string {
		if rule.Title == "" {
			return [6]string{}
		}
		all := [6]string{rule.Title, "Allow", cmp.Or(firewall.PortsText(rule.Ports), "all"), "", "", ""}
		if rule.Block {
			all[1] = "Block"
		}
		if rule.Protocol != "" {
			all[2] += " " + strings.ToUpper(rule.Protocol)
		}
		switch rule.Source {
		case firewall.Home:
			all[3] = "Devices at home"
		case firewall.Everyone:
			all[3] = "Everyone"
		case firewall.Containers:
			all[3] = "Containers of this node"
		default:
			all[3] = rule.Source
		}
		if rule.Limited {
			all[4] = firewall.Limit
		}
		if !rule.Until.IsZero() {
			all[5] = text.When(rule.Until)
		}
		return all
	}
	old, new := words(before), words(after)
	var items [][3]string
	for i, label := range []string{"Name", "What it does", "Ports", "Who", "Limit for each address", "Ends"} {
		items = append(items, [3]string{label, old[i], new[i]})
	}
	return differences(items...)
}
