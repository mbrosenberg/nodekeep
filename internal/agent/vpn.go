package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"reflect"
	"slices"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/agent/vpn"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	kindVPN = "vpn"
	vpnLock = "vpn"
	// connectTimeout is how long the node may take until it is in the VPN, linkTimeout how long
	// Tailscale may take to make a link, and signInTimeout how long the user may take to open it.
	connectTimeout = 30 * time.Second
	linkTimeout    = time.Minute
	signInTimeout  = 15 * time.Minute
	vpnInterval    = time.Second
	// signInWarning is how long before the end of the sign-in the user gets a message.
	signInWarning = 7 * 24 * time.Hour
)

var errNoVPN = change.Nothing("Tailscale is not installed.")

// vpnConfig is there if Nodekeep manages the VPN.
type vpnConfig struct {
	// Address is the one at home to which the node leads others.
	Address netip.Addr `json:"address"`
	// Moved tells that the node has had another address, for which the user has done all that
	// Tailscale needs.
	Moved bool `json:"moved,omitempty"`
}

// nodeVPN is the VPN as the node has it now.
type nodeVPN struct {
	vpn.Status
	state nodekeepv1.VpnState
	// settings are empty if the service does not answer.
	settings vpn.Settings
	config   vpnConfig
	version  int // of config, or zero if Nodekeep does not manage it
	home     netip.Addr
	platform platform.Settings
}

func (n nodeVPN) managed() bool { return n.version > 0 }

func (s *service) registerVPN() {
	s.Changes.Handle("set_vpn", s.planSetVPN)
	s.Changes.Handle("renew_vpn", s.planRenewVPN)
	s.Changes.Handle("remove_vpn", s.planRemoveVPN)
}

var vpnStates = map[vpn.State]nodekeepv1.VpnState{
	vpn.SignedOut: nodekeepv1.VpnState_VPN_STATE_SIGNED_OUT, vpn.Unapproved: nodekeepv1.VpnState_VPN_STATE_UNAPPROVED, vpn.Off: nodekeepv1.VpnState_VPN_STATE_OFF,
	vpn.Connecting: nodekeepv1.VpnState_VPN_STATE_CONNECTING, vpn.On: nodekeepv1.VpnState_VPN_STATE_ON,
}

func (s *service) loadVPN(ctx context.Context) (nodeVPN, error) {
	var n nodeVPN
	var err error
	if n.platform, err = s.Platform.Settings(ctx); err != nil {
		return n, err
	}
	if n.home, err = netip.ParseAddr(n.platform.Address); err != nil {
		return n, err
	}
	if n.config, n.version, err = store.Optional[vpnConfig](ctx, s.Store, kindVPN, nodeTarget); err != nil {
		return n, err
	}
	n.Status, err = s.VPN.Status(ctx)
	if err == nil {
		n.settings, err = s.VPN.Settings(ctx)
	}
	switch {
	case errors.Is(err, vpn.ErrMissing):
		n.state = nodekeepv1.VpnState_VPN_STATE_MISSING
	case errors.Is(err, vpn.ErrBroken):
		n.state = nodekeepv1.VpnState_VPN_STATE_BROKEN
	case err != nil:
		return n, err
	default:
		n.state = vpnStates[n.State]
	}
	return n, nil
}

