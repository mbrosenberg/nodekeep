package agent

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

func homeDeviceToProto(device *platform.Device) *nodekeepv1.HomeDevice {
	if device == nil {
		return nil
	}
	result := &nodekeepv1.HomeDevice{Title: device.Title, Address: device.Address}
	if device.Certificate != nil {
		result.Certificate, result.Public = device.Certificate.PEM, device.Certificate.Public
	}
	return result
}

func readDevice(wanted *nodekeepv1.HomeDevice) *platform.Device {
	device := &platform.Device{Title: wanted.GetTitle(), Address: wanted.GetAddress()}
	if wanted.GetCertificate() != "" {
		device.Certificate = &platform.DeviceCertificate{PEM: wanted.GetCertificate(), Public: wanted.GetPublic()}
	}
	return device
}

func certificateToProto(certificate platform.DeviceCertificate) *nodekeepv1.DeviceCertificate {
	return &nodekeepv1.DeviceCertificate{
		Certificate: certificate.PEM, Fingerprint: certificate.Fingerprint(), Public: certificate.Public, EachTime: certificate.EachTime(),
	}
}

// targetTitle returns what the user calls the app or the device that an address leads to.
func targetTitle(route platform.Route, hosted map[string]apps.App) string {
	if route.Device != nil {
		return route.Title()
	}
	return cmp.Or(hosted[route.App].Title, route.App)
}

// deviceDifferences are those between two addresses that only devices have.
func deviceDifferences(before, after *platform.Route) []*nodekeepv1.Difference {
	words := func(route *platform.Route) (title, certificate string) {
		if route == nil || route.Device == nil {
			return "", ""
		}
		if route.Device.Certificate != nil {
			certificate = "SHA-256 " + route.Device.Certificate.Fingerprint()
		}
		return route.Device.Title, certificate
	}
	oldTitle, oldCertificate := words(before)
	title, certificate := words(after)
	return differences([3]string{"Name", oldTitle, title}, [3]string{"Certificate of the device", oldCertificate, certificate})
}

// planSetDevice plans an address that leads to a device at home. before is nil for a new one.
func (s *service) planSetDevice(ctx context.Context, user store.User, before *platform.Route, request *nodekeepv1.SetRoute) (*change.Plan, error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	after, err := s.checkRoute(ctx, "", request.GetHost(), request.GetRoute())
	if err != nil {
		return nil, err
	}
	if err := s.Platform.CheckDevice(ctx, *after.Device); err != nil {
		return nil, err
	}
	if after.Scheme == "https" && after.Device.Certificate == nil {
		if after.Device.Certificate, err = s.Platform.FindCertificate(ctx, after); err != nil {
			return nil, fault.Newf("%w Nodekeep has to see its certificate once.", err)
		}
	}
	plan, err := s.planRoute(user, after.Title(), before, &after)
	if err != nil {
		return nil, err
	}
	if certificate := after.Device.Certificate; certificate != nil && !certificate.EachTime() {
		plan.Warnings = append(plan.Warnings, "Traefik cannot compare the certificate of the device, because it has no name or has ended. Nodekeep looks at it every minute instead.")
	}
	plan.Expect(func(ctx context.Context) error {
		return errors.Join(s.Platform.CheckDevice(ctx, *after.Device), s.sameSettings(ctx, settings))
	})
	return plan, nil
}

// deviceProblems returns the messages about devices that show another certificate, by the host of the
// address.
func (s *service) deviceProblems(ctx context.Context) (map[string]messages.Message, error) {
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	others, err := s.Platform.OtherCertificates(ctx, routes)
	if err != nil {
		return nil, err
	}
	found := map[string]messages.Message{}
	for _, route := range routes {
		if _, ok := others[route.Host]; ok {
			found[route.Host] = messages.Message{
				Title: "The device at " + route.Host + " shows another certificate", Link: "/routing/address?host=" + route.Host,
				Text: "Nodekeep leads nobody there any more. If you have renewed the certificate, or installed the device anew, accept the new one. Otherwise, something else may answer in its place.",
			}
		}
	}
	return found, nil
}

