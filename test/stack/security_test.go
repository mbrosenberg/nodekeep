package stack

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func (b *browser) security() *nodekeepv1.ListVulnerabilitiesResponse {
	b.Helper()
	response, err := b.api.ListVulnerabilities(b.Context(), connect.NewRequest(&nodekeepv1.ListVulnerabilitiesRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

// scan looks for vulnerabilities.
func (b *browser) scan(request *nodekeepv1.Scan) *nodekeepv1.Run {
	b.Helper()
	return b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: request}})
}

func (b *browser) summary() *nodekeepv1.GetSecuritySummaryResponse {
	b.Helper()
	response, err := b.api.GetSecuritySummary(b.Context(), connect.NewRequest(&nodekeepv1.GetSecuritySummaryRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func applyPatches(ids ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_ApplyPatches{ApplyPatches: &nodekeepv1.ApplyPatches{PatchIds: ids}}}
}

// found returns the vulnerabilities of a target.
func (b *browser) found(target string) []string {
	b.Helper()
	var ids []string
	for _, item := range b.security().GetVulnerabilities() {
		if item.GetTarget() == target {
			ids = append(ids, item.GetId())
		}
	}
	slices.Sort(ids)
	return ids
}

func patchIDs(response *nodekeepv1.ListVulnerabilitiesResponse) []string {
	var ids []string
	for _, patch := range response.GetPatches() {
		ids = append(ids, patch.GetId())
	}
	return ids
}

// TestSummary checks that the numbers are those of the whole list.
func TestSummary(t *testing.T) {
	_, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	all, got := b.security(), b.summary()
	// One that is in several places counts once.
	found, fixable := map[string]bool{}, map[string]bool{}
	for _, item := range all.GetVulnerabilities() {
		found[item.GetId()] = true
		if item.GetPatchId() != "" {
			fixable[item.GetId()] = true
		}
	}
	if len(found) == 0 || int(got.GetTotals().GetVulnerabilities()) != len(found) || int(got.GetTotals().GetFixable()) != len(fixable) ||
		int(got.GetNodePatches()+got.GetContainerPatches()) != len(all.GetPatches()) || len(got.GetTargets()) != len(all.GetTargets()) || got.GetScanTime() == nil {
		t.Errorf("summary = %v", got)
	}
	var patches, closed int32
	for _, patch := range all.GetPatches() {
		if patch.GetTarget() == "@node" && patch.GetHarmless() {
			patches, closed = patches+1, closed+patch.GetCritical()+patch.GetHigh()+patch.GetMedium()+patch.GetLow()
		}
	}
	if patches == 0 || got.GetNodeClosingPatches() != patches || got.GetNodeClosed() != closed {
		t.Errorf("%d patches close %d on the node, want %d and %d", got.GetNodeClosingPatches(), got.GetNodeClosed(), patches, closed)
	}
}

func TestScan(t *testing.T) {
	_, b := admin(t)
	if security := b.security(); security.GetScanTime() != nil || len(security.GetVulnerabilities()) > 0 {
		t.Errorf("before the first scan: %v", security)
	}
	b.scan(&nodekeepv1.Scan{})
	security := b.security()
	if security.GetScanTime() == nil || security.GetTargets()[0].GetId() != "@node" {
		t.Errorf("after the scan: %v", security)
	}
	if worst := security.GetVulnerabilities()[0]; worst.GetId() != "CVE-2099-0101" || !worst.GetExploited() || worst.GetPatchId() != "image/ghcr.io/example/photos:2.4.0" {
		t.Errorf("the worst vulnerability is %v", worst)
	}
	want := []string{"image/ghcr.io/example/photos:2.4.0", "node/openssl", "node/sudo", "node/glibc", "package/ghcr.io/example/photos:2.4.0/zlib", "node/tzdata"}
	got := patchIDs(security)
	for _, id := range want {
		if !slices.Contains(got, id) {
			t.Errorf("there is no patch %s in %q", id, got)
		}
	}
	if got[0] != want[0] {
		t.Errorf("the most important patch is %s", got[0])
	}
	for _, target := range security.GetTargets() {
		if target.GetProblem() != "" || target.GetScanTime() == nil {
			t.Errorf("target = %v", target)
		}
	}
}

// TestRisk checks that the risk of a place is that of its worst vulnerability, that a patch
// lowers it as far as it has said, and that the day has the last result.
func TestRisk(t *testing.T) {
	_, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	day := func(security *nodekeepv1.ListVulnerabilitiesResponse) {
		t.Helper()
		if days := security.GetDays(); len(days) != 1 || days[0].GetRisk() != security.GetVulnerabilities()[0].GetRisk() || days[0].GetVulnerabilities() != b.summary().GetTotals().GetVulnerabilities() {
			t.Errorf("days = %v", days)
		}
	}
	target := func(security *nodekeepv1.ListVulnerabilitiesResponse, id string) *nodekeepv1.ScanTarget {
		t.Helper()
		i := slices.IndexFunc(security.GetTargets(), func(target *nodekeepv1.ScanTarget) bool { return target.GetId() == id })
		if i < 0 {
			t.Fatalf("there is no %s", id)
		}
		return security.GetTargets()[i]
	}
	security := b.security()
	day(security)
	worst, patch := security.GetVulnerabilities()[0], security.GetPatches()[0]
	photos := target(security, worst.GetTarget())
	if photos.GetRisk() != worst.GetRisk() || patch.GetRisk() != worst.GetRisk() || photos.GetPatchedRisk() != patch.GetRemainingRisk() || patch.GetRemainingRisk() == 0 {
		t.Errorf("target = %v, patch = %v", photos, patch)
	}
	response, err := b.api.GetVulnerability(t.Context(), connect.NewRequest(&nodekeepv1.GetVulnerabilityRequest{Id: worst.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	if place := response.Msg.GetPlaces()[0]; place.GetScorePercent() != 98 || place.GetAttackPercent() != 100 || place.GetReachPercent() != 80 {
		t.Errorf("place = %v", place)
	}

	run := b.must(applyPatches(patch.GetId()))
	security = b.security()
	day(security)
	if photos = target(security, "ghcr.io/example/photos:2.4.1"); photos.GetRisk() != patch.GetRemainingRisk() {
		t.Errorf("the risk is %d, want %d", photos.GetRisk(), patch.GetRemainingRisk())
	}

	// Meanwhile a scan has forgotten the attacks on what does not run here any more.
	b.scan(&nodekeepv1.Scan{})
	b.undo(run)
	security = b.security()
	day(security)
	if again := security.GetVulnerabilities()[0]; again.GetId() != worst.GetId() || again.GetRisk() != worst.GetRisk() {
		t.Errorf("after the undo, the worst vulnerability is %v", again)
	}
}

// TestWhyTheRiskChanges checks that a day names what a scan has found on it, and the patches that
// were applied. On the first day, everything is new.
func TestWhyTheRiskChanges(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	if days := b.security().GetDays(); len(days) != 1 || days[0].GetFound() != "" {
		t.Errorf("days = %v", days)
	}
	older := []map[string]any{
		{"at": time.Now().AddDate(-2, 0, 0), "risk": 99}, {"at": time.Now().AddDate(0, 0, -200), "risk": 50, "vulnerabilities": 4},
	}
	if err := s.Store.SaveFact(t.Context(), "days", "all", older); err != nil {
		t.Fatal(err)
	}
	b.scan(&nodekeepv1.Scan{})
	days := b.security().GetDays()
	if len(days) != 2 || days[0].GetRisk() != 50 || days[1].GetFound() != "CVE-2099-0101" || len(days[1].GetPatched()) > 0 {
		t.Errorf("days = %v", days)
	}
	b.must(applyPatches("image/ghcr.io/example/photos:2.4.0"))
	b.must(applyPatches("node/openssl", "node/tzdata"))
	b.scan(&nodekeepv1.Scan{})
	days = b.security().GetDays()
	if today := days[len(days)-1]; len(days) != 2 || today.GetFound() == "CVE-2099-0101" || !slices.Equal(today.GetPatched(), []string{"Photos", "openssl"}) {
		t.Errorf("days = %v", days)
	}
}

// TestUnknownCause checks that a day does not blame a small new vulnerability for a risk that an
// older one has.
func TestUnknownCause(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	yesterday := time.Now().AddDate(0, 0, -1)
	const photos = "ghcr.io/example/photos:2.4.0"
	seen, err := store.OptionalFact[map[string]time.Time](t.Context(), s.Store, "seen", photos)
	if err != nil || len(seen) == 0 {
		t.Fatal(seen, err)
	}
	for key := range seen {
		seen[key] = yesterday
	}
	if err := errors.Join(
		s.Store.SaveFact(t.Context(), "seen", photos, seen),
		s.Store.SaveFact(t.Context(), "days", "all", []map[string]any{{"at": yesterday, "risk": 40}}),
	); err != nil {
		t.Fatal(err)
	}
	b.scan(&nodekeepv1.Scan{})
	if today := b.security().GetDays()[1]; today.GetRisk() != 78 || today.GetFound() != "" {
		t.Errorf("today = %v", today)
	}
}

func TestPatchTheNode(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	plan := b.plan(applyPatches("node/openssl"))
	if len(plan.GetDifferences()) != 2 || plan.GetTitle() != "Apply patch to openssl" {
		t.Errorf("plan = %v", plan)
	}
	run := b.must(applyPatches("node/openssl"))
	if s.Host.Package("openssl") != "3.5.1-1+deb13u1" || s.Host.Package("libssl3t64") != "3.5.1-1+deb13u1" || s.Host.Package("sudo") != "1.9.16p2-3" {
		t.Error("not exactly the packages of openssl are new")
	}
	if got, want := b.found("@node"), []string{"CVE-2099-0301", "CVE-2099-0401", "CVE-2099-0801"}; !slices.Equal(got, want) {
		t.Errorf("the node still has %q, want %q", got, want)
	}
	b.refused(applyPatches("node/openssl"))
	b.undo(run)
	if s.Host.Package("openssl") != "3.5.1-1" || !slices.Contains(b.found("@node"), "CVE-2099-0201") {
		t.Error("the undo did not bring the old packages back")
	}

	// What somebody has removed since stays away.
	run = b.must(applyPatches("node/openssl"))
	s.Host.SetPackage("openssl", "")
	if plan := b.plan(undo(run)); len(plan.GetDifferences()) != 1 || !slices.ContainsFunc(plan.GetWarnings(), func(text string) bool { return strings.Contains(text, "not brought back: openssl.") }) {
		t.Errorf("plan = %v", plan)
	}
	b.undo(run)
	if s.Host.Package("openssl") != "" || s.Host.Package("libssl3t64") != "3.5.1-1" {
		t.Error("the undo brought back a removed package, or nothing at all")
	}
	run = b.must(applyPatches("node/sudo"))
	s.Host.SetPackage("sudo", "")
	if _, err := b.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: undo(run)})); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Errorf("PlanChange() = %v", err)
	}
}

func TestPatchAnApp(t *testing.T) {
	_, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	run := b.must(applyPatches("image/ghcr.io/example/photos:2.4.0"))
	if compose := b.app("photos").GetCompose(); !strings.Contains(compose, "photos:2.4.1") {
		t.Errorf("compose.yaml = %s", compose)
	}
	if got, want := b.found("ghcr.io/example/photos:2.4.1"), []string{"CVE-2099-0104"}; !slices.Equal(got, want) {
		t.Errorf("the new version has %q, want %q", got, want)
	}
	version := b.app("photos").GetVersion()
	// Only the image changes now, and not the compose.yaml.
	b.must(applyPatches("package/ghcr.io/example/photos:2.4.1/zlib"))
	if b.app("photos").GetVersion() == version {
		t.Error("the patched image is not a version of the app")
	}
	name := ""
	for image := range b.images() {
		if strings.HasPrefix(image, "nodekeep-patched/") {
			name = image
		}
	}
	if containers := b.images()[name].GetContainers(); !slices.Contains(containers, "photos-web") {
		t.Errorf("%q runs in %q", name, containers)
	}
	b.undo(run)
	if compose := b.app("photos").GetCompose(); !strings.Contains(compose, "photos:2.4.0") {
		t.Errorf("compose.yaml = %s", compose)
	}
	if got := b.found("ghcr.io/example/photos:2.4.0"); !slices.Contains(got, "CVE-2099-0101") {
		t.Errorf("the report of the older version is gone, there is %q", got)
	}
}

func TestPatchAll(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	ids := patchIDs(b.security())
	plan := b.plan(applyPatches(ids...))
	t.Log(plan.GetTitle(), "\n", strings.Join(plan.GetSteps(), "\n"))
	run := b.must(applyPatches(ids...))
	if got := b.found("@node"); !slices.Equal(got, []string{"CVE-2099-0801"}) {
		t.Errorf("the node still has %q", got)
	}
	if restart := b.node().GetRestartFor(); !slices.Equal(restart, []string{"dbus"}) {
		t.Errorf("the node should restart for %q", restart)
	}
	b.undo(run)
	if s.Host.Package("sudo") != "1.9.16p2-3" || !strings.Contains(b.app("photos").GetCompose(), "photos:2.4.0") {
		t.Error("the undo did not take back all")
	}
}

// TestPatchAllFails checks that the version of an app is the one that runs, if the patch of
// another app fails afterwards.
func TestPatchAllFails(t *testing.T) {
	s, b := admin(t)
	recipes := s.Internet.Images["ghcr.io/example/recipes"]
	recipes.Tags = append(recipes.Tags, "1.9.3")
	s.Internet.Images["ghcr.io/example/recipes"] = recipes
	b.scan(&nodekeepv1.Scan{})
	s.Engine.Break("ghcr.io/example/recipes:1.9.3")
	run, _ := b.apply(applyPatches("image/ghcr.io/example/photos:2.4.0", "image/ghcr.io/example/recipes:1.9.2"))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Fatalf("run = %v", run)
	}
	if image, compose := s.Engine.Find("photos-web").Image, b.app("photos").GetCompose(); !strings.Contains(image, "photos:2.4.0") || !strings.Contains(compose, "photos:2.4.0") {
		t.Errorf("%s runs, and compose.yaml = %s", image, compose)
	}
}

