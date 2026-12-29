package telemetry

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestScanFilterMatches(t *testing.T) {
	web := Container{ID: "0123456789abcdef0123", Name: "photos-web", Image: "demo/photos:2.4.1", Stack: "photos"}
	for name, tt := range map[string]struct {
		filter ScanFilter
		want   bool
	}{
		"everything":           {ScanFilter{}, true},
		"image":                {ScanFilter{Image: "demo/photos:2.4.1"}, true},
		"other tag":            {ScanFilter{Image: "demo/photos:2.5.0"}, false},
		"image without tag":    {ScanFilter{Image: "demo/photos"}, false},
		"name":                 {ScanFilter{Container: "photos-web"}, true},
		"part of the name":     {ScanFilter{Container: "photos"}, false},
		"start of the ID":      {ScanFilter{Container: "0123456789ab"}, true},
		"too short for an ID":  {ScanFilter{Container: "0123"}, false},
		"stack":                {ScanFilter{Stack: "photos"}, true},
		"other stack":          {ScanFilter{Stack: "notes"}, false},
		"all of them":          {ScanFilter{Image: "demo/photos:2.4.1", Container: "photos-web", Stack: "photos"}, true},
		"name in other stack":  {ScanFilter{Container: "photos-web", Stack: "notes"}, false},
		"image of other stack": {ScanFilter{Image: "demo/photos:2.4.1", Stack: "notes"}, false},
	} {
		if got := tt.filter.Matches(web); got != tt.want || tt.filter.Empty() != (tt.filter == ScanFilter{}) {
			t.Errorf("%s: Matches() = %t, want %t", name, got, tt.want)
		}
	}

	// An image that is called like the host is listed with its tag, and is not
	// the host.
	impostor := Container{Name: "impostor", Image: HostTarget}
	for image, want := range map[string]bool{HostTarget: true, HostTarget + ":latest": true, HostTarget + ":1.0": false} {
		if got := (ScanFilter{Image: image}).Matches(impostor); got != want {
			t.Errorf("Matches() of the image %q = %t, want %t", image, got, want)
		}
	}
	if (ScanFilter{Image: HostTarget + ":latest"}).Matches(web) {
		t.Error("the image of the host matches another container")
	}
}

func TestApplyWaivers(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	scan := SecurityScan{Vulnerabilities: []Vulnerability{
		{ID: "CVE-2099-0001", Target: "demo/photos:2.4.1", StackName: "photos"},
		{ID: "CVE-2099-0001", Target: "demo/notes:3.1.0", StackName: "notes"},
		{ID: "CVE-2099-0002", Target: "demo/notes:3.1.0", StackName: "notes"},
		{ID: "CVE-2099-0003", Target: HostTarget, Scope: FindingHost},
		// What an earlier call has said no longer holds.
		{ID: "CVE-2099-0004", Target: "demo/budget:1.4.2", StackName: "budget", Waived: true, Waiver: &FindingWaiver{Reason: "Old."}},
	}, WaivedCount: 7}
	list := []Waiver{
		{CVEID: "CVE-2099-0001", Image: "demo/photos", Reason: "Not reachable.", ExpiresAt: &future, MatchCount: 5},
		{CVEID: "CVE-2099-0002", Stack: "notes", Reason: "Until the next release.", ExpiresAt: &past},
		{CVEID: "CVE-2099-0003", Reason: "The host has no such service."},
		{CVEID: "CVE-2099-0009", Reason: "Names nothing."},
	}
	counted := scan.ApplyWaivers(list, now)

	var waived, named []string
	for _, finding := range scan.Vulnerabilities {
		if finding.Waived {
			waived = append(waived, finding.ID+" "+finding.Target)
		}
		if finding.Waiver != nil {
			named = append(named, finding.ID+" "+finding.Target)
		}
	}
	if want := []string{"CVE-2099-0001 demo/photos:2.4.1", "CVE-2099-0003 host"}; !slices.Equal(waived, want) || scan.WaivedCount != 2 {
		t.Errorf("waived = %q with a count of %d, want %q", waived, scan.WaivedCount, want)
	}
	// An expired waiver still shows, and covers nothing.
	if want := []string{"CVE-2099-0001 demo/photos:2.4.1", "CVE-2099-0002 demo/notes:3.1.0", "CVE-2099-0003 host"}; !slices.Equal(named, want) {
		t.Errorf("findings with a waiver = %q, want %q", named, want)
	}
	if expired := scan.Vulnerabilities[2].Waiver; expired == nil || !expired.Expired || expired.Reason != "Until the next release." || !expired.ExpiresAt.Equal(past) {
		t.Errorf("expired waiver of a finding = %+v", expired)
	}
	var counts []int
	var expired []bool
	for _, waiver := range counted {
		counts, expired = append(counts, waiver.MatchCount), append(expired, waiver.Expired)
	}
	if !slices.Equal(counts, []int{1, 1, 1, 0}) || !slices.Equal(expired, []bool{false, true, false, false}) || list[0].MatchCount != 5 {
		t.Errorf("counts = %v, expired = %v, and the list of the caller has %d", counts, expired, list[0].MatchCount)
	}
	if empty := (&SecurityScan{}).ApplyWaivers(nil, now); empty == nil || len(empty) != 0 {
		t.Errorf("ApplyWaivers() without waivers = %v, want an empty list", empty)
	}
}

