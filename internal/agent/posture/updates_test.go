package posture

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/faketool"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
)

const simulation = `NOTE: This is only a simulation!
Reading package lists...
The following packages have been kept back:
  linux-image-amd64
The following packages will be upgraded:
  curl libssl3t64 openssl tzdata
4 upgraded, 0 newly installed, 0 to remove and 1 not upgraded.
Inst tzdata [2026a-0] (2026b-0 Debian:13.4/stable [all])
Inst openssl [3.5.4-1] (3.5.4-2 Debian:13.4/stable, Debian-Security:13/stable-security [arm64]) []
Inst libssl3t64 [3.5.4-1] (3.5.4-2 Ubuntu:26.04/resolute-security [arm64])
Inst curl [8.14.1-1] (8.14.1-2 [arm64])
Inst new-package (1.0 Debian:13.4/stable [arm64])
Conf openssl (3.5.4-2 Debian-Security:13/stable-security [arm64])
`

func TestParseSimulation(t *testing.T) {
	updates, heldBack := parseSimulation(simulation)
	want := []Update{
		{"libssl3t64", "3.5.4-1", "3.5.4-2", true, "Ubuntu:26.04/resolute-security"},
		{"openssl", "3.5.4-1", "3.5.4-2", true, "Debian:13.4/stable, Debian-Security:13/stable-security"},
		{"curl", "8.14.1-1", "8.14.1-2", false, ""},
		{"tzdata", "2026a-0", "2026b-0", false, "Debian:13.4/stable"},
	}
	if !slices.Equal(updates, want) || heldBack != 1 {
		t.Errorf("parseSimulation() = %+v, %d, want %+v", updates, heldBack, want)
	}
	if updates, heldBack := parseSimulation("0 upgraded, 0 newly installed, 0 to remove and 0 not upgraded.\n"); len(updates) != 0 || heldBack != 0 {
		t.Errorf("parseSimulation() without updates = %+v, %d", updates, heldBack)
	}
}

// newUpdater returns an updater on a host where apt-get does what script says. The
// file named by $STATE exists once an update was installed.
func newUpdater(t *testing.T, script string) (*Updater, *runs.Tracker) {
	t.Helper()
	state := filepath.Join(t.TempDir(), "state")
	faketool.Install(t, "apt-get", "STATE="+state+"\n"+script)
	tracker := runs.NewTracker()
	updater := NewUpdater(UpdaterConfig{Schedule: "Sundays at 05:00", RebootSchedule: "Sundays at 05:30"}, tracker)
	updater.rebootFile = state
	return updater, tracker
}

func TestApplyUpdates(t *testing.T) {
	updater, tracker := newUpdater(t, `
if [ "$1" = "-s" ]; then
  [ -e "$STATE" ] && echo "0 upgraded, 0 newly installed, 0 to remove and 0 not upgraded." && exit
  cat <<'END'
`+simulation+`END
  exit
fi
echo "$DEBIAN_FRONTEND: $*"
case "$*" in *upgrade)
  echo "Get:1 https://alex:hunter2@archive.example.net openssl"
  echo "4 upgraded, 0 newly installed, 0 to remove and 1 not upgraded."
  touch "$STATE" ;;
esac
`)
	status := updater.Status(t.Context())
	if status.State != Ready || len(status.Updates) != 4 || status.HeldBack != 1 || status.RebootRequired || status.CheckedAt.IsZero() ||
		status.Schedule != "Sundays at 05:00" || status.RebootSchedule != "Sundays at 05:30" {
		t.Errorf("status = %+v", status)
	}

	started, err := updater.Apply("alex@example.com")
	run, log := runstest.Finished(t, tracker, started, err)
	if run.Status != runs.StatusSucceeded || run.Summary != "Updated 4 packages; a reboot is required" || run.Kind != runs.KindHostUpdates {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if !strings.Contains(log, "noninteractive: -q -o DPkg::Lock::Timeout=300 update") ||
		!strings.Contains(log, "noninteractive: -q -y -o DPkg::Lock::Timeout=300 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold upgrade") || strings.Contains(log, "hunter2") {
		t.Errorf("log = %s", log)
	}
	if status := updater.Status(t.Context()); len(status.Updates) != 0 || !status.RebootRequired {
		t.Errorf("status afterwards = %+v", status)
	}
}

func TestFailedUpdate(t *testing.T) {
	updater, tracker := newUpdater(t, `
[ "$1" = "-s" ] && exit
echo "E: Could not get lock"
exit 100
`)
	started, err := updater.Apply("")
	if run, log := runstest.Finished(t, tracker, started, err); run.Status != runs.StatusFailed || run.Summary != "E: Could not get lock: exit status 100" || strings.Contains(log, "Installing") {
		t.Errorf("run = %+v\n%s", run, log)
	}
	if status := updater.Status(t.Context()); status.State != Degraded || !strings.Contains(status.Problem, "Could not get lock") {
		t.Errorf("status = %+v", status)
	}
}

func TestFailedCheck(t *testing.T) {
	updater, _ := newUpdater(t, "echo 'E: The list of sources could not be read.' >&2; exit 100")
	if status := updater.Status(t.Context()); status.State != Degraded || !strings.Contains(status.Problem, "The list of sources") || !status.CheckedAt.IsZero() {
		t.Errorf("status = %+v", status)
	}
}

func TestUpdatesWithoutApt(t *testing.T) {
	updater, _ := newUpdater(t, "")
	faketool.Hide(t)
	if err := os.WriteFile(updater.rebootFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if status := updater.Status(t.Context()); status.State != Unavailable || status.Problem != ErrNoPackageManager.Error() || !status.RebootRequired {
		t.Errorf("status = %+v", status)
	}
	if _, err := updater.Apply(""); !errors.Is(err, ErrNoPackageManager) {
		t.Errorf("Apply() = %v, want %v", err, ErrNoPackageManager)
	}
}
