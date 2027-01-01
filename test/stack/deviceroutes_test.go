package stack

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const nasPlace = "192.168.1.30:5001"

func nasRoute(edit func(*nodekeepv1.Route)) *nodekeepv1.Route {
	route := &nodekeepv1.Route{
		Host: "nas.home.example.dev", Port: 5001, Https: true, Access: nodekeepv1.Access_ACCESS_GROUPS, Groups: []string{"family"},
		Device: &nodekeepv1.HomeDevice{Title: "NAS", Address: "192.168.1.30"},
	}
	if edit != nil {
		edit(route)
	}
	return route
}

func (b *browser) test(route *nodekeepv1.Route) *nodekeepv1.TestRouteResponse {
	b.Helper()
	response, err := b.api.TestRoute(b.Context(), connect.NewRequest(&nodekeepv1.TestRouteRequest{Route: route}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

// routes returns the file with the routes of Traefik.
func (s *Stack) routes(t *testing.T) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(s.dir, "state", "stacks", "traefik", "dynamic", "routes.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// TestDeviceAddress leads an address to a device at home, which gets another certificate later.
func TestDeviceAddress(t *testing.T) {
	s, b := admin(t)
	first, firstPEM := fake.DeviceCertificate("nas.lan")
	second, secondPEM := fake.DeviceCertificate("nas.lan")
	s.Home.Put(nasPlace, fake.HomeDevice{Certificate: first})

	tested := b.test(nasRoute(func(r *nodekeepv1.Route) { r.Host, r.Groups = "", nil }))
	if tested.GetProblem() != "" || tested.GetCertificate().GetCertificate() != firstPEM || !tested.GetCertificate().GetEachTime() || tested.GetProxy() != "192.168.1.20" {
		t.Errorf("test = %v", tested)
	}
	if plan := b.plan(setRoute("", nasRoute(nil))); !slices.ContainsFunc(plan.GetDifferences(), func(d *nodekeepv1.Difference) bool {
		return d.GetAfter() == "SHA-256 "+tested.GetCertificate().GetFingerprint()
	}) || len(plan.GetWarnings()) > 0 {
		t.Errorf("plan = %v", plan)
	}
	added := b.must(setRoute("", nasRoute(nil)))
	address := b.address("nas.home.example.dev")
	if got := address.GetRoute(); got.GetDevice().GetCertificate() != firstPEM || got.GetApp() != "" || address.GetTitle() != "NAS" || !address.GetRunning() || address.GetDeviceCertificate().GetFingerprint() != tested.GetCertificate().GetFingerprint() {
		t.Errorf("address = %v", address)
	}
	if routes := s.routes(t); !strings.Contains(routes, `"url": "https://192.168.1.30:5001"`) {
		t.Errorf("Traefik does not lead to the device:\n%s", routes)
	}

	for want, change := range map[string]*nodekeepv1.Change{
		"not an IP address":          setRoute("", nasRoute(func(r *nodekeepv1.Route) { r.Host, r.Device.Address = "tv", "tv.lan" })),
		"this node itself":           setRoute("", nasRoute(func(r *nodekeepv1.Route) { r.Host, r.Device.Address = "tv", "192.168.1.20" })),
		"a network of Docker":        setRoute("", nasRoute(func(r *nodekeepv1.Route) { r.Host, r.Device.Address = "tv", "172.20.0.5" })),
		"not an address of a home":   setRoute("", nasRoute(func(r *nodekeepv1.Route) { r.Host, r.Device.Address = "tv", "203.0.113.7" })),
		"see its certificate once":   setRoute("", nasRoute(func(r *nodekeepv1.Route) { r.Host, r.Device.Address = "tv", "192.168.1.77" })),
		"There is no group":          setRoute("", nasRoute(func(r *nodekeepv1.Route) { r.Host, r.Groups = "tv", []string{"nobody"} })),
		"leads to a device":          setRoute("nas.home.example.dev", &nodekeepv1.Route{Host: "nas", App: "photos", Container: "photos-web", Port: 80, Access: nodekeepv1.Access_ACCESS_EVERYONE}),
		"leads to an app":            setRoute("photos.home.example.dev", nasRoute(nil)),
		"under Network, Names":       setRoute("", nasRoute(func(r *nodekeepv1.Route) { r.Host = "printer" })),
		"leads to 192.168.1.30 alre": setRoute("", nasRoute(nil)),
		"one of its containers":      {Change: &nodekeepv1.Change_AddApp{AddApp: &nodekeepv1.AddApp{Name: "tv", Title: "TV", Compose: "services:\n  web:\n    image: ghcr.io/example/tv:1.0.0\n", Route: nasRoute(nil)}}},
	} {
		if problem := b.refused(change); !strings.Contains(problem, want) {
			t.Errorf("problem = %q, want %q", problem, want)
		}
	}

	// The device gets another certificate, or something else answers in its place.
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic}, ""))
	s.told(b)
	s.Home.Put(nasPlace, fake.HomeDevice{Certificate: second})
	if told := s.told(b); !slices.Contains(told, "The device at nas.home.example.dev shows another certificate") {
		t.Errorf("told = %q", told)
	}
	address = b.address("nas.home.example.dev")
	if address.GetOtherCertificate().GetCertificate() != secondPEM || address.GetRoute().GetDevice().GetCertificate() != firstPEM {
		t.Errorf("address = %v", address)
	}
	if routes := s.routes(t); strings.Contains(routes, "https://192.168.1.30:5001") {
		t.Error("Traefik still leads to the device")
	}
	if tested := b.test(address.GetRoute()); !strings.Contains(tested.GetProblem(), "another certificate") || tested.GetCertificate().GetCertificate() != secondPEM {
		t.Errorf("test = %v", tested)
	}
	s.told(b)
	if problem := b.address("nas.home.example.dev").GetProblem(); !strings.Contains(problem, "another certificate") {
		t.Errorf("problem = %q", problem)
	}
	// It is off while the user accepts the certificate that Nodekeep has seen.
	s.Home.Put(nasPlace, fake.HomeDevice{Off: true})
	accept := proto.Clone(address.GetRoute()).(*nodekeepv1.Route)
	accept.Device.Certificate, accept.Device.Public = address.GetOtherCertificate().GetCertificate(), address.GetOtherCertificate().GetPublic()
	accepted := b.must(setRoute("nas.home.example.dev", accept))
	if address = b.address("nas.home.example.dev"); address.GetOtherCertificate() != nil || address.GetProblem() != "" || address.GetDeviceCertificate().GetCertificate() != secondPEM {
		t.Errorf("after it was accepted: %v", address)
	}
	if routes := s.routes(t); !strings.Contains(routes, "https://192.168.1.30:5001") {
		t.Error("Traefik does not lead to the device again")
	}
	b.undo(accepted)
	s.Home.Put(nasPlace, fake.HomeDevice{Certificate: first})
	s.told(b)
	if address = b.address("nas.home.example.dev"); address.GetOtherCertificate() != nil || address.GetDeviceCertificate().GetCertificate() != firstPEM {
		t.Errorf("with the certificate from before: %v", address)
	}

	removed := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveRoute{RemoveRoute: &nodekeepv1.RemoveRoute{Host: "nas.home.example.dev"}}})
	if b.address("nas.home.example.dev") != nil || strings.Contains(s.routes(t), "192.168.1.30") {
		t.Error("the address is still there")
	}
	s.Home.Put(nasPlace, fake.HomeDevice{Off: true})
	b.undo(removed)
	if address = b.address("nas.home.example.dev"); address.GetRoute().GetDevice().GetCertificate() != firstPEM {
		t.Errorf("after the undo: %v", address)
	}
	b.undo(added)
	if b.address("nas.home.example.dev") != nil {
		t.Error("the first change was not undone")
	}
}