func TestAcceptAVulnerability(t *testing.T) {
	_, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	accept := func(reason string, days int) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptVulnerability{AcceptVulnerability: &nodekeepv1.AcceptVulnerability{
			Id: "CVE-2099-0801", Targets: []string{"@node"}, Reason: reason, UntilTime: timestamppb.New(time.Now().AddDate(0, 0, days)),
		}}}
	}
	b.refused(accept(" ", 30))
	b.refused(accept("Nobody sorts files of others here.", 800))
	run := b.must(accept("Nobody sorts files of others here.", 30))
	if slices.Contains(b.found("@node"), "CVE-2099-0801") {
		t.Error("it is still in the list")
	}
	if accepted := b.security().GetAccepted(); len(accepted) != 1 || accepted[0].GetReason() == "" || accepted[0].GetActor() == "" {
		t.Errorf("accepted = %v", accepted)
	}
	b.undo(run)
	if !slices.Contains(b.found("@node"), "CVE-2099-0801") {
		t.Error("it is not in the list again")
	}

	// One place where the user has ended it does not keep the undo of the others back.
	b.must(addApp(&nodekeepv1.AddApp{Name: "links", Compose: "services: {web: {image: 'ghcr.io/example/photos:2.4.1'}}"}))
	b.scan(&nodekeepv1.Scan{})
	places := []string{"ghcr.io/example/photos:2.4.0", "ghcr.io/example/photos:2.4.1"}
	several := accept("Nobody uploads archives.", 30)
	several.GetAcceptVulnerability().Id, several.GetAcceptVulnerability().Targets = "CVE-2099-0104", places
	run = b.must(several)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EndAcceptance{EndAcceptance: &nodekeepv1.AcceptedVulnerability{Id: "CVE-2099-0104", Target: places[0]}}})
	b.undo(run)
	if accepted := b.security().GetAccepted(); len(accepted) != 0 {
		t.Errorf("accepted = %v", accepted)
	}
}

