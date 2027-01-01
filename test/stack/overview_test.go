package stack

import (
	"slices"
	"testing"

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
		all.GetBackups() == nil || all.GetAutomation().GetJobs() == 0 || all.GetStorage().GetTotalBytes() == 0 || all.GetNode().GetHostName() == "" {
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
	if devices := b.overview().GetPeople().GetNewDevices(); len(devices) != 1 || devices[0].GetBrowser() != "Safari on iPhone" || !devices[0].GetPerson().GetOwn() {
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

func TestOverviewOfTheNode(t *testing.T) {
	s, b := admin(t)
	s.Host.SetSpace("/", 100<<30, 8<<30)
	storage := b.overview().GetStorage()
	if storage.GetPath() != "/" || storage.GetUsedBytes() != 92<<30 || storage.RemovableBytes == nil ||
		!slices.ContainsFunc(storage.GetProblems(), func(p *nodekeepv1.HealthProblem) bool {
			return p.GetKind() == nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FULL
		}) {
		t.Errorf("storage = %v, want a full disk and what a clean-up frees", storage)
	}
	if slices.ContainsFunc(b.overview().GetNode().GetProblems(), func(p *nodekeepv1.HealthProblem) bool {
		return p.GetKind() == nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FULL
	}) {
		t.Error("the full disk is a problem of the node too")
	}
}
