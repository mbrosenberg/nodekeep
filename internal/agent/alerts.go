package agent

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/attack"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// attackersPause is how long the user hears nothing about more attackers after a message.
const attackersPause = 6 * time.Hour

// toldSecurity is what the user knows about who can get in. A part is nil until the agent has
// looked at it once. What was there before then is no news.
type toldSecurity struct {
	// People are everyone in Pocket ID, by their ID.
	People map[string]toldPerson `json:"people"`
	// Devices are those that nobody had seen before. The value is always true.
	Devices map[string]bool `json:"devices"`
	// Attackers are those that are blocked, and until when.
	Attackers map[string]time.Time `json:"attackers"`
	// AttackersAt is when the user has heard of some.
	AttackersAt time.Time `json:"attackersAt,omitzero"`
	// Tunnels are the addresses for home that a tunnel leads to. The value is always true.
	Tunnels map[string]bool `json:"tunnels"`
}

type toldPerson struct {
	Admin bool `json:"admin,omitempty"`
	// Passkeys are the IDs of those that the user knows.
	Passkeys []string `json:"passkeys,omitempty"`
}

var attackWords = map[string]string{attack.Guess: "guesses passwords", attack.Probe: "looks for gaps", attack.Flood: "sends too many requests"}

// securityNews returns who has got new ways into the node, or has tried to. All of it happens
// once, so nothing says later that it is over.
func (s *service) securityNews(ctx context.Context, known *told) ([]news, error) {
	if known.Security == nil {
		known.Security = &toldSecurity{}
	}
	var found []news
	var problems []error
	for _, look := range []func(context.Context, *toldSecurity) ([]news, error){s.newDevices, s.newRights, s.newAttackers, s.newTunnels} {
		more, err := look(ctx, known.Security)
		found, problems = append(found, more...), append(problems, err)
	}
	return found, errors.Join(problems...)
}

// securityMessage is one that nobody should miss.
func securityMessage(title, text, link string, learn func()) news {
	return news{kind: aboutSecurity, message: messages.Message{Title: title, Text: text, Link: link, Urgent: true}, learn: learn}
}

// silently notes something without a message.
func silently(learn func()) []news { return []news{{kind: aboutSecurity, silent: true, learn: learn}} }