func acceptCVE(id, target, reason string, until time.Time) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptVulnerability{AcceptVulnerability: &nodekeepv1.AcceptVulnerability{
		Id: id, Targets: []string{target}, Reason: reason, UntilTime: timestamppb.New(until),
	}}}
}

// findings changes what the last scan has found in the node.
func (s *Stack) findings(t *testing.T, edit func([]scan.Finding) []scan.Finding) {
	t.Helper()
	report, err := store.OptionalFact[scan.Report](t.Context(), s.Store, "report", "@node")
	if err == nil {
		report.Findings = edit(report.Findings)
		err = s.Store.SaveFact(t.Context(), "report", "@node", report)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestUndoOfAnAcceptance checks that an undo brings an older acceptance back only if that one still
// holds. Otherwise it would hide a vulnerability that nobody has accepted as bad as it is.
func TestUndoOfAnAcceptance(t *testing.T) {
	const id, other = "CVE-2099-0801", "CVE-2099-0301"
	rate := func(severity scan.Severity) func([]scan.Finding) []scan.Finding {
		return func(findings []scan.Finding) []scan.Finding {
			for i := range findings {
				if findings[i].ID == id {
					findings[i].Severity = severity
				}
			}
			return findings
		}
	}
	gone := func(findings []scan.Finding) []scan.Finding {
		return slices.DeleteFunc(findings, func(f scan.Finding) bool { return f.ID == id })
	}
	same := func(findings []scan.Finding) []scan.Finding { return findings }
	tests := map[string]struct {
		until         time.Duration
		before, after func([]scan.Finding) []scan.Finding
		want          string
	}{
		"it still holds":        {time.Hour, same, same, "older"},
		"it was worse before":   {time.Hour, rate(scan.Critical), same, ""},
		"it is worse now":       {time.Hour, same, rate(scan.Critical), ""},
		"it is less bad now":    {time.Hour, rate(scan.Unknown), same, "older"},
		"the older one is over": {3 * time.Second, same, same, ""},
		"a patch has closed it": {time.Hour, same, gone, ""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			b.scan(&nodekeepv1.Scan{})
			end := time.Now().Add(test.until)
			b.must(acceptCVE(id, "@node", "older", end))
			s.findings(t, test.before)
			run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptVulnerabilities{AcceptVulnerabilities: &nodekeepv1.AcceptVulnerabilities{
				Vulnerabilities: []*nodekeepv1.VulnerabilityInPlaces{{Id: id, Targets: []string{"@node"}}, {Id: other, Targets: []string{"@node"}}},
				Reason:          "newer", UntilTime: timestamppb.New(time.Now().Add(time.Hour)),
			}}})
			s.findings(t, test.after)
			if test.until < time.Minute {
				time.Sleep(time.Until(end))
			}
			// The other one comes back in any case.
			b.undo(run)
			if !slices.Contains(b.found("@node"), other) {
				t.Error("the other one is still accepted")
			}
			stored, err := store.LoadAll[struct{ Reason string }](t.Context(), s.Store, "accepted")
			if err != nil || len(stored) > 1 || stored[id+" @node"].Reason != test.want {
				t.Errorf("accepted = %v, %v, want %q", stored, err, test.want)
			}
			if test.want == "" {
				return
			}
			if accepted := b.security().GetAccepted(); len(accepted) != 1 || accepted[0].GetReason() != test.want {
				t.Errorf("accepted = %v", accepted)
			}
		})
	}
}

