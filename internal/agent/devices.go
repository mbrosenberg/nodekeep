package agent

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/useragent"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// From where somebody reaches the node.
const (
	fromHome     = "home"
	fromVPN      = "vpn"
	fromInternet = "internet"
	fromTunnel   = "tunnel"
)

// maxProviderSessions is how many sessions in Pocket ID a sign-out ends one by one.
const maxProviderSessions = 30

var (
	origins = map[string]nodekeepv1.Origin{
		fromHome: nodekeepv1.Origin_ORIGIN_HOME, fromVPN: nodekeepv1.Origin_ORIGIN_VPN, fromInternet: nodekeepv1.Origin_ORIGIN_INTERNET, fromTunnel: nodekeepv1.Origin_ORIGIN_TUNNEL,
	}
	// originTexts follow an address.
	originTexts = map[string]string{fromHome: "at home", fromVPN: "over the VPN", fromInternet: "on the internet", fromTunnel: "through a tunnel"}
	// originWords stand alone.
	originWords = map[string]string{fromHome: "from home", fromVPN: "over the VPN", fromInternet: "from the internet", fromTunnel: "through a tunnel"}

	// vpnNetworks have the addresses that Tailscale gives to devices.
	vpnNetworks = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

	errNoDevice = fault.Missing("There is no such device any more.")
)

// originOf says from where an address reaches the node. home are the networks that count as home
// for Traefik. tunnel tells that the request itself says that it comes through one.
func originOf(address string, tunnel bool, home []netip.Prefix) string {
	parsed, err := netip.ParseAddr(address)
	if err != nil {
		return ""
	}
	parsed = parsed.Unmap()
	switch {
	case !homenet.Contains(parsed):
		return fromInternet
	case tunnel || !homenet.In(parsed, home): // The address is that of the program at the end of the tunnel.
		return fromTunnel
	case homenet.In(parsed, vpnNetworks):
		return fromVPN
	}
	return fromHome
}

// device returns what a sign-in says about its browser.
func (s *service) device(ctx context.Context, req *nodekeepv1.SignInRequest, provider string) (store.Device, error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return store.Device{}, err
	}
	home, err := s.Platform.Home(ctx)
	if err != nil {
		slog.Warn("cannot find out which networks are at home", "error", err)
		home = homenet.WithoutNode(nil, nil)
	}
	device := store.Device{Browser: useragent.Words(req.GetUserAgent()), Origin: originOf(req.GetAddress(), req.GetTunnel(), home), Provider: provider, Domain: settings.Domain}
	if device.Origin != "" {
		device.Address = req.GetAddress()
	}
	// Nobody recognizes a browser without a token.
	device.Token = hashToken(cmp.Or(req.GetDeviceToken(), change.NewID()))
	if req.GetReplacedToken() != "" {
		device.Replaced = hashToken(req.GetReplacedToken())
	}
	return device, nil
}

// describeDevice says which device it is, and from where it has signed in.
func describeDevice(device store.Device) string {
	text := nameOfDevice(device)
	if device.Address != "" {
		text += ", from " + device.Address + " " + originTexts[device.Origin]
	}
	return text
}

func nameOfDevice(device store.Device) string { return nameOfBrowser(device.Browser) }

func nameOfBrowser(browser string) string { return cmp.Or(browser, "A browser") }

// optionalTimestamp returns nothing for a time that nobody knows.
func optionalTimestamp(at time.Time) *timestamppb.Timestamp {
	if at.IsZero() {
		return nil
	}
	return timestamppb.New(at)
}

// deviceToProto returns a device as the page of a person shows it. own is the one that asks.
func deviceToProto(device store.Device, own string) *nodekeepv1.Device {
	item := &nodekeepv1.Device{
		Id: device.ID, Browser: device.Browser, Address: device.Address, Origin: origins[device.Origin], SignInTime: optionalTimestamp(device.Last), FirstTime: optionalTimestamp(device.First),
		SignedIn: len(device.Sessions) > 0, Unknown: !device.Known, Own: device.ID == own,
	}
	var since, used time.Time
	for _, session := range device.Sessions {
		// A session begins its lifetime with the sign-in, and its time without a use with each use.
		lifetime, idle := limits(session.Host)
		if began := session.ExpiresAt.Add(-lifetime); since.IsZero() || began.Before(since) {
			since = began
		}
		if last := session.IdleAt.Add(-idle); last.After(used) {
			used = last
		}
	}
	item.SinceTime, item.UseTime = optionalTimestamp(since), optionalTimestamp(used)
	return item
}

