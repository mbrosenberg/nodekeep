package stack

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	vpnMissing   = nodekeepv1.VpnState_VPN_STATE_MISSING
	vpnBroken    = nodekeepv1.VpnState_VPN_STATE_BROKEN
	vpnSignedOut = nodekeepv1.VpnState_VPN_STATE_SIGNED_OUT
	vpnOff       = nodekeepv1.VpnState_VPN_STATE_OFF
	vpnOn        = nodekeepv1.VpnState_VPN_STATE_ON
)

func (b *browser) vpn() *nodekeepv1.GetVpnResponse {
	b.Helper()
	response, err := b.api.GetVpn(b.Context(), connect.NewRequest(&nodekeepv1.GetVpnRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func setVPN(on bool) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetVpn{SetVpn: &nodekeepv1.SetVpn{On: on}}}
}

func renewVPN() *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RenewVpn{RenewVpn: &nodekeepv1.RenewVpn{}}}
}

func removeVPN() *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveVpn{RemoveVpn: &nodekeepv1.RemoveVpn{}}}
}

// signsIn sets how long the user takes to open the link. Nobody does if it is negative.
func (s *Stack) signsIn(after time.Duration) {
	s.VPN.Change(func(node *fake.VPNNode) { node.SignInTime = after })
}

// withVPN returns a node with a VPN that is on.
func withVPN(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s, b := admin(t)
	s.signsIn(0)
	b.must(setVPN(true))
	return s, b
}

// link waits until a run has a link to sign the node in.
func (b *browser) link(id string) string {
	b.Helper()
	stream, err := b.api.StreamRun(b.Context(), connect.NewRequest(&nodekeepv1.StreamRunRequest{RunId: id}))
	if err != nil {
		b.Fatal(err)
	}
	defer stream.Close()
	for stream.Receive() {
		if stream.Msg().GetRun().GetHasResult() {
			result, err := b.api.GetRunResult(b.Context(), connect.NewRequest(&nodekeepv1.GetRunResultRequest{RunId: id}))
			if err != nil || !result.Msg.GetLink() {
				b.Fatalf("GetRunResult() = %v, %v", result, err)
			}
			return result.Msg.GetValue()
		}
	}
	b.Fatalf("the run has no link: %v", stream.Err())
	return ""
}

