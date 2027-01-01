package agent

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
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
	// Added tells that the node has New already, next to Old, but only until its restart.
	Added bool `json:"added"`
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
	s.Changes.Handle("clean_up", s.planCleanUp)
}

// networkPlan is for a change that ends the connections of the whole platform.
func networkPlan(title string) *change.Plan {
	plan := nodePlan(title)
	plan.Locks = networkLocks(plan.Locks...)
	return plan
}

func nodePlan(title string) *change.Plan {
	return &change.Plan{Title: title, Locks: []string{nodeLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE}}
}

// nodeName returns what the node is called. Without the file of Debian, the kernel knows it.
func (s *service) nodeName() string {
	name, _ := s.Host.Name()
	return cmp.Or(s.System.Name(), name)
}

func (s *service) GetNode(ctx context.Context, _ *connect.Request[nodekeepv1.GetNodeRequest]) (*connect.Response[nodekeepv1.GetNodeResponse], error) {
	_, release := s.Host.Name()
	response := &nodekeepv1.GetNodeResponse{
		HostName: s.nodeName(), Model: s.System.Model(), OperatingSystem: release, Architecture: runtime.GOARCH,
		CpuCount: int32(runtime.NumCPU()), TimeZone: s.System.TimeZone(), WatchesPower: s.System.WatchesPower(), //nolint:gosec // No computer has that many.
	}
	response.Kernel, _ = s.Host.Kernel()
	if memory, err := s.Host.Memory(); err == nil {
		response.MemoryBytes = memory.Total
	}
	if started := s.System.Started(); !started.IsZero() {
		response.BootTime = timestamppb.New(started)
	}
	pending, err := store.OptionalFact[debian.Pending](ctx, s.Store, factPending, nodeTarget)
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
			response.Network.Blocked = system.ErrNoKeeper.Error()
		}
	} else if !errors.Is(err, system.ErrNoNetwork) {
		return nil, err
	}
	users, err := s.System.Users()
	if err != nil {
		return nil, err
	}
	for _, user := range users {
		item := &nodekeepv1.NodeUser{Name: user.Name, Admin: user.Admin, Unreadable: user.Unreadable}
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
	report, err := store.OptionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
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

// checkRulesAfterRestart compares the node with the rules again, if somebody has done so before.
// Some have waited for the restart, and another kernel can make others possible, or break them.
func (s *service) checkRulesAfterRestart(ctx context.Context) error {
	report, err := store.OptionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
	if err != nil || report.At.IsZero() {
		return err
	}
	_, err = s.checkHardening(ctx, quickRules(hardening.Rules))
	return err
}

func (s *service) planRestartNode(ctx context.Context, _ store.User, _ *nodekeepv1.Change) (*change.Plan, error) {
	plan := nodePlan("Restart the node")
	plan.Downtime, plan.Summary = "Nodekeep and all apps are not reachable for a few minutes.", "The node has restarted, and everything runs again."
	return plan, s.addRestart(ctx, plan, false)
}

func (s *service) planShutDownNode(ctx context.Context, _ store.User, _ *nodekeepv1.Change) (*change.Plan, error) {
	plan := nodePlan("Shut down the node")
	plan.Final = true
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
	plan.Steps = []change.Step{
		{Title: plan.Title, Restarts: true, Disconnects: true, Do: func(ctx context.Context, run *change.Run) error {
			containers, err := s.Docker.List(ctx)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil { // A restart may be just what helps.
				run.Warn("Docker does not answer, so Nodekeep does not know which containers have to run afterwards.")
			}
			// One that has a problem already must not delay the end of the run.
			working := slices.DeleteFunc(containers, func(c docker.Container) bool { return !c.Works() })
			if err := s.Store.SaveFact(ctx, factRunning, nodeTarget, namesOf(working)); err != nil {
				return err
			}
			return s.System.Restart(ctx, off)
		}},
		{Title: "Wait until everything runs again", Do: s.waitForContainers},
		{Title: "Look at what is different now", Do: func(ctx context.Context, run *change.Run) error {
			if err := errors.Join(s.checkRulesAfterRestart(ctx), s.savePending(ctx)); err != nil {
				run.Warn(text.Sentence(err.Error())) // The next scan does the same.
			}
			return ctx.Err()
		}},
	}
	return nil
}

// waitForContainers waits until all containers work that ran before the node has restarted.
func (s *service) waitForContainers(ctx context.Context, run *change.Run) error {
	names, err := store.OptionalFact[[]string](ctx, s.Store, factRunning, nodeTarget)
	if err != nil {
		return err
	}
	for end := time.Now().Add(returnTimeout); ; {
		containers, err := s.Docker.List(ctx) // Docker may still be starting.
		missing := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
			return slices.ContainsFunc(containers, func(c docker.Container) bool {
				return c.Name == name && c.Works()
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
		if err := wait.For(ctx, returnInterval); err != nil {
			return err
		}
	}
}

var errNodeChanged = fault.New("The node has changed in the meantime. Make the change again.")

func (s *service) planChangeNode(_ context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name, oldName, oldZone := strings.TrimSpace(c.GetChangeNode().GetHostName()), s.System.Name(), s.System.TimeZone()
	if name != oldName { // One that somebody has given it before may stay.
		if err := system.CheckName(name); err != nil {
			return nil, err
		}
	}
	zone, err := s.System.FindTimeZone(c.GetChangeNode().GetTimeZone())
	if err != nil {
		return nil, err
	}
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
		return nil, change.ErrNothing
	}
	plan.Expect(func(context.Context) error {
		if s.System.Name() != oldName || s.System.TimeZone() != oldZone {
			return errNodeChanged
		}
		return nil
	})
	if name == oldName || system.CheckName(oldName) == nil {
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeNode{ChangeNode: &nodekeepv1.ChangeNode{HostName: oldName, TimeZone: oldZone}}}
	}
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
	return a == b || a.Automatic && b.Automatic
}

func addressTitle(a system.Addressing) string {
	if a.Automatic {
		return "From the router"
	}
	return a.Address.String()
}

// movedNode returns the address that waits for a restart of the node, or nil.
func (s *service) movedNode(ctx context.Context) (*movedNode, error) {
	moved, err := store.OptionalFact[movedNode](ctx, s.Store, factMoved, nodeTarget)
	if err != nil || moved.Boot != s.System.Boot() {
		return nil, err
	}
	return &moved, nil
}

func (s *service) planChangeNodeAddress(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	if user.Subject == change.Recoverer {
		return s.planReturnToAddress(ctx, user)
	}
	network, err := s.System.Network(ctx)
	if err != nil {
		return nil, err
	}
	if !network.Changeable() {
		return nil, system.ErrNoKeeper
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
		return nil, change.ErrNothing
	case moved != nil && !same:
		return nil, fault.New("The node gets another address with its next restart already. Restart it first, or take that change back.")
	}

	plan := networkPlan("Change the address of the node")
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_NETWORK)
	if moved != nil {
		return s.planKeepAddress(ctx, user, plan, network, *moved)
	}
	plan.Undo = changeAddress(now)
	plan.Differences = differences([3]string{"Address", addressTitle(now), addressTitle(wanted)}, [3]string{"Router", now.Router.String(), cmp.Or(wanted.Router, now.Router).String()})
	moves := !wanted.Automatic && wanted.Address.Addr() != now.Address.Addr()
	switch {
	case wanted.Automatic:
		plan.Warnings = []string{"After the next restart, the router can give the node another address. Nodekeep then uses that one, but the DNS server and the port forwarding in your router stay as they are."}
		plan.Summary = "After its next restart, the node gets its address from the router."
	case moves:
		plan.Warnings = []string{"Change your router right away: it has to tell all devices the DNS server " + wanted.Address.Addr().String() + ", and to forward the ports to this address. The DNS server answers only there from now on. Everything else works with the old address too, until the next restart."}
		plan.Summary = "The node has the address " + wanted.Address.Addr().String() + ". The old one works until the next restart, but not as a DNS server."
	default:
		plan.Summary = "The node keeps the address " + wanted.Address.Addr().String() + "."
	}
	if moves {
		warnings, err := s.vpnWarnings(ctx)
		if err != nil {
			return nil, err
		}
		plan.Warnings = append(plan.Warnings, warnings...)
	}
	added := false // The node can have the address already, and then it stays.
	if moves {
		if err := s.System.CheckFree(ctx, network, wanted.Address.Addr()); err != nil {
			return nil, err
		}
		plan.Steps = append(plan.Steps, change.Step{
			Title: "Use " + wanted.Address.Addr().String() + " next to the address of today",
			Do: func(ctx context.Context, _ *change.Run) (err error) {
				added, err = s.System.AddAddress(ctx, network, wanted)
				return err
			},
			Undo: func(ctx context.Context, _ *change.Run) error {
				if !added {
					return nil
				}
				return s.System.RemoveAddress(ctx, network, wanted.Address)
			},
		})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Keep it after the next restart", Do: func(ctx context.Context, _ *change.Run) error {
		kept, err := s.System.Configure(ctx, network, wanted)
		if err != nil {
			return err
		}
		next := movedNode{Boot: s.System.Boot(), Interface: network.Interface, Old: now, New: wanted, Added: added, Kept: kept}
		if err := s.Store.SaveFact(ctx, factMoved, nodeTarget, next); err != nil {
			// Nobody could go back to it later.
			return errors.Join(err, s.System.Restore(context.WithoutCancel(ctx), network.Interface, kept, false))
		}
		return nil
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		moved, err := s.movedNode(ctx)
		if err != nil || moved == nil {
			return err
		}
		return s.keepAddress(ctx, *moved)
	}})
	if moves {
		if err := s.planAddress(ctx, user, plan, now.Address.Addr(), wanted.Address.Addr()); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func changeAddress(a system.Addressing) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeNodeAddress{ChangeNodeAddress: &nodekeepv1.ChangeNodeAddress{Addressing: addressingToProto(a)}}}
}

