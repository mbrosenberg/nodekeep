package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/rbac"
	"github.com/mbrosenberg/nodekeep/internal/server/sse"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const (
	posturePath = "/api/v1/admin/posture"
	backupsPath = "/api/v1/admin/backups"
	updatesPath = "/api/v1/admin/updates"
	applyPath   = "/api/v1/admin/updates/apply"

	baselinePath      = "/api/v1/admin/baseline"
	applyBaselinePath = "/api/v1/admin/baseline/apply"
)

func TestInitialMaintenance(t *testing.T) {
	f := newFixture(t, true)
	cookie := f.signIn(rbac.Admin)
	var posture telemetry.Posture
	f.decode(f.do(http.MethodGet, posturePath, "", cookie), &posture)
	if want := (telemetry.SeverityCounts{High: 2, Medium: 6, Low: 1}); posture.LastScan == nil || posture.LastScan.Counts != want || len(posture.LastScan.Vulnerabilities) != 9 || posture.Scanner.Status != telemetry.ToolReady {
		t.Errorf("posture = %+v", posture)
	}
	if certificate := posture.Certificate; certificate.Subject != "home.example.dev" || certificate.DaysRemaining == nil || *certificate.DaysRemaining != 61 || certificate.Status != telemetry.CertificateValid {
		t.Errorf("certificate = %+v", certificate)
	}
	var backups telemetry.Backups
	f.decode(f.do(http.MethodGet, backupsPath, "", cookie), &backups)
	if backups.Status != telemetry.BackupsHealthy || len(backups.Snapshots) == 0 || backups.LastRestoreTest.VerifiedFileCount != 1284 || backups.LastBackup.SnapshotID != backups.Snapshots[0].ID {
		t.Errorf("backups = %+v", backups)
	}
	var updates telemetry.Updates
	f.decode(f.do(http.MethodGet, updatesPath, "", cookie), &updates)
	if updates.TotalCount != 3 || updates.SecurityCount != 3 || !updates.RebootRequired || updates.LastCheckedAt == nil {
		t.Errorf("updates = %+v", updates)
	}
	var baseline telemetry.Baseline
	rec := f.do(http.MethodGet, baselinePath, "", cookie)
	f.decode(rec, &baseline)
	if baseline.Playbook != "site.yml" || baseline.Status != telemetry.BaselineDrifted || baseline.Runner.Status != telemetry.ToolReady || len(baseline.Controls) != 10 ||
		baseline.LastCheckedAt == nil || baseline.LastAppliedAt == nil || !baseline.LastAppliedAt.Before(*baseline.LastCheckedAt) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("baseline = %+v", baseline)
	}
}

// TestMaintenanceRuns starts each operation, and checks its run, its audit
// events, its events for browsers, and the new state.
func TestMaintenanceRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, true)
		cookie := f.steppedUp(0)
		ctx, cancel := context.WithCancel(t.Context())
		stream, streamed := httptest.NewRecorder(), make(chan struct{})
		go func() {
			defer close(streamed)
			_ = f.api.Events.Serve(stream, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil), sse.Stream{Admin: true, Valid: func() bool { return true }})
		}()
		// The fix for one of the vulnerabilities.
		f.accepted(f.do(http.MethodPost, "/api/v1/admin/stacks/docs/apply", "", cookie))
		time.Sleep(time.Minute)

		for _, tt := range []struct{ path, kind, target string }{
			{posturePath + "/scan", runs.KindSecurityScan, "images"},
			{backupsPath + "/run", runs.KindBackup, "backups"},
			{backupsPath + "/restore-test", runs.KindRestoreTest, "backups"},
			{applyPath, runs.KindHostUpdates, "host"},
			{baselinePath + "/check", runs.KindBaselineCheck, "host"},
			{applyBaselinePath, runs.KindBaselineApply, "host"},
		} {
			// The step-up of the previous round may have expired.
			cookie := f.steppedUp(0)
			run := f.accepted(f.do(http.MethodPost, tt.path, "", cookie))
			if run.Status != runs.StatusRunning || run.Kind != tt.kind || run.Target != tt.target || run.Title == "" {
				t.Errorf("%s started %+v", tt.path, run)
			}
			if rec := f.do(http.MethodPost, tt.path, "", cookie); rec.Code != http.StatusConflict {
				t.Errorf("second %s = %d, want 409", tt.path, rec.Code)
			}
			time.Sleep(time.Minute)
			f.decode(f.do(http.MethodGet, "/api/v1/admin/runs/"+run.ID, "", cookie), &run)
			if run.Status != runs.StatusSucceeded || run.Summary == "" {
				t.Errorf("%s ended with %+v", tt.path, run)
			}
			if got, want := f.actions(2), []string{tt.kind + " " + tt.target + " success", "run.finish " + tt.target + " success"}; !slices.Equal(got, want) {
				t.Errorf("audit events = %q, want %q", got, want)
			}
		}
		cancel()
		<-streamed
		for _, kind := range []string{runs.KindSecurityScan, runs.KindBackup, runs.KindRestoreTest, runs.KindHostUpdates, runs.KindBaselineCheck, runs.KindBaselineApply} {
			if !strings.Contains(stream.Body.String(), `"kind":"`+kind+`"`) {
				t.Errorf("the event stream does not mention %s", kind)
			}
		}

		recent := func(at time.Time) bool { return time.Since(at) < 10*time.Minute }
		var posture telemetry.Posture
		f.decode(f.do(http.MethodGet, posturePath, "", cookie), &posture)
		if want := (telemetry.SeverityCounts{High: 2, Medium: 5, Low: 1}); posture.LastScan.Counts != want || !recent(posture.LastScan.FinishedAt) {
			t.Errorf("scan = %+v, want one finding less", posture.LastScan)
		}
		var backups telemetry.Backups
		f.decode(f.do(http.MethodGet, backupsPath, "", cookie), &backups)
		if !recent(backups.LastBackup.FinishedAt) || !recent(backups.LastRestoreTest.FinishedAt) || backups.LastRestoreTest.SnapshotID != backups.LastBackup.SnapshotID || backups.LastBackup.SnapshotID != backups.Snapshots[0].ID {
			t.Errorf("backups = %+v", backups)
		}
		var updates telemetry.Updates
		f.decode(f.do(http.MethodGet, updatesPath, "", cookie), &updates)
		if updates.TotalCount != 0 || !updates.RebootRequired || !recent(*updates.LastCheckedAt) {
			t.Errorf("updates = %+v", updates)
		}
		var baseline telemetry.Baseline
		f.decode(f.do(http.MethodGet, baselinePath, "", cookie), &baseline)
		if baseline.Status != telemetry.BaselinePass || !recent(*baseline.LastCheckedAt) || !recent(*baseline.LastAppliedAt) {
			t.Errorf("baseline = %+v", baseline)
		}
		if _, err := f.api.Store.VerifyAudit(t.Context()); err != nil {
			t.Errorf("the audit log is not intact: %v", err)
		}

		// The server keeps the results.
		if stored, err := f.api.Store.LastBaseline(t.Context()); err != nil || stored == nil || len(stored.Controls) != 10 || stored.AppliedAt == nil || !stored.AppliedAt.Equal(*baseline.LastAppliedAt) {
			t.Errorf("stored baseline = %+v, %v", stored, err)
		}
		scan, err := f.api.Store.LastScan(t.Context())
		if err != nil || scan == nil || len(scan.Vulnerabilities) != 8 || len(scan.Images) != 11 {
			t.Errorf("stored scan = %+v, %v", scan, err)
		}
		if backup, err := f.api.Store.LastBackup(t.Context()); err != nil || backup == nil || backup.SnapshotID != backups.LastBackup.SnapshotID {
			t.Errorf("stored backup = %+v, %v", backup, err)
		}
		if test, err := f.api.Store.LastRestoreTest(t.Context()); err != nil || test == nil || test.VerifiedFileCount != 1284 {
			t.Errorf("stored restore test = %+v, %v", test, err)
		}
		if check, err := f.api.Store.LastUpdateCheck(t.Context()); err != nil || check == nil || len(check.Updates) != 0 {
			t.Errorf("stored updates = %+v, %v", check, err)
		}
	})
}

