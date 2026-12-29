package posture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

type fakeEngine struct {
	// images are the images of containers without a name or a stack.
	images     []string
	containers []docker.Container
	err        error
}

func (e fakeEngine) List(context.Context) ([]docker.Container, error) {
	containers := slices.Clone(e.containers)
	for _, image := range e.images {
		containers = append(containers, docker.Container{Image: image})
	}
	return containers, e.err
}

func newScanner(engine fakeEngine) (*Scanner, *runs.Tracker) {
	tracker := runs.NewTracker()
	return NewScanner(ScannerConfig{DockerSocket: "/run/docker.sock", CacheDir: "/var/cache/nodekeep"}, engine, tracker), tracker
}

// scanAll runs a scan of everything to its end.
func scanAll(t *testing.T, scanner *Scanner, tracker *runs.Tracker) (runs.Run, string) {
	t.Helper()
	started, err := scanner.Start(t.Context(), "", Filter{})
	return runstest.Finished(t, tracker, started, err)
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
	started, err := scanner.Start(t.Context(), "alex@example.com", Filter{})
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
	if want := (Vulnerability{ID: "CVE-2099-0001", Package: "libimage", Installed: "2.4.0-r1", Fixed: "2.4.0-r3", Severity: High, Image: "demo/photos:2.4.1", Title: "Out-of-bounds read", Containers: []string{""}}); !reflect.DeepEqual(scan.Vulnerabilities[1], want) {
		t.Errorf("vulnerability = %+v, want %+v", scan.Vulnerabilities[1], want)
	}
	// The image that could not be scanned is a target too, without findings.
	if len(scan.Targets) != 3 || scan.Targets[1].Image != "demo/gone:1" || !scan.Targets[1].Failed || !scan.Targets[1].ScannedAt.IsZero() ||
		scan.Targets[2].Counts != (Counts{Unknown: 1, Medium: 1, High: 1}) || scan.Targets[2].Failed || scan.Targets[2].ScannedAt.IsZero() {
		t.Errorf("targets = %+v", scan.Targets)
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
			scanner.lastRun = "before"
			scanner.targets["demo/old:1"] = &scanned{Target: Target{Image: "demo/old:1", ScannedAt: time.Now(), Counts: Counts{High: 2}}}
			if run, log := scanAll(t, scanner, tracker); run.Status != runs.StatusFailed || run.Summary != tt.want {
				t.Errorf("run = %+v\n%s", run, log)
			}
			status := scanner.Status()
			if status.State != Degraded || status.Problem != "the last scan failed: "+tt.want {
				t.Errorf("status = %+v", status)
			}
			if last := status.Last; last == nil || last.Run != "before" || last.Images != 1 || last.Failed != 0 || last.Counts[High] != 2 || len(last.Targets) != 1 {
				t.Errorf("last scan = %+v, want the previous one", last)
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
	if _, err := scanner.Start(t.Context(), "", Filter{}); !errors.Is(err, ErrNoTrivy) {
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
	_, log := scanAll(t, scanner, tracker)
	if !strings.Contains(log, "Only the 2000 most severe vulnerabilities are listed") {
		t.Errorf("log = %s", log)
	}
	scan := scanner.Status().Last
	if scan == nil || len(scan.Vulnerabilities) != maxVulnerabilities || scan.Counts[Low] != 2500 || scan.Vulnerabilities[0].Severity != High {
		t.Errorf("scan with too many findings is not cut as expected")
	}
}

// hostContainers are the containers of a small host: two stacks, a part of the
// platform, and a container that somebody has started by hand.
var hostContainers = []docker.Container{
	{ID: strings.Repeat("a", 64), Name: "budget-web-1", Image: "demo/budget:1.4.2", Stack: "budget", Service: "web"},
	{ID: strings.Repeat("b", 64), Name: "photos-web-1", Image: "demo/photos:2.4.1", Stack: "photos", Service: "web"},
	{ID: strings.Repeat("c", 64), Name: "photos-worker-1", Image: "demo/photos:2.4.1", Stack: "photos", Service: "worker"},
	{ID: strings.Repeat("d", 64), Name: "traefik", Image: "traefik:v3.4", Stack: "traefik", Service: "traefik"},
	{ID: strings.Repeat("e", 64), Name: "scratch", Image: "demo/photos:2.4.1"},
	{ID: strings.Repeat("f", 64), Name: "coredns", Image: "coredns/coredns:1.12.0"},
}

// countingTrivy installs a Trivy that finds one vulnerability of the severity in
// the file severity in every target, and records its targets.
func countingTrivy(t *testing.T) (calls, severity string) {
	t.Helper()
	directory := t.TempDir()
	calls, severity = filepath.Join(directory, "calls"), filepath.Join(directory, "severity")
	if err := os.WriteFile(severity, []byte("HIGH"), 0o600); err != nil {
		t.Fatal(err)
	}
	faketool.Install(t, "trivy", `
for target; do :; done
echo "$1 $target" >> `+calls+`
[ -e `+directory+`/fail ] && [ "$target" = "$(cat `+directory+`/fail)" ] && { echo "cannot read the image" >&2; exit 1; }
echo '{"SchemaVersion": 2, "Results": [{"Vulnerabilities": [{"VulnerabilityID": "CVE-2099-0009", "PkgName": "zlib", "InstalledVersion": "1", "Severity": "'"$(cat `+severity+`)"'"}]}]}'
`)
	return calls, severity
}

func targets(scan *Scan) map[string]Target {
	result := map[string]Target{}
	for _, target := range scan.Targets {
		result[target.Image] = target
	}
	return result
}

func TestScanAttributesFindings(t *testing.T) {
	countingTrivy(t)
	scanner, tracker := newScanner(fakeEngine{containers: hostContainers})
	if run, log := scanAll(t, scanner, tracker); run.Status != runs.StatusSucceeded || run.Summary != "Found 4 vulnerabilities in 4 images, 0 critical and 4 high" {
		t.Fatalf("run = %+v\n%s", run, log)
	}
	scan := scanner.Status().Last
	want := map[string]Target{
		"demo/budget:1.4.2": {Containers: []string{"budget-web-1"}, Stack: "budget", Scope: ScopeApp},
		// Two stacks are none: the image also runs outside of Photos.
		"demo/photos:2.4.1":      {Containers: []string{"photos-web-1", "photos-worker-1", "scratch"}, Scope: ScopeApp},
		"traefik:v3.4":           {Containers: []string{"traefik"}, Stack: "traefik", Scope: ScopePlatform},
		"coredns/coredns:1.12.0": {Containers: []string{"coredns"}, Scope: ScopePlatform},
	}
	got := targets(scan)
	if len(got) != len(want) {
		t.Fatalf("targets = %+v", scan.Targets)
	}
	for image, target := range want {
		if found := got[image]; !slices.Equal(found.Containers, target.Containers) || found.Stack != target.Stack || found.Scope != target.Scope || found.Counts[High] != 1 || found.ScannedAt.IsZero() || found.Failed {
			t.Errorf("target %s = %+v, want %+v", image, found, target)
		}
	}
	for _, item := range scan.Vulnerabilities {
		if target := want[item.Image]; !slices.Equal(item.Containers, target.Containers) || item.Stack != target.Stack || item.Scope != target.Scope {
			t.Errorf("finding in %s = %+v, want the containers of %+v", item.Image, item, target)
		}
	}
}

// The configuration repository can say what belongs to the platform.
func TestScanAsksForThePlatform(t *testing.T) {
	countingTrivy(t)
	tracker := runs.NewTracker()
	scanner := NewScanner(ScannerConfig{Classes: func() stackclass.Classes {
		return stackclass.Classes{"budget": {Scope: stackclass.Platform, Role: stackclass.RoleApp}, "traefik": {Scope: stackclass.App, Role: stackclass.RoleApp}}
	}}, fakeEngine{containers: hostContainers}, tracker)
	scanAll(t, scanner, tracker)
	got := targets(scanner.Status().Last)
	if got["demo/budget:1.4.2"].Scope != ScopePlatform || got["traefik:v3.4"].Scope != ScopeApp {
		t.Errorf("targets = %+v", got)
	}
}

func TestScopedScan(t *testing.T) {
	calls, severity := countingTrivy(t)
	scanner, tracker := newScanner(fakeEngine{containers: hostContainers})
	first, _ := scanAll(t, scanner, tracker)
	before := targets(scanner.Status().Last)
	if err := os.WriteFile(severity, []byte("CRITICAL"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, tt := range map[string]struct {
		filter Filter
		want   []string
	}{
		"an image":               {Filter{Image: "demo/budget:1.4.2"}, []string{"demo/budget:1.4.2"}},
		"a container":            {Filter{Container: "photos-worker-1"}, []string{"demo/photos:2.4.1"}},
		"an ID":                  {Filter{Container: strings.Repeat("d", 12)}, []string{"traefik:v3.4"}},
		"a stack":                {Filter{Stack: "photos"}, []string{"demo/photos:2.4.1"}},
		"a stack and a service":  {Filter{Stack: "photos", Container: "photos-web-1"}, []string{"demo/photos:2.4.1"}},
		"an image and its stack": {Filter{Stack: "budget", Image: "demo/budget:1.4.2"}, []string{"demo/budget:1.4.2"}},
	} {
		if err := os.Remove(calls); err != nil {
			t.Fatal(err)
		}
		started, err := scanner.Start(t.Context(), "alex@example.com", tt.filter)
		run, log := runstest.Finished(t, tracker, started, err)
		if run.Status != runs.StatusSucceeded || run.Summary != "Found 1 vulnerability in 1 image, 1 critical and 0 high" {
			t.Errorf("%s: run = %+v\n%s", name, run, log)
			continue
		}
		var scanned []string
		for line := range strings.Lines(readText(t, calls)) {
			scanned = append(scanned, strings.TrimSpace(strings.TrimPrefix(line, "image ")))
		}
		if !slices.Equal(scanned, tt.want) {
			t.Errorf("%s: scanned %q, want %q", name, scanned, tt.want)
		}
	}

	// The other images keep the findings and the time of the first scan.
	scan := scanner.Status().Last
	after := targets(scan)
	if len(after) != 4 || scan.Images != 4 || scan.Run == first.ID {
		t.Fatalf("scan = %+v", scan)
	}
	if kept := after["coredns/coredns:1.12.0"]; kept.Counts != (Counts{High: 1}) || !kept.ScannedAt.Equal(before["coredns/coredns:1.12.0"].ScannedAt) {
		t.Errorf("an image that was not scanned again = %+v", kept)
	}
	if again := after["demo/budget:1.4.2"]; again.Counts != (Counts{Critical: 1}) || !again.ScannedAt.After(before["demo/budget:1.4.2"].ScannedAt) {
		t.Errorf("an image that was scanned again = %+v", again)
	}
	if want := (Counts{High: 1, Critical: 3}); scan.Counts != want || len(scan.Vulnerabilities) != 4 {
		t.Errorf("counts = %v, want %v", scan.Counts, want)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// A scan that fails for an image keeps what was known about it.
func TestScopedScanFailure(t *testing.T) {
	calls, _ := countingTrivy(t)
	scanner, tracker := newScanner(fakeEngine{containers: hostContainers})
	scanAll(t, scanner, tracker)
	if err := os.WriteFile(filepath.Join(filepath.Dir(calls), "fail"), []byte("demo/budget:1.4.2"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The only image of the run fails, so the run does.
	started, err := scanner.Start(t.Context(), "", Filter{Stack: "budget"})
	if run, _ := runstest.Finished(t, tracker, started, err); run.Status != runs.StatusFailed || run.Summary != "no image could be scanned: cannot read the image: exit status 1" {
		t.Errorf("run = %+v", run)
	}
	if scan := scanner.Status().Last; scan.Images != 4 || scan.Failed != 0 {
		t.Errorf("scan after a failed run = %+v", scan)
	}
	// In a scan of everything, it is one of several.
	if run, _ := scanAll(t, scanner, tracker); run.Status != runs.StatusSucceeded || !strings.HasSuffix(run.Summary, "; 1 image could not be scanned") {
		t.Errorf("run = %+v", run)
	}
	status := scanner.Status()
	budget := targets(status.Last)["demo/budget:1.4.2"]
	if !budget.Failed || budget.ScannedAt.IsZero() || budget.Counts != (Counts{High: 1}) || status.Last.Images != 3 || status.Last.Failed != 1 || status.Problem != "1 of 4 images could not be scanned" {
		t.Errorf("status = %+v, budget = %+v", status, budget)
	}
	if len(status.Last.Vulnerabilities) != 4 {
		t.Errorf("the findings of the scan before are gone: %+v", status.Last.Vulnerabilities)
	}
}

// A scan of everything forgets the images that no container uses any more.
func TestScanForgetsRemovedImages(t *testing.T) {
	countingTrivy(t)
	engine := fakeEngine{containers: slices.Clone(hostContainers)}
	tracker := runs.NewTracker()
	scanner := NewScanner(ScannerConfig{}, &engine, tracker)
	scanAll(t, scanner, tracker)
	engine.containers = engine.containers[:1]
	started, err := scanner.Start(t.Context(), "", Filter{Image: "demo/budget:1.4.2"})
	runstest.Finished(t, tracker, started, err)
	if scan := scanner.Status().Last; len(scan.Targets) != 4 {
		t.Errorf("a scan of one image has forgotten others: %+v", scan.Targets)
	}
	scanAll(t, scanner, tracker)
	if scan := scanner.Status().Last; len(scan.Targets) != 1 || scan.Targets[0].Image != "demo/budget:1.4.2" || len(scan.Vulnerabilities) != 1 {
		t.Errorf("scan = %+v", scan)
	}
}

func TestFilterIsChecked(t *testing.T) {
	calls, _ := countingTrivy(t)
	scanner, tracker := newScanner(fakeEngine{containers: hostContainers})
	for name, filter := range map[string]Filter{
		"an option as the image":     {Image: "--config=/etc/shadow"},
		"a command in the image":     {Image: "demo/budget:1.4.2;id"},
		"a substitution":             {Image: "$(id)"},
		"a parent directory":         {Image: "demo/../../etc/passwd"},
		"an absolute path":           {Image: "/etc/passwd"},
		"a space":                    {Image: "demo/budget:1.4.2 demo/photos:2.4.1"},
		"a line break":               {Image: "demo/budget:1.4.2\n--help"},
		"an image that is too long":  {Image: strings.Repeat("a", 513)},
		"an option as the container": {Container: "-v"},
		"a path as the container":    {Container: "../budget-web-1"},
		"a pipe in the container":    {Container: "budget-web-1|id"},
		"an option as the stack":     {Stack: "--all"},
		"an upper case stack":        {Stack: "Budget"},
		"a path as the stack":        {Stack: "budget/../photos"},
		"one invalid field of two":   {Stack: "budget", Image: "`id`"},
	} {
		if run, err := scanner.Start(t.Context(), "", filter); !errors.Is(err, ErrInvalidFilter) {
			t.Errorf("%s: %+v, %v, want ErrInvalidFilter", name, run, err)
		}
	}
	for name, filter := range map[string]Filter{
		"an image that is not here":      {Image: "demo/recipes:0.9.3"},
		"a registry instead of the host": {Image: "registry.example.net/demo/budget:1.4.2"},
		"another tag":                    {Image: "demo/budget:latest"},
		"a part of the image":            {Image: "demo/budget"},
		"no such container":              {Container: "recipes-web-1"},
		"a short ID":                     {Container: "aaaaaaaa"},
		"no such stack":                  {Stack: "recipes"},
		"an image of another stack":      {Stack: "budget", Image: "demo/photos:2.4.1"},
		"a container of another stack":   {Stack: "photos", Container: "budget-web-1"},
	} {
		if run, err := scanner.Start(t.Context(), "", filter); !errors.Is(err, ErrNoMatch) {
			t.Errorf("%s: %+v, %v, want ErrNoMatch", name, run, err)
		}
	}
	if len(tracker.List(10)) != 0 {
		t.Errorf("runs were started: %+v", tracker.List(10))
	}
	if _, err := os.Stat(calls); err == nil {
		t.Errorf("Trivy was called: %s", readText(t, calls))
	}
	// The engine decides what is here.
	unreachable, _ := newScanner(fakeEngine{err: errors.New("dial unix: refused")})
	if _, err := unreachable.Start(t.Context(), "", Filter{Stack: "budget"}); !errors.Is(err, docker.ErrUnavailable) {
		t.Errorf("without the engine: %v", err)
	}
}

func TestHostScan(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	faketool.Install(t, "trivy", `
echo "$*" >> `+calls+`
echo '{"SchemaVersion": 2, "Results": [{"Vulnerabilities": [{"VulnerabilityID": "CVE-2099-0010", "PkgName": "openssl", "InstalledVersion": "3.5.1-1", "FixedVersion": "3.5.1-2", "Severity": "HIGH"}]}]}'
`)
	tracker := runs.NewTracker()
	scanner := NewScanner(ScannerConfig{Host: true}, fakeEngine{containers: hostContainers[:1]}, tracker)
	if run, log := scanAll(t, scanner, tracker); run.Status != runs.StatusSucceeded {
		t.Fatalf("run = %+v\n%s", run, log)
	}
	scan := scanner.Status().Last
	host := targets(scan)[HostTarget]
	if host.Scope != ScopeHost || len(host.Containers) != 0 || host.Stack != "" || host.Counts[High] != 1 || len(scan.Targets) != 2 {
		t.Errorf("targets = %+v", scan.Targets)
	}
	var found bool
	for _, item := range scan.Vulnerabilities {
		if item.Image == HostTarget {
			found = item.Scope == ScopeHost && item.Package == "openssl" && len(item.Containers) == 0
		}
	}
	if !found {
		t.Errorf("findings = %+v", scan.Vulnerabilities)
	}
	want := "rootfs --quiet --format json --scanners vuln --timeout 20m0s --pkg-types os --skip-dirs /proc --skip-dirs /sys --skip-dirs /dev --skip-dirs /run --skip-dirs /var/lib/docker --skip-dirs /var/lib/containerd -- /\n"
	if text := readText(t, calls); !strings.HasSuffix(text, want) {
		t.Errorf("Trivy was called with %q, want %q", text, want)
	}

	// A scan of some containers leaves the host out, and so does a scanner that
	// was not asked for it.
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	started, err := scanner.Start(t.Context(), "", Filter{Stack: "budget"})
	runstest.Finished(t, tracker, started, err)
	plain, plainTracker := newScanner(fakeEngine{containers: hostContainers[:1]})
	scanAll(t, plain, plainTracker)
	if text := readText(t, calls); strings.Contains(text, "rootfs") {
		t.Errorf("the host was scanned: %s", text)
	}
}

// An image can be called like the target that stands for the host. It is still
// an image: Trivy reads it from the engine, and never the files of the host.
func TestImageCalledLikeTheHost(t *testing.T) {
	calls, _ := countingTrivy(t)
	containers := []docker.Container{
		{ID: strings.Repeat("a", 64), Name: "impostor", Image: HostTarget, Stack: "budget"},
		{ID: strings.Repeat("b", 64), Name: "tagged", Image: HostTarget + ":latest", Stack: "budget"},
	}
	scanner, tracker := newScanner(fakeEngine{containers: containers})
	if run, log := scanAll(t, scanner, tracker); run.Status != runs.StatusSucceeded || run.Summary != "Found 1 vulnerability in 1 image, 0 critical and 1 high" {
		t.Fatalf("run = %+v\n%s", run, log)
	}
	if text := readText(t, calls); text != "image host:latest\n" {
		t.Errorf("Trivy was called with %q", text)
	}
	scan := scanner.Status().Last
	want := Target{Image: "host:latest", Containers: []string{"impostor", "tagged"}, Stack: "budget", Scope: ScopeApp, Counts: Counts{High: 1}}
	if len(scan.Targets) != 1 || scan.Targets[0].ScannedAt.IsZero() {
		t.Fatalf("targets = %+v", scan.Targets)
	}
	got := scan.Targets[0]
	got.ScannedAt = time.Time{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("target = %+v, want %+v", got, want)
	}
	if len(scan.Vulnerabilities) != 1 || scan.Vulnerabilities[0].Image != "host:latest" || scan.Vulnerabilities[0].Scope != ScopeApp {
		t.Errorf("findings = %+v", scan.Vulnerabilities)
	}

	// A filter names the image as the engine does, or as the scan does.
	for _, image := range []string{HostTarget, "host:latest"} {
		if err := os.Remove(calls); err != nil {
			t.Fatal(err)
		}
		started, err := scanner.Start(t.Context(), "", Filter{Image: image})
		if run, log := runstest.Finished(t, tracker, started, err); run.Status != runs.StatusSucceeded {
			t.Errorf("scan of %q = %+v\n%s", image, run, log)
		}
		if text := readText(t, calls); text != "image host:latest\n" {
			t.Errorf("a scan of %q called Trivy with %q", image, text)
		}
	}

	// With the host among the targets, the two stay apart.
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	withHost := NewScanner(ScannerConfig{Host: true}, fakeEngine{containers: containers}, tracker)
	scanAll(t, withHost, tracker)
	if text := readText(t, calls); text != "image host:latest\nrootfs /\n" {
		t.Errorf("Trivy was called with %q", text)
	}
	both := targets(withHost.Status().Last)
	if len(both) != 2 || both[HostTarget].Scope != ScopeHost || len(both[HostTarget].Containers) != 0 || both["host:latest"].Scope != ScopeApp {
		t.Errorf("targets = %+v", both)
	}
}

// A finding names its target exactly as the list of targets does, however long
// the name of the image is.
func TestFindingNamesItsTarget(t *testing.T) {
	countingTrivy(t)
	image := "registry.example.net/" + strings.Repeat("a", 240) + ":1.0.0"
	scanner, tracker := newScanner(fakeEngine{images: []string{image}})
	scanAll(t, scanner, tracker)
	scan := scanner.Status().Last
	if len(scan.Targets) != 1 || len(scan.Vulnerabilities) != 1 || scan.Targets[0].Image != image || scan.Vulnerabilities[0].Image != image {
		t.Errorf("scan = %+v", scan)
	}
}
