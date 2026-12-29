package waivers

import (
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

func TestParse(t *testing.T) {
	t.Parallel()
	list, err := Parse([]byte(`version: 1
waivers:
  - cve_id: CVE-2026-10001
    image: demo/budget
    reason: "  The vulnerable function is not reachable.  "
    expires_at: 2027-03-31
  - cve_id: ghsa-aaaa-bbbb-cccc
    stack: photos
    reason: Fixed by the next release.
    expires_at: 2027-01-15T08:30:00+02:00
  - {cve_id: CVE-2026-10003, reason: Accepted for good.}
`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Waiver{
		{ID: "CVE-2026-10001", Image: "demo/budget", Reason: "The vulnerable function is not reachable.", ExpiresAt: time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)},
		{ID: "GHSA-AAAA-BBBB-CCCC", Stack: "photos", Reason: "Fixed by the next release.", ExpiresAt: time.Date(2027, 1, 15, 6, 30, 0, 0, time.UTC)},
		{ID: "CVE-2026-10003", Reason: "Accepted for good."},
	}
	if len(list) != len(want) {
		t.Fatalf("Parse = %+v", list)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Errorf("waiver %d = %+v, want %+v", i+1, list[i], want[i])
		}
	}
	if list, err := Parse([]byte("version: 1\n")); err != nil || len(list) != 0 {
		t.Errorf("a file without waivers = %+v, %v", list, err)
	}
}

func TestParseRejects(t *testing.T) {
	t.Parallel()
	const secret = "hunter2-Token"
	entry := func(fields string) string { return "version: 1\nwaivers:\n  - " + fields + "\n" }
	for name, tt := range map[string]struct{ content, want string }{
		"empty":             {"", "is empty"},
		"not YAML":          {"waivers: [" + secret, "is not valid YAML"},
		"wrong version":     {"version: 2\n", "version must be 1"},
		"unknown key":       {entry("{cve_id: CVE-2026-1, reason: x, severity: " + secret + "}"), "line 3 has an unexpected key or type"},
		"no identifier":     {entry("{reason: Accepted.}"), "waiver 1: cve_id must be the identifier"},
		"not an identifier": {entry("{cve_id: '" + secret + " or all', reason: x}"), "waiver 1: cve_id must be the identifier"},
		"a pattern":         {entry("{cve_id: 'CVE-*', reason: x}"), "waiver 1: cve_id must be the identifier"},
		"no reason":         {entry("{cve_id: CVE-2026-1}"), "waiver 1: a waiver needs a reason"},
		"blank reason":      {entry("{cve_id: CVE-2026-1, reason: '  '}"), "waiver 1: a waiver needs a reason"},
		"long reason":       {entry("{cve_id: CVE-2026-1, reason: " + strings.Repeat("x", MaxReasonBytes+1) + "}"), "the reason has more than"},
		"invalid image":     {entry("{cve_id: CVE-2026-1, reason: x, image: 'demo/budget; " + secret + "'}"), "waiver 1: image must be a reference"},
		"a parent in image": {entry("{cve_id: CVE-2026-1, reason: x, image: demo/../budget}"), "waiver 1: image must be a reference"},
		"invalid stack":     {entry("{cve_id: CVE-2026-1, reason: x, stack: ../budget}"), "waiver 1: stack must be the name"},
		"invalid day":       {entry("{cve_id: CVE-2026-1, reason: x, expires_at: 31.03.2027}"), "waiver 1: expires_at must be a day"},
		"no such day":       {entry("{cve_id: CVE-2026-1, reason: x, expires_at: 2027-02-30}"), "waiver 1: expires_at must be a day"},
		"twice":             {"version: 1\nwaivers:\n  - {cve_id: CVE-2026-1, reason: x}\n  - {cve_id: cve-2026-1, reason: y}\n", "waiver 2 repeats an earlier one"},
		"several documents": {"version: 1\n---\nversion: 1\n", "several YAML documents"},
		"too many":          {"version: 1\nwaivers:\n" + strings.Repeat("  - {cve_id: CVE-2026-1, reason: x}\n", MaxWaivers+1), "waivers are not supported"},
	} {
		list, err := Parse([]byte(tt.content))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %+v, %v, want an error with %q", name, list, err, tt.want)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error quotes the file: %v", name, err)
		}
	}
}

