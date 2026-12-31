package stack

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	everything = nodekeepv1.OutgoingMode_OUTGOING_MODE_EVERYTHING
	only       = nodekeepv1.OutgoingMode_OUTGOING_MODE_ONLY
	nothing    = nodekeepv1.OutgoingMode_OUTGOING_MODE_NOTHING
)

func setOutgoing(app string, mode nodekeepv1.OutgoingMode, destinations ...*nodekeepv1.Destination) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetOutgoing{SetOutgoing: &nodekeepv1.SetOutgoing{App: app, Outgoing: &nodekeepv1.Outgoing{Mode: mode, Destinations: destinations}}}}
}

func (b *browser) outgoing(app string) *nodekeepv1.GetOutgoingResponse {
	b.Helper()
	response, err := b.api.GetOutgoing(b.Context(), connect.NewRequest(&nodekeepv1.GetOutgoingRequest{App: app}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

var dnsServer = regexp.MustCompile(`"dns": \[\s*"([^"]+)"`)

// dns returns the server that the containers of an app ask, or nothing if Docker decides.
func (s *Stack) dns(t *testing.T, app string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(s.Socket), "state", "stacks", app, "compose.override.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if server := dnsServer.FindSubmatch(data); server != nil {
		return string(server[1])
	}
	return ""
}

func has(texts []string, part string) bool {
	return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, part) })
}

// TestLimitWithHomeNetwork has an app of which one container is directly in the home network.
func TestLimitWithHomeNetwork(t *testing.T) {
	_, b := admin(t)
	const home = "networks: {home: {driver: macvlan, driver_opts: {parent: eth0}}}\n"
	b.must(editApp(b.app("recipes"), recipesFile+"  dns: {image: 'example/dns:1.0', mem_limit: 1m, networks: [home]}\n"+home))
	plan := b.plan(setOutgoing("recipes", nothing))
	if about := slices.DeleteFunc(slices.Clone(plan.GetWarnings()), func(text string) bool { return !strings.Contains(text, "network") }); !slices.Equal(about, []string{
		"The network recipes_home is directly in the home network. Containers there still connect to everything.",
	}) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}

	// Nothing is left of the limit if all containers are there.
	b.must(editApp(b.app("recipes"), recipesFile+"    networks: [home]\n"+home))
	if reason := b.refused(setOutgoing("recipes", nothing)); !strings.Contains(reason, "directly in the home network") || strings.Contains(reason, "network_mode") {
		t.Errorf("refused: %s", reason)
	}
}

