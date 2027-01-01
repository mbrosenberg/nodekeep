package stack

import (
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func (b *browser) overview() *nodekeepv1.GetOverviewResponse {
	b.Helper()
	response, err := b.api.GetOverview(b.Context(), connect.NewRequest(&nodekeepv1.GetOverviewRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func overviewOf(list []*nodekeepv1.WorkloadOverview, name string) *nodekeepv1.WorkloadOverview {
	i := slices.IndexFunc(list, func(item *nodekeepv1.WorkloadOverview) bool { return item.GetName() == name })
	if i < 0 {
		return nil
	}
	return list[i]
}

func TestOverview(t *testing.T) {
	s, b := admin(t)
	all := b.overview()
	if all.GetCheckTime() == nil || all.GetNetwork().GetAddresses() == 0 || all.GetPeople().GetPeople() != 2 || all.GetSecrets().GetSecrets() == 0 || all.GetSecurity().GetTotals() == nil ||
		all.GetBackups() == nil || all.GetAutomation().GetJobs() == 0 || len(all.GetStorage().GetMounts()) == 0 || all.GetNode().GetHostName() == "" || all.GetNode().GetWithoutDocker() {
		t.Errorf("overview = %v, want something about each area", all)
	}
	if photos := overviewOf(all.GetApps().GetApps(), "photos"); !photos.GetRuns() || photos.GetStopped() || photos.GetProblem() != "" {
		t.Errorf("photos = %v, want that it runs", photos)
	}

	// What a change is about is looked at again, and only that.
	asked := s.People.Asked()
	b.must(stop("photos", ""))
	photos := overviewOf(b.overview().GetApps().GetApps(), "photos")
	if photos.GetRuns() || !photos.GetStopped() || !photos.GetStoppedByUser() {
		t.Errorf("photos = %v, want that the user has stopped it", photos)
	}
	if now := s.People.Asked(); now != asked {
		t.Errorf("Pocket ID was asked %d times more, want none", now-asked)
	}
}

func TestOverviewOfPeople(t *testing.T) {
	s, b := admin(t)
	people := b.overview().GetPeople()
	if mine := people.GetWithOnePasskey(); len(mine) != 2 || !mine[0].GetOwn() || mine[1].GetOwn() || len(people.GetNewDevices()) != 0 {
		t.Errorf("people = %v, want that Alex and Sam have one passkey each", people)
	}
	signInFrom(t, s, fake.Alex, "203.0.113.24", safari)
	if devices := b.overview().GetPeople().GetNewDevices(); len(devices) != 1 || devices[0].GetDevice().GetBrowser() != "Safari on iPhone" ||
		devices[0].GetDevice().GetAddress() != "203.0.113.24" || devices[0].GetDevice().GetOrigin() != nodekeepv1.Origin_ORIGIN_INTERNET || devices[0].GetDevice().GetSignInTime() == nil || !devices[0].GetPerson().GetOwn() {
		t.Errorf("new devices = %v, want the one of Alex", devices)
	}

	// The others are there, although nobody knows now who the people are.
	signInFrom(t, s, fake.Sam, "192.168.1.9", firefox)
	s.People.SetAway(true)
	if all := b.overview(); all.GetPeople() != nil || all.GetApps() == nil || all.GetNode() == nil {
		t.Errorf("overview = %v, want everything except for the people", all)
	}
	s.People.SetAway(false)
	if b.overview().GetPeople() == nil {
		t.Error("the people are not there again")
	}
}

func isFull(storage *nodekeepv1.StorageOverview) bool {
	return slices.ContainsFunc(storage.GetProblems(), func(p *nodekeepv1.HealthProblem) bool {
		return p.GetKind() == nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FULL
	})
}

func TestOverviewOfTheNode(t *testing.T) {
	s, b := admin(t)
	s.Host.SetSpace("/", 100<<30, 8<<30)
	storage := b.overview().GetStorage()
	system := slices.IndexFunc(storage.GetMounts(), func(m *nodekeepv1.DiskMount) bool { return m.GetPath() == "/" })
	if system < 0 || storage.GetMounts()[system].GetUsedBytes() != 92<<30 || storage.RemovableBytes == nil || !isFull(storage) {
		t.Errorf("storage = %v, want a full disk and what a clean-up frees", storage)
	}
	if slices.ContainsFunc(b.overview().GetNode().GetProblems(), func(p *nodekeepv1.HealthProblem) bool {
		return p.GetKind() == nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FULL
	}) {
		t.Error("the full disk is a problem of the node too")
	}
}

// TestOverviewOfNewProblem has a disk that gets full while the overview still remembers how it was. The
// look at the node finds that first, and the storage knows it with the next answer.
func TestOverviewOfNewProblem(t *testing.T) {
	s, b := admin(t)
	if isFull(b.overview().GetStorage()) {
		t.Fatal("the disk is full already")
	}
	s.Host.SetSpace("/", 100<<30, 8<<30)
	b.must(stop("photos", "photos-web"))
	b.overview()
	if storage := b.overview().GetStorage(); !isFull(storage) {
		t.Errorf("storage = %v, want a full disk", storage)
	}
}

// TestOverviewWithoutDocker checks that what the agent knows without Docker is still there. A full
// disk can be the reason why Docker does not answer.
func TestOverviewWithoutDocker(t *testing.T) {
	s, b := admin(t)
	s.Host.SetSpace("/", 100<<30, 8<<30)
	s.Host.FailService("smbd.service", true)
	s.Engine.Starting.Store(true)
	all := b.overview()
	if all.GetApps() != nil || !all.GetNode().GetWithoutDocker() || len(all.GetNode().GetBrokenServices()) != 0 || len(all.GetNode().GetProblems()) == 0 {
		t.Errorf("apps = %v, node = %v, want the problems of the node, and that Docker does not answer", all.GetApps(), all.GetNode())
	}
	if storage := all.GetStorage(); !isFull(storage) || storage.RemovableBytes != nil {
		t.Errorf("storage = %v, want a full disk, and nothing about a clean-up", storage)
	}
}

// TestOverviewWithSlowDocker has a node on which Docker needs too long to say what a clean-up frees.
func TestOverviewWithSlowDocker(t *testing.T) {
	s, b := admin(t)
	s.Host.SetSpace("/", 100<<30, 8<<30)
	s.Engine.Sizeless.Store(true)
	all := b.overview()
	if storage := all.GetStorage(); !isFull(storage) || storage.RemovableBytes != nil || all.GetApps() == nil || all.GetNode() == nil {
		t.Errorf("overview = %v, want everything except for what a clean-up frees", all)
	}
	// Nobody asks Docker for it again at once.
	began := time.Now()
	if b.overview().GetStorage() == nil || time.Since(began) > 3*time.Second {
		t.Errorf("the second answer took %v", time.Since(began))
	}
}

// TestOverviewOfBackups checks that what Nodekeep saves before a change does not count as the
// backup of all apps.
func TestOverviewOfBackups(t *testing.T) {
	_, b, _ := withBackups(t)
	edit := func(from, to string) {
		app := b.app("photos")
		b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: strings.Replace(app.GetCompose(), from, to, 1)}}})
	}
	edit("photos:2.4.0", "photos:2.5.0")
	if backups := b.overview().GetBackups(); backups.GetApps() != 0 || backups.GetLastTime() != nil || !slices.Contains(backups.GetMissing(), "Photos") {
		t.Errorf("backups = %v, want none from before the first one", backups)
	}

	b.must(backUp())
	first := b.saved("photos")[0].GetCreateTime().AsTime()
	if recipes := b.saved("recipes")[0].GetCreateTime().AsTime(); recipes.Before(first) {
		first = recipes
	}
	b.must(backUp("recipes"))
	edit("photos:2.5.0", "photos:2.4.0")
	if !b.saved("photos")[0].GetBeforeChange() {
		t.Fatal("there is no backup from before the change")
	}
	if backups := b.overview().GetBackups(); backups.GetApps() != 2 || !backups.GetLastTime().AsTime().Equal(first) || len(backups.GetMissing()) != 0 {
		t.Errorf("backups = %v, want those of 2 apps from %v", backups, first)
	}
}
