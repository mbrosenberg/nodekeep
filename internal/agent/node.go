package agent

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	nodeLock = "node"
	// factRunning is what ran before the node has restarted, and factMoved is a movedNode.
	factRunning = "running"
	factMoved   = "moved"
	// returnTimeout is how long the containers may take after a start of the node.
	returnTimeout  = 5 * time.Minute
	returnInterval = 2 * time.Second
)

// movedNode is another address that the node gets for good with its next restart.
type movedNode struct {
	// Boot is the start of the node in which somebody has changed the address.
	Boot      string            `json:"boot"`
	Interface string            `json:"interface"`
	Old       system.Addressing `json:"old"`
	New       system.Addressing `json:"new"`
	// Kept is the configuration of the network from before.
	Kept system.Kept `json:"kept"`
}

// strangeAddress is one that the node has, but that the platform does not know.
type strangeAddress struct {
	address string
	tried   bool
}

func (s *service) registerNode() {
	s.Changes.Handle("restart_node", s.planRestartNode)
	s.Changes.Handle("shut_down_node", s.planShutDownNode)
	s.Changes.Handle("change_node", s.planChangeNode)
	s.Changes.Handle("change_node_address", s.planChangeNodeAddress)
	s.Changes.Handle("add_ssh_key", s.planAddSSHKey)
	s.Changes.Handle("remove_ssh_key", s.planRemoveSSHKey)
	s.Changes.Handle("control_service", s.planControlService)
	s.Changes.Handle("clean_up", s.planCleanUp)
}

func nodePlan(title string) *change.Plan {
	return &change.Plan{Title: title, Locks: []string{nodeLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE}}
}

func (s *service) GetNode(ctx context.Context, _ *connect.Request[nodekeepv1.GetNodeRequest]) (*connect.Response[nodekeepv1.GetNodeResponse], error) {
	name, release := s.Host.Name()
	response := &nodekeepv1.GetNodeResponse{
		HostName: cmp.Or(s.System.Name(), name), Model: s.System.Model(), OperatingSystem: release, Architecture: runtime.GOARCH,
		CpuCount: int32(runtime.NumCPU()), TimeZone: s.System.TimeZone(), //nolint:gosec // No computer has that many.
	}
	response.Kernel, _ = s.Host.Kernel()
	if memory, err := s.Host.Memory(); err == nil {
		response.MemoryBytes = memory.Total
	}
	if started := s.System.Started(); !started.IsZero() {
		response.BootTime = timestamppb.New(started)
	}
	pending, err := optionalFact[debian.Pending](ctx, s.Store, factPending, nodeTarget)
	if err != nil {
		return nil, err
	}
	response.RestartFor = pending.Node
	waiting, err := s.rulesAfterRestart(ctx)
	if err != nil {
		return nil, err
	}
	for _, rule := range waiting {
		response.RestartForRules = append(response.RestartForRules, rule.Title)
	}
	network, err := s.System.Network(ctx)
	if err == nil {
		moved, err := s.movedNode(ctx)
		if err != nil {
			return nil, err
		}
		response.Network = &nodekeepv1.NodeNetwork{Interface: network.Interface, Now: addressingToProto(network.Addressing)}
		if moved != nil {
			response.Network.Now, response.Network.Next = addressingToProto(moved.Old), addressingToProto(moved.New)
		}
		if !network.Changeable() {
			response.Network.Blocked = "Nodekeep does not know the program that sets up the network of this node."
		}
	} else if !errors.Is(err, system.ErrNoNetwork) {
		return nil, err
	}
	users, err := s.System.Users()
	if err != nil {
		return nil, err
	}
	for _, user := range users {
		item := &nodekeepv1.NodeUser{Name: user.Name, Admin: user.Admin}
		for _, key := range user.Keys {
			item.Keys = append(item.Keys, &nodekeepv1.SshKey{Fingerprint: key.Fingerprint, Type: key.Type, Comment: key.Comment})
		}
		response.Users = append(response.Users, item)
	}
	return connect.NewResponse(response), nil
}