func TestAcceptSeveralVulnerabilities(t *testing.T) {
	_, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	const photos = "ghcr.io/example/photos:2.4.0"
	const older, newer = "Nobody uploads archives.", "Only at home."
	in := func(id string, targets ...string) *nodekeepv1.VulnerabilityInPlaces {
		return &nodekeepv1.VulnerabilityInPlaces{Id: id, Targets: targets}
	}
	accept := func(list ...*nodekeepv1.VulnerabilityInPlaces) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptVulnerabilities{AcceptVulnerabilities: &nodekeepv1.AcceptVulnerabilities{
			Vulnerabilities: list, Reason: newer, UntilTime: timestamppb.New(time.Now().AddDate(0, 0, 30)),
		}}}
	}
	b.refused(accept())
	b.refused(accept(in("CVE-2099-0801")))
	// One that is not there keeps the others back.
	b.refused(accept(in("CVE-2099-0801", "@node", photos)))
	b.refused(accept(in("CVE-2099-0104", photos), in("CVE-2099-0801", photos)))
	b.must(acceptCVE("CVE-2099-0104", photos, older, time.Now().AddDate(0, 0, 30)))
	run := b.must(accept(in("CVE-2099-0801", "@node"), in("CVE-2099-0104", photos)))
	if run.GetTitle() != "Accept 2 CVEs" {
		t.Errorf("title = %q", run.GetTitle())
	}
	if accepted := b.security().GetAccepted(); len(accepted) != 2 || accepted[0].GetReason() != newer || accepted[1].GetReason() != newer {
		t.Errorf("accepted = %v", accepted)
	}
	b.undo(run)
	if accepted := b.security().GetAccepted(); len(accepted) != 1 || accepted[0].GetId() != "CVE-2099-0104" || accepted[0].GetReason() != older {
		t.Errorf("accepted = %v", accepted)
	}
}