func TestMerged(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	later := at.Add(time.Hour)
	image := func(name string, scanned *time.Time, counts SeverityCounts, failed bool) ScannedImage {
		return ScannedImage{Image: name, LastScannedAt: scanned, Counts: counts, Failed: failed}
	}
	earlier := &SecurityScan{
		AgentRunID: "run-1", FinishedAt: at, TargetCount: 2, FailedTargetCount: 1, Counts: SeverityCounts{High: 1, Low: 2},
		Vulnerabilities: []Vulnerability{
			{ID: "CVE-2099-0001", Severity: SeverityHigh, Target: "demo/photos:2.4.1"},
			{ID: "CVE-2099-0002", Severity: SeverityLow, Target: "demo/notes:3.1.0", Waived: true, Waiver: &FindingWaiver{Reason: "Old."}},
			{ID: "CVE-2099-0003", Severity: SeverityLow, Target: HostTarget},
		},
		Images: []ScannedImage{
			image("demo/budget:1.4.2", nil, SeverityCounts{}, true), image("demo/notes:3.1.0", &at, SeverityCounts{Low: 1}, false),
			image("demo/photos:2.4.1", &at, SeverityCounts{High: 1}, false), image(HostTarget, &at, SeverityCounts{Low: 1}, false),
		},
	}
	scan := SecurityScan{
		AgentRunID: "run-2", FinishedAt: later, TargetCount: 1, Counts: SeverityCounts{Medium: 1}, Partial: true,
		Vulnerabilities: []Vulnerability{{ID: "CVE-2099-0004", Severity: SeverityMedium, Target: "demo/photos:2.4.1"}},
		Images:          []ScannedImage{image("demo/photos:2.4.1", &later, SeverityCounts{Medium: 1}, false)},
	}
	merged := scan.Merged(earlier)
	want := SecurityScan{
		AgentRunID: "run-2", FinishedAt: later, TargetCount: 3, FailedTargetCount: 1, Counts: SeverityCounts{Medium: 1, Low: 2}, Partial: true,
		Vulnerabilities: []Vulnerability{
			{ID: "CVE-2099-0004", Severity: SeverityMedium, Target: "demo/photos:2.4.1"},
			{ID: "CVE-2099-0002", Severity: SeverityLow, Target: "demo/notes:3.1.0"},
			{ID: "CVE-2099-0003", Severity: SeverityLow, Target: HostTarget},
		},
		Images: []ScannedImage{
			image("demo/budget:1.4.2", nil, SeverityCounts{}, true), image("demo/notes:3.1.0", &at, SeverityCounts{Low: 1}, false),
			image("demo/photos:2.4.1", &later, SeverityCounts{Medium: 1}, false), image(HostTarget, &at, SeverityCounts{Low: 1}, false),
		},
	}
	if !reflect.DeepEqual(merged, want) {
		t.Errorf("Merged() = %+v\nwant %+v", merged, want)
	}
	if len(scan.Images) != 1 || len(earlier.Vulnerabilities) != 3 || !earlier.Vulnerabilities[1].Waived {
		t.Error("Merged() has changed one of its scans")
	}

	// A scan from before the targets were stored has findings only. A scan of one
	// image keeps those of the others, and no longer those of its own image.
	legacy := &SecurityScan{
		AgentRunID: "run-0", FinishedAt: at, TargetCount: 3, Counts: SeverityCounts{Critical: 1, High: 1, Low: 1},
		Vulnerabilities: []Vulnerability{
			{ID: "CVE-2099-0005", Severity: SeverityCritical, Target: "demo/notes:3.1.0", Scope: FindingApp},
			{ID: "CVE-2099-0001", Severity: SeverityHigh, Target: "demo/photos:2.4.1", Scope: FindingApp},
			{ID: "CVE-2099-0006", Severity: SeverityLow, Target: "demo/notes:3.1.0", Scope: FindingApp},
		},
		Images: []ScannedImage{},
	}
	first := scan.Merged(legacy)
	wantFirst := SecurityScan{
		AgentRunID: "run-2", FinishedAt: later, TargetCount: 2, Counts: SeverityCounts{Critical: 1, Medium: 1, Low: 1}, Partial: true,
		Vulnerabilities: []Vulnerability{
			{ID: "CVE-2099-0005", Severity: SeverityCritical, Target: "demo/notes:3.1.0", Scope: FindingApp},
			{ID: "CVE-2099-0004", Severity: SeverityMedium, Target: "demo/photos:2.4.1"},
			{ID: "CVE-2099-0006", Severity: SeverityLow, Target: "demo/notes:3.1.0", Scope: FindingApp},
		},
		Images: []ScannedImage{image("demo/photos:2.4.1", &later, SeverityCounts{Medium: 1}, false)},
	}
	if !reflect.DeepEqual(first, wantFirst) {
		t.Errorf("Merged() with a scan without targets = %+v\nwant %+v", first, wantFirst)
	}
	// What was merged that way is merged the same way again.
	if again := scan.Merged(&first); !reflect.DeepEqual(again, wantFirst) {
		t.Errorf("Merged() a second time = %+v\nwant %+v", again, wantFirst)
	}

	// A scan of everything stands for itself, and so does one without a past.
	complete := scan
	complete.Partial = false
	if got := complete.Merged(earlier); !reflect.DeepEqual(got, complete) {
		t.Errorf("Merged() of a complete scan = %+v", got)
	}
	if got := scan.Merged(nil); !reflect.DeepEqual(got, scan) {
		t.Errorf("Merged() without an earlier scan = %+v", got)
	}
	many := SecurityScan{Partial: true, Images: []ScannedImage{image("demo/budget:1.4.2", &later, SeverityCounts{}, false)}}
	crowded := &SecurityScan{Images: []ScannedImage{image("demo/docs:1.8.0", &at, SeverityCounts{Low: MaxVulnerabilities + 10}, false)}}
	for range MaxVulnerabilities + 10 {
		crowded.Vulnerabilities = append(crowded.Vulnerabilities, Vulnerability{ID: "CVE-2099-0005", Severity: SeverityLow, Target: "demo/docs:1.8.0"})
	}
	if got := many.Merged(crowded); len(got.Vulnerabilities) != MaxVulnerabilities || got.Counts.Low != MaxVulnerabilities+10 {
		t.Errorf("Merged() lists %d findings and counts %d", len(got.Vulnerabilities), got.Counts.Low)
	}
}