// planReturnToAddress gives the node its old address at once, because it does not work with
// the other one after its restart.
func (s *service) planReturnToAddress(ctx context.Context, user store.User) (*change.Plan, error) {
	moved, err := store.OptionalFact[movedNode](ctx, s.Store, factMoved, nodeTarget)
	if err != nil {
		return nil, err
	}
	if moved.Boot == "" || moved.Boot == s.System.Boot() {
		return nil, fault.New("The node has its address already.")
	}
	plan := networkPlan("Go back to the old address of the node")
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_NETWORK)
	plan.Differences = differences([3]string{"Address", addressTitle(moved.New), addressTitle(moved.Old)})
	plan.Summary = "The node did not reach the router with " + addressTitle(moved.New) + ". It has its old address again."
	plan.Steps = []change.Step{{Title: "Use the old address", Do: func(ctx context.Context, _ *change.Run) error {
		if err := s.System.Restore(ctx, moved.Interface, moved.Kept, true); err != nil {
			return err
		}
		return s.Store.RemoveFact(ctx, factMoved, nodeTarget)
	}}}
	if !moved.New.Automatic {
		if err := s.planAddress(ctx, user, plan, moved.New.Address.Addr(), moved.Old.Address.Addr()); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// planKeepAddress takes another address back before the node has restarted.
func (s *service) planKeepAddress(ctx context.Context, user store.User, plan *change.Plan, network system.Network, moved movedNode) (*change.Plan, error) {
	plan.Title, plan.Summary = "Keep the address of the node", "The node keeps the address "+moved.Old.Address.Addr().String()+"."
	plan.Differences = differences([3]string{"Address after the next restart", addressTitle(moved.New), addressTitle(moved.Old)})
	moves := !moved.New.Automatic && moved.New.Address.Addr() != moved.Old.Address.Addr()
	if moves {
		if err := s.planAddress(ctx, user, plan, moved.New.Address.Addr(), moved.Old.Address.Addr()); err != nil {
			return nil, err
		}
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Keep it after the next restart", Do: func(ctx context.Context, _ *change.Run) error {
		if err := s.keepAddress(ctx, moved); err != nil || !moved.Added {
			return err
		}
		return s.System.RemoveAddress(ctx, network, moved.New.Address)
	}})
	return plan, nil
}