func TestGetVulnerability(t *testing.T) {
	_, b := admin(t)
	b.scan(&nodekeepv1.Scan{})
	response, err := b.api.GetVulnerability(t.Context(), connect.NewRequest(&nodekeepv1.GetVulnerabilityRequest{Id: "CVE-2099-0101"}))
	if err != nil {
		t.Fatal(err)
	}
	if places := response.Msg.GetPlaces(); len(places) != 1 || places[0].GetPatch() == nil || !slices.Equal(places[0].GetTarget().GetWorkloads(), []string{"photos"}) || response.Msg.GetDescription() == "" {
		t.Errorf("vulnerability = %v", response.Msg)
	}
	response, err = b.api.GetVulnerability(t.Context(), connect.NewRequest(&nodekeepv1.GetVulnerabilityRequest{Id: "CVE-2099-0601"}))
	if err != nil {
		t.Fatal(err)
	}
	if places := response.Msg.GetPlaces(); len(places) != 1 || !slices.Equal(places[0].GetVolumes(), []string{"traefik_data"}) {
		t.Errorf("places = %v", places)
	}
	_, err = b.api.GetVulnerability(t.Context(), connect.NewRequest(&nodekeepv1.GetVulnerabilityRequest{Id: "CVE-1999-0001"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("GetVulnerability() = %v", err)
	}
}

// TestVulnerabilityInSeveralPlaces checks that a page about one tells of each place, and
// describes it once.
func TestVulnerabilityInSeveralPlaces(t *testing.T) {
	_, b := admin(t)
	b.must(addApp(&nodekeepv1.AddApp{Name: "gallery", Compose: "services:\n  web:\n    image: ghcr.io/example/photos:2.4.1\n"}))
	b.scan(&nodekeepv1.Scan{})
	response, err := b.api.GetVulnerability(t.Context(), connect.NewRequest(&nodekeepv1.GetVulnerabilityRequest{Id: "CVE-2099-0104"}))
	if err != nil {
		t.Fatal(err)
	}
	var workloads []string
	for _, place := range response.Msg.GetPlaces() {
		workloads = append(workloads, place.GetTarget().GetWorkloads()...)
	}
	slices.Sort(workloads)
	if !slices.Equal(workloads, []string{"gallery", "photos"}) || response.Msg.GetDescription() != "A prepared archive makes zlib write beyond its memory." || response.Msg.GetPublishTime() == nil || len(response.Msg.GetLinks()) == 0 {
		t.Errorf("vulnerability = %v", response.Msg)
	}
}

func updateAll(names ...string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_UpdateWorkloads{UpdateWorkloads: &nodekeepv1.UpdateWorkloads{Names: names}}}
}

// TestUpdateAll checks that several workloads get their newest versions in one run, without
// those that have a new first number.
func TestUpdateAll(t *testing.T) {
	s, b := admin(t)
	recipes := s.Internet.Images["ghcr.io/example/recipes"]
	recipes.Tags = append(recipes.Tags, "2.0.0")
	s.Internet.Images["ghcr.io/example/recipes"] = recipes
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	notes := false
	for _, patch := range b.security().GetPatches() {
		notes = notes || patch.GetNotesUrl() == "https://github.com/example/photos/releases/tag/v2.4.1"
	}
	if !notes {
		t.Error("no patch leads to the release notes of Photos")
	}
	if got := b.refused(updateAll("recipes")); got == "" {
		t.Error("a new first number comes along")
	}
	if got := b.refused(updateAll("photos", "wrong")); got == "" {
		t.Error("an app that does not exist is updated")
	}
	run := b.must(updateAll("traefik", "recipes", "photos"))
	if run.GetTitle() != "Update Photos, Traefik" {
		t.Errorf("title = %q", run.GetTitle())
	}
	images := func() string {
		return s.Engine.Find("photos-web").Image + " " + s.Engine.Find("traefik").Image + " " + s.Engine.Find("recipes-web").Image
	}
	if got := images(); !strings.Contains(got, "photos:2.4.1") || !strings.Contains(got, "traefik:v3.8.4") || !strings.Contains(got, "recipes:1.9.2") {
		t.Errorf("images = %s", got)
	}
	b.undo(run)
	if got := images(); !strings.Contains(got, "photos:2.4.0") || !strings.Contains(got, "traefik:v3.8.3") {
		t.Errorf("after the undo, images = %s", got)
	}
}

// TestUpdateAllBringsEverythingBack checks that one version which does not work takes back the
// others too.
func TestUpdateAllBringsEverythingBack(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	s.Engine.Break("traefik:v3.8.4")
	run, lines := b.apply(updateAll("photos", "traefik"))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || run.GetCanUndo() || strings.Contains(run.GetSummary(), "taken back completely") {
		t.Errorf("run = %v, log:\n%s", run, strings.Join(lines, "\n"))
	}
	for container, want := range map[string]string{"photos-web": "photos:2.4.0", "photos-db": "postgres:18.1", "traefik": "traefik:v3.8.3"} {
		if got := s.Engine.Find(container); !strings.Contains(got.Image, want) || !got.Running {
			t.Errorf("%s has %s, want %s", container, got.Image, want)
		}
	}
	if got := b.app("photos").GetCompose(); !strings.Contains(got, "photos:2.4.0") || !strings.Contains(got, "postgres:18.1") {
		t.Errorf("compose.yaml = %s", got)
	}
}

// TestUpdateAllLeavesSomeOut checks that an app which cannot be updated does not hold up the
// others, and that a stopped one does not start.
func TestUpdateAllLeavesSomeOut(t *testing.T) {
	s, b := admin(t)
	for name, tag := range map[string]string{"links": "1.1.0", "recipes": "1.9.3"} {
		image := s.Internet.Images["ghcr.io/example/"+name]
		image.Tags = append(image.Tags, tag)
		s.Internet.Images["ghcr.io/example/"+name] = image
	}
	b.must(addApp(&nodekeepv1.AddApp{Name: "links", Compose: "services:\n  web:\n    image: ghcr.io/example/links:${VERSION}\n    environment:\n      VERSION: ${VERSION}\n", Values: []*nodekeepv1.SecretValue{{Name: "VERSION", Value: "1.0.0"}}}))
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	b.must(stop("recipes", ""))
	if got := b.refused(updateAll("recipes")); !strings.Contains(got, "Nothing would change") {
		t.Errorf("a stopped app: %s", got)
	}
	if got := b.refused(updateAll("links")); !strings.Contains(got, "not clear") {
		t.Errorf("an app that uses its version somewhere else too: %s", got)
	}
	run, lines := b.apply(updateAll("links", "photos", "recipes"))
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || run.GetTitle() != "Update Photos" || !strings.Contains(run.GetSummary(), "could not update Links") {
		t.Errorf("run = %v", run)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "Links: ") {
		t.Errorf("the log does not say why: %q", lines)
	}
	if got := s.Engine.Find("photos-web").Image; !strings.Contains(got, "photos:2.4.1") {
		t.Errorf("photos-web has %s", got)
	}
	if got := s.Engine.Find("recipes-web"); got.Running || !strings.Contains(got.Image, "recipes:1.9.2") {
		t.Errorf("recipes-web = %v", got)
	}
}

const (
	photosSigner = "release@example.com"
	stranger     = "somebody@example.net"
)

// signers changes the signatures that the registry has for Photos, and adds versions.
func (s *Stack) signers(signers map[string][]string, tags ...string) {
	image := s.Internet.Images["ghcr.io/example/photos"]
	image.Signers, image.Tags = signers, append(image.Tags, tags...)
	s.Internet.Images["ghcr.io/example/photos"] = image
}

// newerPhotos looks for a newer version of the image of Photos.
func (b *browser) newerPhotos() *nodekeepv1.Patch {
	b.Helper()
	b.scan(&nodekeepv1.Scan{Targets: []string{b.photos()}, VersionsOnly: true})
	for _, target := range b.security().GetTargets() {
		if target.GetImage() == b.photos() && target.GetUpdate() != nil {
			return target.GetUpdate()
		}
	}
	b.Fatal("there is no newer version of Photos")
	return nil
}

// photos returns the image of Photos that runs.
func (b *browser) photos() string {
	b.Helper()
	for _, target := range b.security().GetTargets() {
		if strings.HasPrefix(target.GetImage(), "ghcr.io/example/photos:") {
			return target.GetImage()
		}
	}
	b.Fatal("Photos does not run")
	return ""
}

func setVersion(app, service, version string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetAppVersion{SetAppVersion: &nodekeepv1.SetAppVersion{App: app, Service: service, Version: version}}}
}

