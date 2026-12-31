package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/email"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factRelay is the address at which the apps find the relay for their emails.
	factRelay = "relay"
	// commonNetwork is the one that every Docker has, and whose address every container reaches.
	commonNetwork = "bridge"
	// usualAddress is that of the node in the common network, unless somebody has changed it.
	usualAddress = "172.17.0.1"
	// recordTime is how long the agent may take to store what has become of an email.
	recordTime = 10 * time.Second
)

// relayState is whether the relay for the emails of the apps runs.
type relayState struct {
	*email.Relay
	// change is locked while it starts or stops.
	change sync.Mutex
	// begun tells that the agent has dealt with the emails that were on their way when it ended.
	begun bool

	mu sync.Mutex
	// at is where it listens. It is not valid while it does not.
	at netip.AddrPort
	// problem is why it should listen, but does not.
	problem string
	end     context.CancelFunc
	ended   chan struct{}
}

// address returns where the relay listens. It is not valid while it does not.
func (r *relayState) address() netip.AddrPort {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.at
}

func (r *relayState) stop() {
	r.mu.Lock()
	end, ended := r.end, r.ended
	r.mu.Unlock()
	if end != nil {
		end()
		<-ended
	}
}

// HoldEmail lets the relay take emails for as long as an app may send some and there is a mail
// server for them.
func (s *service) HoldEmail(ctx context.Context) error {
	s.relay.change.Lock()
	defer s.relay.change.Unlock()
	if !s.relay.begun {
		if err := s.Store.EndEmails(ctx, "Nodekeep has ended in the middle of it."); err != nil {
			return err
		}
		s.relay.begun = true
	}
	senders, err := s.Platform.Emails(ctx)
	if err != nil {
		return err
	}
	settings, err := s.Messages.Settings(ctx)
	if err != nil {
		return err
	}
	before := s.relay.address()
	if len(senders) == 0 || settings.Email == nil {
		s.relay.stop()
		err = nil
	} else {
		err = s.startRelay(ctx)
	}
	s.relay.mu.Lock()
	if s.relay.problem = ""; err != nil {
		s.relay.problem = text.Sentence(err.Error())
	}
	s.relay.mu.Unlock()
	if s.relay.address() != before { // An app with a limit has to reach it too.
		err = errors.Join(err, s.HoldFirewall(ctx))
	}
	return err
}

// startRelay starts the relay, unless it runs at the right address.
func (s *service) startRelay(ctx context.Context) error {
	address, err := s.relayAddress(ctx)
	if err != nil {
		return err
	}
	if s.relay.address() == address {
		return nil
	}
	s.relay.stop()
	if err := s.Store.SaveFact(ctx, factRelay, nodeTarget, address); err != nil {
		return err
	}
	listener, err := s.ListenEmail(ctx, address)
	if err != nil {
		return fault.Newf("Nodekeep cannot take emails from apps at %s, because something else uses this port or address: %w", address, err)
	}
	// It goes on when the run that has started it is over.
	running, end := context.WithCancel(context.WithoutCancel(ctx))
	ended := make(chan struct{})
	s.relay.mu.Lock()
	s.relay.at, s.relay.end, s.relay.ended = address, end, ended
	s.relay.mu.Unlock()
	go func() {
		defer close(ended)
		defer end()
		if err := s.relay.Serve(running, listener); err != nil {
			slog.Error("the relay for emails has ended", "error", err)
		}
		s.relay.mu.Lock()
		s.relay.at, s.relay.end, s.relay.ended = netip.AddrPort{}, nil, nil
		s.relay.mu.Unlock()
	}()
	return nil
}

// relayAddress returns where apps reach the relay: the address of the node in the common network
// of Docker. Every container can reach it, and nobody in the home network or on the internet.
func (s *service) relayAddress(ctx context.Context) (netip.AddrPort, error) {
	networks, err := s.Docker.Networks(ctx)
	if err != nil {
		if known, unknown := store.Fact[netip.AddrPort](ctx, s.Store, factRelay, nodeTarget); unknown == nil {
			return known, nil // Docker can start later than the agent.
		}
		return netip.AddrPort{}, err
	}
	for _, network := range networks {
		if network.Name == commonNetwork && network.Gateway.IsValid() {
			return netip.AddrPortFrom(network.Gateway, email.Port), nil
		}
	}
	return netip.AddrPort{}, fault.New("Docker has no network named bridge with an IPv4 address, and apps reach Nodekeep there. Remove \"bridge\": \"none\" from /etc/docker/daemon.json.")
}

// emailAccess returns how an app reaches the relay. An app has to start also when that is not
// known, so there is always an answer.
func (s *service) emailAccess(ctx context.Context, app string) (platform.EmailAccess, error) {
	address := s.relay.address()
	if !address.IsValid() {
		var err error
		if address, err = s.relayAddress(ctx); err != nil {
			address = netip.AddrPortFrom(netip.MustParseAddr(usualAddress), email.Port)
		}
	}
	settings, err := s.Messages.Settings(ctx)
	access := platform.EmailAccess{Host: address.Addr().String(), Port: int(address.Port()), User: app}
	if settings.Email != nil {
		access.From = settings.Email.Sender(app)
	}
	return access, err
}