func TestOutgoing(t *testing.T) {
	s, b := admin(t)
	maps := &nodekeepv1.Destination{To: "*.example.com", Ports: "443", Protocol: nodekeepv1.PortProtocol_PORT_PROTOCOL_TCP}

	// Without the firewall, the limit is kept, but does not hold.
	if got := b.outgoing("photos"); got.GetFirewallOn() || got.GetOutgoing().GetMode() != everything || len(got.GetConnections()) != 0 {
		t.Errorf("outgoing = %v", got)
	}
	saved := b.plan(setOutgoing("photos", nothing))
	if !has(saved.GetWarnings(), "The firewall is off") {
		t.Errorf("warnings = %q", saved.GetWarnings())
	}
	run := b.finish(saved)
	b.keep(b.begin(b.plan(setFirewall(true))))
	if rules := s.Host.Rules(); !strings.Contains(rules, "chain out_photos {") {
		t.Errorf("the limit does not hold with the firewall:\n%s", rules)
	}
	b.undo(run)
	if rules := s.Host.Rules(); strings.Contains(rules, "chain limits {") || b.outgoing("photos").GetOutgoing().GetMode() != everything {
		t.Errorf("the limit stays:\n%s", rules)
	}

	// The plan says what would close.
	seen := b.outgoing("photos").GetConnections()
	if len(seen) != 2 || seen[0].GetConnections()+seen[1].GetConnections() != 15 || !seen[0].GetAllowed() {
		t.Errorf("connections = %v", seen)
	}
	plan := b.plan(setOutgoing("photos", only, maps))
	if !has(plan.GetWarnings(), "does not reach 192.168.1.20 port 445 TCP") || has(plan.GetWarnings(), "maps.example.com") || len(plan.GetSteps()) != 2 {
		t.Errorf("plan = %v", plan)
	}
	container := s.Engine.Find("photos-web").ID()
	b.finish(plan)
	device, _ := s.Engine.Place("photos-web")
	if rules := s.Host.Rules(); !strings.Contains(rules, `"`+device+`" : goto out_photos`) || !strings.Contains(rules, "iifname { \"") {
		t.Errorf("rules = %s", rules)
	}
	if s.dns(t, "photos") == "" || s.Engine.Find("photos-web").ID() == container {
		t.Error("the app does not ask Nodekeep for the addresses of names")
	}
	s.Host.Connect(fake.Connection{Interface: device, Source: "172.20.0.99", Address: "203.0.113.66", Protocol: "udp", Port: 9000, Times: 2, Refused: true})
	allowed := map[string]bool{}
	for _, connection := range b.outgoing("photos").GetConnections() {
		allowed[strings.Join(connection.GetNames(), " ")+connection.GetAddress()] = connection.GetAllowed()
	}
	if len(allowed) != 3 || !allowed["maps.example.com203.0.113.80"] || allowed["192.168.1.20"] || allowed["203.0.113.66"] {
		t.Errorf("allowed = %v", allowed)
	}

	export, err := b.api.ExportSettings(t.Context(), connect.NewRequest(&nodekeepv1.ExportSettingsRequest{}))
	if err != nil || !strings.Contains(export.Msg.GetContent(), "to: '*.example.com'") {
		t.Errorf("the export has no limit: %v", err)
	}

	// Another address needs no new containers.
	container = s.Engine.Find("photos-web").ID()
	b.must(setOutgoing("photos", only, maps, &nodekeepv1.Destination{To: "192.168.1.20"}))
	if s.Engine.Find("photos-web").ID() != container || !strings.Contains(s.Host.Rules(), "ct original ip daddr 192.168.1.20 return") {
		t.Errorf("rules = %s", s.Host.Rules())
	}
	b.must(b.settings("", func(settings *nodekeepv1.Settings) { settings.Address = "192.168.1.21" }))
	if got := s.dns(t, "photos"); got != "192.168.1.21" || !strings.Contains(s.Host.Rules(), "ct original ip daddr 192.168.1.21 meta l4proto tcp") {
		t.Errorf("after another address, the app asks %q", got)
	}
	if warnings := b.plan(setFirewall(false)).GetWarnings(); !has(warnings, "Photos") {
		t.Errorf("warnings = %q", warnings)
	}
	b.undo(b.must(setOutgoing("photos", nothing)))
	if s.dns(t, "photos") == "" || len(b.outgoing("photos").GetOutgoing().GetDestinations()) != 2 {
		t.Error("the undo does not bring the limit back")
	}

	for want, change := range map[string]*nodekeepv1.Change{
		"is not a name":  setOutgoing("photos", only, &nodekeepv1.Destination{To: "https://example.com"}),
		"is not a port":  setOutgoing("photos", only, &nodekeepv1.Destination{To: "example.com", Ports: "web"}),
		"Enter what":     setOutgoing("photos", only),
		"Choose what":    setOutgoing("photos", 0),
		"no app named":   setOutgoing("nobody", nothing),
		"Nothing would":  setOutgoing("recipes", everything),
		"cannot limit R": hostNetwork(s, "recipes-web"),
	} {
		if got := b.refused(change); !strings.Contains(got, want) {
			t.Errorf("refused with %q, want %q", got, want)
		}
	}

	b.must(removeApp("photos", false))
	if strings.Contains(s.Host.Rules(), "chain out_photos {") {
		t.Errorf("the limit is still there:\n%s", s.Host.Rules())
	}
}

