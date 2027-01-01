package stack

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	healthy = `{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":5,"raw":{"value":%d,"string":"%[1]d"}}]}}`
	failing = `{"smart_status":{"passed":false},"ata_smart_attributes":{"table":[{"id":5,"raw":{"value":214,"string":"214"}}]}}`
)

// problems returns what the overview says is wrong with the disks and the rest of the node.
func (b *browser) problems() []*nodekeepv1.HealthProblem {
	b.Helper()
	overview := b.overview()
	return slices.Concat(overview.GetStorage().GetProblems(), overview.GetNode().GetProblems())
}

func (b *browser) health() (titles []string) {
	b.Helper()
	for _, problem := range b.problems() {
		titles = append(titles, problem.GetTitle())
	}
	return titles
}

func (b *browser) disk(title string) *nodekeepv1.Disk {
	b.Helper()
	response, err := b.api.GetStorage(b.Context(), connect.NewRequest(&nodekeepv1.GetStorageRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, disk := range response.Msg.GetDisks() {
		if slices.ContainsFunc(disk.GetMounts(), func(m *nodekeepv1.DiskMount) bool { return m.GetPath() == title }) {
			return disk
		}
	}
	b.Fatalf("no disk has %s", title)
	return nil
}

// withMessages returns a node with messages, on which every service works.
func withMessages(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s, b := admin(t)
	s.Host.FailService("smbd.service", false)
	s.Host.FailService("fancontrol.service", false)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic}, ""))
	s.Engine.Settle()
	s.Internet.Messages()
	s.told(b)
	return s, b
}

// aDayLater lets the agent believe that it has asked the disks a day ago.
func (s *Stack) aDayLater(b *browser) {
	b.Helper()
	disks, err := store.OptionalFact[[]map[string]any](b.Context(), s.Store, "disks", "@node")
	if err != nil {
		b.Fatal(err)
	}
	for _, disk := range disks {
		delete(disk, "asked")
	}
	if err := s.Store.SaveFact(b.Context(), "disks", "@node", disks); err != nil {
		b.Fatal(err)
	}
	if err := s.Agent.WatchDisks(b.Context()); err != nil {
		b.Fatal(err)
	}
}