// TestVersionOfSomebodyElse checks that nothing installs a newer image by itself that those who
// have signed the older one have not signed, and that a click on it still does.
func TestVersionOfSomebodyElse(t *testing.T) {
	s, b := admin(t)
	s.signers(map[string][]string{"2.4.0": {photosSigner}})
	if patch := b.newerPhotos(); !strings.Contains(patch.GetDoubt(), "nobody this one") {
		t.Errorf("patch = %v", patch)
	}
	// The signature of the image that runs is gone too, but Nodekeep has seen it.
	s.signers(map[string][]string{"2.4.1": {stranger}})
	patch := b.newerPhotos()
	if !strings.Contains(patch.GetDoubt(), photosSigner) || !strings.Contains(patch.GetDoubt(), stranger) || patch.GetHarmless() {
		t.Errorf("patch = %v", patch)
	}
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	// The database of the app has a newer version that nobody doubts.
	for _, c := range []*nodekeepv1.Change{setVersion("photos", "", ""), updateAll("photos")} {
		if plan := fmt.Sprint(b.plan(c)); strings.Contains(plan, "photos:2.4.1") || !strings.Contains(plan, "postgres") {
			t.Errorf("plan = %s", plan)
		}
	}
	for name, c := range map[string]*nodekeepv1.Change{
		"the newest version": setVersion("photos", "web", ""),
		"a certain version":  setVersion("photos", "web", "2.4.1"),
	} {
		if got := b.refused(c); !strings.Contains(got, stranger) {
			t.Errorf("%s: %s", name, got)
		}
	}
	// The page can still show it without the doubt.
	b.refused(applyPatches("image/ghcr.io/example/photos:2.4.0"))
	if plan := b.plan(applyPatches(patch.GetId())); !strings.Contains(strings.Join(plan.GetWarnings(), " "), stranger) {
		t.Errorf("warnings = %q", plan.GetWarnings())
	}
	run := b.must(applyPatches(patch.GetId()))
	if got := s.Engine.Find("photos-web").Image; !strings.Contains(got, "photos:2.4.1") {
		t.Errorf("after %v, photos-web has %s", run, got)
	}
}