func TestNamesOfApps(t *testing.T) {
	s, b := admin(t)
	limit := setOutgoing("photos", only, &nodekeepv1.Destination{To: "api.example.com"})
	// A limit does not start an app that is stopped, but it holds as soon as somebody does.
	b.must(stop("photos", ""))
	if plan := b.plan(limit); len(plan.GetSteps()) != 1 {
		t.Errorf("plan = %v", plan)
	}
	b.must(limit)
	if s.Engine.Runs("photos-web") {
		t.Error("the limit starts the app")
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	address := s.dns(t, "photos")
	if !s.Engine.Runs("photos-web") || address == "" || s.Engine.Find("photos-web").Labels["dev.nodekeep.names"] != address {
		t.Errorf("after the start, the app asks %q", address)
	}

	// Nobody has opened the addresses that the app knows, so it has to ask again.
	before, id := s.Engine.Find("photos-web").Started(), s.Engine.Find("photos-web").ID()
	run, log := b.keep(b.begin(b.plan(setFirewall(true))))
	if !has(log, "start again") {
		t.Errorf("run = %v\n%s", run, strings.Join(log, "\n"))
	}
	if web := s.Engine.Find("photos-web"); !web.Started().After(before) || web.ID() != id {
		t.Error("the app goes on with the addresses that it knows")
	}

	// An app that fails does not keep the node from having another address.
	s.Engine.Break(s.Engine.Find("photos-web").Image)
	run, log = b.apply(b.settings("", func(settings *nodekeepv1.Settings) { settings.Address = "192.168.1.21" }))
	if got := s.dns(t, "photos"); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || got != "192.168.1.21" || !has(log, "Photos does not start again") {
		t.Errorf("after another address, the app asks %q: %v\n%s", got, run, strings.Join(log, "\n"))
	}
}

// hostNetwork lets a container use the network of the node, and returns a limit for its app.
func hostNetwork(s *Stack, container string) *nodekeepv1.Change {
	c := s.Engine.Find(container)
	c.HostNetwork = true
	return setOutgoing(c.Project, nothing)
}

// TestGateway has a node on which Docker was too old when Traefik started.
func TestGateway(t *testing.T) {
	s, b, _ := withBackups(t)
	b.keep(b.begin(b.plan(setFirewall(true))))
	b.must(setOutgoing("photos", nothing))
	b.must(backUp("photos"))
	b.must(removeApp("photos", true))
	older := func() string {
		traefik := s.Engine.Find("traefik")
		traefik.Gateway = ""
		return traefik.ID()
	}
	for _, change := range []*nodekeepv1.Change{setOutgoing("recipes", nothing), restoreApp(b.saved("photos")[0].GetId(), false)} {
		before := older()
		plan := b.plan(change)
		if !slices.Contains(plan.GetSteps(), "Start Traefik") {
			t.Errorf("steps = %q", plan.GetSteps())
		}
		b.finish(plan)
		if traefik := s.Engine.Find("traefik"); traefik.Gateway != "nodekeep" || traefik.ID() == before {
			t.Error("Traefik still connects to the outside through the network of an app")
		}
	}
	if plan := b.plan(setOutgoing("recipes", everything)); len(plan.GetSteps()) != 1 {
		t.Errorf("steps = %v", plan.GetSteps())
	}
}

func TestLimitComesBack(t *testing.T) {
	s, b, _ := withBackups(t)
	b.keep(b.begin(b.plan(setFirewall(true))))
	limit := []*nodekeepv1.Destination{{To: "api.example.com", Ports: "443"}}
	b.must(setOutgoing("photos", only, limit...))
	b.must(backUp("photos"))
	b.must(setOutgoing("photos", everything))
	id := b.saved("photos")[0].GetId()

	// An app that is there keeps what the user has decided since then.
	b.must(restoreApp(id, false))
	if got := b.outgoing("photos").GetOutgoing(); got.GetMode() != everything {
		t.Errorf("outgoing = %v", got)
	}
	run := b.must(restoreApp(id, true))
	if got := b.outgoing("photos-restored").GetOutgoing(); got.GetMode() != only || got.GetDestinations()[0].GetTo() != "api.example.com" || !strings.Contains(s.Host.Rules(), "chain out_photos_restored {") {
		t.Errorf("outgoing = %v", got)
	}
	b.undo(run)
	if strings.Contains(s.Host.Rules(), "chain limits {") {
		t.Errorf("the limit of the copy stays:\n%s", s.Host.Rules())
	}
	b.must(removeApp("photos", true))
	b.must(restoreApp(id, false))
	if got := b.outgoing("photos").GetOutgoing(); got.GetMode() != only || s.dns(t, "photos") == "" {
		t.Errorf("outgoing = %v", got)
	}
}
