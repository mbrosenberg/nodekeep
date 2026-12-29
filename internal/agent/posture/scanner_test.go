package posture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
)

type fakeEngine struct {
	images []string
	err    error
}

func (e fakeEngine) List(context.Context) ([]docker.Container, error) {
	var containers []docker.Container
	for _, image := range e.images {
		containers = append(containers, docker.Container{Image: image})
	}
	return containers, e.err
}

func newScanner(engine fakeEngine) (*Scanner, *runs.Tracker) {
	tracker := runs.NewTracker()
	return NewScanner(ScannerConfig{DockerSocket: "/run/docker.sock", CacheDir: "/var/cache/nodekeep"}, engine, tracker), tracker
}

const photosReport = `{"SchemaVersion": 2, "Results": [
	{"Target": "os", "Vulnerabilities": [
		{"VulnerabilityID": "CVE-2099-0002", "PkgName": "zlib", "InstalledVersion": "1.3.1-r1", "Severity": "MEDIUM", "Title": "a\nb"},
		{"VulnerabilityID": "CVE-2099-0001", "PkgName": "libimage", "InstalledVersion": "2.4.0-r1", "FixedVersion": "2.4.0-r3", "Severity": "HIGH", "Title": "Out-of-bounds read"}
	]},
	{"Target": "clean"},
	{"Target": "app", "Vulnerabilities": [
		{"VulnerabilityID": "CVE-2099-0002", "PkgName": "zlib", "InstalledVersion": "1.3.1-r1", "Severity": "MEDIUM"},
		{"VulnerabilityID": "CVE-2099-0003", "PkgName": "zlib", "InstalledVersion": "1.3.1-r1", "Severity": "NEW"}
	]}
]}`

func TestScan(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("TMPDIR", "")
	faketool.Install(t, "trivy", `
echo "$DOCKER_HOST $TRIVY_CACHE_DIR $TRIVY_DISABLE_TELEMETRY $TMPDIR $*" >> `+calls+`
for image; do :; done
case "$image" in
  demo/photos:2.4.1) cat <<'END'
`+photosReport+`
END
  ;;
  demo/budget:1.4.2) echo '{"SchemaVersion": 2, "Results": [{"Vulnerabilities": [{"VulnerabilityID": "CVE-2099-0004", "PkgName": "ssl", "InstalledVersion": "1", "Severity": "CRITICAL"}]}]}' ;;
  *) echo "FATAL error: https://alex:hunter2@registry.example.net refused" >&2; exit 1 ;;
esac
`)
	scanner, tracker := newScanner(fakeEngine{images: []string{"demo/photos:2.4.1", "demo/budget:1.4.2", "demo/photos:2.4.1", "demo/gone:1"}})
	if status := scanner.Status(); status.State != Ready || status.Problem != "" || status.Last != nil {
		t.Errorf("status before the first scan = %+v", status)
	}
	started, err := scanner.Start("alex@example.com")
	run, log := runstest.Finished(t, tracker, started, err)
	if want := "Found 4 vulnerabilities in 2 images, 1 critical and 1 high; 1 image could not be scanned"; run.Status != runs.StatusSucceeded || run.Summary != want || run.Kind != runs.KindSecurityScan || run.Actor != "alex@example.com" {
		t.Errorf("run = %+v\n%s", run, log)
	}
	for _, line := range []string{"info Scanning demo/budget:1.4.2 (1 of 3)", "warn Cannot scan demo/gone:1: FATAL error: https://registry.example.net refused", "info demo/photos:2.4.1: 0 critical, 1 high, 1 medium, 0 low"} {
		if !strings.Contains(log, line) {
			t.Errorf("the log does not contain %q:\n%s", line, log)
		}
	}

	status := scanner.Status()
	scan := status.Last
	if status.State != Degraded || status.Problem != "1 of 3 images could not be scanned" || scan == nil {
		t.Fatalf("status = %+v", status)
	}
	if want := (Counts{Unknown: 1, Medium: 1, High: 1, Critical: 1}); scan.Run != run.ID || scan.Counts != want || scan.Images != 2 || scan.Failed != 1 || time.Since(scan.FinishedAt) > time.Minute {
		t.Errorf("scan = %+v", scan)
	}
	var ids []string
	for _, item := range scan.Vulnerabilities {
		ids = append(ids, item.ID)
	}
	if want := []string{"CVE-2099-0004", "CVE-2099-0001", "CVE-2099-0002", "CVE-2099-0003"}; !slices.Equal(ids, want) {
		t.Errorf("order = %q, want %q", ids, want)
	}
	if want := (Vulnerability{ID: "CVE-2099-0001", Package: "libimage", Installed: "2.4.0-r1", Fixed: "2.4.0-r3", Severity: High, Image: "demo/photos:2.4.1", Title: "Out-of-bounds read"}); scan.Vulnerabilities[1] != want {
		t.Errorf("vulnerability = %+v, want %+v", scan.Vulnerabilities[1], want)
	}

	data, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if want := "unix:///run/docker.sock /var/cache/nodekeep/trivy true /var/tmp image --quiet --format json --scanners vuln --timeout 20m0s --image-src docker -- demo/budget:1.4.2\n"; !strings.HasPrefix(string(data), want) {
		t.Errorf("trivy was called with %q, want %q", data, want)
	}
}

