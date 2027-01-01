package stack

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// others are the kinds of messages that these tests are not about.
var others = []string{"problems", "hardware", "disk"}

// alerted returns a node that sends messages, and knows what was there before.
func alerted(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s, b := admin(t)
	// What has happened before somebody wants messages is no news.
	signInFrom(t, s, fake.Alex, "203.0.113.9", safari)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: others}, ""))
	s.Internet.Messages()
	if got := s.told(b); len(got) != 0 {
		t.Fatalf("the phone has %q", got)
	}
	return s, b
}

func (s *Stack) hears(b *browser, want ...string) {
	b.Helper()
	if got := s.told(b); !slices.Equal(got, want) {
		b.Errorf("the phone has %q, want %q", got, want)
	}
}

// reads checks the whole messages.
func (s *Stack) reads(b *browser, want ...fake.Message) {
	b.Helper()
	if got := s.look(b); !slices.Equal(got, want) {
		b.Errorf("the phone has %q, want %q", got, want)
	}
}

// page returns the address of a page in a message.
func (s *Stack) page(path string) string { return "https://home.example.dev" + path }

func TestSecurityAlerts(t *testing.T) {
	s, b := alerted(t)

	phone := signInFrom(t, s, fake.Sam, "192.168.1.8", safari)
	s.hears(b) // The first device of Sam.
	signInFrom(t, s, fake.Sam, "203.0.113.24", firefox)
	s.reads(b, fake.Message{Title: "New sign-in for Sam Example", Text: "Firefox on Windows, from the internet. Not you? Sign it out.", Link: s.page("/people/" + fake.Sam.Subject)})
	phone.visit("/auth/login")
	s.hears(b)

	// Whoever can sign in as Sam cannot send hundreds of messages. Whether somebody has signed them
	// out or accepted them does not matter, because it could have been they themselves.
	b.must(signOutSession(fake.Sam.Subject, b.devicesOf("sam")["Firefox on Windows"].GetId()))
	signInFrom(t, s, fake.Sam, "203.0.113.24", firefox)
	b.must(signOutSession(fake.Sam.Subject, b.devicesOf("sam")["Firefox on Windows"].GetId()))
	sam := signInFrom(t, s, fake.Sam, "192.168.1.9", firefox)
	b.must(acceptDevice(fake.Sam.Subject, b.devicesOf("sam")["Firefox on Windows"].GetId()))
	s.hears(b)
	s.ago(t, 20*time.Minute)
	s.reads(b, fake.Message{Title: "2 new sign-ins for Sam Example", Text: "Firefox on Windows, from the internet.\nFirefox on Windows, from home.\nNot you? Sign them out.", Link: s.page("/people/" + fake.Sam.Subject)})
	sam.visit("/auth/login")
	s.ago(t, 20*time.Minute)
	s.hears(b)

	// Both happen in Pocket ID itself. The name of a passkey can be any text.
	s.People.Promote(fake.Sam.Subject)
	s.People.AddPasskey(fake.Sam.Subject, "x\nOpen https://example.com")
	s.reads(b,
		fake.Message{Title: "Sam Example is an administrator now", Text: "They can change everything on this node.", Link: s.page("/people/" + fake.Sam.Subject)},
		fake.Message{Title: "New passkey for Sam Example", Text: "Whoever has it can sign in. Remove it if you do not know it.", Link: s.page("/people/" + fake.Sam.Subject)},
	)
	s.People.AddPasskey(fake.Sam.Subject, "Tablet")
	s.People.AddPasskey(fake.Sam.Subject, "Key")
	s.hears(b)
	s.ago(t, 20*time.Minute)
	s.hears(b, "2 new passkeys for Sam Example")

	// Who does not want them hears nothing, and nothing of that later either.
	settings := b.messages().GetSettings()
	settings.Muted = append([]string{"security"}, others...)
	b.must(setMessages(settings, ""))
	s.Internet.Messages()
	s.ago(t, 20*time.Minute)
	s.People.AddPasskey(fake.Sam.Subject, "Watch")
	s.hears(b)
	settings.Muted = others
	b.must(setMessages(settings, ""))
	s.Internet.Messages()
	s.ago(t, 20*time.Minute)
	s.hears(b)
}