// TestHostChangesRequireStepUp checks the operations that change the host as a
// whole.
func TestHostChangesRequireStepUp(t *testing.T) {
	for path, kind := range map[string]string{applyPath: runs.KindHostUpdates, applyBaselinePath: runs.KindBaselineApply} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, false)
			before := f.actions(200)
			for name, cookie := range map[string]*http.Cookie{"none": f.signIn(rbac.Admin), "expired": f.steppedUp(DefaultStepUpWindow)} {
				rec := f.do(http.MethodPost, path, "", cookie)
				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"step_up_required"`) || rec.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("step-up %s = %d %s", name, rec.Code, rec.Body)
				}
			}
			for name, rec := range map[string]*httptest.ResponseRecorder{
				"member":       f.do(http.MethodPost, path, "", f.signIn(rbac.Member)),
				"another site": f.do(http.MethodPost, path, "", f.steppedUp(0), "Sec-Fetch-Site", "cross-site"),
			} {
				if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "step_up_required") {
					t.Errorf("%s = %d %s, want 403 without a way to step up", name, rec.Code, rec.Body)
				}
			}
			if rec := f.do(http.MethodPost, path, "", nil); rec.Code != http.StatusUnauthorized {
				t.Errorf("without a session = %d, want 401", rec.Code)
			}
			var updates telemetry.Updates
			f.decode(f.do(http.MethodGet, updatesPath, "", f.signIn(rbac.Admin)), &updates)
			var baseline telemetry.Baseline
			f.decode(f.do(http.MethodGet, baselinePath, "", f.signIn(rbac.Admin)), &baseline)
			if updates.TotalCount != 3 || baseline.Status != telemetry.BaselineDrifted {
				t.Errorf("a rejected request changed the host: %+v, %+v", updates, baseline)
			}
			for _, action := range f.actions(200)[len(before):] {
				if strings.HasPrefix(action, kind) {
					t.Errorf("a rejected request was recorded as %q", action)
				}
			}

			if run := f.accepted(f.do(http.MethodPost, path, "", f.steppedUp(DefaultStepUpWindow-time.Minute))); run.Kind != kind {
				t.Errorf("with a step-up = %+v", run)
			}
		})
	}
}

// TestBaselineCheck checks that a check needs no step-up, but the other protections.
func TestBaselineCheck(t *testing.T) {
	f := newFixture(t, false)
	const path = baselinePath + "/check"
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"member":       f.do(http.MethodPost, path, "", f.signIn(rbac.Member)),
		"another site": f.do(http.MethodPost, path, "", f.signIn(rbac.Admin), "Sec-Fetch-Site", "cross-site"),
	} {
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s = %d %s, want 403", name, rec.Code, rec.Body)
		}
	}
	if run := f.accepted(f.do(http.MethodPost, path, "", f.signIn(rbac.Admin))); run.Kind != runs.KindBaselineCheck {
		t.Errorf("run = %+v", run)
	}
}