// TestDeviceVisits checks who gets to a device, and what the device learns about them.
func TestDeviceVisits(t *testing.T) {
	s, b := admin(t)
	s.Home.Put("192.168.1.40:80", fake.HomeDevice{})
	camera := &nodekeepv1.Route{Host: "camera.home.example.dev", Port: 80, Access: nodekeepv1.Access_ACCESS_GROUPS, Groups: []string{"family"}, Device: &nodekeepv1.HomeDevice{Address: "192.168.1.40"}}
	b.must(setRoute("", camera))
	mine := func() []string {
		t.Helper()
		response, err := b.api.ListMyApps(t.Context(), connect.NewRequest(&nodekeepv1.ListMyAppsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		var titles []string
		for _, app := range response.Msg.GetApps() {
			titles = append(titles, app.GetTitle())
		}
		return titles
	}
	if titles := mine(); !slices.Contains(titles, "camera") {
		t.Errorf("the page with the apps has %q", titles)
	}
	v := b.visitor("camera.home.example.dev")
	if response, _ := v.get("/"); response.StatusCode != http.StatusSeeOther {
		t.Errorf("without a sign-in, the device answers %d", response.StatusCode)
	}
	v.signIn("/", fake.Alex)
	response, _ := v.get("/live", "Cookie", "lang=de")
	if response.StatusCode != http.StatusOK || response.Header.Get("Cookie") != "lang=de" {
		t.Errorf("a visit = %d, and the device gets the cookies %q", response.StatusCode, response.Header.Get("Cookie"))
	}
	if response, _ := v.get("/live"); response.StatusCode != http.StatusOK || len(response.Header.Values("Cookie")) != 0 {
		t.Errorf("the device gets the cookies %q", response.Header.Values("Cookie"))
	}

	open := proto.Clone(camera).(*nodekeepv1.Route)
	open.Access, open.Groups, open.Internet = nodekeepv1.Access_ACCESS_PUBLIC, nil, true
	if plan := b.plan(setRoute("camera.home.example.dev", open)); !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool { return strings.HasPrefix(warning, "Danger: everyone on the internet") }) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	b.must(setRoute("camera.home.example.dev", open))
	if response, _ := b.visitor("camera.home.example.dev").get("/", "Cookie", "nodekeep_visit=old; lang=de"); response.StatusCode != http.StatusOK || response.Header.Get("Cookie") != "lang=de" {
		t.Errorf("without a sign-in, a visit = %d with the cookies %q", response.StatusCode, response.Header.Get("Cookie"))
	}
}

// TestDeviceProblems checks what the page says about a device that does not work, and that nobody
// else may test one.
func TestDeviceProblems(t *testing.T) {
	s, b := admin(t)
	route := func(edit func(*nodekeepv1.Route)) *nodekeepv1.Route {
		return nasRoute(func(r *nodekeepv1.Route) {
			r.Https = false
			if edit != nil {
				edit(r)
			}
		})
	}
	if tested := b.test(route(nil)); !strings.Contains(tested.GetProblem(), "Nothing answers on port 5001 of 192.168.1.30") {
		t.Errorf("test of a device that is off = %v", tested)
	}
	b.must(setRoute("", route(nil))) // It can be off now.
	s.told(b)
	s.told(b)
	if problem := b.address("nas.home.example.dev").GetProblem(); !strings.Contains(problem, "Nothing answers on port 5001") {
		t.Errorf("problem = %q", problem)
	}
	certificate, _ := fake.DeviceCertificate()
	s.Home.Put(nasPlace, fake.HomeDevice{Certificate: certificate})
	if tested := b.test(route(nil)); !strings.Contains(tested.GetProblem(), "speaks HTTPS on port 5001") {
		t.Errorf("test of a device with HTTPS = %v", tested)
	}
	if tested := b.test(nasRoute(nil)); tested.GetProblem() != "" || tested.GetCertificate().GetEachTime() {
		t.Errorf("test with HTTPS = %v", tested)
	}
	if plan := b.plan(setRoute("nas.home.example.dev", nasRoute(nil))); !slices.ContainsFunc(plan.GetWarnings(), func(warning string) bool { return strings.Contains(warning, "every minute") }) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	b.must(setRoute("nas.home.example.dev", nasRoute(nil)))
	asked := 0
	s.Home.Put(nasPlace, fake.HomeDevice{Certificate: certificate, Page: func(http.ResponseWriter, *http.Request) { asked++ }})
	for range 3 {
		s.told(b)
	}
	if problem := b.address("nas.home.example.dev").GetProblem(); problem != "" || asked != 1 {
		t.Errorf("problem = %q, and the device had to make a page %d times", problem, asked)
	}
	if took := b.address("nas.home.example.dev").GetAnswerTime(); took.AsDuration() <= 0 {
		t.Errorf("nobody knows how long the page took: %v", took)
	}
	// What one device has answered says nothing about another one, nor about another port.
	s.Home.Put("192.168.1.31:8123", fake.HomeDevice{Page: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) }})
	b.must(setRoute("nas.home.example.dev", route(func(r *nodekeepv1.Route) { r.Device.Address, r.Port = "192.168.1.31", 8123 })))
	if took := b.address("nas.home.example.dev").GetAnswerTime(); took != nil {
		t.Errorf("a device that nobody has asked has taken %v", took.AsDuration())
	}
	s.told(b)
	s.told(b)
	if problem := b.address("nas.home.example.dev").GetProblem(); !strings.Contains(problem, "trusted proxies") {
		t.Errorf("problem of another device = %q", problem)
	}

	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	if _, err := sam.api.TestRoute(t.Context(), connect.NewRequest(&nodekeepv1.TestRouteRequest{Route: route(nil)})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("somebody who is no administrator gets %v", err)
	}
}