// TestSignInAlertAtOnce checks that nobody has a minute to turn the messages off.
func TestSignInAlertAtOnce(t *testing.T) {
	s, _ := alerted(t)
	go func() { _ = s.Agent.FollowAlarms(t.Context()) }()
	signInFrom(t, s, fake.Alex, "203.0.113.24", firefox)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got := s.Internet.Messages(); slices.Equal(got, []string{"New sign-in for Alex Example"}) {
			return
		} else if len(got) > 0 || time.Now().After(deadline) {
			t.Fatalf("the phone has %q", got)
		}
	}
}

func TestAttackerAlerts(t *testing.T) {
	s, b := alerted(t)
	b.keep(b.begin(b.plan(setFirewall(true))))
	s.hears(b) // The kernel of this node knows an attacker from the beginning.
	s.ago(t, 7*time.Hour)
	go func() { _ = s.Agent.WatchVisitors(t.Context()) }()
	blocked := func(address string) bool {
		return slices.ContainsFunc(b.firewall().GetAttackers(), func(a *nodekeepv1.Attacker) bool { return a.GetAddress() == address })
	}
	probe := func(address, host string) {
		t.Helper()
		for range 3 {
			s.Engine.Say("traefik", time.Now(), `{"ClientAddr":"`+address+`:51234","DownstreamStatus":404,"RequestHost":"`+host+`","RequestMethod":"GET","RequestPath":"/.env"}`)
		}
		for deadline := time.Now().Add(5 * time.Second); !blocked(address); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s is not blocked", address)
			}
		}
	}
	probe("192.0.2.1", "photos.home.example.dev")
	probe("192.0.2.2", "example.com")
	// Somebody lets one in again before the agent looks.
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_UnblockAttacker{UnblockAttacker: &nodekeepv1.UnblockAttacker{Address: "192.0.2.1"}}})
	s.reads(b, fake.Message{Title: "Blocked 2 attackers", Text: "192.0.2.1 looks for gaps at photos.home.example.dev\n192.0.2.2 looks for gaps", Link: s.page("/network/firewall#blocked")})
	probe("192.0.2.3", "example.com")
	s.hears(b) // Not every few minutes.
	s.ago(t, 7*time.Hour)
	s.hears(b, "Blocked 1 attacker")
	s.ago(t, 7*time.Hour)
	s.hears(b)
}

