package stack

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	notNeeded = nodekeepv1.ServiceVerdict_SERVICE_VERDICT_NOT_NEEDED
	unknown   = nodekeepv1.ServiceVerdict_SERVICE_VERDICT_UNKNOWN
	inUse     = nodekeepv1.ServiceVerdict_SERVICE_VERDICT_IN_USE
	needed    = nodekeepv1.ServiceVerdict_SERVICE_VERDICT_NEEDED
)

func removeService(name string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveService{RemoveService: &nodekeepv1.RemoveService{Name: name}}}
}

func restoreService(id string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreService{RestoreService: &nodekeepv1.RestoreService{KeptId: id}}}
}

func (b *browser) services() *nodekeepv1.ListServicesResponse {
	b.Helper()
	response, err := b.api.ListServices(b.Context(), connect.NewRequest(&nodekeepv1.ListServicesRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

// service returns a service from the list, or nil.
func (b *browser) service(name string) *nodekeepv1.NodeService {
	b.Helper()
	for _, item := range b.services().GetServices() {
		if item.GetName() == name {
			return item
		}
	}
	return nil
}

// isWhole fails unless smbd is there as before, with what came along.
func (b *browser) isWhole() {
	b.Helper()
	item := b.service("smbd")
	if item.GetState() != nodekeepv1.ServiceState_SERVICE_STATE_RUNNING || !b.stack.Host.StartsWithNode("smbd.service") || item.GetVerdict() != notNeeded {
		b.Errorf("smbd = %v", item)
	}
	host := b.stack.Host
	for _, name := range sambaPackages {
		if host.Package(name) == "" || host.Manual(name) != (name == "samba") {
			b.Errorf("the package %s has the version %q, and manual = %v", name, host.Package(name), host.Manual(name))
		}
	}
	if removed := b.services().GetRemoved(); len(removed) != 0 {
		b.Errorf("removed = %v", removed)
	}
}

var sambaPackages = []string{"samba", "libldb2", "samba-common-bin", "samba-libs"}

// ready starts smbd, which does not run at first.
func ready(t *testing.T) (*Stack, *browser) {
	s, b := admin(t)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ControlService{ControlService: &nodekeepv1.ControlService{Name: "smbd", Action: nodekeepv1.ServiceAction_SERVICE_ACTION_RESTART}}})
	return s, b
}

func TestServiceAnalysis(t *testing.T) {
	s, b := admin(t)
	for name, want := range map[string]nodekeepv1.ServiceVerdict{
		"smbd": notNeeded, "bluetooth": notNeeded, "fancontrol": unknown, "cron": inUse,
		"ssh": needed, "docker": needed, "containerd": needed, "dbus": needed, "systemd-timesyncd": needed, "nodekeep-agent": needed,
	} {
		item := b.service(name)
		if item.GetVerdict() != want || item.GetReason() == "" || (item.GetRemoval() != nil) != (want == notNeeded) {
			t.Errorf("%s = %v", name, item)
		}
	}
	samba := b.service("smbd")
	ports := samba.GetPorts()
	if len(ports) != 1 || ports[0].GetPort() != 445 || ports[0].GetReach() != nodekeepv1.Reach_REACH_HOME {
		t.Errorf("ports = %v", ports)
	}
	if samba.GetPackage() != "samba" || samba.GetPurpose() == "" || samba.GetAbout() == "" || samba.Vulnerabilities != nil {
		t.Errorf("smbd = %v", samba)
	}
	if removal := samba.GetRemoval(); !slices.Equal(removal.GetPackages(), sambaPackages) || removal.GetSizeBytes() == 0 || removal.GetBlocked() != "" {
		t.Errorf("removal = %v", removal)
	}
	// libpopt0 is there for logrotate as well.
	if s.Host.Package("libpopt0") == "" {
		t.Error("there is no libpopt0")
	}
	s.Host.SetAnswer("testparm", "[global]\n[films]\n\tpath = /srv/films\n")
	if item := b.service("smbd"); item.GetVerdict() != inUse || !slices.Equal(item.GetNeededBy(), []string{"The shared folder films"}) || item.GetRemoval() != nil {
		t.Errorf("smbd = %v", item)
	}
	if text := b.refused(removeService("smbd")); !strings.Contains(text, "only removes what nobody needs") {
		t.Errorf("refusal = %s", text)
	}
}

func TestRemoveService(t *testing.T) {
	s, b := ready(t)
	plan := b.plan(removeService("smbd"))
	if plan.GetFinal() || len(plan.GetDifferences()) != 4 || plan.GetDifferences()[2].GetLabel() != "Port 445" {
		t.Errorf("plan = %v", plan)
	}
	run := b.must(removeService("smbd"))
	if !run.GetCanUndo() || s.Host.Package("samba") != "" || s.Host.Package("samba-libs") != "" || s.Host.Package("libpopt0") == "" {
		t.Errorf("run = %v", run)
	}
	if until := run.GetKeptUntil(); until == nil || until.AsTime().Before(time.Now().Add(29*24*time.Hour)) {
		t.Errorf("the service stays until %v", until)
	}
	about := []string{"SERVICE smbd", "NODE"}
	if got := aboutOf(run); !slices.Equal(got, about) {
		t.Errorf("subjects = %q", got)
	}
	list := b.services()
	if b.service("smbd") != nil || len(list.GetRemoved()) != 1 {
		t.Fatalf("removed = %v", list.GetRemoved())
	}
	removed := list.GetRemoved()[0]
	if removed.GetName() != "smbd" || removed.GetPurpose() == "" || !slices.Equal(removed.GetPackages(), sambaPackages) || removed.GetUntilTime().AsTime().Sub(removed.GetRemovedTime().AsTime()) != 30*24*time.Hour {
		t.Errorf("removed = %v", removed)
	}
	b.refused(removeService("smbd"))
	b.undo(run)
	b.isWhole()
	b.refused(restoreService(removed.GetKeptId()))

	// The list brings it back too, and that can be undone.
	b.must(removeService("smbd"))
	id := b.services().GetRemoved()[0].GetKeptId()
	run = b.must(restoreService(id))
	if got := aboutOf(run); !slices.Equal(got, about) {
		t.Errorf("subjects = %q", got)
	}
	b.isWhole()
	b.undo(run)
	if b.service("smbd") != nil {
		t.Error("smbd is still there")
	}
}

// TestRemoveServiceRefused has all that must never go away, and what Nodekeep is not sure about.
func TestRemoveServiceRefused(t *testing.T) {
	s, b := ready(t)
	for _, name := range []string{"ssh", "docker", "containerd", "dbus", "nodekeep-agent", "systemd-timesyncd", "cron", "fancontrol", "nothing", "", "smbd.service", "../smbd", "--purge"} {
		b.refused(removeService(name))
	}
	for _, id := range []string{"", ".", "..", "../copies", "/etc", "0000000000000000"} {
		b.refused(restoreService(id))
	}
	s.Host.Hold("samba-libs") // It then stays when nothing needs it any more.
	if packages := b.service("smbd").GetRemoval().GetPackages(); slices.Contains(packages, "samba-libs") || !slices.Contains(packages, "samba") {
		t.Errorf("packages = %v", packages)
	}
	s.Host.Hold("samba")
	if text := b.refused(removeService("smbd")); !strings.Contains(text, "hold the package samba") {
		t.Errorf("refusal = %s", text)
	}
	s.Host.AddPackage("scanner", "samba")
	if item := b.service("smbd"); item.GetVerdict() != inUse || item.GetReason() != "The package scanner needs it" {
		t.Errorf("smbd = %v", item)
	}

	guest := open(t, s, fake.Sam)
	guest.visit("/auth/login")
	if _, err := guest.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: removeService("bluetooth")})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("PlanChange() of a member = %v", err)
	}
	if _, err := guest.api.ListServices(t.Context(), connect.NewRequest(&nodekeepv1.ListServicesRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("ListServices() of a member = %v", err)
	}
}

