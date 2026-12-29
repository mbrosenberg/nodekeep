package demo

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const alex = "alex@example.com"

func TestScopesAndRoles(t *testing.T) {
	source := NewSource()
	list, err := source.Containers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	platform := map[string]string{"coredns": "dns", "nodekeep-server": "control-plane", "openbao": "secret-store", "pocket-id": "identity", "traefik": "ingress"}
	for _, container := range list.Containers {
		wantScope, wantRole, wantGroup := telemetry.ScopeApp, "app", telemetry.GroupApplication
		if role, ok := platform[container.Name]; ok {
			wantScope, wantRole, wantGroup = telemetry.ScopePlatform, role, telemetry.GroupPlatform
			delete(platform, container.Name)
		}
		if container.Scope != wantScope || container.Role != wantRole || container.Group != wantGroup {
			t.Errorf("%s has the scope %s, the role %s, and the group %s; want %s, %s, and %s", container.Name, container.Scope, container.Role, container.Group, wantScope, wantRole, wantGroup)
		}
	}
	if len(platform) != 0 {
		t.Errorf("no containers for %v", platform)
	}
	stacks, err := source.Stacks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var scopes []string
	for _, stack := range stacks.Stacks {
		scopes = append(scopes, stack.Name+" "+stack.Scope+" "+stack.Role)
	}
	want := []string{
		"budget app app", "coredns platform dns", "docs app app", "nodekeep platform control-plane", "notes app app",
		"openbao platform secret-store", "photos app app", "pocket-id platform identity", "recipes app app", "traefik platform ingress",
	}
	if !slices.Equal(scopes, want) {
		t.Errorf("stacks = %q, want %q", scopes, want)
	}
}