// TestAppOnNode gives an address to an app that uses the network of the node.
func TestAppOnNode(t *testing.T) {
	s, b := admin(t)
	if run, _ := b.keep(b.begin(b.plan(setFirewall(true)))); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatal("the firewall is off")
	}
	s.Home.Put("192.168.1.20:8123", fake.HomeDevice{})
	const compose = "services:\n  web:\n    image: ghcr.io/example/assistant:1.0.0\n    network_mode: host\n  helper:\n    image: ghcr.io/example/helper:1.0.0\n    network_mode: service:web\n  alone:\n    image: ghcr.io/example/helper:1.0.0\n    network_mode: none\n"
	add := func(container string, port int32) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_AddApp{AddApp: &nodekeepv1.AddApp{
			Name: "assistant", Title: "Assistant", Compose: compose, Route: &nodekeepv1.Route{Host: "assistant", Container: container, Port: port, Access: nodekeepv1.Access_ACCESS_EVERYONE},
		}}}
	}
	for want, change := range map[string]*nodekeepv1.Change{
		"uses the network of the service web": add("assistant-helper", 8123), "has no network": add("assistant-alone", 8123), "belongs to Traefik": add("assistant-web", 443),
	} {
		if problem := b.refused(change); !strings.Contains(problem, want) {
			t.Errorf("problem = %q, want %q", problem, want)
		}
	}
	b.must(add("assistant-web", 8123))
	if routes := s.routes(t); !strings.Contains(routes, `"url": "http://192.168.1.20:8123"`) {
		t.Errorf("Traefik does not go to the node:\n%s", routes)
	}
	const rule = "meta l4proto tcp ct original proto-dst { 8123 } counter name rule_visits8123 goto noticed"
	if rules := s.Host.Rules(); strings.Count(rules, "{ 8123 }") != 1 || !strings.Contains(rules, "ip saddr { 172.20.0.") || !strings.Contains(rules, rule) {
		t.Errorf("rules = %s", rules)
	}
	visits := b.firewall().GetRules()
	if i := slices.IndexFunc(visits, func(r *nodekeepv1.FirewallRule) bool { return r.GetTitle() == "Visitors of Assistant" }); i < 0 || !visits[i].GetOwn() || visits[i].GetAddress() != "Traefik" {
		t.Errorf("rules = %v", visits)
	}
	if tested := b.test(&nodekeepv1.Route{App: "assistant", Container: "assistant-web", Port: 8123}); tested.GetProblem() != "" || tested.GetProxy() != "172.20.0.0/16" {
		t.Errorf("test = %v", tested)
	}
	if tested := b.test(&nodekeepv1.Route{App: "assistant", Container: "assistant-web", Port: 8124}); !strings.Contains(tested.GetProblem(), "Nothing answers on port 8124") {
		t.Errorf("test = %v", tested)
	}
	if tested := b.test(&nodekeepv1.Route{App: "assistant", Container: "photos-web", Port: 8080}); !strings.Contains(tested.GetProblem(), "does not run") {
		t.Errorf("test = %v", tested)
	}
	block := &nodekeepv1.FirewallRule{Title: "Closed", Block: true, Ports: "8123, 8125", Source: nodekeepv1.FirewallSource_FIREWALL_SOURCE_EVERYONE}
	if problem := b.refused(saveRule(block)); !strings.Contains(problem, "Nobody would reach") {
		t.Errorf("problem = %q", problem)
	}
	block.Ports = "8125"
	if run, _ := b.keep(b.begin(b.plan(saveRule(block)))); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v", run)
	}
	if problem := b.refused(setRoute("", &nodekeepv1.Route{Host: "other", App: "assistant", Container: "assistant-web", Port: 8125, Access: nodekeepv1.Access_ACCESS_EVERYONE})); !strings.Contains(problem, `The rule "Closed" of the firewall`) {
		t.Errorf("problem = %q", problem)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveRoute{RemoveRoute: &nodekeepv1.RemoveRoute{Host: "assistant.home.example.dev"}}})
	if strings.Contains(s.Host.Rules(), "{ 8123 }") {
		t.Error("the port is still open")
	}
}