func (s *service) keepAddress(ctx context.Context, moved movedNode) error {
	return errors.Join(s.System.Restore(ctx, moved.Interface, moved.Kept, false), s.Store.RemoveFact(ctx, factMoved, nodeTarget))
}

// planAddress adds what tells the platform about another address of the node, if it uses the
// old one.
func (s *service) planAddress(ctx context.Context, user store.User, plan *change.Plan, from, to netip.Addr) error {
	before, err := s.Platform.Settings(ctx)
	if err != nil || before.Address != from.String() {
		return err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return err
	}
	after := before
	after.Address = to.String()
	if err := platform.CheckNetwork(&after, routes); err != nil {
		return err
	}
	asking, err := s.askingApps(ctx)
	if err != nil {
		return err
	}
	for _, app := range asking {
		plan.Locks = append(plan.Locks, workloadLock(app))
	}
	effects := s.settingsEffects(before, after, asking, false, false)
	save := s.settingsStep(user, before, after, routes, routes, &replacedToken{}, effects)
	save.UndoTimeout = time.Duration(1+len(asking)) * change.UndoTimeout // It starts these apps again too.
	// The node has the other address already, so there the platform belongs in any case.
	save.Recovery = &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeSettings{ChangeSettings: &nodekeepv1.ChangeSettings{Settings: settingsToProto(after)}}}
	save.Check = func(ctx context.Context) error { return s.sameSettings(ctx, before) }
	plan.Steps = append(append(plan.Steps, save), effects...)
	return nil
}