// TestRemoveServiceChanged has a node that changes between the plan and the click.
func TestRemoveServiceChanged(t *testing.T) {
	s, b := ready(t)
	plan := b.plan(removeService("smbd"))
	s.Host.AddPackage("scanner", "samba-libs")
	run, _ := b.follow(b.begin(plan))
	if run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || s.Host.Package("samba") == "" || s.Host.Package("scanner") == "" {
		t.Errorf("run = %v", run)
	}

	plan = b.plan(removeService("bluetooth"))
	s.Host.Hold("bluez")
	if run, _ := b.follow(b.begin(plan)); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || s.Host.Package("bluez") == "" {
		t.Errorf("run = %v", run)
	}
}

// TestRemoveServiceShared has somebody who shares a folder between the plan and the click.
func TestRemoveServiceShared(t *testing.T) {
	s, b := ready(t)
	plan := b.plan(removeService("smbd"))
	s.Host.SetAnswer("testparm", "[films]\n\tpath = /srv/films\n")
	if run, _ := b.follow(b.begin(plan)); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || s.Host.Package("samba") == "" {
		t.Errorf("run = %v", run)
	}
}

// TestRemoveServicesAtOnce has two removals at the same time. Only one of them changes the packages.
func TestRemoveServicesAtOnce(t *testing.T) {
	s, b := ready(t)
	first, second, busy, goOn := b.plan(removeService("smbd")), b.plan(removeService("bluetooth")), make(chan struct{}), make(chan struct{})
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "run dpkg --remove samba") {
			close(busy)
			<-goOn
		}
		return nil
	})
	id := b.begin(first)
	<-busy
	s.life.onEvent(nil)
	_, err := b.api.ApplyPlan(t.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: second.GetId()}))
	if err == nil || s.Host.Package("bluez") == "" {
		t.Errorf("ApplyPlan() = %v", err)
	}
	close(goOn)
	if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("run = %v", run)
	}
	b.must(removeService("bluetooth"))
}