func (s *service) GetVpn(ctx context.Context, _ *connect.Request[nodekeepv1.GetVpnRequest]) (*connect.Response[nodekeepv1.GetVpnResponse], error) {
	n, err := s.loadVPN(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetVpnResponse{
		// A node that was restored from a backup has no Tailscale yet.
		State: n.state, Managed: n.managed() && n.state != nodekeepv1.VpnState_VPN_STATE_MISSING, Name: n.Self.Name, Address: n.Self.Address, Account: n.Self.Account,
		Network: n.Network, HomeAddress: n.home.String(), Domain: n.platform.Domain, RouteAllowed: n.Self.Leads(n.home),
		RunId: s.Changes.Holder(vpnLock),
	}
	if !n.Self.SignInEnd.IsZero() {
		response.SignInEndTime, response.SignInEndsSoon = timestamppb.New(n.Self.SignInEnd), time.Until(n.Self.SignInEnd) < signInWarning
	}
	if n.state == nodekeepv1.VpnState_VPN_STATE_ON {
		known, err := s.VPN.KnowsNames(ctx, n.platform.Domain, n.home)
		if err != nil { // Such as an older version of Tailscale, which does not tell.
			slog.Debug("cannot find out whether the VPN knows the names of the apps", "error", err)
		} else if !known { // The DNS provider may have them, which the VPN does not change.
			answer := s.lookUp(ctx, n.platform.PublicResolver(), n.platform.PeopleHost())
			response.NamesMissing = !slices.Contains(answer.GetAddresses(), response.GetHomeAddress())
		}
	}
	for _, device := range n.Devices {
		item := &nodekeepv1.VpnDevice{Name: device.Name, Address: device.Address, System: device.System, Account: device.Account, Online: device.Online}
		if !device.Online && !device.LastSeen.IsZero() {
			item.LastTime = timestamppb.New(device.LastSeen)
		}
		response.Devices = append(response.Devices, item)
	}
	return connect.NewResponse(response), nil
}

func setVPN(on bool) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetVpn{SetVpn: &nodekeepv1.SetVpn{On: on}}}
}

func removeVPN() *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveVpn{RemoveVpn: &nodekeepv1.RemoveVpn{}}}
}

// vpnPlan is for a change of the VPN. It does not lock the network, because somebody may take
// minutes to sign the node in: holdVPN follows what changes there meanwhile.
func (s *service) vpnPlan(title string, n nodeVPN, steps ...change.Step) *change.Plan {
	plan := &change.Plan{Title: title, Locks: []string{vpnLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NETWORK}, Steps: steps}
	if trial := steps[0].Trial; trial != nil {
		plan.Warnings = []string{trial.Warning("The VPN goes on again by itself")}
	}
	plan.Expect(func(ctx context.Context) error {
		now, err := s.loadVPN(ctx)
		loses := now.connected() && n.connected() // It may only lose its connection for a moment.
		if err == nil && (now.version != n.version || now.state != n.state && !loses) {
			err = fault.New("The VPN has changed in the meantime. Make the change again.")
		}
		return err
	})
	return plan
}

// connected reports whether somebody may be using the VPN.
func (n nodeVPN) connected() bool {
	return n.state == nodekeepv1.VpnState_VPN_STATE_ON || n.state == nodekeepv1.VpnState_VPN_STATE_CONNECTING
}

