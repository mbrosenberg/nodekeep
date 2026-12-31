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

	errNoDevice = fault.Missing("This device is not signed in any more.")
)

// originOf says from where an address reaches the node. home are the networks that count as home
// for Traefik. tunnel tells that the request itself says that it comes through one.
func originOf(address string, tunnel bool, home []string) string {
	parsed, err := netip.ParseAddr(address)
	if err != nil {
		return ""
	}
	parsed = parsed.Unmap()
	inside := slices.ContainsFunc(home, func(network string) bool {
		prefix, err := netip.ParsePrefix(network)
		return err == nil && prefix.Contains(parsed)
	})
	switch {
	case !homenet.Contains(parsed):
		return fromInternet
	case tunnel || !inside: // The address is that of the program at the end of the tunnel.
		return fromTunnel
	case slices.ContainsFunc(vpnNetworks, func(network netip.Prefix) bool { return network.Contains(parsed) }):
		return fromVPN
	}
	return fromHome
}

// device returns what a sign-in says about its browser.
func (s *service) device(ctx context.Context, req *nodekeepv1.SignInRequest, provider string) store.Device {
	home, err := s.Platform.Home(ctx)
	if err != nil {
		slog.Warn("cannot find out which networks are at home", "error", err)
		home = homenet.Networks
	}
	device := store.Device{Browser: useragent.Words(req.GetUserAgent()), Origin: originOf(req.GetAddress(), req.GetTunnel(), home), Provider: provider}
	if device.Origin != "" {
		device.Address = req.GetAddress()
	}
	// Nobody recognizes a browser without a token.
	device.Token = hashToken(cmp.Or(req.GetDeviceToken(), change.NewID()))
	return device
}

// describe says which device it is, and from where it has signed in.
func describe(device store.Device) string {
	text := nameOfDevice(device)
	if device.Address != "" {
		text += ", from " + device.Address + " " + originTexts[device.Origin]
	}
	return text
}

func nameOfDevice(device store.Device) string { return cmp.Or(device.Browser, "An unknown browser") }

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

// findDevice returns a device of somebody that is signed in, or that nobody knows.
func (s *service) findDevice(ctx context.Context, person, id string) (store.Device, error) {
	devices, err := s.Store.Devices(ctx, time.Now())
	if err != nil {
		return store.Device{}, err
	}
	if i := slices.IndexFunc(devices, func(device store.Device) bool { return device.ID == id && device.Subject == person }); i >= 0 {
		return devices[i], nil
	}
	return store.Device{}, errNoDevice
}

// endSessions ends everything that is still open in some sessions, once they are gone from the
// database.
func (s *service) endSessions(ids []string) {
	s.calls.end(ids)
	s.terminals.end(ids)
}

// signOutDevice ends the session in Pocket ID first, for the same reason as signOut.
func (s *service) signOutDevice(ctx context.Context, device store.Device) error {
	var err error
	if device.Provider != "" {
		err = s.Platform.People.EndSession(ctx, device.Subject, device.Provider)
	} else {
		// Nobody knows which one it is. Other devices stay signed in here, and need the passkey for
		// the next app.
		err = s.Platform.People.EndSessions(ctx, device.Subject)
	}
	ids, err2 := s.Store.DeleteSessionsOn(ctx, device.ID)
	s.endSessions(ids)
	return errors.Join(err, err2)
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
		summary += " If it signs in again, you hear of it again."
	}
	check := func(ctx context.Context) (err error) {
		device, err = s.findDevice(ctx, user.ID, device.ID) // It can have signed in anew.
		return err
	}
	plan, err := peoplePlan(ctx, "Sign out a device of "+user.DisplayName, summary, check,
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
	plan, err := peoplePlan(ctx, title, summary,
		func(ctx context.Context) error {
			_, err := s.findDevice(ctx, user.ID, device.ID)
			return err
		},
		change.Step{Title: "Remember the device", Do: func(ctx context.Context, _ *change.Run) error { return s.Store.AcceptDevice(ctx, device.ID, known) }})
	if err != nil {
		return nil, err
	}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptDevice{AcceptDevice: &nodekeepv1.AcceptDevice{PersonId: user.ID, DeviceId: device.ID, Unknown: known}}}
	return plan, nil
}