func TestCovers(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		waiver           Waiver
		id, image, stack string
		want             bool
	}{
		"everywhere":               {Waiver{ID: "CVE-2026-1"}, "CVE-2026-1", "demo/budget:1.4.2", "budget", true},
		"case of the identifier":   {Waiver{ID: "GHSA-AAAA"}, "ghsa-aaaa", "demo/budget:1.4.2", "", true},
		"another vulnerability":    {Waiver{ID: "CVE-2026-1"}, "CVE-2026-10", "demo/budget:1.4.2", "budget", false},
		"image without a tag":      {Waiver{ID: "CVE-2026-1", Image: "demo/budget"}, "CVE-2026-1", "demo/budget:1.4.2", "", true},
		"image with a digest":      {Waiver{ID: "CVE-2026-1", Image: "demo/budget"}, "CVE-2026-1", "demo/budget@sha256:abc", "", true},
		"image with its tag":       {Waiver{ID: "CVE-2026-1", Image: "demo/budget:1.4.2"}, "CVE-2026-1", "demo/budget:1.4.2", "", true},
		"another tag":              {Waiver{ID: "CVE-2026-1", Image: "demo/budget:1.4.2"}, "CVE-2026-1", "demo/budget:1.5.0", "", false},
		"another image":            {Waiver{ID: "CVE-2026-1", Image: "demo/budget"}, "CVE-2026-1", "demo/budget-worker:1.4.2", "", false},
		"a prefix of the image":    {Waiver{ID: "CVE-2026-1", Image: "demo"}, "CVE-2026-1", "demo/budget:1.4.2", "", false},
		"registry with a port":     {Waiver{ID: "CVE-2026-1", Image: "registry.example.net:5000/budget"}, "CVE-2026-1", "registry.example.net:5000/budget:2", "", true},
		"the port is not a tag":    {Waiver{ID: "CVE-2026-1", Image: "registry.example.net"}, "CVE-2026-1", "registry.example.net:5000/budget", "", false},
		"its stack":                {Waiver{ID: "CVE-2026-1", Stack: "budget"}, "CVE-2026-1", "demo/budget:1.4.2", "budget", true},
		"another stack":            {Waiver{ID: "CVE-2026-1", Stack: "budget"}, "CVE-2026-1", "demo/budget:1.4.2", "photos", false},
		"no stack":                 {Waiver{ID: "CVE-2026-1", Stack: "budget"}, "CVE-2026-1", "demo/budget:1.4.2", "", false},
		"image and stack":          {Waiver{ID: "CVE-2026-1", Image: "demo/budget", Stack: "budget"}, "CVE-2026-1", "demo/budget:1.4.2", "budget", true},
		"image in another stack":   {Waiver{ID: "CVE-2026-1", Image: "demo/budget", Stack: "budget"}, "CVE-2026-1", "demo/budget:1.4.2", "staging", false},
		"the host":                 {Waiver{ID: "CVE-2026-1", Image: "host"}, "CVE-2026-1", "host", "", true},
		"an image is not the host": {Waiver{ID: "CVE-2026-1", Image: "host"}, "CVE-2026-1", "demo/budget:1.4.2", "", false},
	} {
		if got := tt.waiver.Covers(tt.id, tt.image, tt.stack); got != tt.want {
			t.Errorf("%s: Covers = %t, want %t", name, got, tt.want)
		}
	}
}

func TestExpiry(t *testing.T) {
	t.Parallel()
	list, err := Parse([]byte("version: 1\nwaivers:\n  - {cve_id: CVE-2026-1, reason: x, expires_at: 2026-12-29}\n  - {cve_id: CVE-2026-2, reason: x, expires_at: 2026-12-28}\n  - {cve_id: CVE-2026-3, reason: x}\n"))
	if err != nil {
		t.Fatal(err)
	}
	// A waiver holds until the end of its last day.
	if list[0].Expired(now) || list[0].Expired(time.Date(2026, 12, 29, 23, 59, 59, 0, time.UTC)) || !list[0].Expired(time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("a waiver until today: %+v", list[0])
	}
	if !list[1].Expired(now) || list[2].Expired(now.AddDate(100, 0, 0)) {
		t.Errorf("expired = %t, never expires = %t", list[1].Expired(now), !list[2].Expired(now.AddDate(100, 0, 0)))
	}
}

func TestFind(t *testing.T) {
	t.Parallel()
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	list := []Waiver{
		{ID: "CVE-2026-1", Image: "demo/budget", Reason: "expired", ExpiresAt: past},
		{ID: "CVE-2026-1", Reason: "active", ExpiresAt: future},
		{ID: "CVE-2026-1", Stack: "budget", Reason: "later"},
		{ID: "CVE-2026-2", Reason: "only expired", ExpiresAt: past},
	}
	// The one that still holds wins, and of those the first.
	if index := Find(list, "CVE-2026-1", "demo/budget:1.4.2", "budget", now); index != 1 {
		t.Errorf("Find = %d, want 1", index)
	}
	// An expired one is still found, so that the finding can say so.
	if index := Find(list, "CVE-2026-2", "demo/budget:1.4.2", "budget", now); index != 3 || !list[index].Expired(now) {
		t.Errorf("Find of an expired waiver = %d, want 3", index)
	}
	if index := Find(list, "CVE-2026-3", "demo/budget:1.4.2", "budget", now); index != -1 {
		t.Errorf("Find without a waiver = %d", index)
	}
	if index := Find(nil, "CVE-2026-1", "", "", now); index != -1 {
		t.Errorf("Find in an empty list = %d", index)
	}
}