func (s *service) planSetVPN(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	n, err := s.loadVPN(ctx)
	if err != nil {
		return nil, err
	}
	if !c.GetSetVpn().GetOn() {
		return s.planVPNOff(user, n)
	}
	missing, broken := n.state == nodekeepv1.VpnState_VPN_STATE_MISSING, n.state == nodekeepv1.VpnState_VPN_STATE_BROKEN
	signedOut := missing || n.state == nodekeepv1.VpnState_VPN_STATE_SIGNED_OUT
	after := n.settings.Leading(n.home, n.config.Address)
	// The address is empty if Nodekeep does not manage the VPN, and the settings are if the service does not answer.
	if !signedOut && n.config.Address == n.home && reflect.DeepEqual(n.settings, after) {
		return nil, change.ErrNothing
	}

	// This comes first, so that Nodekeep knows after an interruption that Tailscale is its own.
	steps := []change.Step{{Title: "Remember the address of the node", Do: func(ctx context.Context, _ *change.Run) error {
		// If the node has another one by now, holdVPN follows.
		return store.Save(ctx, s.Store, user.Actor(), kindVPN, nodeTarget, vpnConfig{Address: n.home})
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		if !n.managed() {
			return store.Remove(ctx, s.Store, user.Actor(), kindVPN, nodeTarget)
		}
		return store.Save(ctx, s.Store, user.Actor(), kindVPN, nodeTarget, n.config)
	}}}
	if missing {
		steps = append(steps, change.Step{Title: "Install Tailscale", Do: func(ctx context.Context, run *change.Run) error {
			if err := s.VPN.Install(ctx, run.Log); err != nil {
				return err
			}
			return s.VPN.Start(ctx)
		}, Undo: func(ctx context.Context, run *change.Run) error { return s.VPN.Uninstall(ctx, run.Log) }})
	}
	if broken {
		steps = append(steps, s.startVPNStep(n))
	}
	settings := s.vpnSettingsStep("Lead your devices to the node", func(now vpn.Settings) vpn.Settings { return now.Leading(n.home, n.config.Address) })
	join := change.Step{Title: "Connect the node", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.joinVPN(ctx, run, user, false, func(status vpn.Status) bool { return status.State == vpn.On }); err != nil {
			return err
		}
		return s.VPN.KeepVisitors(ctx)
	}}
	if signedOut {
		join.Title = "Sign the node in"
	}
	// If only its sign-in is over, the node keeps its place in the network.
	if signedOut && !n.managed() && !n.Known {
		join.Undo = func(ctx context.Context, run *change.Run) error {
			s.signOutOfVPN(ctx, run)
			return nil
		}
	}
	steps = append(steps, settings, join)

	plan := s.vpnPlan("Turn the VPN on", n, steps...)
	plan.Summary = "The VPN is on. The page VPN says if something is missing at Tailscale."
	plan.Warnings = []string{"The firewall counts the devices of your Tailscale network as being at home."}
	switch {
	case missing:
		plan.Locks = append(plan.Locks, packagesLock)
		plan.Undo = removeVPN()
		plan.Differences = differences([3]string{"Tailscale", "", "Installed"})
	case n.managed() && n.state == nodekeepv1.VpnState_VPN_STATE_OFF:
		plan.Undo = setVPN(false)
	case !n.managed():
		plan.Title, plan.Summary = "Take over Tailscale", "Nodekeep manages Tailscale from now on."
	}
	plan.Steps[0].Recovery = plan.Undo
	if !missing && !broken {
		plan.Differences = differences(
			[3]string{"VPN", onOff[n.settings.On], onOff[true]}, [3]string{"DNS of Tailscale on the node", onOff[n.settings.Names], onOff[false]},
			[3]string{"Automatic updates of Tailscale", onOff[n.settings.Updates.Apply != nil && *n.settings.Updates.Apply], onOff[false]},
		)
	}
	plan.Differences = append(plan.Differences, differences([3]string{"Leads to", addressText(n.config.Address), n.home.String()})...)
	return plan, nil
}

func addressText(address netip.Addr) string {
	if !address.IsValid() {
		return ""
	}
	return address.String()
}

func (s *service) startVPNStep(n nodeVPN) change.Step {
	var before system.Service
	return change.Step{Title: "Start Tailscale", Do: func(ctx context.Context, _ *change.Run) (err error) {
		if before, err = s.System.Service(ctx, vpn.Service); err != nil {
			return err
		}
		return s.VPN.Start(ctx)
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		if n.managed() || before.State != system.Stopped { // The user has not wanted it to stop.
			return nil
		}
		return s.System.StopService(ctx, before)
	}}
}

// vpnSettingsStep changes the settings of Tailscale.
func (s *service) vpnSettingsStep(title string, edit func(vpn.Settings) vpn.Settings) change.Step {
	var before *vpn.Settings // The user may have others by the time that the step begins.
	return change.Step{Title: title, Do: func(ctx context.Context, _ *change.Run) error {
		s.vpnChange.Lock()
		defer s.vpnChange.Unlock()
		now, err := s.VPN.Settings(ctx)
		if err != nil {
			return err
		}
		before = &now
		return s.VPN.Set(ctx, edit(now))
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		if before == nil {
			return nil
		}
		s.vpnChange.Lock()
		defer s.vpnChange.Unlock()
		return s.VPN.Set(ctx, *before)
	}}
}