// rulesAfterRestart returns the rules of the hardening that only hold after the next
// restart of the node.
func (s *service) rulesAfterRestart(ctx context.Context) ([]hardening.Rule, error) {
	report, err := optionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
	if err != nil {
		return nil, err
	}
	decisions, err := s.decisions(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(hardening.Rules), func(rule hardening.Rule) bool {
		return report.Rules[rule.ID].state(decisions[rule.ID]) != nodekeepv1.HardeningState_HARDENING_STATE_RESTART
	}), nil
}

func (s *service) planRestartNode(ctx context.Context, _ store.User, _ *nodekeepv1.Change) (*change.Plan, error) {
	plan := nodePlan("Restart the node")
	plan.Downtime, plan.Summary = "Nodekeep and all apps are not reachable for a few minutes.", "The node has restarted, and everything runs again."
	return plan, s.addRestart(ctx, plan, false)
}

func (s *service) planShutDownNode(ctx context.Context, _ store.User, _ *nodekeepv1.Change) (*change.Plan, error) {
	plan := nodePlan("Shut down the node")
	plan.Downtime, plan.Summary = "Nodekeep and all apps are not reachable until somebody turns the node on again.", "The node was off, and everything runs again."
	plan.Warnings = []string{"Nodekeep cannot turn the node on. Somebody has to be at the computer, and connect it with the power again."}
	return plan, s.addRestart(ctx, plan, true)
}

// addRestart adds the steps for the end and the next start of the node. A run goes on with
// the second one after it, so their number is always the same.
func (s *service) addRestart(ctx context.Context, plan *change.Plan, off bool) error {
	moved, err := s.movedNode(ctx)
	if err != nil {
		return err
	}
	if moved != nil && !moved.New.Automatic {
		plan.Warnings = append(plan.Warnings, "Afterwards, the node has only the address "+moved.New.Address.Addr().String()+".")
	}
	plan.Exclusive = true
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECURITY, nodekeepv1.Topic_TOPIC_HARDENING)
	plan.OnFailure = "Nothing has to be taken back."
	plan.Steps = []change.Step{
		{Title: plan.Title, Restarts: true, Disconnects: true, Do: func(ctx context.Context, _ *change.Run) error {
			containers, err := s.Docker.List(ctx)
			if err != nil {
				return err
			}
			if err := s.Store.SaveFact(ctx, factRunning, nodeTarget, namesOf(inState(containers, true))); err != nil {
				return err
			}
			return s.System.Restart(ctx, off)
		}},
		{Title: "Wait until everything runs again", Do: s.waitForContainers},
		{Title: "Look at what is different now", Do: func(ctx context.Context, run *change.Run) error {
			waiting, err := s.rulesAfterRestart(ctx)
			if err == nil && len(waiting) > 0 {
				_, err = s.checkHardening(ctx, waiting)
			}
			if err := errors.Join(err, s.saveUpgrades(ctx)); err != nil {
				run.Warn(text.Sentence(err.Error())) // The next scan does the same.
			}
			return ctx.Err()
		}},
	}
	return nil
}

// waitForContainers waits until all containers work that ran before the node has restarted.
func (s *service) waitForContainers(ctx context.Context, run *change.Run) error {
	names, err := optionalFact[[]string](ctx, s.Store, factRunning, nodeTarget)
	if err != nil {
		return err
	}
	for end := time.Now().Add(returnTimeout); ; {
		containers, err := s.Docker.List(ctx) // Docker may still be starting.
		missing := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
			return slices.ContainsFunc(containers, func(c docker.Container) bool {
				return c.Name == name && c.State == "running" && (c.Health == "" || c.Health == "healthy")
			})
		})
		switch {
		case err == nil && len(missing) == 0:
			return nil
		case time.Now().After(end) && err != nil:
			return err
		case time.Now().After(end):
			run.SetSummary("The node runs again, but not " + strings.Join(missing, ", ") + ".")
			return nil
		}
		select {
		case <-time.After(returnInterval):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *service) planChangeNode(_ context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name, zone := strings.TrimSpace(c.GetChangeNode().GetHostName()), c.GetChangeNode().GetTimeZone()
	if err := errors.Join(system.CheckName(name), system.CheckTimeZone(zone)); err != nil {
		return nil, err
	}
	oldName, oldZone := s.System.Name(), s.System.TimeZone()
	plan := nodePlan("Change the node")
	plan.Summary = "The node is called " + name + ", and its time zone is " + zone + "."
	plan.Differences = differences([3]string{"Name", oldName, name}, [3]string{"Time zone", oldZone, zone})
	if name != oldName {
		plan.Steps = append(plan.Steps, change.Step{Title: "Call the node " + name, Do: func(ctx context.Context, _ *change.Run) error { return s.System.SetName(ctx, name) }, Undo: func(ctx context.Context, _ *change.Run) error { return s.System.SetName(ctx, oldName) }})
	}
	if zone != oldZone {
		plan.Steps = append(plan.Steps, change.Step{Title: "Set the time zone", Do: func(ctx context.Context, _ *change.Run) error { return s.System.SetTimeZone(ctx, zone) }, Undo: func(ctx context.Context, _ *change.Run) error { return s.System.SetTimeZone(ctx, oldZone) }})
	}
	if len(plan.Steps) == 0 {
		return nil, fault.New("Nothing would change.")
	}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeNode{ChangeNode: &nodekeepv1.ChangeNode{HostName: oldName, TimeZone: oldZone}}}
	return plan, nil
}

