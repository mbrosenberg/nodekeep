package stack

import (
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func (b *browser) network() *nodekeepv1.GetNetworkResponse {
	b.Helper()
	response, err := b.api.GetNetwork(b.Context(), connect.NewRequest(&nodekeepv1.GetNetworkRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func (b *browser) address(host string) *nodekeepv1.Address {
	b.Helper()
	for _, address := range b.network().GetAddresses() {
		if address.GetRoute().GetHost() == host {
			return address
		}
	}
	return nil
}

func setRoute(host string, route *nodekeepv1.Route) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetRoute{SetRoute: &nodekeepv1.SetRoute{Host: host, Route: route}}}
}

func setName(old, name, address string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetName{SetName: &nodekeepv1.SetName{OldName: old, Name: &nodekeepv1.Name{Name: name, Address: address}}}}
}

// settings plans the settings of today with a difference.
func (b *browser) settings(token string, edit func(*nodekeepv1.Settings)) *nodekeepv1.Change {
	b.Helper()
	settings := b.network().GetSettings()
	edit(settings)
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_ChangeSettings{ChangeSettings: &nodekeepv1.ChangeSettings{Settings: settings, DnsToken: token}}}
}

func useCloudflare(settings *nodekeepv1.Settings) {
	settings.Certificate.Method, settings.Certificate.Provider = "dns", "cloudflare"
}

func TestAddresses(t *testing.T) {
	s, b := admin(t)
	photos := b.address("photos.home.example.dev")
	if !photos.GetRunning() || photos.GetTitle() != "Photos" || photos.GetCertificate().GetIssuer() != "Example CA" {
		t.Errorf("address = %v", photos)
	}
	if people := b.address("id.home.example.dev"); people.GetRoute().GetInternet() || people.GetTitle() != "Pocket ID" {
		t.Errorf("address of the sign-in = %v", people)
	}

	route := &nodekeepv1.Route{Host: "albums", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE, Internet: true}
	added := b.must(setRoute("", route))
	if !b.address("albums.home.example.dev").GetRoute().GetInternet() {
		t.Error("the address is missing")
	}
	if !b.address("id.home.example.dev").GetRoute().GetInternet() {
		t.Error("nobody can sign in from the internet")
	}
	for name, change := range map[string]*nodekeepv1.Change{
		"leads to photos-web already": setRoute("", route),
		"belongs to":                  setRoute("", &nodekeepv1.Route{Host: "home.example.dev", App: "photos", Container: "photos-web", Port: 80, Access: nodekeepv1.Access_ACCESS_PUBLIC}),
		"under Network, Names, which leads to 192.168.1.31, and an address under Network, Addresses": setRoute("", &nodekeepv1.Route{Host: "printer", App: "photos", Container: "photos-web", Port: 80, Access: nodekeepv1.Access_ACCESS_PUBLIC}),
		"no container": setRoute("albums.home.example.dev", &nodekeepv1.Route{Host: "albums", Container: "recipes-web", Port: 80, Access: nodekeepv1.Access_ACCESS_PUBLIC}),
		"no address":   setRoute("nobody.home.example.dev", route),
		"under Network, Names, which leads to 192.168.1.40, and an address under Network, Addresses": setName("", "albums", "192.168.1.40"),
		"Nothing would":                      setRoute("albums.home.example.dev", route),
		"both 192.168.1.31 and 192.168.1.40": setName("", "printer", "192.168.1.40"),
		"not an address":                     setName("", "camera", "camera.example.com"),
		"There is no name":                   setName("camera.home.example.dev", "camera", "192.168.1.40"),
	} {
		if problem := b.refused(change); !strings.Contains(problem, name) {
			t.Errorf("problem = %q, want %q", problem, name)
		}
	}

	renamed := proto.Clone(route).(*nodekeepv1.Route)
	renamed.Host, renamed.Access, renamed.Internet = "pictures", nodekeepv1.Access_ACCESS_GROUPS, false
	renamed.Groups = []string{"family"}
	changed := b.must(setRoute("albums.home.example.dev", renamed))
	if b.address("albums.home.example.dev") != nil || b.address("pictures.home.example.dev") == nil {
		t.Error("the address has not changed")
	}
	b.undo(changed)
	if b.address("pictures.home.example.dev") != nil || b.address("albums.home.example.dev") == nil {
		t.Error("the address has not changed back")
	}
	b.must(setRoute("", &nodekeepv1.Route{Host: "database", App: "photos", Container: "photos-db", Port: 5432, Access: nodekeepv1.Access_ACCESS_EVERYONE}))
	if networks := s.Engine.Find("photos-db").Networks; !slices.Contains(networks, "photos-web") {
		t.Errorf("Traefik does not reach the container in %v", networks)
	}
	b.undo(added)
	if b.address("albums.home.example.dev") != nil {
		t.Error("the address is still there")
	}
}

