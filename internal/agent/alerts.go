package agent

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/attack"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// attackersPause is how long the user hears nothing about more attackers after a message.
	attackersPause = 6 * time.Hour
	// personPause is how long the user hears nothing more about the sign-ins of the same person
	// after a message, or about their passkeys. Whoever can sign in could otherwise send so many
	// messages that others do not arrive.
	personPause = 15 * time.Minute
	// tunnelGone is how long nobody has come through a tunnel until it is news when somebody does
	// again.
	tunnelGone = 30 * 24 * time.Hour
)

// toldSecurity is what the user knows about who can get in. A part is nil or zero until the agent
// has looked at it once. What was there before then is no news.
type toldSecurity struct {
	// People are everyone in Pocket ID, by their ID.
	People map[string]toldPerson `json:"people"`
	// SignIns are those from new devices, by the ID of the person.
	SignIns map[string]toldSignIns `json:"signIns"`
	// AttackersAt is until when the user knows who was blocked.
	AttackersAt time.Time `json:"attackersAt,omitzero"`
	// Tunnels are the addresses for home that a tunnel leads to, and when somebody has come through
	// it the last time.
	Tunnels map[string]time.Time `json:"tunnels"`
	// Limited is when an app has sent as many emails as it may, by its name.
	Limited map[string]time.Time `json:"limited"`
}

type toldPerson struct {
	Admin bool `json:"admin,omitempty"`
	// Passkeys are the IDs of those that the user knows, and PasskeysAt when they have heard of some.
	Passkeys   []string  `json:"passkeys,omitempty"`
	PasskeysAt time.Time `json:"passkeysAt,omitzero"`
}

type toldSignIns struct {
	// Last is the ID of the last one, and At when the user has heard of it.
	Last int64     `json:"last"`
	At   time.Time `json:"at,omitzero"`
}

var attackWords = map[string]string{attack.Guess: "guesses passwords", attack.Probe: "looks for gaps", attack.Flood: "sends too many requests"}

// securityNews returns who has got new ways into the node, or has tried to. All of it happens
// once, so nothing says later that it is over. The rights come first, because they matter most.
func (s *service) securityNews(ctx context.Context, known *told) ([]news, error) {
	if known.Security == nil {
		known.Security = &toldSecurity{}
	}
	return lookFor(ctx, known.Security, s.newRights, s.newSignIns, s.newTerminal, s.newAttackers, s.newTunnels, s.newLimited)
}

func lookFor(ctx context.Context, known *toldSecurity, looks ...func(context.Context, *toldSecurity) ([]news, error)) ([]news, error) {
	var found []news
	var problems []error
	for _, look := range looks {
		more, err := look(ctx, known)
		found, problems = append(found, more...), append(problems, err)
	}
	return found, errors.Join(problems...)
}

// alarm lets FollowAlarms look at once.
func (s *service) alarm() {
	select {
	case s.alarms <- struct{}{}:
	default: // Somebody is about to look already.
	}
}

// FollowAlarms sends a message as soon as somebody signs in from a new device or can use the
// terminal of the node, or an app has sent as many emails as it may. Until the next look at
// everything, they could otherwise turn the messages off.
func (s *service) FollowAlarms(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.alarms:
		}
		if err := s.tellNews(ctx, func(ctx context.Context, known *told) ([]news, error) {
			if known.Security == nil {
				return nil, nil
			}
			return lookFor(ctx, known.Security, s.newSignIns, s.newTerminal, s.newLimited)
		}); err != nil {
			return err
		}
	}
}

// securityMessage is one that nobody should miss.
func securityMessage(title, text, link string, learn func()) news {
	return news{kind: aboutSecurity, message: messages.Message{Title: title, Text: text, Link: link, Urgent: true}, learn: learn}
}

// silently notes something without a message.
func silently(learn func()) []news { return []news{{kind: aboutSecurity, silent: true, learn: learn}} }