func addressingToProto(a system.Addressing) *nodekeepv1.NodeAddressing {
	view := &nodekeepv1.NodeAddressing{Automatic: a.Automatic}
	if a.Address.IsValid() {
		view.Address = a.Address.String()
	}
	if a.Router.IsValid() {
		view.Router = a.Router.String()
	}
	return view
}

// readAddressing completes what the user has entered with what the network has now.
func readAddressing(a *nodekeepv1.NodeAddressing, now system.Addressing) (system.Addressing, error) {
	if a.GetAutomatic() {
		return system.Addressing{Automatic: true}, nil
	}
	address := strings.TrimSpace(a.GetAddress())
	if !strings.Contains(address, "/") {
		address += "/" + strconv.Itoa(now.Address.Bits())
	}
	wanted := system.Addressing{Router: now.Router}
	var err error
	if wanted.Address, err = netip.ParsePrefix(address); err != nil {
		return wanted, fault.Newf("%q is no address.", a.GetAddress())
	}
	if router := strings.TrimSpace(a.GetRouter()); router != "" {
		if wanted.Router, err = netip.ParseAddr(router); err != nil {
			return wanted, fault.Newf("%q is no address.", router)
		}
	}
	return wanted, wanted.Check()
}

func sameAddressing(a, b system.Addressing) bool {
	return a.Automatic && b.Automatic || a.Automatic == b.Automatic && a.Address == b.Address && a.Router == b.Router
}

func addressTitle(a system.Addressing) string {
	if a.Automatic {
		return "From the router"
	}
	return a.Address.String()
}

// movedNode returns the address that waits for a restart of the node, or nil.
func (s *service) movedNode(ctx context.Context) (*movedNode, error) {
	moved, err := optionalFact[movedNode](ctx, s.Store, factMoved, nodeTarget)
	if err != nil || moved.Boot != s.System.Boot() {
		return nil, err
	}
	return &moved, nil
}

