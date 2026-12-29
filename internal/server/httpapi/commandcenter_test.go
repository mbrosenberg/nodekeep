package httpapi

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	scanPath        = "/api/v1/admin/posture/scan"
	photosImagePath = "/api/v1/admin/stacks/photos/image-update"
	firewallPath    = "/api/v1/admin/firewall"
	upgradePath     = "/api/v1/admin/self-upgrade"
)

// nullList matches a list that a response shows as null, where the contract
// promises a list.
var nullList = regexp.MustCompile(`"(containers|stacks|services|images|facts|updates|container_names|rules|ssh_ports|changes|renders|secret_keys|sources|vulnerabilities|waivers|secrets)":null`)

// TestCommandCenterReads checks that the endpoints of the six areas answer with
// the fields that the contract names.
func TestCommandCenterReads(t *testing.T) {
	f := newFixture(t, true)
	cookie := f.signIn(rbac.Admin)
	for path, fields := range map[string][]string{
		"/api/v1/admin/containers":    {`"scope":"platform"`, `"role":"secret-store"`, `"role":"control-plane"`, `"scope":"app"`},
		"/api/v1/admin/stacks":        {`"scope":"platform"`, `"role":"ingress"`, `"role":"dns"`, `"role":"identity"`},
		"/api/v1/admin/posture":       {`"container_names":["photos-web","photos-worker"]`, `"stack_name":"photos"`, `"scope":"host"`, `"waived":true`, `"waiver":{"reason":`, `"expired":true`, `"last_scanned_at":`, `"waived_count":2`, `"waivers":[`, `"match_count":1`, `"waivers_message":""`},
		"/api/v1/admin/hardening":     {`"docker_available":true`, `"check":"non_root"`, `"check":"no_public_ports","passed":false,"expected":true`, `"finding_count":3`, `"container_name":"traefik"`},
		"/api/v1/admin/image-updates": {`"enabled":true`, `"current_tag":"2.4.1","available_tag":"2.5.0","update_available":true,"status":"available"`, `"available_tag":null`, `"status":"failed"`, `"checked_at":`, `"managed":true`},
		firewallPath:                  {`"status":"ready"`, `"enabled":true`, `"default_incoming":"deny"`, `"protected":true`, `"sync_state":"drifted"`, `"desired":{"default_incoming":"deny"`, `"kind":"add_rule"`, `"kind":"remove_rule"`, `"ssh_ports":[22]`, `"commit_sha":"`, `"policy":null`},
		upgradePath:                   {`"status":"ready"`, `"current_version":"v0.4.0"`, `"latest_version":"v0.4.1"`, `"update_available":true`, `"release_url":"https://`, `"release_notes":"`, `"published_at":"`, `"checked_at":"`, `"last_upgrade":{"status":"succeeded","target_version":"v0.4.0"`},
		"/api/v1/admin/secrets":       {`"renders":[`, `"render_mode":"tmpfs","saved_version":5,"running_version":4,"drifted":true`, `"render_mode":"env_file"`, `"render_mode":"none"`, `"secret_keys":["DATABASE_URL","DB_PASSWORD"]`, `"rendered_at":`},
	} {
		rec := f.do(http.MethodGet, path, "", cookie)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s = %d %s", path, rec.Code, rec.Body)
			continue
		}
		for _, field := range fields {
			if !strings.Contains(rec.Body.String(), field) {
				t.Errorf("GET %s lacks %s:\n%s", path, field, rec.Body)
			}
		}
		// Whatever the page is about, it never comes with the value of a secret or
		// of a variable of a container.
		for _, forbidden := range []string{`"value`, `"values`, `"env"`, `"environment"`} {
			if strings.Contains(rec.Body.String(), forbidden) {
				t.Errorf("GET %s mentions %s", path, forbidden)
			}
		}
		if found := nullList.FindString(rec.Body.String()); found != "" {
			t.Errorf("GET %s has %s", path, found)
		}
	}
}