// checkTarget returns why Traefik cannot go to a port of a container.
func (s *service) checkTarget(ctx context.Context, service apps.Service, port int) error {
	other, shares := strings.CutPrefix(service.NetworkMode, "service:")
	switch {
	case shares:
		return fault.Newf("%s uses the network of the service %s. Choose the container of that one, with the same port.", service.Container, other)
	case service.NetworkMode == "none":
		return fault.Newf("%s has no network, so nobody can open it.", service.Container)
	case service.NetworkMode == "bridge":
		return fault.Newf("Traefik does not reach %s, because its network_mode is bridge. Remove that from its Compose file first.", service.Container)
	case service.NetworkMode != "host":
		return nil
	case port == 80 || port == 443:
		return fault.Newf("The port %d of the node belongs to Traefik. Let %s use another one.", port, service.Container)
	}
	config, _, err := store.Optional[firewallConfig](ctx, s.Store, kindFirewall, nodeTarget)
	for _, rule := range config.Rules {
		if rule.Closes(uint16(port), "tcp") { //nolint:gosec // A port.
			return fault.Newf("The rule %q of the firewall keeps Traefik out of port %d too. Block a single address, or your home network, instead.", rule.Title, port)
		}
	}
	return err
}

// TestRoute asks what an address leads to like Traefik would. Nobody has saved it yet, so most of it
// can still be missing.
func (s *service) TestRoute(ctx context.Context, req *connect.Request[nodekeepv1.TestRouteRequest]) (*connect.Response[nodekeepv1.TestRouteResponse], error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return nil, err
	}
	route := readRoute(req.Msg.GetRoute().GetApp(), req.Msg.GetRoute())
	route.Host, route.Access = settings.Below(cmp.Or(route.Host, "test")), platform.AccessEveryone
	if err := route.Check(settings); err != nil {
		return nil, err
	}
	response := &nodekeepv1.TestRouteResponse{}
	if route.Device != nil {
		response.Proxy = settings.Address
		err = s.testDevice(ctx, route, response)
	} else {
		err = s.testApp(ctx, route, response)
	}
	if known := (*fault.Error)(nil); errors.As(err, &known) {
		response.Problem = text.Sentence(known.Error())
	} else if err != nil {
		return nil, err
	}
	return connect.NewResponse(response), nil
}

func (s *service) testDevice(ctx context.Context, route platform.Route, response *nodekeepv1.TestRouteResponse) error {
	home, err := s.Platform.Home(ctx)
	if err != nil {
		return err
	}
	other, err := s.Platform.LookAt(ctx, route, home)
	if other != nil { // It is one to accept, or the first one.
		response.Certificate = certificateToProto(*other)
		if route.Device.Certificate != nil {
			return err
		}
		route.Device.Certificate = other
	} else if err != nil {
		return err
	} else if route.Device.Certificate != nil {
		response.Certificate = certificateToProto(*route.Device.Certificate)
	}
	return s.Platform.Ask(ctx, route)
}

func (s *service) testApp(ctx context.Context, route platform.Route, response *nodekeepv1.TestRouteResponse) error {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(containers, func(c docker.Container) bool { return c.Name == route.Container && c.Stack == route.App })
	if i < 0 || !runs(containers[i]) {
		return fault.Newf("%s does not run.", route.Container)
	}
	situated, err := s.Platform.Situate(ctx, []platform.Route{route}, containers)
	if err != nil {
		return err
	}
	if situated[0].OnNode {
		networks, err := s.Docker.Networks(ctx)
		if err != nil {
			return err
		}
		for _, network := range networks {
			if network.Name == platform.ControlNetwork && len(network.Subnets) > 0 {
				response.Proxy = network.Subnets[0].String()
			}
		}
	}
	return s.Platform.Try(ctx, situated[0])
}