func (s *service) planChangeNodeAddress(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	network, err := s.System.Network(ctx)
	if err != nil {
		return nil, err
	}
	if !network.Changeable() {
		return nil, fault.New("Nodekeep does not know the program that sets up the network of this node.")
	}
	moved, err := s.movedNode(ctx)
	if err != nil {
		return nil, err
	}
	now := network.Addressing
	if moved != nil {
		now = moved.Old
	}
	wanted, err := readAddressing(c.GetChangeNodeAddress().GetAddressing(), now)
	if err != nil {
		return nil, err
	}
	switch same := sameAddressing(now, wanted); {
	case moved == nil && same:
		return nil, fault.New("Nothing would change.")
	case moved != nil && !same:
		return nil, fault.New("The node gets another address with its next restart already. Restart it first, or take that change back.")
	}

	plan := nodePlan("Change the address of the node")
	plan.Locks = append(append(plan.Locks, networkLock), platformLocks()...)
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_NETWORK)
	asChange := func(a system.Addressing) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeNodeAddress{ChangeNodeAddress: &nodekeepv1.ChangeNodeAddress{Addressing: addressingToProto(a)}}}
	}
	if moved != nil {
		return s.planKeepAddress(ctx, user, plan, network, *moved)
	}
	plan.Undo = asChange(now)
	plan.Differences = differences([3]string{"Address", addressTitle(now), addressTitle(wanted)}, [3]string{"Router", now.Router.String(), cmp.Or(addressingToProto(wanted).GetRouter(), now.Router.String())})
	moves := !wanted.Automatic && wanted.Address.Addr() != now.Address.Addr()
	switch {
	case wanted.Automatic:
		plan.Warnings = []string{"After the next restart, the router can give the node another address. Nodekeep then uses that one, but the DNS server and the port forwarding in your router stay as they are."}
		plan.Summary = "After its next restart, the node gets its address from the router."
	case moves:
		plan.Warnings = []string{"Change your router too: it has to tell all devices the DNS server " + wanted.Address.Addr().String() + ", and to forward the ports to this address. The old address works until the next restart."}
		plan.Summary = "The node has the address " + wanted.Address.Addr().String() + ". The old one works until the next restart."
	default:
		plan.Summary = "The node keeps the address " + wanted.Address.Addr().String() + "."
	}
	if moves {
		if err := s.System.CheckFree(ctx, network, wanted.Address.Addr()); err != nil {
			return nil, err
		}
		plan.Steps = append(plan.Steps, change.Step{
			Title: "Use " + wanted.Address.Addr().String() + " next to the address of today",
			Do:    func(ctx context.Context, _ *change.Run) error { return s.System.AddAddress(ctx, network, wanted) },
			Undo: func(ctx context.Context, _ *change.Run) error {
				return s.System.RemoveAddress(ctx, network, wanted.Address)
			},
		})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Keep it after the next restart", Do: func(ctx context.Context, _ *change.Run) error {
		kept, err := s.System.Configure(ctx, network, wanted)
		if err != nil {
			return err
		}
		next := movedNode{Boot: s.System.Boot(), Interface: network.Interface, Old: now, New: wanted, Kept: kept}
		return s.Store.SaveFact(ctx, factMoved, nodeTarget, next)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		moved, err := s.movedNode(ctx)
		if err != nil || moved == nil {
			return err
		}
		return s.keepAddress(ctx, *moved)
	}})
	if moves {
		steps, err := s.addressSteps(ctx, user, now.Address.Addr(), wanted.Address.Addr())
		if err != nil {
			return nil, err
		}
		plan.Steps = append(plan.Steps, steps...)
	}
	return plan, nil
}

// planKeepAddress takes another address back before the node has restarted.
func (s *service) planKeepAddress(ctx context.Context, user store.User, plan *change.Plan, network system.Network, moved movedNode) (*change.Plan, error) {
	plan.Title, plan.Summary = "Keep the address of the node", "The node keeps the address "+moved.Old.Address.Addr().String()+"."
	plan.Differences = differences([3]string{"Address after the next restart", addressTitle(moved.New), addressTitle(moved.Old)})
	moves := !moved.New.Automatic && moved.New.Address.Addr() != moved.Old.Address.Addr()
	if moves {
		steps, err := s.addressSteps(ctx, user, moved.New.Address.Addr(), moved.Old.Address.Addr())
		if err != nil {
			return nil, err
		}
		plan.Steps = steps
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Keep it after the next restart", Do: func(ctx context.Context, _ *change.Run) error {
		if err := s.keepAddress(ctx, moved); err != nil || !moves {
			return err
		}
		return s.System.RemoveAddress(ctx, network, moved.New.Address)
	}})
	return plan, nil
}

func (s *service) keepAddress(ctx context.Context, moved movedNode) error {
	return errors.Join(s.System.Restore(ctx, moved.Interface, moved.Kept, false), s.Store.RemoveFact(ctx, factMoved, nodeTarget))
}