func TestNames(t *testing.T) {
	_, b := admin(t)
	names := func() string {
		var all []string
		for _, name := range b.network().GetNames() {
			if !name.GetOwn() {
				all = append(all, name.GetName()+"="+name.GetAddress())
			}
		}
		return strings.Join(all, " ")
	}
	before := names()
	added := b.must(setName("", "camera", "192.168.1.40"))
	b.must(setName("camera.home.example.dev", "camera", "fd00::40"))
	if want := before + " camera.home.example.dev=fd00::40"; names() != want {
		t.Errorf("names = %q, want %q", names(), want)
	}
	b.undo(added)
	if names() != before {
		t.Errorf("names = %q, want %q", names(), before)
	}

	for name, want := range map[string]string{"photos": "192.168.1.20 ", "example.com": "203.0.113.80 203.0.113.80", "nobody.example.com": " "} {
		response, err := b.api.LookUpName(t.Context(), connect.NewRequest(&nodekeepv1.LookUpNameRequest{Name: name}))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(response.Msg.GetHome().GetAddresses(), ",") + " " + strings.Join(response.Msg.GetInternet().GetAddresses(), ","); got != want || response.Msg.GetHome().GetError() != "" {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestSettings(t *testing.T) {
	s, b := admin(t)
	if problem := b.refused(b.settings("", useCloudflare)); !strings.Contains(problem, "token") {
		t.Errorf("without a token: %s", problem)
	}
	if problem := b.refused(b.settings("wrong-token", useCloudflare)); !strings.Contains(problem, "does not accept") || strings.Contains(problem, "wrong-token") {
		t.Errorf("a wrong token: %s", problem)
	}
	if run := b.must(b.settings(fake.DNSToken, useCloudflare)); run.GetCanUndo() {
		t.Error("the run can be undone, but the old token is gone")
	}
	// The domain itself leads to a website of the user, which only Nodekeep on the internet replaces.
	const domain, apps, router, website = "home.example.dev", "*.home.example.dev", "203.0.113.7", "203.0.113.99"
	s.Internet.Records[domain], s.Internet.Foreign = website, []string{domain}
	shared := b.must(b.settings("", func(s *nodekeepv1.Settings) { s.PublicRecord = true }))
	record := b.network().GetPublicRecord()
	if s.Internet.Record(apps) != router || record.GetAddress() != router || record.GetProblem() != "" || record.GetCheckTime() == nil {
		t.Errorf("record = %v", record)
	}
	open := b.settings("", func(s *nodekeepv1.Settings) { s.Internet = true })
	if run, _ := b.apply(open); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || s.Internet.Record(domain) != website || s.Internet.Record(apps) != router {
		t.Errorf("the record of the user was replaced: %v", run)
	}
	delete(s.Internet.Records, domain)
	s.Internet.Foreign = nil
	opened := b.must(open)
	if names := b.network().GetPublicRecord().GetNames(); s.Internet.Record(domain) != router || !slices.Equal(names, []string{domain, apps}) {
		t.Errorf("%s leads to %q, records %q", domain, s.Internet.Record(domain), names)
	}
	// Nodekeep has to leave the internet even if Cloudflare does not accept the token any more.
	s.Vault.Set("platform/traefik", map[string]string{"DNS_TOKEN": "revoked"})
	closed := b.must(b.settings("", func(s *nodekeepv1.Settings) { s.Internet = false }))
	if names := b.network().GetPublicRecord().GetNames(); closed.GetSummary() == "" || !slices.Equal(names, []string{apps}) {
		t.Errorf("run = %v, records %q", closed, names)
	}
	s.Vault.Set("platform/traefik", map[string]string{"DNS_TOKEN": fake.DNSToken})
	b.undo(closed)
	b.undo(opened)
	if s.Internet.Record(domain) != "" || s.Internet.Record(apps) != router {
		t.Errorf("records after the undo: %q, %q", s.Internet.Record(domain), s.Internet.Record(apps))
	}
	b.undo(shared)
	if s.Internet.Record(apps) != "" || b.network().GetPublicRecord() != nil {
		t.Error("the record is still there")
	}
}

func TestMoveToAnotherDomain(t *testing.T) {
	s, b := admin(t)
	// move starts the change, and returns when it asks the user.
	move := func() string {
		plan := b.plan(b.settings("", func(s *nodekeepv1.Settings) { s.Domain = "home.example.org" }))
		id := b.begin(plan)
		b.asked(id)
		return id
	}
	hosts := func() string {
		var all []string
		for _, address := range b.network().GetAddresses() {
			all = append(all, address.GetRoute().GetHost())
		}
		slices.Sort(all)
		return strings.Join(all, " ")
	}
	before := hosts()

	// During the move, this address would belong to both.
	taken := b.must(setRoute("", &nodekeepv1.Route{Host: "home", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE}))
	if problem := b.refused(b.settings("", func(s *nodekeepv1.Settings) { s.Domain = "example.dev" })); !strings.Contains(problem, "belongs to Nodekeep") {
		t.Errorf("problem = %q", problem)
	}
	b.undo(taken)
	b.must(setSignOn("photos", "/callback"))
	b.useSignOn()
	issuer := func() string {
		checkSignOn(t, s, "photos", "photos-web")
		return s.Engine.Find("photos-web").Environment["ISSUER"]
	}

	// Nobody signs in at the new domain, so everything goes back.
	s.withoutAnswer(t, func() {
		id := move()
		session, err := b.api.GetSession(t.Context(), connect.NewRequest(&nodekeepv1.GetSessionRequest{}))
		if err != nil || session.Msg.GetWaitingRun().GetId() != id {
			t.Errorf("GetSession() = %v, %v", session, err)
		}
		if now := " " + hosts() + " "; !strings.Contains(now, " home.example.dev ") || !strings.Contains(now, " home.example.org ") {
			t.Errorf("addresses during the move = %s", hosts())
		}
		if got := issuer(); got != "https://id.home.example.org" {
			t.Errorf("during the move, the app asks %s", got)
		}
		if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || hosts() != before {
			t.Errorf("run = %v, addresses %s", run, hosts())
		}
	})
	if got := issuer(); got != "https://id.home.example.dev" {
		t.Errorf("after the move has gone back, the app asks %s", got)
	}

	// An app that does not run gets the new address when it starts.
	b.must(stop("photos", ""))
	id := move()
	result, err := b.api.GetRunResult(t.Context(), connect.NewRequest(&nodekeepv1.GetRunResultRequest{RunId: id}))
	if err != nil || !strings.HasPrefix(result.Msg.GetValue(), "https://id.home.example.org/lc/code-") {
		t.Fatalf("result = %v, %v", result, err)
	}
	run, lines := b.keep(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || hosts() != strings.ReplaceAll(before, ".dev", ".org") {
		t.Errorf("run = %v, log %v, addresses %s", run, lines, hosts())
	}
	if s.Engine.Find("photos-web").Running {
		t.Error("the move has started an app that was stopped")
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	if got := issuer(); got != "https://id.home.example.org" {
		t.Errorf("after the move, the app asks %s", got)
	}
	if names := b.network().GetNames(); names[len(names)-1].GetName() != "printer.home.example.org" {
		t.Errorf("names = %v", names)
	}
	if callbacks := s.People.Client("nodekeep")["callbackURLs"].([]any); callbacks[0] != "https://home.example.org/auth/callback" {
		t.Errorf("Pocket ID sends people to %v", callbacks)
	}
}