// findDevice returns a device of somebody, whether it is signed in or not.
func (s *service) findDevice(ctx context.Context, person, id string) (store.Device, error) {
	device, err := s.Store.Device(ctx, person, id)
	if errors.Is(err, store.ErrNotFound) {
		err = errNoDevice
	}
	return device, err
}

// endSessions ends everything that is still open in some sessions, once they are gone from the
// database.
func (s *service) endSessions(ids []string) {
	s.calls.end(ids)
	s.terminals.end(ids)
	s.endNodeTerminal(ids)
}

// signOutDevice ends the sessions in Pocket ID first, for the same reason as signOut.
func (s *service) signOutDevice(ctx context.Context, device store.Device) error {
	known, err := s.Store.ProviderSessions(ctx, device.ID)
	if err != nil {
		return err
	}
	if slices.Contains(known, "") || len(known) > maxProviderSessions {
		// Other devices stay signed in here, and need the passkey for the next app.
		err = s.Platform.People.EndSessions(ctx, device.Subject)
	} else {
		// Each sign-in with a passkey begins another one, and the earlier ones go on.
		for _, id := range known {
			err = errors.Join(err, s.Platform.People.EndSession(ctx, device.Subject, id))
		}
	}
	ids, err2 := s.Store.DeleteSessionsOn(ctx, device.ID)
	s.endSessions(ids)
	return errors.Join(err, err2)
}

// sameDevice returns a check that a device is still there.
func (s *service) sameDevice(device store.Device) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := s.findDevice(ctx, device.Subject, device.ID)
		return err
	}
}

func (s *service) planSignOutSession(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSignOutSession()
	_, user, err := s.findPerson(ctx, request.GetPersonId())
	if err != nil {
		return nil, err
	}
	device, err := s.findDevice(ctx, user.ID, request.GetDeviceId())
	if err != nil {
		return nil, err
	}
	summary := nameOfDevice(device) + " is signed out of Nodekeep and of all apps."
	if !device.Known {
		summary += " If it signs in again, Nodekeep warns you again."
	}
	plan, err := peoplePlan(ctx, "Sign out a device of "+user.DisplayName, summary, s.sameDevice(device),
		change.Step{Title: "End its sessions", Do: func(ctx context.Context, _ *change.Run) error { return s.signOutDevice(ctx, device) }})
	if err != nil {
		return nil, err
	}
	plan.Warnings = []string{"An app that has a sign-in of its own may keep it open there."}
	return plan, nil
}

func (s *service) planAcceptDevice(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetAcceptDevice()
	_, user, err := s.findPerson(ctx, request.GetPersonId())
	if err != nil {
		return nil, err
	}
	device, err := s.findDevice(ctx, user.ID, request.GetDeviceId())
	if err != nil {
		return nil, err
	}
	known := !request.GetUnknown()
	if device.Known == known {
		return nil, change.ErrNothing
	}
	title, summary := "Accept a device of "+user.DisplayName, nameOfDevice(device)+" is known from now on."
	if !known {
		title, summary = "Mark a device of "+user.DisplayName+" as unknown", nameOfDevice(device)+" is a device that nobody has seen before."
	}
	plan, err := peoplePlan(ctx, title, summary, s.sameDevice(device),
		change.Step{Title: "Remember the device", Do: func(ctx context.Context, _ *change.Run) error { return s.Store.AcceptDevice(ctx, device.ID, known) }})
	if err != nil {
		return nil, err
	}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptDevice{AcceptDevice: &nodekeepv1.AcceptDevice{PersonId: user.ID, DeviceId: device.ID, Unknown: known}}}
	return plan, nil
}