// newSignIns returns who has signed in from a device that nobody had seen before. What has happened
// to the device since does not matter, because whoever has signed in could have accepted it.
func (s *service) newSignIns(ctx context.Context, known *toldSecurity) ([]news, error) {
	strangers, err := s.Store.Strangers(ctx)
	if err != nil {
		return nil, err
	}
	now, fresh := map[string]toldSignIns{}, map[string][]store.Stranger{}
	for _, stranger := range strangers {
		now[stranger.Subject] = toldSignIns{Last: stranger.ID}
		if stranger.ID > known.SignIns[stranger.Subject].Last {
			fresh[stranger.Subject] = append(fresh[stranger.Subject], stranger)
		}
	}
	if known.SignIns == nil {
		return silently(func() { known.SignIns = now }), nil
	}
	var found []news
	for _, person := range slices.Sorted(maps.Keys(fresh)) {
		if time.Since(known.SignIns[person].At) < personPause {
			continue
		}
		var lines []string
		for _, stranger := range fresh[person] {
			line := nameOfBrowser(stranger.Browser)
			if stranger.Origin != "" {
				line += ", " + originWords[stranger.Origin]
			}
			lines = append(lines, line+".")
		}
		title, advice := "New sign-in for ", " Not you? Sign it out."
		if len(lines) > 1 {
			title, advice = text.Count(len(lines), "", "new sign-ins for "), "\nNot you? Sign them out."
		}
		found = append(found, securityMessage(title+fresh[person][0].Name, namedLines(lines)+advice, "/people/"+person, func() {
			known.SignIns[person] = toldSignIns{now[person].Last, time.Now()}
		}))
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
		fresh := 0
		for _, passkey := range passkeys {
			person.Passkeys = append(person.Passkeys, passkey.ID)
			if !slices.Contains(before.Passkeys, passkey.ID) {
				fresh++
			}
		}
		if fresh > 0 && time.Since(before.PasskeysAt) >= personPause {
			// Everyone chooses the names of their passkeys, so a name could be a message of its own.
			title, advice := "New passkey for ", "Whoever has it can sign in. Remove it if you do not know it."
			if fresh > 1 {
				title, advice = text.Count(fresh, "", "new passkeys for "), "Whoever has them can sign in. Remove those that you do not know."
			}
			found = append(found, securityMessage(title+user.DisplayName, advice, link, func() {
				after := known.People[user.ID]
				after.Passkeys, after.PasskeysAt = person.Passkeys, time.Now()
				known.People[user.ID] = after
			}))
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
			left[id] = toldPerson{before.Admin && person.Admin, slices.DeleteFunc(slices.Clone(before.Passkeys), func(id string) bool { return !slices.Contains(person.Passkeys, id) }), before.PasskeysAt}
		}
	}
	if !maps.EqualFunc(left, known.People, func(a, b toldPerson) bool { return a.Admin == b.Admin && len(a.Passkeys) == len(b.Passkeys) }) {
		found = append(silently(func() { known.People = left }), found...)
	}
	return found, nil
}

// newAttackers returns those that were blocked, all in one message.
func (s *service) newAttackers(ctx context.Context, known *toldSecurity) ([]news, error) {
	now := time.Now()
	learn := func() { known.AttackersAt = now }
	if known.AttackersAt.IsZero() {
		return silently(learn), nil
	}
	if now.Sub(known.AttackersAt) < attackersPause {
		return nil, nil
	}
	all, err := store.Facts[blocked](ctx, s.Store, factBlocked)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, address := range slices.Sorted(maps.Keys(all)) {
		if attacker := all[address]; attacker.At.After(known.AttackersAt) {
			line := address + " " + attackWords[attacker.Kind]
			if attacker.Host != "" {
				line += " at " + attacker.Host
			}
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil, nil
	}
	return []news{securityMessage("Blocked "+text.Count(len(lines), "attacker", "attackers"), namedLines(lines), "/network/firewall#blocked", learn)}, nil
}

// newTunnels returns the addresses for home that a tunnel leads to.
func (s *service) newTunnels(ctx context.Context, known *toldSecurity) ([]news, error) {
	refused, err := s.refusedAt(ctx)
	if err != nil {
		return nil, err
	}
	now, left := map[string]time.Time{}, map[string]time.Time{}
	var found []news
	for _, host := range slices.Sorted(maps.Keys(refused)) {
		at := refused[host].Tunnel
		if at.IsZero() {
			continue
		}
		route, home, err := s.homeAddress(ctx, host)
		if err != nil {
			return nil, err
		}
		if !home {
			// Somebody wants it on the internet now. If it is for home again, a tunnel is news.
			if err := s.Store.RemoveFact(ctx, factRefused, host); err != nil {
				return nil, err
			}
			continue
		}
		now[host] = at
		if _, told := known.Tunnels[host]; told {
			left[host] = at
			continue
		}
		link, advice := "/network/address?host="+host, "turn on “Reachable from the internet” for it"
		if route.App == platform.Nodekeep || route.App == platform.PocketID {
			link, advice = "/network/domain", "turn on “Open Nodekeep from the internet”"
		}
		found = append(found, securityMessage("A tunnel leads to "+host, "This address is for home only, so nobody gets in that way. Remove it from the tunnel, or "+advice+". A VPN that runs in a container looks like a tunnel too.", link, func() {
			known.Tunnels[host] = at
		}))
	}
	if known.Tunnels == nil {
		return silently(func() { known.Tunnels = now }), nil
	}
	for host, at := range known.Tunnels {
		if _, still := left[host]; still || time.Since(at) > tunnelGone {
			continue
		}
		if _, home, err := s.homeAddress(ctx, host); err != nil {
			return nil, err
		} else if home {
			left[host] = at
		}
	}
	if !maps.EqualFunc(left, known.Tunnels, time.Time.Equal) {
		found = append(silently(func() { known.Tunnels = left }), found...)
	}
	return found, nil
}

// newLimited returns the apps that have sent as many emails as they may in a day.
func (s *service) newLimited(ctx context.Context, known *toldSecurity) ([]news, error) {
	emails, err := s.Store.LimitedEmails(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	now := map[string]time.Time{}
	for _, email := range emails {
		now[email.App] = email.At
	}
	if known.Limited == nil {
		return silently(func() { known.Limited = now }), nil
	}
	var found []news
	for _, name := range slices.Sorted(maps.Keys(now)) {
		if !now[name].After(known.Limited[name]) {
			continue
		}
		app, _, err := s.Apps.Load(ctx, name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		found = append(found, securityMessage(app.Title+" sends too many emails", "It has sent as many as it may in a day, so Nodekeep refuses more. If you do not know why, somebody may have taken over the app. Turn off its emails then.", "/apps/"+name+"/network#email", func() {
			known.Limited[name] = now[name]
		}))
	}
	return found, nil
}
