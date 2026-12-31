package outgoing

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
)

func connection(address string, port uint16) firewall.Connection {
	return firewall.Connection{Interface: "br-aaaaaaaaaaaa", Address: netip.MustParseAddr(address), Protocol: "tcp", Port: port}
}

func TestLog(t *testing.T) {
	file := filepath.Join(t.TempDir(), "outgoing.json")
	log := &Log{File: file}
	names := map[string][]string{}
	describe := func(c firewall.Connection) (string, []string) {
		if c.Interface == "br-aaaaaaaaaaaa" {
			return "photos", names[c.Address.String()]
		}
		return "", nil
	}
	add := func(noticed map[firewall.Connection]firewall.Noticed) []Entry {
		t.Helper()
		if err := log.Add(noticed, describe); err != nil {
			t.Fatal(err)
		}
		entries, err := log.Of("photos")
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	now := time.Now()
	first, second := connection("203.0.113.10", 443), connection("203.0.113.11", 443)
	other := first
	other.Interface = "br-bbbbbbbbbbbb"
	if got := add(map[firewall.Connection]firewall.Noticed{first: {Times: 2, Last: now.Add(-time.Minute)}, other: {Times: 1, Last: now}}); len(got) != 1 || got[0].Times != 2 || got[0].Names != nil {
		t.Errorf("entries = %+v", got)
	}
	// The name comes later, and has another address by then.
	names["203.0.113.10"], names["203.0.113.11"] = []string{"api.example.com"}, []string{"api.example.com"}
	got := add(map[firewall.Connection]firewall.Noticed{first: {Times: 5, Last: now.Add(-30 * time.Second)}})
	got = add(map[firewall.Connection]firewall.Noticed{first: {Times: 5, Last: now.Add(-30 * time.Second)}, second: {Times: 1, Last: now}})
	if len(got) != 1 || got[0].Times != 6 || !slices.Equal(got[0].Names, []string{"api.example.com"}) || got[0].Address != "203.0.113.11" || !got[0].Last.Equal(now) {
		t.Errorf("entries = %+v", got)
	}
	// Another name gets the address. The app may still use the one from before.
	names["203.0.113.11"] = []string{"cdn.example.com"}
	got = add(map[firewall.Connection]firewall.Noticed{first: {Times: 5, Last: now.Add(-30 * time.Second)}, second: {Times: 1, Last: time.Now().Add(time.Second)}})
	if len(got) != 1 || !slices.Equal(got[0].Names, []string{"api.example.com", "cdn.example.com"}) {
		t.Errorf("entries = %+v", got)
	}
	// nftables has forgotten it, and starts again.
	if got = add(map[firewall.Connection]firewall.Noticed{first: {Times: 1, Last: now}}); got[0].Times != 7 {
		t.Errorf("entries = %+v", got)
	}
	refused := first
	refused.Refused = true
	if got = add(map[firewall.Connection]firewall.Noticed{refused: {Times: 1, Last: now}}); len(got) != 2 {
		t.Errorf("entries = %+v", got)
	}

	// Another connection is open since before.
	if got = add(map[firewall.Connection]firewall.Noticed{first: {Times: 1, Last: time.Now().Add(time.Second)}, connection("192.168.1.30", 1883): {Last: time.Now().Add(time.Second)}}); len(got) != 3 || got[0].Times+got[1].Times != 9 {
		t.Errorf("entries = %+v", got)
	}

	// After a restart, nothing counts twice.
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	log = &Log{File: file}
	if got = add(map[firewall.Connection]firewall.Noticed{first: {Times: 1, Last: now}, connection("192.168.1.20", 445): {Times: 3, Last: time.Now().Add(time.Second)}}); len(got) != 4 || got[0].Times+got[1].Times+got[2].Times+got[3].Times != 11 {
		t.Errorf("entries = %+v", got)
	}
	if err := log.Forget("photos"); err != nil {
		t.Fatal(err)
	}
	if got, _ := (&Log{File: file}).Of("photos"); len(got) != 0 {
		t.Errorf("entries of an app that is gone: %+v", got)
	}
}

func TestLogIsBounded(t *testing.T) {
	log := &Log{File: filepath.Join(t.TempDir(), "outgoing.json")}
	noticed := map[firewall.Connection]firewall.Noticed{connection("203.0.113.1", 80): {Times: 1, Last: time.Now().Add(-Lifetime - time.Hour)}}
	for port := range uint16(2 * maxEntries) {
		noticed[connection("203.0.113.7", port+1000)] = firewall.Noticed{Times: 1, Last: time.Now().Add(-time.Duration(port) * time.Second)}
	}
	if err := log.Add(noticed, func(firewall.Connection) (string, []string) { return "photos", nil }); err != nil {
		t.Fatal(err)
	}
	got, err := log.Of("photos")
	if err != nil || len(got) != maxEntries || got[0].Port != 1000 {
		t.Errorf("there are %d entries, %v", len(got), err)
	}
	if data, err := os.ReadFile(log.File); err == nil {
		t.Errorf("each entry is written at once: %s", data)
	}
}

func TestBrokenFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "outgoing.json")
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := &Log{File: file}
	if err := log.Add(nil, nil); err == nil {
		t.Error("nobody hears of a broken file")
	}
	if err := log.Add(map[firewall.Connection]firewall.Noticed{connection("203.0.113.1", 80): {Times: 1, Last: time.Now()}}, func(firewall.Connection) (string, []string) { return "photos", nil }); err != nil {
		t.Fatal(err)
	}
	if got, err := log.Of("photos"); err != nil || len(got) != 1 {
		t.Errorf("Of() = %v, %v", got, err)
	}
}