func TestWaiversAndTargets(t *testing.T) {
	source := NewSource()
	posture, err := source.Posture(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	scan := posture.LastScan
	scopes := map[string]int{}
	var waived, expired, unfixable []string
	for _, finding := range scan.Vulnerabilities {
		scopes[finding.Scope]++
		if (finding.Scope == telemetry.FindingHost) != (finding.Target == telemetry.HostTarget) || (finding.Scope == telemetry.FindingHost) != (len(finding.ContainerNames) == 0) || finding.ContainerNames == nil {
			t.Errorf("finding = %+v", finding)
		}
		switch {
		case finding.Waived:
			waived = append(waived, finding.ID)
		case finding.Waiver != nil && finding.Waiver.Expired:
			expired = append(expired, finding.ID)
		}
		if finding.FixedVersion == "" {
			unfixable = append(unfixable, finding.ID)
		}
	}
	if scopes[telemetry.FindingHost] != 2 || scopes[telemetry.FindingPlatform] != 2 || scopes[telemetry.FindingApp] != 5 {
		t.Errorf("findings by scope = %v", scopes)
	}
	if !slices.Equal(waived, []string{"CVE-2099-0005", "CVE-2099-0007"}) || !slices.Equal(expired, []string{"CVE-2099-0004"}) || !slices.Equal(unfixable, waived) || scan.WaivedCount != 2 {
		t.Errorf("waived = %q, with an expired waiver = %q, without a fix = %q, counted %d", waived, expired, unfixable, scan.WaivedCount)
	}
	if len(posture.Waivers) != 3 || posture.Waivers[0].Expired || !posture.Waivers[1].Expired || posture.Waivers[2].ExpiresAt != nil || posture.WaiversMessage != "" {
		t.Errorf("waivers = %+v", posture.Waivers)
	}
	for _, waiver := range posture.Waivers {
		if waiver.MatchCount != 1 || waiver.Reason == "" {
			t.Errorf("waiver = %+v, want one finding", waiver)
		}
	}

	if len(scan.Images) != 11 || scan.TargetCount != 11 || scan.Images[10].Image != telemetry.HostTarget || scan.Images[10].Scope != telemetry.FindingHost {
		t.Fatalf("targets = %+v", scan.Images)
	}
	var total telemetry.SeverityCounts
	for _, image := range scan.Images {
		if image.LastScannedAt == nil || image.Failed || image.ContainerNames == nil {
			t.Errorf("target = %+v", image)
		}
		total.High, total.Medium, total.Low = total.High+image.Counts.High, total.Medium+image.Counts.Medium, total.Low+image.Counts.Low
	}
	if total != scan.Counts {
		t.Errorf("counts of the targets = %+v, of the scan = %+v", total, scan.Counts)
	}
	if photos := scan.Images[6]; photos.Image != "demo/photos:2.4.1" || !slices.Equal(photos.ContainerNames, []string{"photos-web", "photos-worker"}) || photos.StackName != "photos" || photos.Scope != telemetry.FindingApp {
		t.Errorf("target of photos = %+v", photos)
	}
}

func TestScanOfSomeContainers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		before, _ := source.Posture(t.Context())
		for name, filter := range map[string]telemetry.ScanFilter{
			"unknown container": {Container: "wiki-web"},
			"unknown stack":     {Stack: "wiki"},
			"image elsewhere":   {Image: "demo/photos:2.4.1", Stack: "notes"},
		} {
			if _, err := source.StartScan(t.Context(), filter, alex); !errors.Is(err, telemetry.ErrNoTarget) {
				t.Errorf("scan of an %s = %v, want ErrNoTarget", name, err)
			}
		}

		run, err := source.StartScan(t.Context(), telemetry.ScanFilter{Stack: "photos"}, alex)
		if run = finished(t, source, run, err); run.Summary != "Found 1 vulnerability in 1 image, 0 critical and 1 high" {
			t.Errorf("summary = %q", run.Summary)
		}
		after, _ := source.Posture(t.Context())
		if after.LastScan.AgentRunID != run.ID || after.LastScan.Counts != before.LastScan.Counts || len(after.LastScan.Vulnerabilities) != 9 || len(after.LastScan.Images) != 11 {
			t.Fatalf("scan = %+v, want the findings of the other targets too", after.LastScan)
		}
		for i, image := range after.LastScan.Images {
			if rescanned := image.LastScannedAt.After(*before.LastScan.Images[i].LastScannedAt); rescanned != (image.StackName == "photos") {
				t.Errorf("%s was scanned at %s", image.Image, image.LastScannedAt)
			}
		}

		// The updates of the host remove its findings, which only a scan of
		// everything notices.
		run, err = source.StartUpdate(t.Context(), alex)
		finished(t, source, run, err)
		list, _ := source.Containers(t.Context())
		index := slices.IndexFunc(list.Containers, func(container telemetry.Container) bool { return container.Name == "traefik" })
		run, err = source.StartScan(t.Context(), telemetry.ScanFilter{Container: list.Containers[index].ID[:12]}, alex)
		finished(t, source, run, err)
		if posture, _ := source.Posture(t.Context()); len(posture.LastScan.Vulnerabilities) != 9 {
			t.Errorf("%d findings after a scan of one container, want 9", len(posture.LastScan.Vulnerabilities))
		}
		run, err = source.StartScan(t.Context(), telemetry.ScanFilter{}, alex)
		if run = finished(t, source, run, err); run.Summary != "Found 7 vulnerabilities in 11 images, 0 critical and 1 high" {
			t.Errorf("summary = %q", run.Summary)
		}
		posture, _ := source.Posture(t.Context())
		if host := posture.LastScan.Images[10]; len(posture.LastScan.Vulnerabilities) != 7 || host.Image != telemetry.HostTarget || host.Counts != (telemetry.SeverityCounts{}) {
			t.Errorf("scan after the updates = %+v", posture.LastScan)
		}
	})
}