// FollowAddress goes back to the address from before if the node does not work with another
// one after a restart, and tells the platform about an address that the router has given.
// It must not run twice at once.
func (s *service) FollowAddress(ctx context.Context) error {
	moved, err := store.OptionalFact[movedNode](ctx, s.Store, factMoved, nodeTarget)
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
			return s.Changes.Repair(ctx, changeAddress(moved.Old))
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
	// Without a run, such as while the node still comes back from its restart, it tries again.
	s.strange.tried = err == nil
	return err
}

func (s *service) planAddSSHKey(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	user, err := s.System.User(c.GetAddSshKey().GetUser())
	if err != nil {
		return nil, err
	}
	if user.Unreadable {
		return nil, unreadableKeys(user)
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
		plan.Warnings = []string{user.Name + " can become root. Whoever has the key can change everything on the node."}
	}
	plan.Steps = []change.Step{{Title: "Let the key sign in as " + user.Name, Do: func(context.Context, *change.Run) error { return s.System.AddKey(user, line) }}}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveSshKey{RemoveSshKey: &nodekeepv1.RemoveSshKey{User: user.Name, Fingerprint: key.Fingerprint}}}
	return plan, nil
}

func unreadableKeys(user system.User) error {
	return fault.Newf("Nodekeep cannot read the keys of %s. Their files have to be ordinary ones in the home of the user.", user.Name)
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
	if user.Unreadable {
		return nil, unreadableKeys(user)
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
			plan.Locks = networkLocks(plan.Locks...)
		}
	default:
		return nil, fault.Newf("This is not possible with %s right now.", service.Name)
	}
	return plan, nil
}