// TestRemoveServiceFails lets programs fail. The service is there again afterwards.
func TestRemoveServiceFails(t *testing.T) {
	for title, at := range map[string]moment{
		"the packages cannot be kept": before("run dpkg-repack"),
		"it does not stop":            before("run systemctl stop"),
		"dpkg fails":                  before("run dpkg --remove"),
	} {
		t.Run(title, func(t *testing.T) {
			s, b := ready(t)
			s.life.onEvent(func(event string) error {
				if at(event) {
					return errors.New("no")
				}
				return nil
			})
			run, _ := b.follow(b.begin(b.plan(removeService("smbd"))))
			s.life.onEvent(nil)
			if run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
				t.Errorf("run = %v", run)
			}
			b.isWhole()
			b.must(removeService("smbd"))
		})
	}
	t.Run("the disk is full", func(t *testing.T) {
		s, b := ready(t)
		s.Host.SetSpace("/", 100<<30, 50<<20)
		run, lines := b.follow(b.begin(b.plan(removeService("smbd"))))
		if run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(strings.Join(lines, "\n"), "not enough space") {
			t.Errorf("run = %v, %v", run, lines)
		}
		b.isWhole()
	})
	t.Run("apt is busy", func(t *testing.T) {
		s, b := ready(t)
		s.Host.SetBusy(1)
		b.must(removeService("smbd"))
	})
	// The first run cannot even take back what it has done. Another one does, with what is kept.
	t.Run("the service does not come back at first", func(t *testing.T) {
		s, b := ready(t)
		removed, installed := false, 0
		s.life.onEvent(func(event string) error {
			switch {
			case strings.HasPrefix(event, "run dpkg --remove") && !removed:
				removed = true
				return errors.New("no space left on device")
			case strings.HasPrefix(event, "run apt-get") && strings.Contains(event, " install ") && installed < 2: // From the files, and from Debian.
				installed++
				return errors.New("no space left on device")
			}
			return nil
		})
		run, _ := b.follow(b.begin(b.plan(removeService("smbd"))))
		if run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || installed != 2 {
			t.Errorf("run = %v, after %d tries", run, installed)
		}
		b.repaired(run.GetId())
		s.life.onEvent(nil)
		b.isWhole()
		b.must(removeService("smbd"))
	})
}