// joinVPN waits until the node is in the VPN as wanted. The user gets a link if somebody has to
// sign the node in, or with again in any case.
func (s *service) joinVPN(ctx context.Context, run *change.Run, user store.User, again bool, wanted func(vpn.Status) bool) (err error) {
	asked, link := false, ""
	defer func() {
		run.DropResult() // It is of no use any more.
		if asked && err != nil {
			s.forgetVPNLink(ctx, run)
		}
	}()
	for end := time.Now().Add(connectTimeout); ; {
		status, err := s.VPN.Status(ctx)
		switch {
		case errors.Is(err, vpn.ErrBroken): // It may only restart, such as for a patch.
		case err != nil:
			return err
		case wanted(status):
			return nil
		case status.State == vpn.Unapproved:
			run.SetSummary("The node is signed in. An administrator of the Tailscale network has to let it in now.")
			return nil
		case !asked && (again || status.State == vpn.SignedOut):
			if user.Subject == change.Recoverer { // Nobody would see the link.
				return errors.New("somebody has to sign the node in")
			}
			if err := s.VPN.SignIn(ctx); err != nil {
				return err
			}
			asked, end = true, time.Now().Add(linkTimeout)
			continue
		case asked && status.Link != "" && status.Link != link: // The first one can be from an earlier attempt.
			if link == "" {
				end = time.Now().Add(signInTimeout)
				run.Log("Wait until somebody has opened the link, and signed the node in")
			}
			link = status.Link
			run.SetResult(change.Result{Label: "Link to sign the node in", Value: link, Link: true, Hint: "Open it on any device, and sign in at Tailscale. This page goes on by itself."})
		}
		if time.Now().After(end) {
			switch {
			case err != nil:
				return err
			case asked && link == "":
				return errors.New("Tailscale makes no link for the sign-in. Check whether the node reaches the internet") //nolint:staticcheck // A sentence for users.
			case again || status.State == vpn.SignedOut:
				return fmt.Errorf("nobody has signed the node in within %d minutes", int(signInTimeout.Minutes()))
			}
			run.SetSummary("The VPN is on, but Tailscale does not reach its servers yet. It tries that again by itself.")
			return nil
		}
		if err := wait.For(ctx, vpnInterval); err != nil {
			return err
		}
	}
}

// forgetVPNLink makes a link useless that nobody has opened. Whoever did so later would take the
// node into a network of their own. Tailscale forgets a link only with a restart.
func (s *service) forgetVPNLink(ctx context.Context, run *change.Run) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), change.UndoTimeout)
	defer cancel()
	err := s.System.RestartService(ctx, system.Service{Name: vpn.Service})
	if err == nil {
		err = s.VPN.Wait(ctx)
	}
	if err != nil {
		run.Warn("The link to sign the node in may still work. Restart tailscaled. " + text.Sentence(err.Error()))
	}
}

// signOutOfVPN takes the node out of the network, as far as Tailscale can do that right now.
func (s *service) signOutOfVPN(ctx context.Context, run *change.Run) {
	if err := s.VPN.SignOut(ctx); err != nil {
		run.Warn("Tailscale cannot sign the node out. Remove it from your machines there. " + err.Error())
	}
}

// checkManaged refuses to change a Tailscale that belongs to the user.
func (n nodeVPN) checkManaged() error {
	if !n.managed() {
		return fault.New("Nodekeep has not set up this Tailscale. Take it over first.")
	}
	return nil
}

// vpnOffStep turns the VPN off. If the user has come over it, nobody could turn it on again, so
// it goes back without an answer. finish is the rest of the change.
func (s *service) vpnOffStep(user store.User, n nodeVPN, finish *nodekeepv1.Change) change.Step {
	step := s.vpnSettingsStep("Turn the VPN off", func(now vpn.Settings) vpn.Settings {
		now.On = false
		return now
	})
	if n.connected() && user.Subject != change.Recoverer {
		step.Title, step.Disconnects = "Turn the VPN off, and wait for you", true
		step.Recovery = setVPN(true)
		step.Trial = &change.Trial{Question: "Do you still reach this page without the VPN?", Lifetime: s.Trial / shortTrials, Finish: finish}
	}
	return step
}