// TestDeviceIsInterrupted brings back what was before a power failure, and the way to the device
// with it. Of two changes at once, only one happens.
func TestDeviceIsInterrupted(t *testing.T) {
	s, b := admin(t)
	certificate, _ := fake.DeviceCertificate("nas.lan")
	s.Home.Put(nasPlace, fake.HomeDevice{Certificate: certificate})
	b.must(setRoute("", &nodekeepv1.Route{Host: "albums", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE}))
	run := b.interrupted(setRoute("", nasRoute(nil)), before("docker"))
	if run.Status != store.RunFailed || b.address("nas.home.example.dev") != nil || strings.Contains(s.routes(t), "192.168.1.30") {
		t.Errorf("the address is there after %+v", run)
	}
	first, second := b.plan(setRoute("", nasRoute(nil))), b.plan(setRoute("", nasRoute(func(r *nodekeepv1.Route) { r.Internet = true })))
	b.follow(b.begin(first))
	if run, _ := b.follow(b.begin(second)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "leads to 192.168.1.30 already") {
		t.Errorf("the same address is added twice: %v", run)
	}
	run = b.interrupted(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveRoute{RemoveRoute: &nodekeepv1.RemoveRoute{Host: "nas.home.example.dev"}}}, before("docker"))
	if run.Status != store.RunFailed || b.address("nas.home.example.dev").GetRoute().GetInternet() || !strings.Contains(s.routes(t), "https://192.168.1.30:5001") {
		t.Errorf("the address is not there after %+v", run)
	}
}