func (s *service) GetStorage(ctx context.Context, _ *connect.Request[nodekeepv1.GetStorageRequest]) (*connect.Response[nodekeepv1.GetStorageResponse], error) {
	var own uint64
	var diskErr, ownErr error
	var jobs sync.WaitGroup // Each of them takes a while on a small computer.
	response := &nodekeepv1.GetStorageResponse{}
	jobs.Go(func() {
		var h holdings
		if h, diskErr = s.holdings(ctx); diskErr != nil {
			return
		}
		var rows []diskRow
		rows, diskErr = s.disks(ctx, h, true)
		for _, row := range rows {
			response.Disks = append(response.Disks, row.Disk)
		}
	})
	jobs.Go(func() { own, ownErr = s.ownSize(ctx) })
	use, err := s.usage(ctx)
	old, oldErr := s.oldAlone(ctx)
	kept, keptErr := s.keptOnSystem(ctx)
	jobs.Wait()
	if err := errors.Join(err, diskErr, ownErr, oldErr, keptErr); err != nil {
		return nil, err
	}
	response.OldData = old
	for _, rest := range s.rests(use) {
		response.Removable = append(response.Removable, &nodekeepv1.StorageUse{Title: rest.title, SizeBytes: rest.size, Kind: rest.kind})
		response.RemovableOnSystemBytes += rest.size
	}
	for _, old := range use.old {
		if old.Disk != "" {
			response.RemovableOnSystemBytes -= old.Size
		}
	}
	for _, item := range []*nodekeepv1.StorageUse{
		{Title: "Images", SizeBytes: use.layers, Kind: nodekeepv1.StorageUseKind_STORAGE_USE_KIND_IMAGES},
		{Title: "Nodekeep and its services", SizeBytes: own, Kind: nodekeepv1.StorageUseKind_STORAGE_USE_KIND_SERVICES},
		{Title: "What remains of builds", SizeBytes: use.builds, Kind: nodekeepv1.StorageUseKind_STORAGE_USE_KIND_BUILDS},
		{Title: "Downloads of installed packages", SizeBytes: use.downloads, Kind: nodekeepv1.StorageUseKind_STORAGE_USE_KIND_DOWNLOADS},
		{Title: "Log of the node", SizeBytes: use.log, Kind: nodekeepv1.StorageUseKind_STORAGE_USE_KIND_LOG},
		{Title: "Removed, and kept for 7 days", SizeBytes: kept, Kind: nodekeepv1.StorageUseKind_STORAGE_USE_KIND_KEPT},
	} {
		if item.GetSizeBytes() > 0 {
			response.Uses = append(response.Uses, item)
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

// storageUse is how much space some things take.
type storageUse struct {
	builds, downloads, log uint64
	// layers are all images together, and images those that a clean-up removes.
	layers uint64
	images cleaning
	// old are the old copies of moved data that nobody needs.
	old oldCopies
}

func (s *service) usage(ctx context.Context) (storageUse, error) {
	var use storageUse
	var buildErr, logErr error
	var jobs sync.WaitGroup
	jobs.Go(func() { use.builds, buildErr = s.Docker.BuildCache(ctx) })
	jobs.Go(func() { use.log, logErr = s.System.LogSize(ctx) })
	use.downloads = s.System.Downloads()
	images, layers, err := s.images(ctx)
	sizes, sizeErr := s.sizing(ctx, images)
	use.layers, use.images = layers, cleaningOf(images, sizes)
	data, oldErr := s.movedData(ctx)
	maps.DeleteFunc(data.old, func(_ string, old oldCopy) bool { return !s.reachable(ctx, data, old) || !s.loose(ctx, data, old) })
	use.old = data.old
	jobs.Wait()
	return use, errors.Join(err, sizeErr, buildErr, logErr, oldErr)
}

// rest is something that nobody needs any more. Its removal returns how much space that has freed.
type rest struct {
	title  string
	kind   nodekeepv1.StorageUseKind
	size   uint64
	remove func(ctx context.Context, run *change.Run) (uint64, error)
}

// shrink removes something, and returns how much smaller it is then.
func shrink(size func() (uint64, error), remove func() error) (uint64, error) {
	before, err := size()
	if err != nil {
		return 0, err
	}
	failed := remove()
	after, err := size()
	if err != nil {
		after = before
	}
	return before - min(before, after), errors.Join(failed, err)
}

func (s *service) rests(use storageUse) []rest {
	return append(s.imageRests(use.images), slices.DeleteFunc([]rest{
		s.oldRest(use.old),
		{"What remains of builds", nodekeepv1.StorageUseKind_STORAGE_USE_KIND_BUILDS, use.builds, func(ctx context.Context, _ *change.Run) (uint64, error) { return s.Docker.RemoveBuildCache(ctx) }},
		{"Downloads of installed packages", nodekeepv1.StorageUseKind_STORAGE_USE_KIND_DOWNLOADS, use.downloads, func(ctx context.Context, run *change.Run) (uint64, error) {
			return shrink(func() (uint64, error) { return s.System.Downloads(), nil }, func() error { return s.Packages.Clean(ctx, run.Log) })
		}},
		{"Log of the node above " + system.KeptLog, nodekeepv1.StorageUseKind_STORAGE_USE_KIND_LOG, system.OldLog(use.log), func(ctx context.Context, _ *change.Run) (uint64, error) {
			return shrink(func() (uint64, error) { return s.System.LogSize(ctx) }, func() error { return s.System.ShortenLog(ctx) })
		}},
	}, func(r rest) bool { return r.size == 0 })...)
}

func (s *service) planCleanUp(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	if key := c.GetCleanUp().GetOldData(); key != "" {
		return s.planRemoveOld(ctx, user, key)
	}
	use, err := s.usage(ctx)
	if err != nil {
		return nil, err
	}
	plan := nodePlan("Clean up the node")
	stays := len(use.images.old)+len(use.images.unused) > 0 && s.appChanges()
	if stays {
		use.images = cleaning{}
		plan.Warnings = []string{"The old images stay this time, because an app is changing right now and may need one of them."}
	}
	rests := s.rests(use)
	if c.GetCleanUp().GetOnlyImages() {
		plan.Title = "Clean up the images"
		rests = s.imageRests(use.images)
	}
	if len(rests) == 0 && stays {
		return nil, errAppChanges
	}
	if len(rests) == 0 {
		return nil, fault.New("There is nothing to clean up.")
	}
	plan.Locks, plan.Topics = append(plan.Locks, imagesLock), append(plan.Topics, nodekeepv1.Topic_TOPIC_DOCKER)
	var freed uint64
	for _, rest := range rests {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: rest.title, Before: text.Size(rest.size), After: "Removed"})
		plan.Steps = append(plan.Steps, change.Step{Title: "Remove: " + rest.title, Do: func(ctx context.Context, run *change.Run) error {
			size, err := rest.remove(ctx, run)
			freed += size
			run.Log("Freed " + text.Size(size) + ".")
			run.SetSummary("Freed " + text.Size(freed) + ".")
			return err
		}})
	}
	return plan, nil
}