func TestScanFailures(t *testing.T) {
	for name, tt := range map[string]struct {
		script string
		engine fakeEngine
		want   string
	}{
		"no engine":  {"exit 1", fakeEngine{err: errors.New("dial unix: refused")}, docker.ErrUnavailable.Error()},
		"no report":  {"echo '{}'", fakeEngine{images: []string{"demo/docs:1"}}, "no image could be scanned: Trivy returned a report that cannot be read"},
		"exit code":  {"echo 'database error' >&2; exit 1", fakeEngine{images: []string{"demo/docs:1"}}, "no image could be scanned: database error: exit status 1"},
		"other text": {"echo oops", fakeEngine{images: []string{"demo/docs:1"}}, "no image could be scanned: Trivy returned a report that cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			faketool.Install(t, "trivy", tt.script)
			scanner, tracker := newScanner(tt.engine)
			previous := &Scan{Images: 7}
			scanner.last = previous
			started, err := scanner.Start("")
			if run, log := runstest.Finished(t, tracker, started, err); run.Status != runs.StatusFailed || run.Summary != tt.want {
				t.Errorf("run = %+v\n%s", run, log)
			}
			if status := scanner.Status(); status.State != Degraded || status.Problem != "the last scan failed: "+tt.want || status.Last != previous {
				t.Errorf("status = %+v, want the previous scan", status)
			}
		})
	}
}

func TestScanWithoutTrivy(t *testing.T) {
	faketool.Hide(t)
	scanner, _ := newScanner(fakeEngine{})
	if status := scanner.Status(); status.State != Unavailable || status.Problem != ErrNoTrivy.Error() {
		t.Errorf("status = %+v", status)
	}
	if _, err := scanner.Start(""); !errors.Is(err, ErrNoTrivy) {
		t.Errorf("Start() = %v, want %v", err, ErrNoTrivy)
	}
}

func TestFindingsAreBounded(t *testing.T) {
	faketool.Install(t, "trivy", `
printf '{"SchemaVersion": 2, "Results": [{"Vulnerabilities": [{"VulnerabilityID": "CVE-2026-1", "PkgName": "last", "InstalledVersion": "1", "Severity": "HIGH"}'
seq -f ',{"VulnerabilityID": "CVE-2025-%.0f", "PkgName": "a", "InstalledVersion": "1", "Severity": "LOW"}' 2500
printf ']}]}'
`)
	scanner, tracker := newScanner(fakeEngine{images: []string{"demo/docs:1"}})
	started, err := scanner.Start("")
	runstest.Finished(t, tracker, started, err)
	scan := scanner.Status().Last
	if scan == nil || len(scan.Vulnerabilities) != maxVulnerabilities || scan.Counts[Low] != 2500 || scan.Vulnerabilities[0].Severity != High {
		t.Errorf("scan with too many findings is not cut as expected")
	}
}