// restart ends the agent, and starts another one.
func (s *Stack) restart(t *testing.T) {
	t.Helper()
	s.life.kill()
	if err := s.startAgent(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
}

// remembered changes something that the agent keeps about the node.
func (s *Stack) remembered(t *testing.T, kind string, change func(fact map[string]any)) {
	t.Helper()
	fact, err := store.OptionalFact[map[string]any](t.Context(), s.Store, kind, "@node")
	if err != nil {
		t.Fatal(err)
	}
	change(fact)
	if err := s.Store.SaveFact(t.Context(), kind, "@node", fact); err != nil {
		t.Fatal(err)
	}
}

func (s *Stack) expect(b *browser, want ...string) {
	b.Helper()
	if got := s.told(b); !slices.Equal(got, want) {
		b.Errorf("the phone has %q, want %q", got, want)
	}
	if got := s.told(b); len(got) != 0 {
		b.Errorf("the phone has %q again", got)
	}
}

func TestDiskThatFails(t *testing.T) {
	s, b := withMessages(t)
	if err := s.Host.AddMedia(); err != nil {
		t.Fatal(err)
	}
	s.Host.SetSmart(fake.Media, fmt.Sprintf(healthy, 3))
	s.aDayLater(b)
	s.expect(b)
	if got := b.health(); len(got) != 0 {
		t.Errorf("problems = %q", got)
	}

	// Once a day is enough.
	s.Host.SetSmart(fake.Media, fmt.Sprintf(healthy, 8))
	if err := s.Agent.WatchDisks(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.expect(b)
	s.aDayLater(b)
	s.expect(b, "The disk “Media” has new damaged sectors")
	if disk := b.disk("/srv/media"); disk.GetHealth() != nodekeepv1.DiskHealth_DISK_HEALTH_WEAK || disk.GetDamagedSectors() != 8 || !strings.HasPrefix(disk.GetProblem(), "It has 8 damaged sectors now, and had 3 on ") {
		t.Errorf("disk = %v", disk)
	}

	// The page asks the disk at once, and one that fails is worse than one that is weak.
	s.Host.SetSmart(fake.Media, failing)
	if disk := b.disk("/srv/media"); disk.GetHealth() != nodekeepv1.DiskHealth_DISK_HEALTH_FAILING || disk.GetProblem() != "It reports 214 damaged sectors." {
		t.Errorf("disk = %v", disk)
	}
	s.expect(b, "The disk “Media” is about to fail")
	if got := b.health(); !slices.Equal(got, []string{"The disk “Media” is about to fail"}) {
		t.Errorf("problems = %q", got)
	}

	// A disk that sleeps, and an agent that starts again, forget nothing.
	before := b.disk("/srv/media").GetHealthTime().AsTime()
	s.Host.SetSmart(fake.Media, "")
	if disk := b.disk("/srv/media"); disk.GetHealth() != nodekeepv1.DiskHealth_DISK_HEALTH_FAILING || !disk.GetHealthTime().AsTime().Equal(before) {
		t.Errorf("a disk that sleeps: %v", disk)
	}
	s.restart(t)
	s.expect(b)
	if got := b.health(); len(got) != 1 {
		t.Errorf("problems = %q", got)
	}

	// A value recovers, but the disk still has new damaged sectors. That is neither good nor news.
	s.Host.SetSmart(fake.Media, fmt.Sprintf(healthy, 214))
	if disk := b.disk("/srv/media"); disk.GetHealth() != nodekeepv1.DiskHealth_DISK_HEALTH_WEAK {
		t.Errorf("disk = %v", disk)
	}
	s.expect(b)
	s.Host.SetSmart(fake.Media, failing)
	b.disk("/srv/media")
	s.expect(b, "The disk “Media” is about to fail")

	// Somebody has replaced it.
	s.Host.SetSmart(fake.Media, fmt.Sprintf(healthy, 0))
	b.disk("/srv/media")
	s.expect(b, "Solved: the disk “Media” is good again", "Solved: the disk “Media” has no new damaged sectors")
}

func TestWornDisk(t *testing.T) {
	s, b := withMessages(t)
	if err := s.Host.AddMedia(); err != nil {
		t.Fatal(err)
	}
	const worn = `{"smart_status":{"passed":true},"nvme_smart_health_information_log":{"percentage_used":%d,"media_errors":%d}}`
	for _, step := range []struct {
		answer   string
		messages []string
		notes    int
	}{
		{fmt.Sprintf(worn, 89, 0), nil, 0},
		{fmt.Sprintf(worn, 92, 0), []string{"The disk “Media” is nearly worn out"}, 1},
		{fmt.Sprintf(worn, 92, 4), []string{"The disk “Media” has new damaged sectors"}, 1}, // Both are in one note.
		{fmt.Sprintf(worn, 92, 0), []string{"Solved: the disk “Media” has no new damaged sectors"}, 1},
		{failing, []string{"The disk “Media” is about to fail"}, 1},
		{fmt.Sprintf(worn, 92, 0), nil, 1},
	} {
		s.Host.SetSmart(fake.Media, step.answer)
		b.disk("/srv/media")
		s.expect(b, step.messages...)
		if got := b.health(); len(got) != step.notes {
			t.Errorf("after %s: %q", step.answer, got)
		}
	}
}

func TestFullDisks(t *testing.T) {
	s, b := withMessages(t)
	if err := s.Host.AddMedia(); err != nil {
		t.Fatal(err)
	}
	s.aDayLater(b)
	// An earlier release has told of the first one, with this key.
	if err := s.Store.SaveFact(t.Context(), "told", "@node", map[string]any{"problems": map[string]any{"disk": map[string]string{"kind": "disk"}}, "jobs": map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	s.Host.SetSpace("/", 100<<30, 8<<30)
	s.expect(b)
	if got := b.health(); !slices.Equal(got, []string{"The system disk is nearly full"}) {
		t.Errorf("problems = %q", got)
	}

	if err := s.Host.Write("proc/self/mounts", "/dev/mmcblk0p2 / ext4 rw 0 0\n/dev/sdb1 /srv/media ext4 rw 0 0\n/dev/loop0 /snap/core squashfs ro 0 0\n"); err != nil {
		t.Fatal(err)
	}
	s.Host.SetSpace("/snap/core", 100, 0)
	s.Host.SetSpace("/srv/media", 1000<<30, 90<<30)
	s.expect(b, "The disk “Media” is nearly full")

	// It stays until there is clearly more space.
	s.Host.SetSpace("/srv/media", 1000<<30, 130<<30)
	s.expect(b)
	if got := b.health(); len(got) != 2 {
		t.Errorf("problems = %q", got)
	}

	// A disk that is not mounted now is neither full nor empty.
	if err := s.Host.Write("proc/self/mounts", "/dev/mmcblk0p2 / ext4 rw 0 0\n"); err != nil {
		t.Fatal(err)
	}
	s.expect(b)
	if err := s.Host.Write("proc/self/mounts", "/dev/mmcblk0p2 / ext4 rw 0 0\n/dev/sdb1 /srv/media ext4 rw 0 0\n"); err != nil {
		t.Fatal(err)
	}
	s.expect(b)
	s.Host.SetSpace("/srv/media", 1000<<30, 200<<30)
	s.Host.SetSpace("/", 100<<30, 50<<30)
	s.expect(b, "Solved: the disk “Media” has enough space again")
	if got := b.health(); len(got) != 0 {
		t.Errorf("problems = %q", got)
	}
}

func TestStrainedNode(t *testing.T) {
	s, b := withMessages(t)
	s.Host.FailService("smbd.service", true)
	if got := s.look(b); len(got) != 1 || got[0].Title != "The service smbd has failed" || got[0].Link != s.page("/nodes/services?open=smbd") {
		t.Errorf("the phone has %+v", got)
	}
	s.Host.FailService("fancontrol.service", true)
	s.expect(b, "2 services have failed")
	s.Host.FailService("smbd.service", false)
	s.expect(b)
	if got := b.health(); !slices.Equal(got, []string{"The service fancontrol has failed"}) {
		t.Errorf("problems = %q", got)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ControlService{ControlService: &nodekeepv1.ControlService{Name: "fancontrol", Action: nodekeepv1.ServiceAction_SERVICE_ACTION_RESTART}}})
	s.expect(b, "Solved: all services work again")

	// Low voltage lasts only for a moment, which is over when somebody looks. So its end is not
	// certain at once.
	s.Host.Say("hwmon hwmon1: Undervoltage detected!")
	s.expect(b, "The power supply is too weak")
	s.expect(b)
	if got := b.health(); !slices.Equal(got, []string{"The power supply is too weak"}) {
		t.Errorf("problems = %q", got)
	}

	// Without messages, the Overview still knows when it is over.
	b.must(setMessages(&nodekeepv1.MessageSettings{}, ""))
	s.Host.ForgetKernelLog()
	s.remembered(t, "health", func(fact map[string]any) { fact["lately"] = time.Now().Add(-25 * time.Hour) })
	for range 2 {
		s.restart(t)
		if got := b.health(); len(got) != 0 {
			t.Errorf("problems = %q", got)
		}
	}
}

func TestNoMemoryLeft(t *testing.T) {
	s, b := withMessages(t)
	kill := func(container, program string) {
		t.Helper()
		if err := s.Host.Kill(container, program); err != nil {
			t.Fatal(err)
		}
	}
	anHourLater := func() {
		t.Helper()
		s.remembered(t, "told", func(fact map[string]any) { fact["kills"].(map[string]any)["at"] = time.Now().Add(-61 * time.Minute) })
	}
	kill("photos-web", "python3")
	kill("photos-web", "python3")
	s.expect(b, "No memory was left for Photos")

	// More of them within an hour are one message.
	kill("photos-web", "python3")
	s.expect(b)
	kill("recipes-web", "node")
	s.expect(b)
	anHourLater()
	s.expect(b, "No memory was left for Photos and Recipes")

	// The node counts from the beginning after a restart. What it has seen before is not lost.
	kill("recipes-web", "node")
	s.expect(b)
	boot := func(id string) {
		t.Helper()
		if err := s.Host.Boot(id); err != nil {
			t.Fatal(err)
		}
		s.restart(t)
	}
	boot("2")
	s.expect(b)
	anHourLater()
	s.expect(b, "No memory was left for Recipes")

	// It stops before anybody can look, or before the message has arrived.
	anHourLater()
	kill("photos-web", "python3")
	boot("3")
	s.Internet.Silent = true
	s.told(b)
	boot("4")
	s.Internet.Silent = false
	s.expect(b, "No memory was left for Photos")
	boot("5")
	anHourLater()
	s.expect(b)

	// Docker starts later than the agent, and only Docker knows the names of the containers.
	kill("recipes-web", "node")
	boot("6")
	s.Engine.Starting.Store(true)
	if err := s.Agent.WatchNode(t.Context()); err == nil {
		t.Error("the agent knows what the kernel has stopped without Docker")
	}
	if got := s.Internet.Messages(); !slices.Equal(got, []string{"Docker does not answer"}) {
		t.Errorf("the phone has %q", got)
	}
	s.Engine.Starting.Store(false)
	s.expect(b, "Docker answers again", "No memory was left for Recipes")
}

func TestAttackedWithoutPatch(t *testing.T) {
	s, b := withMessages(t)
	muted := &nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"hardware", "problems", "jobs", "release", "updates"}}
	b.must(setMessages(muted, ""))
	s.tick(b, "scan")
	s.Engine.Settle()
	s.Internet.Messages()
	if got := s.told(b); len(got) != 1 || !strings.HasSuffix(got[0], "with a patch") {
		t.Fatalf("the phone has %q", got)
	}

	// Somebody uses two of them now. One is accepted, and no message is about it.
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptVulnerability{AcceptVulnerability: &nodekeepv1.AcceptVulnerability{
		Id: "CVE-2099-0801", Targets: []string{"@node"}, Reason: "Nobody sorts files of others here.", UntilTime: timestamppb.New(time.Now().AddDate(0, 0, 30)),
	}}})
	s.Internet.Attacked = append(s.Internet.Attacked, "CVE-2099-0801", "CVE-2099-0901")
	for _, list := range []string{"known.json", "likely.csv.gz"} { // They are news only once a day.
		if err := os.Remove(filepath.Join(s.dir, "scanner", list)); err != nil {
			t.Fatal(err)
		}
	}
	s.overdue(t, 25*time.Hour, "scan")
	s.tick(b, "scan")

	// What does not arrive comes later.
	s.Internet.Silent = true
	if s.told(b); b.messages().GetProblem() == "" {
		t.Error("nobody knows that a message has not arrived")
	}
	s.Internet.Silent = false
	s.restart(t) // Another agent does not wait before it tries again.
	s.expect(b, "1 vulnerability is attacked, and has no patch yet")
	s.overdue(t, 25*time.Hour, "scan")
	s.tick(b, "scan")
	s.expect(b)
}