func (b *browser) cancel(id string) *nodekeepv1.Run {
	b.Helper()
	if _, err := b.api.CancelRun(b.Context(), connect.NewRequest(&nodekeepv1.CancelRunRequest{RunId: id})); err != nil {
		b.Fatal(err)
	}
	run, _ := b.follow(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_CANCELED || run.GetSummary() != "The run was canceled." {
		b.Errorf("run = %v", run)
	}
	return run
}

func TestVPN(t *testing.T) {
	s, b := admin(t)
	if got := b.vpn(); got.GetState() != vpnMissing || got.GetManaged() || got.GetHomeAddress() != "192.168.1.20" || got.GetDomain() != "home.example.dev" {
		t.Errorf("vpn = %v", got)
	}
	b.refused(setVPN(false))
	b.refused(renewVPN())
	b.refused(removeVPN())

	s.signsIn(time.Second)
	id := b.begin(b.plan(setVPN(true)))
	if got := b.link(id); got != "https://login.tailscale.com/a/0123456789abcd" {
		t.Errorf("link = %s", got)
	}
	run, lines := b.follow(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetHasResult() || !run.GetCanUndo() {
		t.Fatalf("run = %v, log %q", run, lines)
	}
	if strings.Contains(strings.Join(lines, "\n"), "login.tailscale.com") {
		t.Errorf("the log has the link: %q", lines)
	}

	got := b.vpn()
	if got.GetState() != vpnOn || !got.GetManaged() || got.GetName() != "node" || got.GetAddress() != "100.64.0.10" || got.GetAccount() != "alex@example.com" || got.GetNetwork() != "example.com" {
		t.Errorf("vpn = %v", got)
	}
	if end := time.Until(got.GetSignInEndTime().AsTime()); end < 179*24*time.Hour || got.GetRouteAllowed() || !got.GetNamesMissing() {
		t.Errorf("the sign-in ends in %v, vpn = %v", end, got)
	}
	var names []string
	for _, device := range got.GetDevices() {
		names = append(names, device.GetName())
		if device.GetOnline() == (device.GetLastTime() != nil) || device.GetAccount() != "alex@example.com" {
			t.Errorf("device = %v", device)
		}
	}
	if !slices.Equal(names, []string{"laptop", "phone", "tablet"}) {
		t.Errorf("devices = %v", names)
	}
	settings := s.VPN.Node().Settings
	if !slices.Equal(settings.AdvertiseRoutes, []string{"192.168.1.20/32"}) || settings.CorpDNS || settings.AutoUpdate.Apply == nil || *settings.AutoUpdate.Apply {
		t.Errorf("settings = %+v", settings)
	}
	s.publicNames = true
	if got := b.vpn(); got.GetNamesMissing() {
		t.Errorf("vpn = %v", got)
	}
	s.publicNames = false
	s.VPN.Change(func(node *fake.VPNNode) { node.RouteAllowed, node.NamesKnown = true, true })
	if got := b.vpn(); !got.GetRouteAllowed() || got.GetNamesMissing() {
		t.Errorf("vpn = %v", got)
	}
	s.VPN.Change(func(node *fake.VPNNode) { node.NamesKnown, node.Old = false, true })
	if got := b.vpn(); got.GetNamesMissing() {
		t.Errorf("an old Tailscale does not tell who knows the names, and vpn = %v", got)
	}
	b.refused(setVPN(true))
	export, err := b.api.ExportSettings(t.Context(), connect.NewRequest(&nodekeepv1.ExportSettingsRequest{}))
	if err != nil || !strings.Contains(export.Msg.GetContent(), "vpn:\n  '@node':\n    address: 192.168.1.20\n") {
		t.Errorf("export = %v, %v", export, err)
	}

	// Taking it back removes what was not there before.
	if undone, _ := b.keep(b.begin(b.plan(undo(run)))); undone.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || s.Host.Package("tailscale") != "" || b.vpn().GetState() != vpnMissing {
		t.Errorf("undo = %v, vpn = %v", undone, b.vpn())
	}
}

// TestCancelSignInToVPN checks that nothing stays if nobody signs the node in.
func TestCancelSignInToVPN(t *testing.T) {
	s, b := admin(t)
	s.signsIn(-1)
	plan := b.plan(setVPN(true))
	second := b.plan(setVPN(true))
	id := b.begin(plan)
	b.link(id)
	if got := b.inTheWay(second); got.GetRunId() != id || got.GetTitle() != plan.GetTitle() {
		t.Errorf("in the way of a second run = %v", got)
	}
	if got := b.vpn(); got.GetRunId() != id {
		t.Errorf("vpn = %v, and the run is %s", got, id)
	}
	// Somebody can still change the network meanwhile.
	b.must(setRoute("", &nodekeepv1.Route{Host: "albums", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE}))
	if run := b.cancel(id); run.GetHasResult() {
		t.Error("the link is still there")
	}
	if got := b.vpn(); got.GetState() != vpnMissing || s.Host.Package("tailscale") != "" {
		t.Errorf("vpn = %v", got)
	}
	for _, file := range []string{"etc/apt/sources.list.d/tailscale.list", "etc/apt/keyrings/tailscale.asc"} {
		if _, err := os.Stat(filepath.Join(s.Host.Root, file)); err == nil {
			t.Errorf("%s is still there", file)
		}
	}
}

// hasTailscale lets the node begin with a Tailscale that the user has installed.
func (s *Stack) hasTailscale(t *testing.T, edit func(*fake.VPNNode)) {
	t.Helper()
	if err := s.Host.Stream(t.Context(), command.Command{Args: []string{"apt-get", "install", "tailscale"}}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	s.VPN.Change(func(node *fake.VPNNode) {
		node.SignedIn, node.SignInTime, node.Settings.WantRunning = true, 0, true
		node.Settings.AdvertiseRoutes = []string{"10.0.0.0/24"}
		edit(node)
	})
}

// TestTakeOverVPN checks that a Tailscale of the user keeps what it does besides.
func TestTakeOverVPN(t *testing.T) {
	s, b := admin(t)
	s.hasTailscale(t, func(*fake.VPNNode) {})
	if got := b.vpn(); got.GetState() != vpnOn || got.GetManaged() || got.GetSignInEndTime() != nil {
		t.Errorf("vpn = %v", got)
	}
	for _, change := range []*nodekeepv1.Change{setVPN(false), removeVPN()} {
		if got := b.refused(change); !strings.Contains(got, "Take it over first") {
			t.Errorf("refused with %q", got)
		}
	}
	if run := b.must(setVPN(true)); run.GetTitle() != "Take over Tailscale" || run.GetCanUndo() {
		t.Errorf("run = %v", run)
	}
	settings := s.VPN.Node().Settings
	if !b.vpn().GetManaged() || !slices.Equal(settings.AdvertiseRoutes, []string{"10.0.0.0/24", "192.168.1.20/32"}) || settings.CorpDNS {
		t.Errorf("settings = %+v", settings)
	}
	if got := b.refused(renewVPN()); !strings.Contains(got, "never has to") {
		t.Errorf("refused with %q", got)
	}
}

// TestCancelTakeOverVPN checks that a Tailscale of the user is as before if the run does not
// succeed. One whose sign-in is only over keeps its place in the network.
func TestCancelTakeOverVPN(t *testing.T) {
	for name, test := range map[string]struct{ signedIn, offline bool }{
		"signed out": {}, "sign-in is over": {signedIn: true}, "sign-in is over, and the node has restarted": {signedIn: true, offline: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			s.hasTailscale(t, func(node *fake.VPNNode) {
				node.SignedIn, node.Offline, node.SignInEnd, node.SignInTime = test.signedIn, test.offline, time.Now().Add(-time.Hour), -1
			})
			before := s.VPN.Node()
			id := b.begin(b.plan(setVPN(true)))
			b.link(id)
			b.cancel(id)
			after := s.VPN.Node()
			if !reflect.DeepEqual(after.Settings, before.Settings) || after.SignedIn != test.signedIn || s.Host.Package("tailscale") == "" {
				t.Errorf("Tailscale was %+v, and is %+v", before, after)
			}
			if got := b.vpn(); got.GetState() != vpnSignedOut || got.GetManaged() || got.GetRunId() != "" {
				t.Errorf("vpn = %v", got)
			}
			if s.VPN.Open() {
				t.Error("the link of the canceled run still signs the node in")
			}
		})
	}

	// One that the user has stopped does not start with the node afterwards.
	s, b := admin(t)
	s.hasTailscale(t, func(node *fake.VPNNode) { node.SignedIn, node.SignInTime = false, -1 })
	if _, err := s.Host.Output(t.Context(), command.Command{Args: []string{"systemctl", "disable", "--now", "tailscaled.service"}}); err != nil {
		t.Fatal(err)
	}
	id := b.begin(b.plan(setVPN(true)))
	b.link(id)
	b.cancel(id)
	if got := b.vpn(); got.GetState() != vpnBroken || got.GetManaged() {
		t.Errorf("vpn = %v", got)
	}
}

// TestUnapprovedVPN checks that the run does not wait for somebody else.
func TestUnapprovedVPN(t *testing.T) {
	s, b := admin(t)
	s.hasTailscale(t, func(node *fake.VPNNode) { node.SignedIn, node.Unapproved = false, true })
	if run := b.must(setVPN(true)); !strings.Contains(run.GetSummary(), "administrator") {
		t.Errorf("run = %v", run)
	}
	if got := b.vpn(); got.GetState() != nodekeepv1.VpnState_VPN_STATE_UNAPPROVED || !got.GetManaged() {
		t.Errorf("vpn = %v", got)
	}
}

func TestTurnVPNOff(t *testing.T) {
	s, b := withVPN(t)
	// The browser may have come over the VPN, and then nobody presses Keep.
	var run *nodekeepv1.Run
	s.withoutAnswer(t, func() { run, _ = b.apply(setVPN(false)) })
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || b.vpn().GetState() != vpnOn {
		t.Errorf("without an answer, the VPN stays off: %v", run)
	}
	run, _ = b.keep(b.begin(b.plan(setVPN(false))))
	if got := b.vpn(); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || got.GetState() != vpnOff || !got.GetManaged() {
		t.Errorf("run = %v, vpn = %v", run, got)
	}
	b.refused(setVPN(false))
	b.refused(renewVPN())
	b.undo(run)
	if got := b.vpn(); got.GetState() != vpnOn {
		t.Errorf("vpn = %v", got)
	}
}

func TestRemoveVPN(t *testing.T) {
	s, b := withVPN(t)
	var run *nodekeepv1.Run
	s.withoutAnswer(t, func() { run, _ = b.apply(removeVPN()) })
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || b.vpn().GetState() != vpnOn {
		t.Errorf("without an answer, the VPN is gone: %v", run)
	}
	// The user can try it again if the packages cannot change right now.
	s.Host.PurgeFails = true
	if run, _ = b.keep(b.begin(b.plan(removeVPN()))); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !b.vpn().GetManaged() {
		t.Errorf("run = %v, vpn = %v", run, b.vpn())
	}
	s.Host.PurgeFails = false
	b.must(renewVPN())
	if run, _ = b.keep(b.begin(b.plan(removeVPN()))); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetCanUndo() {
		t.Errorf("run = %v", run)
	}
	if got := b.vpn(); got.GetState() != vpnMissing || got.GetManaged() || s.Host.Package("tailscale") != "" {
		t.Errorf("vpn = %v", got)
	}

	// Nobody can be cut off from a VPN that is off, but nothing takes the change back.
	b.must(setVPN(true))
	b.keep(b.begin(b.plan(setVPN(false))))
	if run := b.must(removeVPN()); run.GetCanUndo() {
		t.Errorf("run = %v", run)
	}

	// The user removes it by hand, and installs one of their own.
	b.must(setVPN(true))
	if err := s.Host.Stream(t.Context(), command.Command{Args: []string{"apt-get", "purge", "tailscale"}}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent.HoldVPN(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.hasTailscale(t, func(*fake.VPNNode) {})
	if got := b.vpn(); got.GetManaged() {
		t.Errorf("Nodekeep manages a Tailscale that the user has installed: %v", got)
	}
}

func TestRenewVPN(t *testing.T) {
	s, b := withVPN(t)
	soon := time.Now().Add(time.Hour)
	s.VPN.Change(func(node *fake.VPNNode) { node.SignInEnd, node.SignInTime = soon, -1 })
	id := b.begin(b.plan(renewVPN()))
	b.link(id)
	b.cancel(id)
	if got := b.vpn(); got.GetState() != vpnOn || !got.GetSignInEndTime().AsTime().Equal(soon) {
		t.Errorf("vpn = %v", got)
	}
	if s.VPN.Open() {
		t.Error("the link of the canceled run still signs the node in")
	}

	s.signsIn(0)
	b.must(renewVPN())
	if end := b.vpn().GetSignInEndTime().AsTime(); !end.After(soon) {
		t.Errorf("the sign-in ends at %v", end)
	}
	s.VPN.Change(func(node *fake.VPNNode) { node.SignInEnd = time.Now().Add(-time.Hour) })
	if got := b.vpn(); got.GetState() != vpnSignedOut {
		t.Errorf("vpn = %v", got)
	}
	b.must(renewVPN())
	if got := b.vpn(); got.GetState() != vpnOn {
		t.Errorf("vpn = %v", got)
	}
}

// TestVPNFollowsAddress checks that the devices still find the apps if the node gets another
// address.
func TestVPNFollowsAddress(t *testing.T) {
	s, b := withVPN(t)
	move := func(address string) {
		t.Helper()
		b.must(b.settings("", func(settings *nodekeepv1.Settings) { settings.Address = address }))
	}
	leads := func(address string) {
		t.Helper()
		if got := s.VPN.Node().Settings.AdvertiseRoutes; !slices.Equal(got, []string{address + "/32"}) {
			t.Errorf("the VPN leads to %v, and the node is at %s", got, address)
		}
	}
	s.VPN.Change(func(node *fake.VPNNode) { node.RouteAllowed = true })
	plan := b.plan(b.settings("", func(settings *nodekeepv1.Settings) { settings.Address = "192.168.1.21" }))
	if !strings.Contains(strings.Join(plan.GetWarnings(), " "), "until you have allowed the route") {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	move("192.168.1.21")
	leads("192.168.1.21")

	// A run that waits for the sign-in may bring back settings from before.
	s.VPN.Change(func(node *fake.VPNNode) { node.Settings.AdvertiseRoutes = []string{"192.168.1.20/32"} })
	if err := s.Agent.HoldVPN(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.VPN.Node().Settings.AdvertiseRoutes; !slices.Contains(got, "192.168.1.21/32") {
		t.Errorf("the VPN leads to %v", got)
	}
	s.VPN.Change(func(node *fake.VPNNode) { node.Settings.AdvertiseRoutes = []string{"192.168.1.21/32"} })

	// The address does not depend on Tailscale, and the VPN follows later.
	s.VPN.Change(func(node *fake.VPNNode) { node.Runs = false })
	if got := b.vpn(); got.GetState() != vpnBroken || !got.GetManaged() {
		t.Errorf("vpn = %v", got)
	}
	move("192.168.1.22")
	leads("192.168.1.21")
	s.VPN.Change(func(node *fake.VPNNode) { node.Runs = true })
	if err := s.Agent.HoldVPN(t.Context()); err != nil {
		t.Fatal(err)
	}
	leads("192.168.1.22")

	// One that is off stays so.
	b.keep(b.begin(b.plan(setVPN(false))))
	move("192.168.1.23")
	leads("192.168.1.22")
	if got := b.vpn(); got.GetState() != vpnOff {
		t.Errorf("vpn = %v", got)
	}
	b.must(setVPN(true))
	leads("192.168.1.23")
}

// TestStartBrokenVPN checks that somebody can start the service of Tailscale again.
func TestStartBrokenVPN(t *testing.T) {
	s, b := withVPN(t)
	s.VPN.Change(func(node *fake.VPNNode) { node.Runs = false })
	b.must(setVPN(true))
	if got := b.vpn(); got.GetState() != vpnOn {
		t.Errorf("vpn = %v", got)
	}
}

// TestRepairVPN checks what the agent does by itself after an interrupted run, when nobody is
// there to press Keep or to open a link.
func TestRepairVPN(t *testing.T) {
	s, b := admin(t)
	repair := func(change *nodekeepv1.Change) string {
		t.Helper()
		if err := s.changes.Repair(t.Context(), change); err != nil {
			t.Fatal(err)
		}
		history, err := b.api.ListHistory(t.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		run, _ := b.follow(history.Msg.GetEntries()[0].GetRun().GetId())
		return run.GetSummary()
	}
	s.hasTailscale(t, func(node *fake.VPNNode) { node.SignedIn = false })
	if got := repair(setVPN(true)); !strings.Contains(got, "Somebody has to sign the node in") {
		t.Errorf("the run says %q", got)
	}
	b.must(setVPN(true))
	if repair(setVPN(false)); b.vpn().GetState() != vpnOff {
		t.Errorf("vpn = %v", b.vpn())
	}
	if repair(setVPN(true)); b.vpn().GetState() != vpnOn {
		t.Errorf("vpn = %v", b.vpn())
	}
	if repair(removeVPN()); b.vpn().GetState() != vpnMissing {
		t.Errorf("vpn = %v", b.vpn())
	}

	// The agent has ended while it removed Tailscale.
	b.must(setVPN(true))
	if err := s.Host.Stream(t.Context(), command.Command{Args: []string{"apt-get", "purge", "tailscale"}}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	repair(removeVPN())
	if _, err := os.Stat(filepath.Join(s.Host.Root, "etc/apt/sources.list.d/tailscale.list")); err == nil {
		t.Error("the source of the packages is still there")
	}
	s.hasTailscale(t, func(*fake.VPNNode) {})
	if got := b.vpn(); got.GetManaged() {
		t.Errorf("Nodekeep manages a Tailscale that the user has installed: %v", got)
	}
}

// TestEndOfVPNIsNews checks that the user hears once that the node has to sign in again.
func TestEndOfVPNIsNews(t *testing.T) {
	s, b := withVPN(t)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"patches", "hardware", "release", "jobs"}}, ""))
	s.Engine.Settle()
	s.Internet.Messages()
	check := func(want ...string) {
		t.Helper()
		if got := s.told(b); !slices.Equal(got, want) {
			t.Errorf("the phone has %q, want %q", got, want)
		}
	}
	ends := func(in time.Duration) {
		s.VPN.Change(func(node *fake.VPNNode) { node.SignInEnd = time.Now().Add(in) })
	}
	check()
	ends(6 * 24 * time.Hour)
	check("The sign-in of the VPN ends soon")
	check()
	// Another network may ask for a sign-in each week.
	ends(6*24*time.Hour + time.Hour)
	check("The sign-in of the VPN ends soon")
	// Nobody knows more while Tailscale does not answer.
	s.VPN.Change(func(node *fake.VPNNode) { node.Runs = false })
	check()
	s.VPN.Change(func(node *fake.VPNNode) { node.Runs, node.Offline = true, true })
	check()
	s.VPN.Change(func(node *fake.VPNNode) { node.Offline = false })
	check()
	ends(-time.Hour)
	check("The sign-in of the VPN has ended")
	b.must(renewVPN())
	check()

	// The user has to allow the route to another address.
	b.must(b.settings("", func(settings *nodekeepv1.Settings) { settings.Address = "192.168.1.21" }))
	check("The VPN leads to an old address")
	ends(time.Hour)
	check("The sign-in of the VPN ends soon")
	s.VPN.Change(func(node *fake.VPNNode) { node.RouteAllowed = true })
	check()

	b.keep(b.begin(b.plan(setVPN(false))))
	ends(-time.Hour)
	check()
}
