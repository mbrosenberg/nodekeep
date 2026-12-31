package agent

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/attack"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// factRefused is whom Traefik has refused at an address that is meant for home.
	factRefused = "refused"
	// refusedTime is how long that is worth a word next to the address.
	refusedTime = 24 * time.Hour
	// refusedAgain is how often the agent writes down that it goes on.
	refusedAgain = time.Hour
)

// refusals are the last times that Traefik has refused somebody at an address for home only.
type refusals struct {
	// Tunnel is for somebody who came through a tunnel, and Container for a program in a
	// container of this node.
	Tunnel    time.Time `json:"tunnel,omitzero"`
	Container time.Time `json:"container,omitzero"`
}

// refusedAt returns the refusals of an address that are not too old, by their hosts.
func (s *service) refusedAt(ctx context.Context) (map[string]refusals, error) {
	all, err := store.Facts[refusals](ctx, s.Store, factRefused)
	for host, item := range all {
		for _, at := range []*time.Time{&item.Tunnel, &item.Container} {
			if time.Since(*at) > refusedTime {
				*at = time.Time{}
			}
		}
		all[host] = item
	}
	return all, err
}

// noteRefused remembers that a tunnel leads to an address that is meant for home only, or that
// an app cannot call it.
func (s *service) noteRefused(ctx context.Context, request attack.Request) error {
	// Visitors from the internet itself are refused all the time.
	if request.Status != http.StatusForbidden || request.Answered || !homenet.Contains(request.Address) {
		return nil
	}
	noted, err := store.OptionalFact[refusals](ctx, s.Store, factRefused, request.Host)
	if err != nil {
		return err
	}
	// A tunnel ends in a program on this node, or somewhere else at home. That of Cloudflare and
	// Funnel say who they are. For all others, there is a browser that does not run in a container.
	at := &noted.Container
	if request.Tunnelled || request.Proxied || request.Browser {
		at = &noted.Tunnel
	}
	if request.Time.Sub(*at) < refusedAgain {
		return nil
	}
	if !request.Tunnelled && !request.Proxied {
		home, err := s.Platform.Home(ctx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(home, func(network string) bool { return netip.MustParsePrefix(network).Contains(request.Address) }) {
			return nil // Somebody at home who may not open the app.
		}
	}
	if internet, err := s.onInternet(ctx, request.Host); err != nil || internet {
		return err
	}
	*at = request.Time
	if err := s.Store.SaveFact(ctx, factRefused, request.Host, noted); err != nil {
		return err
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_NETWORK)
	return s.Store.ForgetFacts(ctx, factRefused, request.Time.Add(-refusedTime))
}

// onInternet reports whether an address is there for everyone on the internet. It is so for one
// that Nodekeep does not know, because nobody has decided that it is for home.
func (s *service) onInternet(ctx context.Context, host string) (bool, error) {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return false, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return false, err
	}
	all := slices.Concat(settings.Routes(routes), routes)
	i := slices.IndexFunc(all, func(route platform.Route) bool { return route.Host == host })
	return i < 0 || all[i].Internet, nil
}