// TestSignersStay checks that Nodekeep still knows who has signed an app after an update and
// after a patch in its image, and that a second signature does not make somebody else count.
func TestSignersStay(t *testing.T) {
	s, b := admin(t)
	s.signers(map[string][]string{"2.4.0": {photosSigner}, "2.4.1": {photosSigner, stranger}})
	b.scan(&nodekeepv1.Scan{})
	b.must(setVersion("photos", "web", ""))
	s.signers(map[string][]string{"2.4.2": {stranger}}, "2.4.2")
	for _, when := range []string{"after an update", "after a patch in the image"} {
		if patch := b.newerPhotos(); patch.GetTo() != "2.4.2" || !strings.Contains(patch.GetDoubt(), stranger) {
			t.Errorf("%s, the patch = %v", when, patch)
		}
		if when == "after an update" {
			b.must(applyPatches("package/ghcr.io/example/photos:2.4.1/zlib"))
			if got := s.Engine.Find("photos-web").Image; !strings.HasPrefix(got, "nodekeep-patched/") {
				t.Fatalf("photos-web has %s", got)
			}
		}
	}
	s.signers(map[string][]string{"2.4.2": {stranger, photosSigner}})
	if patch := b.newerPhotos(); patch.GetDoubt() != "" {
		t.Errorf("the right signature came later, and the patch = %v", patch)
	}
	// Once it is there, nobody can take it away.
	s.signers(nil)
	if patch := b.newerPhotos(); patch.GetDoubt() != "" {
		t.Errorf("the signature is gone, and the patch = %v", patch)
	}
}

