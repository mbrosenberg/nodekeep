package stack

import (
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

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

// scan looks for vulnerabilities, and returns the log.
func (b *browser) scan(request *nodekeepv1.Scan) (*nodekeepv1.Run, []string) {
	b.Helper()
	run, lines := b.apply(&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: request}})
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		b.Fatalf("run = %v, log:\n%s", run, strings.Join(lines, "\n"))
	}
	return run, lines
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
	fixable := 0
	for _, item := range all.GetVulnerabilities() {
		if item.GetPatchId() != "" {
			fixable++
		}
	}
	if len(all.GetVulnerabilities()) == 0 || int(got.GetVulnerabilities()) != len(all.GetVulnerabilities()) || int(got.GetFixable()) != fixable ||
		int(got.GetNodePatches()+got.GetContainerPatches()) != len(all.GetPatches()) || len(got.GetTargets()) != len(all.GetTargets()) || got.GetScanTime() == nil {
		t.Errorf("summary = %v", got)
	}
}

func TestScan(t *testing.T) {
	_, b := admin(t)
	if security := b.security(); security.GetScanTime() != nil || len(security.GetVulnerabilities()) > 0 {
		t.Errorf("before the first scan: %v", security)
	}
	run, lines := b.scan(&nodekeepv1.Scan{})
	t.Log(run.GetSummary(), "\n", strings.Join(lines, "\n"))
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
	_, err = b.api.GetVulnerability(t.Context(), connect.NewRequest(&nodekeepv1.GetVulnerabilityRequest{Id: "CVE-1999-0001"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("GetVulnerability() = %v", err)
	}
}