func (s *service) planVPNOff(user store.User, n nodeVPN) (*change.Plan, error) {
	if n.state == nodekeepv1.VpnState_VPN_STATE_MISSING {
		return nil, errNoVPN
	}
	if err := n.checkManaged(); err != nil {
		return nil, err
	}
	broken := n.state == nodekeepv1.VpnState_VPN_STATE_BROKEN
	if !broken && !n.settings.On {
		return nil, change.ErrNothing
	}
	steps := []change.Step{s.vpnOffStep(user, n, nil)}
	if broken { // Only the service can change its settings.
		steps = append([]change.Step{s.startVPNStep(n)}, steps...)
	}
	plan := s.vpnPlan("Turn the VPN off", n, steps...)
	plan.Summary, plan.Undo = "Your devices reach the node only at home.", setVPN(true)
	return plan, nil
}

func (s *service) planRemoveVPN(ctx context.Context, user store.User, _ *nodekeepv1.Change) (*change.Plan, error) {
	n, err := s.loadVPN(ctx)
	if err != nil {
		return nil, err
	}
	// After an interruption, only a part of it can be there.
	missing := n.state == nodekeepv1.VpnState_VPN_STATE_MISSING
	if missing && !n.managed() {
		return nil, errNoVPN
	}
	if err := n.checkManaged(); err != nil {
		return nil, err
	}
	var steps []change.Step
	if n.connected() {
		steps = append(steps, s.vpnOffStep(user, n, removeVPN()))
	}
	if !missing {
		steps = append(steps, change.Step{Title: "Sign the node out", Do: func(ctx context.Context, run *change.Run) error {
			s.signOutOfVPN(ctx, run)
			return ctx.Err()
		}, Recovery: removeVPN()})
	}
	steps = append(steps, change.Step{Title: "Remove Tailscale", Do: func(ctx context.Context, run *change.Run) error {
		if err := s.VPN.Uninstall(ctx, run.Log); err != nil {
			return err
		}
		return store.Remove(ctx, s.Store, user.Actor(), kindVPN, nodeTarget)
	}})
	plan := s.vpnPlan("Remove the VPN", n, steps...)
	plan.Locks = append(plan.Locks, packagesLock)
	plan.Final = plan.Steps[0].Trial == nil // The trial asks the user as well.
	plan.Summary = "Tailscale is gone. Your devices reach the node only at home."
	plan.Warnings = append(plan.Warnings, "To turn the VPN on again, somebody has to sign the node in, and allow its route at Tailscale.")
	return plan, nil
}

func (s *service) planRenewVPN(ctx context.Context, user store.User, _ *nodekeepv1.Change) (*change.Plan, error) {
	n, err := s.loadVPN(ctx)
	if err != nil {
		return nil, err
	}
	signedOut, before := n.state == nodekeepv1.VpnState_VPN_STATE_SIGNED_OUT, n.Self.SignInEnd
	switch {
	case !signedOut && n.state != nodekeepv1.VpnState_VPN_STATE_ON:
		return nil, fault.New("The node is not in the VPN right now. Turn the VPN on first.")
	case !signedOut && before.IsZero():
		return nil, change.Nothing("The node never has to sign in again.")
	}
	if err := n.checkManaged(); err != nil {
		return nil, err
	}
	plan := s.vpnPlan("Renew the sign-in of the VPN", n, change.Step{Title: "Sign the node in", Do: func(ctx context.Context, run *change.Run) error {
		return s.joinVPN(ctx, run, user, true, func(status vpn.Status) bool {
			end := status.Self.SignInEnd
			return status.State == vpn.On && (signedOut || end.IsZero() || end.After(before))
		})
	}})
	plan.Summary = "The node is signed in to the VPN again."
	return plan, nil
}

