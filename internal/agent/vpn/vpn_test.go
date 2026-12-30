package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// packages answers like dpkg-query about the package of Tailscale.
type packages struct {
	command.Runner
	installed bool
}

func (p packages) Output(context.Context, command.Command) ([]byte, error) {
	if p.installed {
		return []byte("installed tailscale arm64 tailscale\n"), nil
	}
	return nil, nil
}

// serve returns a Tailscale whose service has these answers, by method and path.
func serve(t *testing.T, answers map[string]string) (Tailscale, map[string]string) {
	t.Helper()
	got := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "local-tailscaled.sock" {
			t.Errorf("the service does not answer to %q", r.Host)
		}
		name := r.Method + " " + r.URL.Path
		body, _ := io.ReadAll(r.Body)
		got[name] = string(body)
		answer, ok := answers[name]
		if !ok {
			http.Error(w, "no netmap", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	return Tailscale{Runner: packages{installed: true}, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}, got
}

func TestStatus(t *testing.T) {
	tailscale, _ := serve(t, map[string]string{"GET /localapi/v0/status": `{
		"BackendState": "Running", "AuthURL": "", "CurrentTailnet": {"Name": "example.com"}, "User": {"1": {"LoginName": "alex@example.com"}},
		"Self": {"HostName": "debian", "DNSName": "node.example.ts.net.", "OS": "linux", "UserID": 1, "TailscaleIPs": ["100.64.0.10", "fd7a:115c:a1e0::a"],
			"AllowedIPs": ["100.64.0.10/32", "192.168.1.20/32", "0.0.0.0/0"], "Online": true, "KeyExpiry": "2027-06-01T10:00:00Z"},
		"Peer": {
			"a": {"HostName": "tablet", "OS": "android", "UserID": 1, "TailscaleIPs": ["100.64.0.13"], "LastSeen": "2026-12-01T10:00:00Z"},
			"b": {"HostName": "phone", "OS": "iOS", "UserID": 1, "TailscaleIPs": ["100.64.0.11"], "Online": true},
			"c": {"HostName": "server", "OS": "linux", "UserID": 1, "Tags": ["tag:server"], "Online": true},
			"d": {"HostName": "stranger", "ShareeNode": true, "Online": true}
		}}`})
	got, err := tailscale.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.State != On || got.Network != "example.com" || got.Self.Name != "node" || got.Self.Address != "100.64.0.10" || got.Self.Account != "alex@example.com" {
		t.Errorf("status = %+v", got)
	}
	if want := time.Date(2027, 6, 1, 10, 0, 0, 0, time.UTC); !got.Self.SignInEnd.Equal(want) {
		t.Errorf("the sign-in ends at %v", got.Self.SignInEnd)
	}
	for address, want := range map[string]bool{"192.168.1.20": true, "192.168.1.21": false} {
		if got.Self.Leads(netip.MustParseAddr(address)) != want {
			t.Errorf("Leads(%s) = %t", address, !want)
		}
	}
	if want := []Device{
		{Name: "phone", Address: "100.64.0.11", System: "iOS", Account: "alex@example.com", Online: true},
		{Name: "server", System: "linux", Online: true},
		{Name: "tablet", Address: "100.64.0.13", System: "android", Account: "alex@example.com", LastSeen: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
	}; !reflect.DeepEqual(got.Devices, want) {
		t.Errorf("devices = %+v", got.Devices)
	}
}

func TestStates(t *testing.T) {
	for name, want := range map[string]State{"NoState": Connecting, "NeedsLogin": SignedOut, "NeedsMachineAuth": Unapproved, "Stopped": Off, "Starting": Connecting, "Running": On} {
		tailscale, _ := serve(t, map[string]string{"GET /localapi/v0/status": `{"BackendState": "` + name + `"}`})
		if got, err := tailscale.Status(t.Context()); err != nil || got.State != want {
			t.Errorf("%s: %v, %v", name, got.State, err)
		}
	}
}

func TestWithoutService(t *testing.T) {
	for installed, want := range map[bool]error{true: ErrBroken, false: ErrMissing} {
		tailscale := Tailscale{Runner: packages{installed: installed}, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no socket") }}
		if _, err := tailscale.Status(t.Context()); !errors.Is(err, want) {
			t.Errorf("installed %t: %v", installed, err)
		}
	}
}

func TestLeading(t *testing.T) {
	home, old := netip.MustParseAddr("192.168.1.20"), netip.MustParseAddr("192.168.1.10")
	for name, test := range map[string]struct {
		leads, want []string
		before      netip.Addr
	}{
		"nothing yet":            {nil, []string{"192.168.1.20/32"}, netip.Addr{}},
		"a route of the user":    {[]string{"10.0.0.0/24"}, []string{"10.0.0.0/24", "192.168.1.20/32"}, netip.Addr{}},
		"the whole home":         {[]string{"192.168.1.0/24"}, []string{"192.168.1.0/24"}, netip.Addr{}},
		"the whole internet":     {[]string{"0.0.0.0/0"}, []string{"0.0.0.0/0", "192.168.1.20/32"}, netip.Addr{}},
		"another address":        {[]string{"192.168.1.10/32", "10.0.0.0/24"}, []string{"10.0.0.0/24", "192.168.1.20/32"}, old},
		"an address of the user": {[]string{"192.168.1.10/32"}, []string{"192.168.1.10/32", "192.168.1.20/32"}, netip.Addr{}},
	} {
		before := Settings{Names: true}
		for _, network := range test.leads {
			before.Leads = append(before.Leads, netip.MustParsePrefix(network))
		}
		after := before.Leading(home, test.before)
		var got []string
		for _, network := range after.Leads {
			got = append(got, network.String())
		}
		if !reflect.DeepEqual(got, test.want) || !after.On || after.Names || after.Updates.Apply == nil || *after.Updates.Apply {
			t.Errorf("%s: %+v", name, after)
		}
		if len(before.Leads) != len(test.leads) || !before.Names {
			t.Errorf("%s: the settings from before are different: %+v", name, before)
		}
	}
}

// TestSet checks that Tailscale gets what it needs to change these settings, and no others.
func TestSet(t *testing.T) {
	tailscale, got := serve(t, map[string]string{"GET /localapi/v0/prefs": `{"WantRunning": false, "CorpDNS": true, "AdvertiseRoutes": null, "AutoUpdate": {"Check": true, "Apply": null}}`, "PATCH /localapi/v0/prefs": "{}"})
	settings, err := tailscale.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := tailscale.Set(t.Context(), settings.Leading(netip.MustParseAddr("192.168.1.20"), netip.Addr{})); err != nil {
		t.Fatal(err)
	}
	var sent, want map[string]any
	if err := json.Unmarshal([]byte(got["PATCH /localapi/v0/prefs"]), &sent); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{
		"WantRunning": true, "WantRunningSet": true, "AdvertiseRoutes": ["192.168.1.20/32"], "AdvertiseRoutesSet": true, "CorpDNS": false, "CorpDNSSet": true,
		"AutoUpdate": {"Check": true, "Apply": false}, "AutoUpdateSet": {"CheckSet": true, "ApplySet": true}}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %v", sent)
	}
}

func TestKnowsNames(t *testing.T) {
	server := netip.MustParseAddr("192.168.1.20")
	for name, test := range map[string]struct {
		config string
		want   bool
	}{
		"nothing":           {`{}`, false},
		"for the domain":    {`{"Routes": {"home.example.dev.": [{"Addr": "192.168.1.20"}]}}`, true},
		"for a part of it":  {`{"Routes": {"example.dev": [{"Addr": "192.168.1.20:53"}]}}`, true},
		"for another one":   {`{"Routes": {"ome.example.dev": [{"Addr": "192.168.1.20"}]}}`, false},
		"at another server": {`{"Routes": {"home.example.dev": [{"Addr": "192.168.1.1"}]}}`, false},
		"for everything":    {`{"Resolvers": [{"Addr": "192.168.1.20"}]}`, true},
	} {
		tailscale, _ := serve(t, map[string]string{"GET /localapi/v0/dns-config": test.config})
		if got, err := tailscale.KnowsNames(t.Context(), "home.example.dev", server); err != nil || got != test.want {
			t.Errorf("%s: %t, %v", name, got, err)
		}
	}
	tailscale, _ := serve(t, nil)
	if _, err := tailscale.KnowsNames(t.Context(), "home.example.dev", server); err == nil {
		t.Error("a node that is signed out knows the names")
	}
}