// newDevices returns the sign-ins from devices that nobody had seen before.
func (s *service) newDevices(ctx context.Context, known *toldSecurity) ([]news, error) {
	devices, err := s.Store.Devices(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	now := map[string]bool{}
	var found []news
	for _, device := range devices {
		if known.Devices[device.ID] {
			now[device.ID] = true
			continue
		}
		if device.Known {
			continue
		}
		if known.Devices == nil {
			now[device.ID] = true
			continue
		}
		where := nameOfDevice(device)
		if device.Origin != "" {
			where += ", " + originWords[device.Origin]
		}
		found = append(found, securityMessage("New sign-in for "+device.Name, where+". Not you? Sign it out.", "/people/"+device.Subject, func() { known.Devices[device.ID] = true }))
	}
	if known.Devices == nil || len(now) < len(known.Devices) {
		found = append(silently(func() { known.Devices = now }), found...)
	}
	return found, nil
}

// newRights returns who has become an administrator, and who has got a passkey. It does not
// matter whether that has happened in Nodekeep or in Pocket ID.
func (s *service) newRights(ctx context.Context, known *toldSecurity) ([]news, error) {
	all, err := s.directory(ctx)
	if err != nil || len(all.people) == 0 {
		return nil, err
	}
	now := map[string]toldPerson{}
	var found []news
	for _, user := range all.people {
		passkeys, err := s.Platform.People.Passkeys(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		before, link := known.People[user.ID], "/people/"+user.ID
		person := toldPerson{Admin: !user.Disabled && slices.Contains(all.groupsOf(user), platform.AdminGroup)}
		if person.Admin && !before.Admin {
			found = append(found, securityMessage(user.DisplayName+" is an administrator now", "They can change everything on this node.", link, func() {
				after := known.People[user.ID]
				after.Admin = true
				known.People[user.ID] = after
			}))
		}
		for _, passkey := range passkeys {
			person.Passkeys = append(person.Passkeys, passkey.ID)
			if !slices.Contains(before.Passkeys, passkey.ID) {
				found = append(found, securityMessage("New passkey for "+user.DisplayName, "“"+passkey.Name+"” can sign in from now on. Remove it if you do not know it.", link, func() {
					after := known.People[user.ID]
					after.Passkeys = append(after.Passkeys, passkey.ID)
					known.People[user.ID] = after
				}))
			}
		}
		now[user.ID] = person
	}
	if known.People == nil {
		return silently(func() { known.People = now }), nil
	}
	// What is gone is news again when it comes back.
	left := map[string]toldPerson{}
	for id, before := range known.People {
		if person, still := now[id]; still {
			left[id] = toldPerson{before.Admin && person.Admin, slices.DeleteFunc(slices.Clone(before.Passkeys), func(id string) bool { return !slices.Contains(person.Passkeys, id) })}
		}
	}
	if !maps.EqualFunc(left, known.People, func(a, b toldPerson) bool { return a.Admin == b.Admin && len(a.Passkeys) == len(b.Passkeys) }) {
		found = append(silently(func() { known.People = left }), found...)
	}
	return found, nil
}

// newAttackers returns those that were blocked, all in one message.
func (s *service) newAttackers(ctx context.Context, known *toldSecurity) ([]news, error) {
	if known.Attackers != nil && time.Since(known.AttackersAt) < attackersPause {
		return nil, nil
	}
	state, err := s.firewallState(ctx)
	if err != nil {
		return nil, err
	}
	var seen firewall.Seen
	if state.On {
		if seen, err = s.Firewall.Seen(ctx); err != nil {
			return nil, err
		}
	}
	now := map[string]time.Time{}
	var fresh []string
	for _, attacker := range seen.Attackers {
		address := attacker.Address.String()
		now[address] = attacker.Until
		// The kernel says how much time is left, so the end differs a little at each look.
		if before, ok := known.Attackers[address]; ok && attacker.Until.Before(before.Add(time.Minute)) {
			continue
		}
		kind, host, _ := strings.Cut(attacker.Reason, " ")
		line := address
		if words := attackWords[kind]; words != "" {
			line += " " + words
			if host != "" {
				line += " at " + host
			}
		}
		fresh = append(fresh, line)
	}
	if known.Attackers == nil {
		return silently(func() { known.Attackers = now }), nil
	}
	if len(fresh) == 0 {
		return nil, nil
	}
	lines := fresh[:min(len(fresh), maxNamed)]
	if more := len(fresh) - len(lines); more > 0 {
		lines = append(slices.Clone(lines), "and "+text.Count(more, "other", "others"))
	}
	return []news{securityMessage("Blocked "+text.Count(len(fresh), "attacker", "attackers"), strings.Join(lines, "\n"), "/firewall", func() {
		known.Attackers, known.AttackersAt = now, time.Now()
	})}, nil
}

// newTunnels returns the addresses for home that a tunnel leads to.
func (s *service) newTunnels(ctx context.Context, known *toldSecurity) ([]news, error) {
	refused, err := s.refusedAt(ctx)
	if err != nil {
		return nil, err
	}
	now := map[string]bool{}
	var found []news
	for _, host := range slices.Sorted(maps.Keys(refused)) {
		if refused[host].Tunnel.IsZero() {
			continue
		}
		if now[host] = true; known.Tunnels == nil || known.Tunnels[host] {
			continue
		}
		if internet, err := s.onInternet(ctx, host); err != nil {
			return found, err
		} else if internet {
			continue
		}
		found = append(found, securityMessage("A tunnel leads to "+host, "This address is meant for home only, so Nodekeep refuses everyone who comes through the tunnel. Remove the address from the tunnel, or make it reachable from the internet.", "/routing", func() {
			known.Tunnels[host] = true
		}))
	}
	if known.Tunnels == nil {
		return silently(func() { known.Tunnels = now }), nil
	}
	return found, nil
}