// addressSteps tell the platform about another address of the node, if it uses the old one.
func (s *service) addressSteps(ctx context.Context, user store.User, from, to netip.Addr) ([]change.Step, error) {
	before, err := s.Platform.Settings(ctx)
	if err != nil || before.Address != from.String() {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	after := before
	after.Address = to.String()
	if err := platform.CheckNetwork(&after, routes); err != nil {
		return nil, err
	}
	effects := []change.Step{s.deployStep(platform.CoreDNS), s.refreshStep()}
	steps := append([]change.Step{s.settingsStep(user, before, after, routes, routes, &replacedToken{}, effects)}, effects...)
	return guarded(steps, func(ctx context.Context) error { return s.sameSettings(ctx, before) }), nil
}

// FollowAddress goes back to the address from before if the node does not work with another
// one after a restart, and tells the platform about an address that the router has given.
// It must not run twice at once.
func (s *service) FollowAddress(ctx context.Context) error {
	moved, err := optionalFact[movedNode](ctx, s.Store, factMoved, nodeTarget)
	if err != nil {
		return err
	}
	if moved.Boot == s.System.Boot() {
		return nil
	}
	if moved.Boot != "" {
		if !s.System.WaitForNetwork(ctx, moved.New) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := s.System.Restore(ctx, moved.Interface, moved.Kept, true); err != nil {
				return err
			}
			if err := s.Store.AppendAudit(ctx, store.AuditRecord{
				Actor: change.Recoverer, Action: store.ActionRunEnd, Target: "Change the address of the node", Outcome: store.OutcomeFailure,
				Detail: "The node did not reach the router with " + addressTitle(moved.New) + ". It has its old address again.",
			}); err != nil {
				return err
			}
		}
		if err := s.Store.RemoveFact(ctx, factMoved, nodeTarget); err != nil {
			return err
		}
	}
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return err
	}
	home, err := platform.HomeAddress()
	if settings.Domain == "" || err != nil || platform.HasAddress(settings.Address) {
		s.strange = strangeAddress{}
		return nil //nolint:nilerr // Without a network, there is nothing to follow.
	}
	// The network may only be about to start, so the address has to stay for a while.
	if s.strange.address != home {
		s.strange = strangeAddress{address: home}
		return nil
	}
	if s.strange.tried {
		return nil
	}
	settings.Address = home
	err = s.Changes.Repair(ctx, &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeSettings{ChangeSettings: &nodekeepv1.ChangeSettings{Settings: settingsToProto(settings)}}})
	s.strange.tried = !errors.Is(err, change.ErrBusy)
	return err
}

func (s *service) planAddSSHKey(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	user, err := s.System.User(c.GetAddSshKey().GetUser())
	if err != nil {
		return nil, err
	}
	line := strings.TrimSpace(c.GetAddSshKey().GetPublicKey())
	key, err := system.ParseKey(line)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(user.Keys, func(k system.Key) bool { return k.Fingerprint == key.Fingerprint }) {
		return nil, fault.Newf("%s has this key already.", user.Name)
	}
	plan := nodePlan("Add a key for " + user.Name)
	plan.Summary = "Whoever has the key can sign in as " + user.Name + "."
	plan.Differences = keyDifferences(key, false)
	if user.Admin {
		plan.Warnings = []string{user.Name + " can become root. Whoever has the key can change everything on the node, without a passkey."}
	}
	plan.Steps = []change.Step{{Title: "Let the key sign in as " + user.Name, Do: func(context.Context, *change.Run) error { return s.System.AddKey(user, line) }}}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSshKey{RemoveSshKey: &nodekeepv1.RemoveSshKey{User: user.Name, Fingerprint: key.Fingerprint}}}
	return plan, nil
}

func keyDifferences(key system.Key, gone bool) []*nodekeepv1.Difference {
	name := strings.TrimSpace(key.Type + " " + key.Comment)
	if gone {
		return differences([3]string{"Key", name, ""}, [3]string{"Fingerprint", key.Fingerprint, ""})
	}
	return differences([3]string{"Key", "", name}, [3]string{"Fingerprint", "", key.Fingerprint})
}

func (s *service) planRemoveSSHKey(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	user, err := s.System.User(c.GetRemoveSshKey().GetUser())
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(user.Keys, func(k system.Key) bool { return k.Fingerprint == c.GetRemoveSshKey().GetFingerprint() })
	if i < 0 {
		return nil, fault.Newf("%s does not have this key any more.", user.Name)
	}
	key := user.Keys[i]
	plan := nodePlan("Remove a key of " + user.Name)
	plan.Summary, plan.Differences = "Nobody signs in as "+user.Name+" with this key any more.", keyDifferences(key, true)
	plan.Warnings = []string{"Whoever is signed in with it right now stays so until they sign out."}
	if len(user.Keys) == 1 && s.System.NeedsKey(ctx) {
		plan.Warnings = append(plan.Warnings, "This is the only key of "+user.Name+", who then cannot sign in over SSH any more.")
	}
	plan.Steps = []change.Step{{Title: "Take the key away from " + user.Name, Do: func(_ context.Context, run *change.Run) error {
		line, err := s.System.RemoveKey(user, key.Fingerprint)
		if err != nil {
			return err
		}
		// A key with special options cannot be added here.
		if _, err := system.ParseKey(line); err == nil {
			run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_AddSshKey{AddSshKey: &nodekeepv1.AddSshKey{User: user.Name, PublicKey: line}}})
		}
		return nil
	}}}
	return plan, nil
}

