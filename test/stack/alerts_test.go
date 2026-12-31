package stack

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// alerted returns a node that sends messages, and knows what was there before.
func alerted(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s, b := admin(t)
	// What has happened before somebody wants messages is no news.
	signInFrom(t, s, fake.Alex, "203.0.113.9", safari)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"problems", "disk"}}, ""))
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

func TestSecurityAlerts(t *testing.T) {
	s, b := alerted(t)

	phone := signInFrom(t, s, fake.Sam, "192.168.1.8", safari)
	s.hears(b) // The first device of Sam.
	signInFrom(t, s, fake.Sam, "203.0.113.24", firefox)
	s.hears(b, "New sign-in for Sam Example")
	phone.visit("/auth/login")
	s.hears(b)
	// A stranger who was signed out is news again, and one that somebody has accepted is not.
	stranger := b.devicesOf("sam")["Firefox on Windows"]
	b.must(signOutSession(fake.Sam.Subject, stranger.GetId()))
	s.hears(b)
	sam := signInFrom(t, s, fake.Sam, "203.0.113.24", firefox)
	stranger = b.devicesOf("sam")["Firefox on Windows"]
	b.must(acceptDevice(fake.Sam.Subject, stranger.GetId()))
	sam.visit("/auth/login")
	s.hears(b)

	// Both happen in Pocket ID itself.
	s.People.Promote(fake.Sam.Subject)
	s.People.AddPasskey(fake.Sam.Subject)
	s.hears(b, "Sam Example is an administrator now", "New passkey for Sam Example")
	s.hears(b)

	// Who does not want them hears nothing, and nothing of that later either.
	settings := b.messages().GetSettings()
	settings.Muted = []string{"problems", "disk", "security"}
	b.must(setMessages(settings, ""))
	s.Internet.Messages()
	s.People.AddPasskey(fake.Sam.Subject)
	s.hears(b)
	settings.Muted = []string{"problems", "disk"}
	b.must(setMessages(settings, ""))
	s.Internet.Messages()
	s.hears(b)
}

func TestAttackerAlerts(t *testing.T) {
	s, b := alerted(t)
	b.keep(b.begin(b.plan(setFirewall(true))))
	s.told(b) // The kernel of this node knows an attacker from the beginning.
	s.ago(t, 7*time.Hour)
	go func() { _ = s.Agent.WatchVisitors(t.Context()) }()
	probe := func(address string) {
		t.Helper()
		for range 3 {
			s.Engine.Say("traefik", time.Now(), `{"ClientAddr":"`+address+`:51234","DownstreamStatus":404,"RequestHost":"198.51.100.4","RequestMethod":"GET","RequestPath":"/.env"}`)
		}
		for deadline := time.Now().Add(5 * time.Second); !slices.ContainsFunc(b.firewall().GetAttackers(), func(a *nodekeepv1.Attacker) bool { return a.GetAddress() == address }); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s is not blocked", address)
			}
		}
	}
	probe("192.0.2.1")
	probe("192.0.2.2")
	s.hears(b, "Blocked 2 attackers")
	probe("192.0.2.3")
	s.hears(b) // Not every few minutes.
	s.ago(t, 7*time.Hour)
	s.hears(b, "Blocked 1 attacker")
	s.ago(t, 7*time.Hour)
	s.hears(b)
}

// ago pretends that the user has heard of attackers some time ago.
func (s *Stack) ago(t *testing.T, before time.Duration) {
	t.Helper()
	known, err := store.Fact[map[string]any](t.Context(), s.Store, "told", "@node")
	if err != nil {
		t.Fatal(err)
	}
	security, _ := known["security"].(map[string]any)
	security["attackersAt"] = time.Now().Add(-before)
	if err := s.Store.SaveFact(t.Context(), "told", "@node", known); err != nil {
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
	const photos, id = "photos.home.example.dev", "id.home.example.dev"
	refused("203.0.113.9", photos, `,"request_Cf-Ray":"1"`)              // from the internet itself
	refused("192.168.1.7", photos, `,"request_Sec-Fetch-Site":"none"`)   // somebody at home without the group
	refused("172.20.0.9", "nobody.example.net", `,"request_Cf-Ray":"1"`) // an address of nobody
	refused("172.20.0.9", photos, ``)                                    // another app
	refused("172.20.0.9", id, `,"request_Sec-Fetch-Site":"cross-site"`)  // a tunnel that does not say so
	for deadline := time.Now().Add(5 * time.Second); times(id).GetTunnelTime() == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nobody notes who was refused")
		}
	}
	if got := times(photos); got.GetTunnelTime() != nil || got.GetContainerTime() == nil {
		t.Errorf("address = %v", got)
	}
	s.hears(b, "A tunnel leads to "+id)
	s.hears(b)
	refused("172.20.0.9", photos, `,"request_Cf-Ray":"1"`)
	for deadline := time.Now().Add(5 * time.Second); times(photos).GetTunnelTime() == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nobody notes the tunnel")
		}
	}
	s.hears(b, "A tunnel leads to "+photos)
	// Whoever wants it on the internet hears no more of it.
	b.must(setRoute(photos, &nodekeepv1.Route{Host: photos, App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE, Internet: true}))
	if got := times(photos); got.GetTunnelTime() != nil || got.GetContainerTime() != nil {
		t.Errorf("address = %v", got)
	}
}