// HoldVPN keeps the VPN as it should be: it leads to the node, and Traefik sees who comes from it.
func (s *service) HoldVPN(ctx context.Context) error {
	return errors.Join(s.holdVPN(ctx), s.VPN.KeepVisitors(ctx))
}

// holdVPN leads the devices of the VPN to the address that the node has today. If the VPN is
// off or changes right now, that waits.
func (s *service) holdVPN(ctx context.Context) error {
	s.vpnChange.Lock()
	defer s.vpnChange.Unlock()
	if s.Changes.Locked(vpnLock) {
		return nil
	}
	config, version, err := store.Optional[vpnConfig](ctx, s.Store, kindVPN, nodeTarget)
	if err != nil || version == 0 {
		return err
	}
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return err
	}
	home, err := netip.ParseAddr(settings.Address)
	if err != nil {
		return err
	}
	moves := home != config.Address
	now, err := s.VPN.Settings(ctx)
	if errors.Is(err, vpn.ErrMissing) {
		// After a restore, or if the user has removed it. The next one is not Nodekeep's.
		if gone, err := s.VPN.Gone(ctx); err != nil || !gone {
			return err
		}
		return store.Remove(ctx, s.Store, change.Recoverer, kindVPN, nodeTarget)
	}
	if errors.Is(err, vpn.ErrBroken) && !moves || err == nil && !now.On {
		return nil
	}
	if err != nil {
		return err
	}
	after := now.Leading(home, config.Address)
	if moves || !slices.Equal(now.Leads, after.Leads) {
		if err := s.VPN.Set(ctx, after); err != nil {
			return err
		}
	}
	if !moves {
		return nil
	}
	return store.Save(ctx, s.Store, change.Recoverer, kindVPN, nodeTarget, vpnConfig{Address: home, Moved: true})
}

// vpnWarnings says what another address of the node means for the devices of the VPN.
func (s *service) vpnWarnings(ctx context.Context) ([]string, error) {
	_, version, err := store.Optional[vpnConfig](ctx, s.Store, kindVPN, nodeTarget)
	if err != nil || version == 0 {
		return nil, err
	}
	if settings, err := s.VPN.Settings(ctx); err != nil || !settings.On {
		return nil, nil //nolint:nilerr // Nobody comes over a VPN that does not work.
	}
	return []string{"Nobody reaches the node over the VPN from then on, until you have allowed the route to its new address at Tailscale. The page VPN says how."}, nil
}

// vpnProblems returns why the devices of the VPN do not reach the node any more, or will not
// soon. Nobody has to know that about a VPN that is off.
func (s *service) vpnProblems(ctx context.Context) (map[string]messages.Message, error) {
	config, version, err := store.Optional[vpnConfig](ctx, s.Store, kindVPN, nodeTarget)
	if err != nil || version == 0 {
		return nil, err
	}
	settings, err := s.VPN.Settings(ctx)
	if errors.Is(err, vpn.ErrMissing) || err == nil && !settings.On {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	status, err := s.VPN.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status.State == vpn.Connecting { // Tailscale does not say when the sign-in ends.
		return nil, errors.New("Tailscale does not reach its servers") //nolint:staticcheck // It is a name.
	}
	found := map[string]messages.Message{}
	if end := status.Self.SignInEnd; status.State == vpn.SignedOut {
		found["ended"] = messages.Message{Title: "The sign-in of the VPN has ended", Text: "Your devices reach the node only at home. Renew the sign-in."}
	} else if !end.IsZero() && time.Until(end) < signInWarning {
		// The next sign-in may be as short, and its end is news again.
		found["ends "+end.UTC().Format(time.RFC3339)] = messages.Message{Title: "The sign-in of the VPN ends soon", Text: "Renew it before " + text.When(end) + ". Afterwards, your devices reach the node only at home."}
	}
	if status.State == vpn.On && config.Moved && !status.Self.Leads(config.Address) {
		found["route"] = messages.Message{Title: "The VPN leads to an old address", Text: "The node has the address " + config.Address.String() + " now. Allow its route at Tailscale."}
	}
	return found, nil
}