var serviceStates = map[system.State]nodekeepv1.ServiceState{
	system.Failed:   nodekeepv1.ServiceState_SERVICE_STATE_FAILED,
	system.Starting: nodekeepv1.ServiceState_SERVICE_STATE_STARTING,
	system.Running:  nodekeepv1.ServiceState_SERVICE_STATE_RUNNING,
	system.Stopped:  nodekeepv1.ServiceState_SERVICE_STATE_STOPPED,
}

func (s *service) ListServices(ctx context.Context, _ *connect.Request[nodekeepv1.ListServicesRequest]) (*connect.Response[nodekeepv1.ListServicesResponse], error) {
	services, err := s.System.Services(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListServicesResponse{}
	for _, service := range services {
		item := &nodekeepv1.NodeService{
			Name: service.Name, Description: service.Description, State: serviceStates[service.State], MemoryBytes: service.Memory,
			CanRestart: service.CanRestart(), CanStop: service.CanStop(),
		}
		if !service.Since.IsZero() {
			item.Since = timestamppb.New(service.Since)
		}
		response.Services = append(response.Services, item)
	}
	return connect.NewResponse(response), nil
}

func (s *service) planControlService(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	service, err := s.System.Service(ctx, c.GetControlService().GetName())
	if err != nil {
		return nil, err
	}
	control := func(action nodekeepv1.ServiceAction) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_ControlService{ControlService: &nodekeepv1.ControlService{Name: service.Name, Action: action}}}
	}
	step := func(title string, do func(context.Context, system.Service) error) change.Step {
		return change.Step{Title: title, Do: func(ctx context.Context, _ *change.Run) error { return do(ctx, service) }}
	}
	plan := nodePlan("")
	plan.Locks = append(plan.Locks, "service/"+service.Name)
	stopped := service.State == system.Stopped
	switch action := c.GetControlService().GetAction(); {
	case action == nodekeepv1.ServiceAction_SERVICE_ACTION_START && stopped:
		plan.Title, plan.Summary = "Start "+service.Name, service.Name+" runs, and starts with the node."
		plan.Steps = []change.Step{step(plan.Title, s.System.StartService)}
		plan.Steps[0].Undo = func(ctx context.Context, _ *change.Run) error { return s.System.StopService(ctx, service) }
		if service.CanStop() {
			plan.Undo = control(nodekeepv1.ServiceAction_SERVICE_ACTION_STOP)
		}
	case action == nodekeepv1.ServiceAction_SERVICE_ACTION_STOP && service.CanStop() && !stopped:
		plan.Title, plan.Summary = "Stop "+service.Name, service.Name+" does not run any more, also not after a restart of the node."
		plan.Steps = []change.Step{step(plan.Title, s.System.StopService)}
		plan.Undo = control(nodekeepv1.ServiceAction_SERVICE_ACTION_START)
		if service.Name == "ssh" {
			plan.Warnings = []string{"Nobody can sign in at the node over SSH then. If Nodekeep does not work, you need a screen and a keyboard."}
		}
	case action == nodekeepv1.ServiceAction_SERVICE_ACTION_RESTART && service.CanRestart() && !stopped:
		plan.Title, plan.Summary = "Restart "+service.Name, service.Name+" runs again."
		plan.Steps = []change.Step{step(plan.Title, s.System.RestartService)}
		if service.Name == system.Docker {
			plan.Steps[0].Disconnects, plan.Downtime = true, "All containers stop for a moment, with Nodekeep and all apps."
			plan.Locks = append(append(plan.Locks, networkLock), platformLocks()...)
		}
	default:
		return nil, fault.Newf("This is not possible with %s right now.", service.Name)
	}
	return plan, nil
}