func TestScanOfSomeContainers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, true)
		cookie := f.signIn(rbac.Admin)
		before := f.actions(100)
		long := strings.Repeat("a", 600)
		for body, want := range map[string]int{
			`{"image":"--config=/etc/passwd"}`:                      400,
			`{"image":"demo/../photos:2.4.1"}`:                      400,
			`{"image":"demo/photos:2.4.1; reboot"}`:                 400,
			`{"image":"$(reboot)"}`:                                 400,
			`{"image":"` + long + `"}`:                              400,
			`{"container":"photos-web && reboot"}`:                  400,
			`{"container":"../photos-web"}`:                         400,
			`{"container":"-photos-web"}`:                           400,
			`{"stack":"Photos"}`:                                    400,
			`{"stack":"photos/../notes"}`:                           400,
			`{"stack":["photos"]}`:                                  400,
			`{"stack":"photos","all":true}`:                         400,
			`{"stack":"photos"} {"stack":"notes"}`:                  400,
			`[`:                                                     400,
			`{"image":"demo/wiki:1.0.0"}`:                           404,
			`{"container":"wiki-web"}`:                              404,
			`{"stack":"wiki"}`:                                      404,
			`{"image":"demo/photos:2.4.1","stack":"notes"}`:         404,
			`{"container":"photos-web","image":"demo/notes:3.1.0"}`: 404,
			`{"container":"ffffffffffff"}`:                          404,
			`{"image":"demo/photos"}`:                               404,
			`{"stack":"photos","container":"notes-web","image":""}`: 404,
		} {
			if rec := f.do(http.MethodPost, scanPath, body, cookie); rec.Code != want {
				t.Errorf("scan with %s = %d, want %d: %s", body, rec.Code, want, rec.Body)
			}
		}
		// None of these is worth a run or an audit event.
		if after := f.actions(100); !slices.Equal(before, after) {
			t.Errorf("audit events = %q, want %q", after, before)
		}

		var posture telemetry.Posture
		f.decode(f.do(http.MethodGet, posturePath, "", cookie), &posture)
		earlier := posture.LastScan.FinishedAt
		for body, title := range map[string]string{
			`{"stack":"photos"}`:                                   "Scan the images of photos",
			`{"container":"notes-web"}`:                            "Scan the image of notes-web",
			`{"image":"demo/traefik:3.8.1","container":"traefik"}`: "Scan the image demo/traefik:3.8.1",
			`{}`: "Scan images for vulnerabilities",
		} {
			run := f.accepted(f.do(http.MethodPost, scanPath, body, cookie))
			if run.Title != title || run.Kind != runs.KindSecurityScan || run.Target != runs.TargetImages {
				t.Errorf("scan with %s started %+v, want the title %q", body, run, title)
			}
			// One scan at a time, whatever it covers.
			if rec := f.do(http.MethodPost, scanPath, `{"stack":"budget"}`, cookie); rec.Code != http.StatusConflict {
				t.Errorf("second scan = %d, want 409", rec.Code)
			}
			time.Sleep(time.Minute)
			f.decode(f.do(http.MethodGet, "/api/v1/admin/runs/"+run.ID, "", cookie), &run)
			if run.Status != runs.StatusSucceeded {
				t.Errorf("scan with %s ended with %+v", body, run)
			}
			f.decode(f.do(http.MethodGet, posturePath, "", cookie), &posture)
			if scan := posture.LastScan; !scan.FinishedAt.After(earlier) || len(scan.Images) != 11 || len(scan.Vulnerabilities) != 9 || scan.WaivedCount != 2 {
				t.Errorf("posture after the scan with %s = %+v", body, scan)
			}
			earlier = posture.LastScan.FinishedAt
		}
		if rec := f.do(http.MethodGet, posturePath, "", cookie); nullList.MatchString(rec.Body.String()) {
			t.Errorf("posture after the scans has %s", nullList.FindString(rec.Body.String()))
		}
		// The server keeps every target, not only those of the last run.
		stored, err := f.api.Store.LastScan(t.Context())
		if err != nil || stored == nil || len(stored.Images) != 11 || len(stored.Vulnerabilities) != 9 {
			t.Errorf("stored scan = %+v, %v", stored, err)
		}
	})
}