// TestSignaturesWithoutAnAnswer checks that updates work without the signatures, and that the
// job which looks every hour does not ask for them each time.
func TestSignaturesWithoutAnAnswer(t *testing.T) {
	s, b := admin(t)
	s.Internet.Reluctant = true
	run, lines := b.apply(&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{}}})
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(strings.Join(lines, "\n"), "cannot find out who has signed ghcr.io/example/photos:2.4.0") {
		t.Errorf("run = %v, log:\n%s", run, strings.Join(lines, "\n"))
	}
	if patch := b.newerPhotos(); patch.GetDoubt() != "" {
		t.Errorf("patch = %v", patch)
	}

	s.Internet.Reluctant = false
	b.scan(&nodekeepv1.Scan{})
	if s.Internet.Asked() == 0 {
		t.Error("nobody has asked who has signed the images")
	}
	look := func() {
		t.Helper()
		s.overdue(t, 0, "scan", "hardening", "backup")
		s.overdue(t, 2*time.Hour, "versions")
		s.tick(b, "versions")
	}
	look()
	if asked := s.Internet.Asked(); asked != 0 {
		t.Errorf("an hour later, it asks %d times again", asked)
	}

	s.Internet.Reluctant = true
	s.signers(nil, "2.4.2")
	look()
	if patch := b.newerPhotos(); patch.GetTo() != "2.4.2" || !strings.Contains(patch.GetDoubt(), "cannot find out now") {
		t.Errorf("patch = %v", patch)
	}
}

// TestScanWithoutGitHub checks that a newer image is scanned also if nobody knows what is new
// in it.
func TestScanWithoutGitHub(t *testing.T) {
	s, b := admin(t)
	patch := func() *nodekeepv1.Patch {
		for _, patch := range b.security().GetPatches() {
			if patch.GetId() == "image/ghcr.io/example/photos:2.4.0" {
				return patch
			}
		}
		t.Fatal("there is no newer version of Photos")
		return nil
	}
	closes := func(patch *nodekeepv1.Patch) int32 {
		return patch.GetCritical() + patch.GetHigh() + patch.GetMedium() + patch.GetLow()
	}
	s.Internet.Limited = true
	b.scan(&nodekeepv1.Scan{})
	before := patch()
	if closes(before) == 0 || before.GetNotesUrl() != "" {
		t.Errorf("without GitHub, the patch = %v", before)
	}
	s.Internet.Limited = false
	b.scan(&nodekeepv1.Scan{})
	if after := patch(); closes(after) != closes(before) || after.GetNotesUrl() == "" {
		t.Errorf("with GitHub, the patch = %v", after)
	}
}