func (s *service) GetStorage(ctx context.Context, _ *connect.Request[nodekeepv1.GetStorageRequest]) (*connect.Response[nodekeepv1.GetStorageResponse], error) {
	disks, err := s.System.Disks(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetStorageResponse{}
	for _, disk := range disks {
		item := &nodekeepv1.Disk{Title: disk.Title, Model: disk.Model, SizeBytes: disk.Size, WornPercent: small(disk.Worn), TemperatureCelsius: small(disk.Temperature)}
		if disk.Healthy != nil {
			item.Health = nodekeepv1.DiskHealth_DISK_HEALTH_FAILING
			if *disk.Healthy {
				item.Health = nodekeepv1.DiskHealth_DISK_HEALTH_GOOD
			}
		}
		for _, mount := range disk.Mounts {
			item.Mounts = append(item.Mounts, &nodekeepv1.DiskMount{Path: mount.Path, UsedBytes: mount.Used, TotalBytes: mount.Total})
		}
		response.Disks = append(response.Disks, item)
	}
	rests, err := s.rests(ctx)
	if err != nil {
		return nil, err
	}
	for _, rest := range rests {
		if rest.size > 0 {
			response.Removable = append(response.Removable, &nodekeepv1.StorageUse{Title: rest.title, SizeBytes: rest.size})
		}
	}
	images, err := s.Docker.LayersSize(ctx)
	if err != nil {
		return nil, err
	}
	journal, err := s.System.LogSize(ctx)
	if err != nil {
		return nil, err
	}
	for _, use := range []*nodekeepv1.StorageUse{
		{Title: "Images of the containers", SizeBytes: images},
		{Title: "Nodekeep and its services", SizeBytes: s.System.SizeOf(s.Platform.Dir)},
		{Title: "Log of the node", SizeBytes: journal},
	} {
		if use.GetSizeBytes() > 0 {
			response.Uses = append(response.Uses, use)
		}
	}
	return connect.NewResponse(response), nil
}

func small(number *int) *int32 {
	if number == nil {
		return nil
	}
	value := int32(*number) //nolint:gosec // A percentage or a temperature.
	return &value
}

// rest is something that nobody needs any more.
type rest struct {
	title  string
	size   uint64
	remove func(ctx context.Context) error
}

func (s *service) rests(ctx context.Context) ([]rest, error) {
	images, err := s.images(ctx)
	if err != nil {
		return nil, err
	}
	var unused uint64
	for _, image := range images {
		if !image.needed() {
			unused += image.Own
		}
	}
	builds, err := s.Docker.BuildCache(ctx)
	if err != nil {
		return nil, err
	}
	journal, err := s.System.LogSize(ctx)
	if err != nil {
		return nil, err
	}
	return []rest{
		{"Images that nobody needs", unused, func(ctx context.Context) error {
			return s.removeImages(ctx, func(image usedImage) (bool, error) { return !image.needed(), nil })
		}},
		{"What remains of builds", builds, s.Docker.RemoveBuildCache},
		{"Downloads of installed packages", s.System.Downloads(), s.System.RemoveDownloads},
		{"Log of the node above " + system.KeptLog, system.OldLog(journal), s.System.ShortenLog},
	}, nil
}

func (s *service) planCleanUp(ctx context.Context, _ store.User, _ *nodekeepv1.Change) (*change.Plan, error) {
	rests, err := s.rests(ctx)
	if err != nil {
		return nil, err
	}
	plan := nodePlan("Clean up the node")
	plan.Locks, plan.Topics = append(plan.Locks, imagesLock), append(plan.Topics, nodekeepv1.Topic_TOPIC_DOCKER)
	plan.OnFailure = "What is removed until then stays so."
	var total uint64
	for _, rest := range rests {
		if rest.size == 0 {
			continue
		}
		total += rest.size
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: rest.title, Before: text.Size(rest.size), After: "Removed"})
		plan.Steps = append(plan.Steps, change.Step{Title: "Remove: " + rest.title, Do: func(ctx context.Context, _ *change.Run) error { return rest.remove(ctx) }})
	}
	if len(plan.Steps) == 0 {
		return nil, fault.New("There is nothing to clean up.")
	}
	plan.Summary = "About " + text.Size(total) + " are free again."
	return plan, nil
}
