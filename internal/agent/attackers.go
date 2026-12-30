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

	"github.com/mbrosenberg/nodekeep/internal/agent/attack"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// visitorLines is how much of the log of Traefik counts that was written while nobody has
// looked, such as during an update of the agent.
const visitorLines = 1000

var attackKinds = map[string]nodekeepv1.AttackKind{
	attack.Guess: nodekeepv1.AttackKind_ATTACK_KIND_GUESS, attack.Probe: nodekeepv1.AttackKind_ATTACK_KIND_PROBE, attack.Flood: nodekeepv1.AttackKind_ATTACK_KIND_FLOOD,
}

// WatchVisitors follows the log of Traefik until it ends, and blocks who attacks an app.
func (s *service) WatchVisitors(ctx context.Context) error {
	traefik, err := s.Docker.Named(ctx, platform.Traefik)
	if errors.Is(err, docker.ErrNotFound) {
		return nil // not set up yet
	}
	if err != nil {
		return err
	}
	finder := &attack.Finder{AsksForPassword: func(host string) bool {
		route, ok := s.routeOf(ctx, host)
		return ok && route.Internet && route.Open()
	}}
	if oldest := time.Now().Add(-attack.Window); s.lastVisit.Before(oldest) {
		s.lastVisit = oldest
	}
	return s.Docker.Logs(ctx, traefik.ID, visitorLines, true, func(line docker.LogLine) error {
		if !line.Time.After(s.lastVisit) {
			return nil // It was already looked at, or counts no more.
		}
		s.lastVisit = line.Time
		request, ok := attack.Parse(line.Message, line.Time)
		if !ok {
			return nil
		}
		if found, ok := finder.Add(request); ok {
			if err := s.blockAttacker(ctx, found); err != nil {
				slog.Error("cannot block an attacker", "address", found.Address, "error", err)
			}
		}
		return ctx.Err()
	})
}

func (s *service) routeOf(ctx context.Context, host string) (platform.Route, bool) {
	routes, err := s.Platform.Routes(ctx)
	i := slices.IndexFunc(routes, func(route platform.Route) bool { return route.Host == host })
	if err != nil || i < 0 {
		return platform.Route{}, false
	}
	return routes[i], true
}

// blockAttacker keeps somebody out for a while, unless the user has decided otherwise.
func (s *service) blockAttacker(ctx context.Context, found attack.Attack) error {
	state, err := s.firewallState(ctx)
	if err != nil || !state.On || state.SparesAttackers || slices.ContainsFunc(state.Rules, func(rule firewall.Rule) bool { return rule.Trusts(found.Address) }) {
		return err
	}
	reason := found.Kind
	if _, ok := s.routeOf(ctx, found.Host); ok {
		reason += " " + found.Host
	}
	if err := s.Firewall.Block(ctx, found.Address, reason); err != nil {
		return err
	}
	slog.Info("blocked an attacker", "address", found.Address, "reason", reason)
	s.Events.Publish(nodekeepv1.Topic_TOPIC_FIREWALL)
	return nil
}

func (s *service) planSetAttackerBlocking(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	before, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	after := before
	if after.SparesAttackers = !c.GetSetAttackerBlocking().GetOn(); after.SparesAttackers == before.SparesAttackers {
		return nil, change.ErrNothing
	}
	plan := &change.Plan{Title: "Block attackers", Summary: "Who attacks an app from the internet reaches nothing on this node for a day."}
	if after.SparesAttackers {
		plan.Title, plan.Summary = "Stop blocking attackers", "Nobody is blocked without a rule, and everyone who was gets in again."
	}
	plan.Locks, plan.Topics = []string{networkLock}, []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FIREWALL}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SetAttackerBlocking{SetAttackerBlocking: &nodekeepv1.SetAttackerBlocking{On: after.SparesAttackers}}}
	put := func(ctx context.Context, state firewallState) error {
		s.firewallChange.Lock()
		defer s.firewallChange.Unlock()
		if err := store.Save(ctx, s.Store, user.Actor(), kindFirewall, nodeTarget, state.firewallConfig); err != nil || !state.On || !state.SparesAttackers {
			return err
		}
		return s.Firewall.UnblockAll(ctx)
	}
	plan.Steps = []change.Step{{
		Title: "Save it",
		Do:    func(ctx context.Context, _ *change.Run) error { return put(ctx, after) },
		Undo:  func(ctx context.Context, _ *change.Run) error { return put(ctx, before) },
	}}
	plan.Expect(s.sameFirewall(before))
	return plan, nil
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

func (s *service) planUnblockAttacker(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	address, err := netip.ParseAddr(c.GetUnblockAttacker().GetAddress())
	if err != nil {
		return nil, fault.New("This is not an address.")
	}
	seen, err := s.Firewall.Seen(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(seen.Attackers, func(attacker firewall.Attacker) bool { return attacker.Address == address }) {
		return nil, fault.Missing("%s is not blocked any more.", address)
	}
	plan := &change.Plan{Title: fmt.Sprintf("Unblock %s", address), Summary: fmt.Sprintf("%s gets in again. If it attacks again, it is blocked again.", address), Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FIREWALL}}
	plan.Steps = []change.Step{{Title: "Let it in", Do: func(ctx context.Context, _ *change.Run) error { return s.Firewall.Unblock(ctx, address) }}}
	return plan, nil
}