func TestHardening(t *testing.T) {
	source := NewSource()
	list, err := source.Hardening(t.Context())
	if err != nil || !list.DockerAvailable || len(list.Containers) != len(containers) {
		t.Fatalf("Hardening() = %+v, %v", list, err)
	}
	findings, expected := map[string][]string{}, map[string][]string{}
	for _, container := range list.Containers {
		count := 0
		for i, fact := range container.Facts {
			if fact.Check != telemetry.HardeningChecks[i] || (fact.Passed && (fact.Expected || fact.Reason != "")) || (!fact.Passed && fact.Reason == "") {
				t.Errorf("fact %d of %s = %+v", i, container.ContainerName, fact)
			}
			switch {
			case fact.Expected:
				expected[container.ContainerName] = append(expected[container.ContainerName], fact.Check)
			case !fact.Passed:
				findings[container.ContainerName] = append(findings[container.ContainerName], fact.Check)
				count++
			}
		}
		if len(container.Facts) != len(telemetry.HardeningChecks) || container.FindingCount != count || container.Scope == "" || container.Role == "" || container.ContainerID == "" {
			t.Errorf("container = %+v", container)
		}
	}
	// What a role needs is no finding.
	wantExpected := map[string][]string{
		"coredns": {"no_public_ports"}, "nodekeep-server": {"isolated_from_control_net"}, "pocket-id": {"isolated_from_control_net"},
		"traefik": {"isolated_from_control_net", "no_public_ports"},
	}
	wantFindings := map[string][]string{
		"notes-web": {"read_only_rootfs", "no_new_privileges"}, "photos-web": {"read_only_rootfs"},
		"photos-worker": {"non_root", "caps_dropped", "no_new_privileges"}, "recipes-web": {"isolated_from_control_net"},
	}
	for name, want := range wantExpected {
		if !slices.Equal(expected[name], want) {
			t.Errorf("expected of %s = %q, want %q", name, expected[name], want)
		}
	}
	for name, want := range wantFindings {
		if !slices.Equal(findings[name], want) {
			t.Errorf("findings of %s = %q, want %q", name, findings[name], want)
		}
	}
	if len(expected) != len(wantExpected) || len(findings) != len(wantFindings) {
		t.Errorf("expected = %v, findings = %v", expected, findings)
	}
}

func TestImageUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		state := func() map[string]telemetry.ImageUpdate {
			t.Helper()
			list, err := source.ImageUpdates(t.Context())
			if err != nil || !list.Enabled || !list.DockerAvailable || len(list.Updates) != len(containers) {
				t.Fatalf("ImageUpdates() = %+v, %v", list, err)
			}
			updates := map[string]telemetry.ImageUpdate{}
			for _, update := range list.Updates {
				if update.CheckedAt == nil || !update.Managed || len(update.ContainerNames) != 1 || update.UpdateAvailable != (update.AvailableTag != nil) || update.UpdateAvailable != (update.Status == telemetry.ImageAvailable) {
					t.Errorf("update = %+v", update)
				}
				updates[update.Stack+"/"+update.Service] = update
			}
			return updates
		}
		before := state()
		if web := before["photos/web"]; web.Image != "demo/photos:2.4.1" || web.CurrentTag != "2.4.1" || *web.AvailableTag != "2.5.0" || web.Scope != telemetry.ScopeApp {
			t.Errorf("update of photos = %+v", web)
		}
		if traefik := before["traefik/traefik"]; traefik.Scope != telemetry.ScopePlatform || *traefik.AvailableTag != "3.8.3" {
			t.Errorf("update of traefik = %+v", traefik)
		}
		if notes, local := before["notes/web"], before["nodekeep/nodekeep"]; notes.Status != telemetry.ImageCurrent || local.Status != telemetry.ImageFailed || local.Message == "" {
			t.Errorf("notes = %+v, nodekeep = %+v", notes, local)
		}

		change, err := source.ImageUpdate(t.Context(), "photos", "worker", "2.5.0")
		want := telemetry.ImageChange{
			Stack: "photos", Service: "worker", Path: "stacks/photos/compose.yaml", Line: 9,
			CurrentImage: "demo/photos:2.4.1", ProposedImage: "demo/photos:2.5.0", CommitSHA: headSHA, HasRemote: true,
		}
		if err != nil || change != want {
			t.Errorf("ImageUpdate() = %+v, %v; want %+v", change, err, want)
		}
		var conflict *telemetry.ConflictError
		if _, err := source.ImageUpdate(t.Context(), "wiki", "web", "1.0.0"); !errors.Is(err, telemetry.ErrNoStack) {
			t.Errorf("review for an unknown stack = %v, want ErrNoStack", err)
		}
		if _, err := source.ImageUpdate(t.Context(), "photos", "db", "1.0.0"); !errors.Is(err, telemetry.ErrNoService) {
			t.Errorf("review for an unknown service = %v, want ErrNoService", err)
		}
		if _, err := source.ImageUpdate(t.Context(), "photos", "web", "2.4.1"); !errors.As(err, &conflict) {
			t.Errorf("review of the tag that is there = %v, want a conflict", err)
		}
		if _, err := source.StartImageUpdate(t.Context(), "photos", "worker", "2.5.0", previousSHA, alex); !errors.As(err, &conflict) {
			t.Errorf("update after another commit = %v, want a conflict", err)
		}

		run, err := source.StartImageUpdate(t.Context(), "photos", "worker", "2.5.0", change.CommitSHA, alex)
		run = finished(t, source, run, err)
		git, _ := source.Git(t.Context())
		if run.CommitSHA == headSHA || run.CommitSHA != git.Commit.SHA || git.Commit.Message != "Update photos/worker to 2.5.0" || run.Target != "photos" || !strings.HasPrefix(run.Summary, "Updated photos/worker to 2.5.0 at ") {
			t.Errorf("run = %+v with the commit %+v", run, git.Commit)
		}
		after := state()
		if worker, web := after["photos/worker"], after["photos/web"]; worker.CurrentTag != "2.5.0" || worker.UpdateAvailable || !web.UpdateAvailable {
			t.Errorf("worker = %+v, web = %+v", worker, web)
		}
		if stacks, _ := source.Stacks(t.Context()); stacks.CommitSHA != run.CommitSHA || *stacks.Stacks[6].Drift != telemetry.DriftInSync || !slices.Equal(stacks.Stacks[6].Images, []string{"demo/photos:2.4.1", "demo/photos:2.5.0"}) {
			t.Errorf("stacks after the update = %+v", stacks)
		}
		// The review from before is about another commit now.
		if _, err := source.StartImageUpdate(t.Context(), "photos", "web", "2.5.0", change.CommitSHA, alex); !errors.As(err, &conflict) {
			t.Errorf("update with an old review = %v, want a conflict", err)
		}
		if _, err := source.StartApply(t.Context(), "photos", change.CommitSHA, alex); !errors.As(err, &conflict) {
			t.Errorf("apply with an old review = %v, want a conflict", err)
		}

		// The repository has more changes for docs, which the update keeps.
		run, err = source.StartImageUpdate(t.Context(), "docs", "web", "1.8.2", "", alex)
		finished(t, source, run, err)
		if diff, err := source.StackDiff(t.Context(), "docs"); err != nil || *diff.Stack.Drift != telemetry.DriftInSync || !slices.Equal(diff.Stack.Images, []string{"demo/docs:1.8.2"}) || diff.Stack.RunningContainers != 1 {
			t.Errorf("docs after its update = %+v, %v", diff.Stack, err)
		}
	})
}

