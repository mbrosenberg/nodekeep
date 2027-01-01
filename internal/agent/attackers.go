package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/attack"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// visitorLines is how much of the log of Traefik counts that was written while nobody has
// looked, such as after Traefik or Docker has started again.
const visitorLines = 1000

// factBlocked is who was blocked, by their address.
const factBlocked = "blocked"

type blocked struct {
	Kind string `json:"kind"`
	// Host is the address of the app that was attacked. Empty if there was none.
	Host string    `json:"host,omitempty"`
	At   time.Time `json:"at"`
}

var attackKinds = map[string]nodekeepv1.AttackKind{
	attack.Guess: nodekeepv1.AttackKind_ATTACK_KIND_GUESS, attack.Probe: nodekeepv1.AttackKind_ATTACK_KIND_PROBE, attack.Flood: nodekeepv1.AttackKind_ATTACK_KIND_FLOOD,
}

// WatchVisitors follows the log of Traefik until it ends, and blocks who attacks an app. It also
// notes who was refused at an address for home that should be there.
func (s *service) WatchVisitors(ctx context.Context) error {
	traefik, err := s.Docker.Named(ctx, platform.Traefik)
	if errors.Is(err, docker.ErrNotFound) {
		return nil // not set up yet
	}
	if err != nil {
		return err
	}
	finder := &attack.Finder{AsksForPassword: func(host string) bool {
		route, err := s.Platform.Route(ctx, host)
		return err == nil && route.Internet && route.Open()
	}}
	_, err = s.Docker.Logs(ctx, traefik.ID, docker.LogQuery{Tail: visitorLines, Follow: true}, func(line docker.LogLine) error {
		if !line.Time.After(s.lastVisit) {
			return nil
		}
		s.lastVisit = line.Time
		request, ok := attack.Parse(line.Message, line.Time)
		if !ok {
			return nil
		}
		if err := s.noteRefused(ctx, request); err != nil {
			slog.Warn("cannot note who was refused", "host", request.Host, "error", err)
		}
		if found, ok := finder.Add(request); ok {
			if err := s.blockAttacker(ctx, found); err != nil {
				slog.Error("cannot block an attacker", "address", found.Address, "error", err)
			}
		}
		return ctx.Err()
	})
	return err
}

// blockAttacker keeps somebody out for a while, unless the user has decided otherwise.
func (s *service) blockAttacker(ctx context.Context, found attack.Attack) error {
	s.firewallChange.Lock() // Otherwise, the user could turn this off in between.
	defer s.firewallChange.Unlock()
	if spared, err := s.whySpared(ctx, found.Address); err != nil || spared != "" {
		return err
	}
	reason := s.blockReason(ctx, found.Kind, found.Host)
	_, found.Host, _ = strings.Cut(reason, " ")
	if err := s.Firewall.Block(ctx, found.Address, reason, firewall.BlockTime); err != nil {
		return err
	}
	if err := s.noteBlocked(ctx, found); err != nil {
		slog.Error("cannot note who was blocked", "address", found.Address, "error", err)
	}
	slog.Info("blocked an attacker", "address", found.Address, "reason", reason)
	s.Events.Publish(nodekeepv1.Topic_TOPIC_FIREWALL)
	return nil
}

// whySpared says why nobody may keep an address out as an attacker. It is empty if they may.
func (s *service) whySpared(ctx context.Context, address netip.Addr) (string, error) {
	state, err := s.firewallState(ctx)
	if err != nil {
		return "", err
	}
	// Devices at home can seem to come from the router if they use its address on the internet.
	router, err := s.Platform.PublicRecord(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case !state.On:
		return "The firewall is off.", nil
	case state.SparesAttackers:
		return "The blocking of attackers is off.", nil
	case !address.Is4() || homenet.Contains(address):
		return fmt.Sprintf("%s is not on the internet. Add a rule to keep it out.", address), nil
	case router.Address == address.String():
		return fmt.Sprintf("%s is the address of your router. Your own devices can come from there.", address), nil
	case state.trusts(address):
		return fmt.Sprintf("A rule of yours allows %s.", address), nil
	}
	return "", nil
}

// blockReason returns what the firewall remembers about an attack. Somebody can ask for any text, so
// only a host that is an address of this node is in it.
func (s *service) blockReason(ctx context.Context, kind, host string) string {
	if _, err := s.Platform.Route(ctx, host); err != nil {
		return kind
	}
	return kind + " " + host
}