func TestImageUpdateIsReviewedAndApplied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, true)
		cookie := f.signIn(rbac.Admin)
		before := f.actions(100)
		for path, want := range map[string]int{
			photosImagePath:                                                  400,
			photosImagePath + "?service=web":                                 400,
			photosImagePath + "?tag=2.5.0":                                   400,
			photosImagePath + "?service=web&tag=-2.5.0":                      400,
			photosImagePath + "?service=web&tag=2.5.0%3Breboot":              400,
			photosImagePath + "?service=web&tag=2.5.0@sha256:abc":            400,
			photosImagePath + "?service=..%2Fweb&tag=2.5.0":                  400,
			photosImagePath + "?service=web&tag=" + strings.Repeat("1", 129): 400,
			"/api/v1/admin/stacks/Photos/image-update?service=web&tag=2.5.0": 400,
			"/api/v1/admin/stacks/wiki/image-update?service=web&tag=2.5.0":   404,
			photosImagePath + "?service=db&tag=2.5.0":                        404,
			photosImagePath + "?service=web&tag=2.4.1":                       409,
		} {
			if rec := f.do(http.MethodGet, path, "", cookie); rec.Code != want {
				t.Errorf("GET %s = %d, want %d: %s", path, rec.Code, want, rec.Body)
			}
		}
		var review telemetry.ImageChange
		f.decode(f.do(http.MethodGet, photosImagePath+"?service=web&tag=2.5.0", "", cookie), &review)
		if review.Stack != "photos" || review.Service != "web" || review.Path != "stacks/photos/compose.yaml" || review.Line != 3 ||
			review.CurrentImage != "demo/photos:2.4.1" || review.ProposedImage != "demo/photos:2.5.0" || !commitSHA.MatchString(review.CommitSHA) || !review.HasRemote {
			t.Errorf("review = %+v", review)
		}

		body := `{"service":"web","tag":"2.5.0","commit_sha":"` + review.CommitSHA + `"}`
		if rec := f.do(http.MethodPost, photosImagePath, body, cookie); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "step_up_required") {
			t.Errorf("update without a step-up = %d %s", rec.Code, rec.Body)
		}
		cookie = f.steppedUp(0)
		stale := strings.Repeat("a", 40)
		for body, want := range map[string]int{
			``:                                400,
			`{}`:                              400,
			`{"service":"web","tag":"2.5.0"}`: 400,
			`{"service":"web","tag":"2.5.0","commit_sha":"c4e8a17"}`:                                 400,
			`{"service":"web","tag":"2.5.0 --force","commit_sha":"` + review.CommitSHA + `"}`:        400,
			`{"service":"web;reboot","tag":"2.5.0","commit_sha":"` + review.CommitSHA + `"}`:         400,
			`{"service":"web","tag":"2.5.0","commit_sha":"` + review.CommitSHA + `","image":"evil"}`: 400,
			`{"service":"db","tag":"2.5.0","commit_sha":"` + review.CommitSHA + `"}`:                 404,
			`{"service":"web","tag":"2.4.1","commit_sha":"` + review.CommitSHA + `"}`:                409,
			`{"service":"web","tag":"2.5.0","commit_sha":"` + stale + `"}`:                           409,
		} {
			if rec := f.do(http.MethodPost, photosImagePath, body, cookie); rec.Code != want {
				t.Errorf("update with %s = %d, want %d: %s", body, rec.Code, want, rec.Body)
			}
		}
		// Nothing so far has started a run.
		if after := f.actions(100); !slices.Equal(before, after) {
			t.Errorf("audit events = %q, want %q", after, before)
		}

		run := f.accepted(f.do(http.MethodPost, photosImagePath, body, cookie))
		if run.Kind != runs.KindImageUpdate || run.Title != "Update web of photos to 2.5.0" || run.Target != "photos" || run.CommitSHA != review.CommitSHA {
			t.Errorf("run = %+v", run)
		}
		time.Sleep(time.Minute)
		f.decode(f.do(http.MethodGet, "/api/v1/admin/runs/"+run.ID, "", cookie), &run)
		// The history names the commit that the update has made.
		if run.Status != runs.StatusSucceeded || run.CommitSHA == review.CommitSHA || !commitSHA.MatchString(run.CommitSHA) {
			t.Errorf("finished run = %+v", run)
		}
		if got, want := f.actions(2), []string{"image.update photos success", "run.finish photos success"}; !slices.Equal(got, want) {
			t.Errorf("audit events = %q, want %q", got, want)
		}
		var list telemetry.ContainerList
		f.decode(f.do(http.MethodGet, "/api/v1/admin/containers", "", cookie), &list)
		if index := slices.IndexFunc(list.Containers, func(c telemetry.Container) bool { return c.Name == "photos-web" }); index < 0 || list.Containers[index].Image != "demo/photos:2.5.0" {
			t.Errorf("containers after the update = %+v", list.Containers)
		}
		// What was reviewed before is no longer what is there.
		if rec := f.do(http.MethodPost, photosImagePath, strings.Replace(body, `"web"`, `"worker"`, 1), f.steppedUp(0)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Review the change again") {
			t.Errorf("update with an old review = %d %s, want 409", rec.Code, rec.Body)
		}
	})
}