// TestRestoreServiceOffline brings a service back without the internet, after the node has changed.
func TestRestoreServiceOffline(t *testing.T) {
	t.Run("another removal has taken what both need", func(t *testing.T) {
		s, b := ready(t)
		first := b.must(removeService("smbd"))
		if s.Host.Package("libtirpc3t64") == "" {
			t.Fatal("rpcbind needs libtirpc3t64")
		}
		second := b.must(removeService("rpcbind"))
		if s.Host.Package("libtirpc3t64") != "" {
			t.Fatal("libtirpc3t64 is still there")
		}
		s.Host.SetOffline(true)
		b.undo(first)
		b.undo(second)
		b.isWhole()
		if s.Host.Package("nfs-common") == "" || s.Host.Manual("libtirpc3t64") {
			t.Error("the packages are not as before")
		}
	})
	t.Run("a library that stayed has got a patch", func(t *testing.T) {
		s, b := ready(t)
		s.Host.AddPackage("scanner", "samba-libs")
		before := s.Host.Package("samba-libs")
		run := b.must(removeService("smbd"))
		if s.Host.Package("samba-libs") == "" || s.Host.Package("samba") != "" {
			t.Fatal("samba-libs does not stay")
		}
		s.Host.SetPackage("samba-libs", before+"+deb13u1")
		s.Host.SetOffline(true)
		back, lines := b.apply(undo(run))
		if back.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(strings.Join(lines, "\n"), "Older versions of some packages are back") {
			t.Errorf("run = %v, %v", back, lines)
		}
		b.isWhole()
		if s.Host.Package("samba-libs") != before {
			t.Errorf("samba-libs = %s", s.Host.Package("samba-libs"))
		}
	})
}

// TestServiceOfRemovedVolume has a volume on another computer. As long as it can come back, something
// needs NFS.
func TestServiceOfRemovedVolume(t *testing.T) {
	s, b := admin(t)
	if err := s.Engine.CreateVolume("films"); err != nil {
		t.Fatal(err)
	}
	s.Engine.Bind("films", ":/films")
	needs := func(want ...string) {
		t.Helper()
		if item := b.service("rpcbind"); !slices.Equal(item.GetNeededBy(), want) || (item.GetRemoval() != nil) != (len(want) == 0) {
			t.Errorf("rpcbind = %v", item)
		}
	}
	needs("The volume films")
	run := b.must(removeVolume("films"))
	needs("The volume films, which can still come back")
	b.undo(run)
	needs("The volume films")
	b.must(removeVolume("films"))
	b.must(removeKept(b.onlyKept().GetId()))
	needs()
}

// TestUnneededServices checks that the overview knows what can go, and only that.
func TestUnneededServices(t *testing.T) {
	_, b := ready(t)
	unneeded := b.overview().GetServices().GetUnneeded()
	for _, item := range b.services().GetServices() {
		if want := item.GetVerdict() == notNeeded && item.GetRemoval().GetBlocked() == ""; slices.Contains(unneeded, item.GetName()) != want {
			t.Errorf("unneeded = %v, but %s is %v", unneeded, item.GetName(), item.GetVerdict())
		}
	}
	if !slices.Contains(unneeded, "smbd") {
		t.Fatalf("unneeded = %v, want smbd too", unneeded)
	}
	b.must(removeService("smbd"))
	if left := b.overview(); left.GetServices() == nil || slices.Contains(left.GetServices().GetUnneeded(), "smbd") {
		t.Errorf("services = %v after smbd has gone", left.GetServices())
	}
}