// noteBlocked remembers for the message who was blocked, also if the user lets them in again or the
// node restarts before. Whoever comes back within the time of a block is no news.
func (s *service) noteBlocked(ctx context.Context, found attack.Attack) error {
	now := time.Now()
	if err := s.Store.ForgetFacts(ctx, factBlocked, now.Add(-firewall.BlockTime)); err != nil {
		return err
	}
	if _, err := store.Fact[blocked](ctx, s.Store, factBlocked, found.Address.String()); !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return s.Store.SaveFact(ctx, factBlocked, found.Address.String(), blocked{found.Kind, found.Host, now})
}

// trusts reports whether a rule of the user lets in an address by name.
func (f firewallState) trusts(address netip.Addr) bool {
	return slices.ContainsFunc(f.Rules, func(rule firewall.Rule) bool { return rule.Trusts(address) })
}

// unblockTrusted lets in the attackers that a rule of the user lets in by name.
func (s *service) unblockTrusted(ctx context.Context, state firewallState) error {
	if !state.On {
		return nil
	}
	seen, err := s.Firewall.Seen(ctx)
	for _, attacker := range seen.Attackers {
		if state.trusts(attacker.Address) {
			err = errors.Join(err, s.Firewall.Unblock(ctx, attacker.Address))
		}
	}
	return err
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

func (s *service) planUnblockAttacker(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	address, err := netip.ParseAddr(c.GetUnblockAttacker().GetAddress())
	if err != nil {
		return nil, fault.New("This is not an address.")
	}
	seen, err := s.Firewall.Seen(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(seen.Attackers, func(attacker firewall.Attacker) bool { return attacker.Address == address })
	if i < 0 {
		return nil, fault.Missing("%s is not blocked any more.", address)
	}
	kind, host, _ := strings.Cut(seen.Attackers[i].Reason, " ")
	plan := &change.Plan{Title: fmt.Sprintf("Unblock %s", address), Summary: fmt.Sprintf("%s gets in again. If it attacks again, it is blocked again.", address), Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FIREWALL}}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_BlockAttacker{BlockAttacker: &nodekeepv1.BlockAttacker{
		Address: address.String(), Kind: attackKinds[kind], Host: host, EndTime: timestamppb.New(seen.Attackers[i].Until),
	}}}
	plan.Steps = []change.Step{{Title: "Let it in", Do: func(ctx context.Context, _ *change.Run) error { return s.Firewall.Unblock(ctx, address) }}}
	return plan, nil
}

func (s *service) planBlockAttacker(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	wanted := c.GetBlockAttacker()
	address, err := netip.ParseAddr(wanted.GetAddress())
	if err != nil {
		return nil, fault.New("This is not an address.")
	}
	kind := ""
	for name, known := range attackKinds {
		if known == wanted.GetKind() {
			kind = name
		}
	}
	if kind == "" {
		return nil, fault.New("Say what the attacker has done.")
	}
	// allowed says why nobody may block the address now. The state can change until the run begins.
	allowed := func(ctx context.Context) error {
		spared, err := s.whySpared(ctx, address)
		if err != nil {
			return err
		}
		left := time.Until(wanted.GetEndTime().AsTime())
		switch {
		case spared != "":
			return fault.New(spared)
		case left <= 0:
			return fault.Newf("The time of %s is over.", address)
		case left > firewall.BlockTime:
			return fault.New("An attacker stays out for a day at most.")
		}
		return nil
	}
	if err := allowed(ctx); err != nil {
		return nil, err
	}
	plan := &change.Plan{Title: fmt.Sprintf("Block %s", address), Summary: fmt.Sprintf("%s reaches nothing on this node again.", address), Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_FIREWALL}}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_UnblockAttacker{UnblockAttacker: &nodekeepv1.UnblockAttacker{Address: address.String()}}}
	plan.Steps = []change.Step{{Title: "Keep it out", Do: func(ctx context.Context, _ *change.Run) error {
		s.firewallChange.Lock()
		defer s.firewallChange.Unlock()
		if err := allowed(ctx); err != nil {
			return err
		}
		return s.Firewall.Block(ctx, address, s.blockReason(ctx, kind, wanted.GetHost()), time.Until(wanted.GetEndTime().AsTime()))
	}}}
	return plan, nil
}