// mailroom takes the emails of the apps from the relay.
type mailroom struct{ *service }

// Near returns the apps that may send and that have a container with this address.
func (m mailroom) Near(ctx context.Context, address netip.Addr) ([]string, error) {
	senders, err := m.Platform.Emails(ctx)
	if err != nil {
		return nil, err
	}
	containers, err := m.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	var near []string
	for _, container := range containers {
		if _, ok := senders[container.Stack]; ok && !slices.Contains(near, container.Stack) && m.uses(container, containers, address) {
			near = append(near, container.Stack)
		}
	}
	return near, nil
}

// uses reports whether the connections of a container come from an address.
func (m mailroom) uses(container docker.Container, all []docker.Container, address netip.Addr) bool {
	if i := slices.IndexFunc(all, func(other docker.Container) bool { return container.NetworkOf != "" && other.ID == container.NetworkOf }); i >= 0 {
		container = all[i]
	}
	if container.HostNetwork {
		return address == m.relay.address().Addr()
	}
	return slices.ContainsFunc(container.Networks, func(a docker.Attachment) bool { return slices.Contains(a.Addresses, address) })
}

// Password returns the password of an app. It is empty if the app may not send.
func (m mailroom) Password(ctx context.Context, app string) (string, error) {
	if sends, _, err := m.Platform.Email(ctx, app); err != nil || sends == nil {
		return "", err
	}
	values, err := m.Platform.Vault.Values(ctx, vault.App(app))
	return values[platform.EmailPassword], err
}

// Open starts to hand over an email to the mail server.
func (m mailroom) Open(ctx context.Context, envelope email.Envelope) (email.Transfer, string, string, error) {
	app, _, err := m.loadApp(ctx, envelope.App)
	if err != nil {
		return nil, "", "", err
	}
	// Somebody can have turned it off since the app has signed in.
	if sends, _, err := m.Platform.Email(ctx, envelope.App); err != nil {
		return nil, "", "", err
	} else if sends == nil {
		return nil, "", "", email.Refuse(true, app.Title+" may not send emails.")
	}
	server, password, err := m.Messages.Server(ctx)
	if err != nil {
		return nil, "", "", err
	}
	if server == nil {
		return nil, "", "", email.Refuse(false, "Nodekeep has no mail server.")
	}
	limit := server.Limit()
	id, err := m.Store.BeginEmail(ctx, envelope.App, len(envelope.To), limit, time.Now())
	switch {
	case errors.Is(err, store.ErrEmailLimit):
		m.alarm()
		m.Events.Publish(nodekeepv1.Topic_TOPIC_SETTINGS)
		return nil, "", "", email.Refuse(true, app.Title+" may send "+strconv.Itoa(limit)+" emails a day, and has sent them.")
	case errors.Is(err, store.ErrEmailsFail):
		return nil, "", "", email.Refuse(false, "Too many emails of "+app.Title+" have failed.")
	case err != nil:
		return nil, "", "", err
	}
	sender := server.Sender(envelope.App)
	handover, err := m.Messages.Mail.Open(ctx, server.Server, password, sender, envelope.To)
	if err != nil {
		m.endEmail(id, err)
		return nil, "", "", err
	}
	return &transfer{Handover: handover, room: m, id: id}, sender, app.Title, nil
}

// endEmail stores what has become of an email, without the addresses that a mail server mentions.
func (m mailroom) endEmail(id int64, problem error) {
	// The app may have gone away already.
	ctx, cancel := context.WithTimeout(context.Background(), recordTime)
	defer cancel()
	result, reason := store.EmailSent, ""
	if problem != nil {
		result, reason = store.EmailFailed, email.Anonymous(text.Sentence(problem.Error()))
	}
	if err := m.Store.EndEmail(ctx, id, result, reason); err != nil {
		slog.Error("cannot store what has become of an email", "error", err)
	}
	m.Events.Publish(nodekeepv1.Topic_TOPIC_SETTINGS)
}

// transfer is an email on its way to the mail server that ends up in the history.
type transfer struct {
	*email.Handover
	room mailroom
	id   int64
}

func (t *transfer) Close() error {
	err := t.Handover.Close()
	t.room.endEmail(t.id, err)
	return err
}

func (t *transfer) Abort(reason error) {
	t.Handover.Abort()
	t.room.endEmail(t.id, reason)
}

// unreachable returns the containers of an app that cannot reach the relay, because their networks
// do not lead to the node. services are those that count, or nil for all.
func (d dockerNetworks) unreachable(app string, services []string) []string {
	leads := map[string]bool{}
	for _, network := range d.networks {
		leads[network.ID] = network.Name == "host" || network.Interface != "" && !network.Internal
	}
	var names []string
	for _, container := range d.containers {
		if container.Stack != app || services != nil && !slices.Contains(services, container.Service) || container.HostNetwork || container.NetworkOf != "" {
			continue
		}
		if !slices.ContainsFunc(container.Networks, func(a docker.Attachment) bool { return leads[a.NetworkID] }) {
			names = append(names, container.Name)
		}
	}
	slices.SortFunc(names, strings.Compare)
	return names
}