// TestServicesOfTheOverview checks that the overview counts the same as the list says.
func TestServicesOfTheOverview(t *testing.T) {
	s, b := ready(t)
	s.Host.Hold("bluez")
	s.Host.FailService("fancontrol.service", true)
	want := &nodekeepv1.ServicesOverview{Failed: []string{"fancontrol"}}
	for _, item := range b.services().GetServices() {
		switch item.GetVerdict() {
		case notNeeded:
			if item.GetRemoval().GetBlocked() == "" {
				want.Unneeded = append(want.Unneeded, item.GetName())
			} else {
				want.UnneededStaying++
			}
		case unknown:
			want.Unknown++
		}
		if item.GetState() == nodekeepv1.ServiceState_SERVICE_STATE_RUNNING {
			want.Running++
		}
		if len(item.GetPorts()) > 0 {
			want.Listening++
		}
	}
	got := b.overview().GetServices()
	slices.Sort(got.GetUnneeded())
	slices.Sort(want.GetUnneeded())
	if want.GetUnneededStaying() == 0 || want.GetUnknown() == 0 || want.GetListening() == 0 || !proto.Equal(got, want) {
		t.Errorf("services = %v, want %v", got, want)
	}
	// Nobody has done it here, and the next look at the health of the node finds it out.
	s.Host.FailService("fancontrol.service", false)
	if err := s.Agent.WatchNode(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := b.overview().GetServices(); len(got.GetFailed()) != 0 || got.GetRunning() != want.GetRunning()+1 {
		t.Errorf("services = %v after all work again", got)
	}
}

// TestServicesWithoutDocker has a node on which nobody can say what the apps need. That says nothing
// against a service.
func TestServicesWithoutDocker(t *testing.T) {
	s, b := ready(t)
	s.Engine.Starting.Store(true)
	for name, want := range map[string]nodekeepv1.ServiceVerdict{
		"smbd": nodekeepv1.ServiceVerdict_SERVICE_VERDICT_UNCHECKED, "ssh": needed,
	} {
		if item := b.service(name); item.GetVerdict() != want || item.GetRemoval() != nil || item.GetPackageUnknown() || item.GetPortsUnknown() {
			t.Errorf("%s = %v, want %v", name, item, want)
		}
	}
	if len(b.service("smbd").GetPorts()) == 0 {
		t.Error("nobody says any more that smbd listens")
	}
	b.refused(removeService("smbd"))
	if got := b.overview().GetServices(); got == nil || len(got.GetUnneeded()) != 0 || got.GetUnknown() == 0 {
		t.Errorf("services = %v, want none that nobody needs", got)
	}
}

// TestLearnServices asks apt ahead, so that nobody waits for it.
func TestLearnServices(t *testing.T) {
	s, b := admin(t)
	status := filepath.Join(s.Host.Root, "var/lib/dpkg/status")
	put(t, status, "1")
	var mu sync.Mutex
	asked := 0
	s.life.onEvent(func(event string) error {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(event, "apt-get --simulate") {
			asked++
			if !strings.HasPrefix(event, "run nice ionice --class idle ") {
				t.Errorf("apt gets in the way of others: %s", event)
			}
		}
		return nil
	})
	learn := func() int {
		t.Helper()
		if err := s.Agent.LearnServices(t.Context()); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		before := asked
		asked = 0
		return before
	}
	if learn() == 0 || learn() != 0 {
		t.Error("the agent does not learn once after its start")
	}
	if b.service("smbd").GetRemoval() == nil || learn() != 0 {
		t.Error("somebody waits for apt")
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(status, later, later); err != nil {
		t.Fatal(err)
	}
	if learn() != 0 {
		t.Error("the agent does not wait until nobody changes the packages any more")
	}
	if learn() == 0 || learn() != 0 {
		t.Error("the agent does not learn after a change of the packages")
	}
}

// TestRemoveServiceIsInterrupted ends the power at each step.
func TestRemoveServiceIsInterrupted(t *testing.T) {
	for title, at := range map[string]func(s *Stack) moment{
		"before the packages are kept": func(*Stack) moment { return before("run dpkg-repack") },
		"while the packages are kept":  func(*Stack) moment { return after(before("run dpkg-repack")) },
		"before it stops":              func(*Stack) moment { return before("run systemctl stop") },
		"before it is removed":         func(*Stack) moment { return before("run dpkg --remove") },
		"while it is removed": func(s *Stack) moment {
			return with(before("run dpkg --remove"), func() { s.Host.BreakPackage("samba"); s.Host.BreakPackage("samba-libs") })
		},
		"after it is removed": func(*Stack) moment { return after(before("run dpkg --remove")) },
		"at the test":         func(*Stack) moment { return after(before("run systemctl reset-failed smbd.service")) },
	} {
		t.Run(title, func(t *testing.T) {
			s, b := ready(t)
			id := b.killDuring(removeService("smbd"), at(s))
			b.restart(nil)
			b.repaired(id)
			b.isWhole()
			b.must(removeService("smbd"))
		})
	}
}

// TestRestoreServiceIsInterrupted ends the power while a service comes back.
func TestRestoreServiceIsInterrupted(t *testing.T) {
	for title, at := range map[string]moment{
		"before it is installed":    before("run apt-get", " install "),
		"after it is installed":     after(before("run apt-get", " install ")),
		"before it starts":          before("run systemctl enable", "smbd"),
		"after it has been started": after(before("run systemctl start", "smbd")),
		"before the marks of apt":   before("run apt-mark auto"),
	} {
		t.Run(title, func(t *testing.T) {
			_, b := ready(t)
			run := b.must(removeService("smbd"))
			id := b.killDuring(undo(run), at)
			b.restart(nil)
			b.repaired(id)
			b.isWhole()
		})
	}
}

// TestKeptService has a directory that somebody has damaged, and one that is too old.
func TestKeptService(t *testing.T) {
	s, b := ready(t)
	run := b.must(removeService("smbd"))
	dir := filepath.Join(s.dir, "state", "copies", b.services().GetRemoved()[0].GetKeptId())
	files, err := filepath.Glob(filepath.Join(dir, "samba_*.deb"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files = %v, %v", files, err)
	}
	if err := os.WriteFile(files[0], []byte("else"), 0o600); err != nil {
		t.Fatal(err)
	}
	fetched := false
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "run apt-get") && strings.Contains(event, ".deb") {
			t.Errorf("a damaged file is installed: %s", event)
		}
		fetched = fetched || strings.HasPrefix(event, "run apt-get") && strings.Contains(event+" ", " samba ")
		return nil
	})
	b.undo(run)
	s.life.onEvent(nil)
	if !fetched {
		t.Error("the packages do not come from Debian")
	}

	run = b.must(removeService("smbd"))
	dir = filepath.Join(s.dir, "state", "copies", b.services().GetRemoved()[0].GetKeptId())
	old := time.Now().AddDate(0, 0, -31)
	if err := errors.Join(os.Chtimes(dir, old, old), agent.RemoveOldCopies(filepath.Join(s.dir, "state"))); err != nil {
		t.Fatal(err)
	}
	if removed := b.services().GetRemoved(); len(removed) != 0 {
		t.Errorf("removed = %v", removed)
	}
	if text := b.refused(undo(run)); !strings.Contains(text, "not there any more") {
		t.Errorf("refusal = %s", text)
	}
}