func TestFirewall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		status, err := source.Firewall(t.Context())
		if err != nil || status.Status != telemetry.ToolReady || !status.Enabled || *status.DefaultIncoming != "deny" || *status.DefaultOutgoing != "allow" ||
			!slices.Equal(status.SSHPorts, []int{22}) || status.SyncState != telemetry.FirewallDrifted || status.CommitSHA != headSHA || status.DesiredMessage != "" {
			t.Fatalf("Firewall() = %+v, %v", status, err)
		}
		if ssh := status.Rules[0]; !ssh.Protected || ssh.Port != "22" || ssh.Proto != "tcp" || ssh.Action != "allow" || ssh.Direction != "in" || ssh.Spec != "allow 22/tcp comment 'SSH'" || !ssh.Managed {
			t.Errorf("rule for SSH = %+v", ssh)
		}
		protected, unmanaged := 0, 0
		for _, rule := range status.Rules {
			if rule.Protected {
				protected++
			}
			if !rule.Managed {
				unmanaged++
			}
		}
		if len(status.Rules) != 6 || protected != 1 || unmanaged != 1 || len(status.Desired.Rules) != 5 {
			t.Errorf("rules = %+v", status.Rules)
		}
		if len(status.Changes) != 2 || status.Changes[0].Kind != "add_rule" || status.Changes[0].Rule.Port != "443" || status.Changes[0].Rule.Proto != "udp" ||
			status.Changes[1].Kind != "remove_rule" || status.Changes[1].Rule.Port != "8080" || status.Changes[1].Policy != nil {
			t.Errorf("changes = %+v", status.Changes)
		}

		var conflict *telemetry.ConflictError
		if _, err := source.StartFirewallApply(t.Context(), previousSHA, alex); !errors.As(err, &conflict) {
			t.Errorf("apply after another commit = %v, want a conflict", err)
		}
		run, err := source.StartFirewallApply(t.Context(), status.CommitSHA, alex)
		if run = finished(t, source, run, err); run.Summary != "Applied firewall.yaml: added 1 rule, removed 1 rule" || run.Target != runs.TargetHost || run.CommitSHA != headSHA {
			t.Errorf("run = %+v", run)
		}
		status, err = source.Firewall(t.Context())
		if err != nil || status.SyncState != telemetry.FirewallSynced || status.Changes == nil || len(status.Changes) != 0 || len(status.Rules) != 6 || !status.Rules[0].Protected || status.Rules[5].Managed {
			t.Errorf("Firewall() after the apply = %+v, %v", status, err)
		}
		run, err = source.StartFirewallApply(t.Context(), "", alex)
		if run = finished(t, source, run, err); run.Summary != "The firewall matches firewall.yaml" {
			t.Errorf("second apply = %+v", run)
		}
	})
}

func TestSelfUpgrade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		status, err := source.SelfUpgrade(t.Context())
		if err != nil || status.Status != telemetry.ToolReady || status.CurrentVersion != "v0.4.0" || *status.LatestVersion != "v0.4.1" || !status.UpdateAvailable ||
			status.ReleaseNotes == "" || !strings.HasSuffix(status.ReleaseURL, "/v0.4.1") || status.PublishedAt == nil || status.CheckedAt == nil {
			t.Fatalf("SelfUpgrade() = %+v, %v", status, err)
		}
		if last := status.LastUpgrade; last == nil || last.Status != runs.StatusSucceeded || last.TargetVersion != "v0.4.0" || last.PreviousVersion != "v0.3.2" || last.FinishedAt == nil || last.Actor != alex {
			t.Errorf("last upgrade = %+v", last)
		}
		var conflict *telemetry.ConflictError
		for _, version := range []string{"v0.4.0", "v0.3.9", "v0.5.0"} {
			if _, err := source.StartSelfUpgrade(t.Context(), version, alex); !errors.As(err, &conflict) {
				t.Errorf("upgrade to %s = %v, want a conflict", version, err)
			}
		}
		if _, err := source.Upgrade(t.Context(), ""); !errors.Is(err, runs.ErrNotFound) {
			t.Errorf("Upgrade() of no run = %v, want ErrNotFound", err)
		}

		run, err := source.StartSelfUpgrade(t.Context(), "v0.4.1", alex)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		if during, err := source.Upgrade(t.Context(), run.ID); err != nil || during.Status != runs.StatusRunning {
			t.Errorf("Upgrade() during the run = %+v, %v", during, err)
		}
		if _, err := source.StartSelfUpgrade(t.Context(), "v0.4.1", alex); !errors.As(err, &conflict) {
			t.Errorf("second upgrade = %v, want a conflict", err)
		}
		if run = finished(t, source, run, nil); run.Summary != "Nodekeep v0.4.1 is running." {
			t.Errorf("run = %+v", run)
		}
		recorded, err := source.Upgrade(t.Context(), run.ID)
		if err != nil || recorded.Status != runs.StatusSucceeded || recorded.Summary != run.Summary || recorded.FinishedAt == nil {
			t.Errorf("Upgrade() = %+v, %v", recorded, err)
		}
		status, err = source.SelfUpgrade(t.Context())
		if last := status.LastUpgrade; err != nil || status.CurrentVersion != "v0.4.1" || status.UpdateAvailable || last.TargetVersion != "v0.4.1" || last.PreviousVersion != "v0.4.0" || last.Status != runs.StatusSucceeded {
			t.Errorf("SelfUpgrade() afterwards = %+v, %v", status, err)
		}
		list, _ := source.Containers(t.Context())
		if index := slices.IndexFunc(list.Containers, func(c telemetry.Container) bool { return c.Name == "nodekeep-server" }); index < 0 || list.Containers[index].Image != "demo/nodekeep:0.4.1" {
			t.Errorf("containers after the upgrade = %+v", list.Containers)
		}
	})
}