func TestFirewallIsApplied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, true)
		var status telemetry.Firewall
		f.decode(f.do(http.MethodGet, firewallPath, "", f.signIn(rbac.Admin)), &status)
		if status.SyncState != telemetry.FirewallDrifted || len(status.Changes) != 2 {
			t.Fatalf("firewall = %+v", status)
		}
		if rec := f.do(http.MethodPost, firewallPath+"/apply", "", f.signIn(rbac.Admin)); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "step_up_required") {
			t.Errorf("apply without a step-up = %d %s", rec.Code, rec.Body)
		}
		cookie := f.steppedUp(0)
		before := f.actions(100)
		for _, body := range []string{`{"commit_sha":"c4e8a17"}`, `{"commit_sha":"main"}`, `{"force":true}`, `{"commit_sha":["` + status.CommitSHA + `"]}`, `[`} {
			if rec := f.do(http.MethodPost, firewallPath+"/apply", body, cookie); rec.Code != http.StatusBadRequest {
				t.Errorf("apply with %s = %d, want 400", body, rec.Code)
			}
		}
		if after := f.actions(100); !slices.Equal(before, after) {
			t.Errorf("audit events = %q, want %q", after, before)
		}

		// An apply that the host refuses is an attempt, and is recorded.
		stale := `{"commit_sha":"` + strings.Repeat("a", 40) + `"}`
		if rec := f.do(http.MethodPost, firewallPath+"/apply", stale, cookie); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Review the changes again") {
			t.Errorf("apply of another commit = %d %s, want 409", rec.Code, rec.Body)
		}
		if got, want := f.actions(2), []string{"firewall.apply host success", "run.finish host failure"}; !slices.Equal(got, want) {
			t.Errorf("audit events = %q, want %q", got, want)
		}

		run := f.accepted(f.do(http.MethodPost, firewallPath+"/apply", `{"commit_sha":"`+status.CommitSHA+`"}`, cookie))
		if run.Kind != runs.KindFirewallApply || run.Title != "Apply firewall rules" || run.Target != runs.TargetHost || run.CommitSHA != status.CommitSHA {
			t.Errorf("run = %+v", run)
		}
		time.Sleep(time.Minute)
		f.decode(f.do(http.MethodGet, "/api/v1/admin/runs/"+run.ID, "", cookie), &run)
		if run.Status != runs.StatusSucceeded || run.Summary != "Applied firewall.yaml: added 1 rule, removed 1 rule" {
			t.Errorf("finished run = %+v", run)
		}
		f.decode(f.do(http.MethodGet, firewallPath, "", cookie), &status)
		if status.SyncState != telemetry.FirewallSynced || len(status.Changes) != 0 || !status.Rules[0].Protected {
			t.Errorf("firewall after the apply = %+v", status)
		}
	})
}