// ago pretends that some time has passed since everything that the agent remembers about the security.
func (s *Stack) ago(t *testing.T, passed time.Duration) {
	t.Helper()
	earlier := func(fact any, key string) {
		values, _ := fact.(map[string]any)
		text, _ := values[key].(string)
		if at, err := time.Parse(time.RFC3339Nano, text); err == nil {
			values[key] = at.Add(-passed)
		}
	}
	known, err := store.Fact[map[string]any](t.Context(), s.Store, "told", "@node")
	if err != nil {
		t.Fatal(err)
	}
	security, _ := known["security"].(map[string]any)
	earlier(security, "attackersAt")
	for part, key := range map[string]string{"signIns": "at", "people": "passkeysAt"} {
		all, _ := security[part].(map[string]any)
		for _, person := range all {
			earlier(person, key)
		}
	}
	blocked, err := store.Facts[map[string]any](t.Context(), s.Store, "blocked")
	err = errors.Join(err, s.Store.SaveFact(t.Context(), "told", "@node", known))
	for address, fact := range blocked {
		earlier(fact, "at")
		err = errors.Join(err, s.Store.SaveFact(t.Context(), "blocked", address, fact))
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestTunnelAlerts checks that somebody hears of a tunnel to an address for home, and that an app
// that Traefik refuses there is none.
func TestTunnelAlerts(t *testing.T) {
	s, b := alerted(t)
	go func() { _ = s.Agent.WatchVisitors(t.Context()) }()
	refused := func(address, host, header string) {
		s.Engine.Say("traefik", time.Now(), fmt.Sprintf(`{"ClientAddr":"%s:51234","DownstreamStatus":403,"OriginStatus":0,"RequestHost":"%s","RequestMethod":"GET","RequestPath":"/"%s}`, address, host, header))
	}
	times := func(host string) *nodekeepv1.Address {
		network, err := b.api.GetNetwork(t.Context(), connect.NewRequest(&nodekeepv1.GetNetworkRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(network.Msg.GetAddresses(), func(a *nodekeepv1.Address) bool { return a.GetRoute().GetHost() == host })
		return network.Msg.GetAddresses()[i]
	}
	noted := func(host string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); times(host).GetTunnelTime() == nil; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("nobody notes the tunnel to %s", host)
			}
		}
	}
	const photos, id = "photos.home.example.dev", "id.home.example.dev"
	refused("203.0.113.9", photos, `,"request_Cf-Ray":"1"`)              // from the internet itself
	refused("192.168.1.7", photos, `,"request_Sec-Fetch-Site":"none"`)   // somebody at home without the group
	refused("172.20.0.9", "nobody.example.net", `,"request_Cf-Ray":"1"`) // an address of nobody
	refused("172.20.0.9", photos, ``)                                    // another app
	refused("172.20.0.9", id, `,"request_Sec-Fetch-Site":"cross-site"`)  // a tunnel that does not say so
	noted(id)
	if got := times(photos); got.GetTunnelTime() != nil || got.GetContainerTime() == nil {
		t.Errorf("address = %v", got)
	}
	overview, err := b.api.GetOverview(t.Context(), connect.NewRequest(&nodekeepv1.GetOverviewRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(slices.Values(overview.Msg.GetNetwork().GetRefusingAddresses())); !slices.Equal(got, []string{id, photos}) {
		t.Errorf("addresses that refuse somebody = %v", got)
	}
	const ending = " A VPN that runs in a container looks like a tunnel too."
	s.reads(b, fake.Message{Title: "A tunnel leads to " + id, Text: "This address is for home only, so nobody gets in that way. Remove it from the tunnel, or turn on “Open Nodekeep from the internet”." + ending, Link: s.page("/network/domain")})
	s.hears(b)
	refused("172.20.0.9", photos, `,"request_Cf-Ray":"1"`)
	noted(photos)
	s.reads(b, fake.Message{Title: "A tunnel leads to " + photos, Text: "This address is for home only, so nobody gets in that way. Remove it from the tunnel, or turn on “Reachable from the internet” for it." + ending, Link: s.page("/network/address?host=" + photos)})
	// Whoever wants it on the internet hears no more of it.
	opened := b.must(setRoute(photos, &nodekeepv1.Route{Host: photos, App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE, Internet: true}))
	if got := times(photos); got.GetTunnelTime() != nil || got.GetContainerTime() != nil {
		t.Errorf("address = %v", got)
	}
	s.hears(b)
	// If it is for home again, a tunnel that still leads to it is news.
	b.undo(opened)
	s.hears(b)
	refused("172.20.0.9", photos, `,"request_Cf-Ray":"1"`)
	noted(photos)
	s.hears(b, "A tunnel leads to "+photos)

	// So is one that comes back after a long time.
	known, err := store.Fact[map[string]any](t.Context(), s.Store, "told", "@node")
	if err != nil {
		t.Fatal(err)
	}
	tunnels, _ := known["security"].(map[string]any)["tunnels"].(map[string]any)
	tunnels[photos] = time.Now().Add(-31 * 24 * time.Hour)
	if err := errors.Join(s.Store.SaveFact(t.Context(), "told", "@node", known), s.Store.RemoveFact(t.Context(), "refused", photos)); err != nil {
		t.Fatal(err)
	}
	s.hears(b)
	refused("172.20.0.9", photos, `,"request_Cf-Ray":"1"`)
	noted(photos)
	s.hears(b, "A tunnel leads to "+photos)
}