func TestSecretRenders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := NewSource()
		renders := func() map[string]telemetry.SecretRender {
			t.Helper()
			list, err := source.Secrets(t.Context())
			if err != nil || len(list.Renders) != 10 {
				t.Fatalf("Secrets() = %+v, %v", list, err)
			}
			byStack := map[string]telemetry.SecretRender{}
			for _, render := range list.Renders {
				if render.SecretKeys == nil || render.Sources == nil || (render.RenderMode == telemetry.RenderTmpfs) != (len(render.Sources) > 0) || (render.RenderedAt != nil) != (len(render.Sources) > 0) {
					t.Errorf("render = %+v", render)
				}
				byStack[render.Stack] = render
			}
			// Names and versions, and nothing else.
			if encoded, err := json.Marshal(list); err != nil || strings.Contains(string(encoded), "value") {
				t.Errorf("the list of secrets mentions a value: %s, %v", encoded, err)
			}
			return byStack
		}
		before := renders()
		// Version 5 is saved, and the containers run with version 4.
		if budget := before["budget"]; !budget.Drifted || *budget.SavedVersion != 5 || *budget.RunningVersion != 4 || !slices.Equal(budget.SecretKeys, []string{"DATABASE_URL", "DB_PASSWORD"}) ||
			budget.Sources[0].Path != "secret/apps/budget/db" || *budget.Sources[0].SavedVersion != 5 || *budget.Sources[0].RunningVersion != 4 {
			t.Errorf("render of budget = %+v", budget)
		}
		if photos := before["photos"]; photos.Drifted || *photos.SavedVersion != 3 || *photos.RunningVersion != 3 {
			t.Errorf("render of photos = %+v", photos)
		}
		if notes, coredns := before["notes"], before["coredns"]; notes.RenderMode != telemetry.RenderEnvFile || notes.SavedVersion != nil || coredns.RenderMode != telemetry.RenderNone {
			t.Errorf("notes = %+v, coredns = %+v", notes, coredns)
		}

		run, err := source.StartApply(t.Context(), "budget", "", alex)
		finished(t, source, run, err)
		if lines, _ := source.RunLogs(t.Context(), run.ID, 0); !strings.Contains(lines[1].Message, "/run/nodekeep/secrets/budget/secrets.env") {
			t.Errorf("log of the apply = %+v", lines)
		}
		if budget := renders()["budget"]; budget.Drifted || *budget.RunningVersion != 5 || !budget.RenderedAt.After(*before["budget"].RenderedAt) {
			t.Errorf("render of budget after an apply = %+v", budget)
		}

		// A new version of a secret is a difference until the stack is applied.
		path := secrets.Path{Scope: secrets.ScopeApps, Target: "photos", Topic: "db"}
		if _, err := source.PutSecret(t.Context(), path, map[string]string{"DATABASE_URL": "a", "DB_PASSWORD": "b"}, nil, alex); err != nil {
			t.Fatal(err)
		}
		if photos := renders()["photos"]; !photos.Drifted || *photos.SavedVersion != 4 || *photos.RunningVersion != 3 {
			t.Errorf("render of photos after a change = %+v", photos)
		}
		// So is a secret that is gone.
		if err := source.DeleteSecret(t.Context(), path, alex); err != nil {
			t.Fatal(err)
		}
		if photos := renders()["photos"]; !photos.Drifted || photos.SavedVersion != nil || *photos.RunningVersion != 3 {
			t.Errorf("render of photos without its secret = %+v", photos)
		}
	})
}