func TestSelfUpgradeIsApplied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, true)
		if rec := f.do(http.MethodPost, upgradePath+"/apply", `{"version":"v0.4.1"}`, f.signIn(rbac.Admin)); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "step_up_required") {
			t.Errorf("upgrade without a step-up = %d %s", rec.Code, rec.Body)
		}
		cookie := f.steppedUp(0)
		before := f.actions(100)
		// The version is one argument of a program that runs as root.
		for _, version := range []string{
			"", "0.4.1", "v0.4", "v0.4.1.2", "V0.4.1", "latest", "v0.4.1-rc1", "v0.4.1+build", " v0.4.1", "v0.4.1 ", "v0.4.1\n", "v0.4.1; reboot", "v0.4.1 --version v9.9.9",
			"$(reboot)", "`reboot`", "v0.4.1|sh", "../v0.4.1", "--version=v0.4.1", "v0.4.x", "v٠.4.1", "v0.4." + strings.Repeat("1", 40),
		} {
			body, err := json.Marshal(map[string]string{"version": version})
			if err != nil {
				t.Fatal(err)
			}
			if rec := f.do(http.MethodPost, upgradePath+"/apply", string(body), cookie); rec.Code != http.StatusBadRequest {
				t.Errorf("upgrade to %q = %d, want 400: %s", version, rec.Code, rec.Body)
			}
		}
		for _, body := range []string{``, `{}`, `{"version":["v0.4.1"]}`, `{"version":"v0.4.1","script":"/tmp/upgrade.sh"}`, `{"version":"v0.4.1"}{"version":"v0.4.2"}`} {
			if rec := f.do(http.MethodPost, upgradePath+"/apply", body, cookie); rec.Code != http.StatusBadRequest {
				t.Errorf("upgrade with %s = %d, want 400", body, rec.Code)
			}
		}
		if after := f.actions(100); !slices.Equal(before, after) {
			t.Errorf("audit events = %q, want %q", after, before)
		}

		// A version that the host refuses is an attempt, and is recorded.
		if rec := f.do(http.MethodPost, upgradePath+"/apply", `{"version":"v0.4.0"}`, cookie); rec.Code != http.StatusConflict {
			t.Errorf("upgrade to the running version = %d %s, want 409", rec.Code, rec.Body)
		}
		if got, want := f.actions(2), []string{"self.upgrade host success", "run.finish host failure"}; !slices.Equal(got, want) {
			t.Errorf("audit events = %q, want %q", got, want)
		}

		run := f.accepted(f.do(http.MethodPost, upgradePath+"/apply", `{"version":"v0.4.1"}`, cookie))
		if run.Kind != runs.KindSelfUpgrade || run.Title != "Upgrade Nodekeep to v0.4.1" || run.Target != runs.TargetHost {
			t.Errorf("run = %+v", run)
		}
		if rec := f.do(http.MethodPost, upgradePath+"/apply", `{"version":"v0.4.1"}`, cookie); rec.Code != http.StatusConflict {
			t.Errorf("second upgrade = %d, want 409", rec.Code)
		}
		time.Sleep(time.Minute)
		f.decode(f.do(http.MethodGet, "/api/v1/admin/runs/"+run.ID, "", cookie), &run)
		if run.Status != runs.StatusSucceeded || run.Summary != "Nodekeep v0.4.1 is running." {
			t.Errorf("finished run = %+v", run)
		}
		var status telemetry.SelfUpgrade
		f.decode(f.do(http.MethodGet, upgradePath, "", cookie), &status)
		if last := status.LastUpgrade; status.CurrentVersion != "v0.4.1" || status.UpdateAvailable || last == nil || last.Status != runs.StatusSucceeded ||
			last.TargetVersion != "v0.4.1" || last.PreviousVersion != "v0.4.0" || !strings.HasPrefix(last.Actor, "alex@example.com") {
			t.Errorf("status after the upgrade = %+v", status)
		}
		if got, want := f.actions(2), []string{"self.upgrade host success", "run.finish host success"}; !slices.Equal(got, want) {
			t.Errorf("audit events = %q, want %q", got, want)
		}
	})
}
