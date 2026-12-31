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

func (b *browser) health() (titles []string) {
	b.Helper()
	response, err := b.api.GetHealth(b.Context(), connect.NewRequest(&nodekeepv1.GetHealthRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, problem := range response.Msg.GetProblems() {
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
	s.Host.AddMedia()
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
	s.life.kill()
	if err := s.startAgent(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	s.expect(b)
	if got := b.health(); len(got) != 1 {
		t.Errorf("problems = %q", got)
	}

	// Somebody has replaced it.
	s.Host.SetSmart(fake.Media, fmt.Sprintf(healthy, 0))
	b.disk("/srv/media")
	s.expect(b, "Solved: the disk “Media” is good again")
}

func TestFullDisks(t *testing.T) {
	s, b := withMessages(t)
	s.Host.AddMedia()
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
	s.expect(b, "The service smbd has failed")
	s.Host.FailService("fancontrol.service", true)
	s.expect(b, "2 services have failed")
	s.Host.FailService("smbd.service", false)
	s.expect(b)
	if got := b.health(); !slices.Equal(got, []string{"The service fancontrol has failed"}) {
		t.Errorf("problems = %q", got)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_ControlService{ControlService: &nodekeepv1.ControlService{Name: "fancontrol", Action: nodekeepv1.ServiceAction_SERVICE_ACTION_RESTART}}})
	s.expect(b, "Solved: all services work again")

	// Low voltage lasts only for moments, so its end is not certain at once.
	const alarm = "sys/class/hwmon/hwmon1/in0_lcrit_alarm"
	if err := s.Host.Write(alarm, "1\n"); err != nil {
		t.Fatal(err)
	}
	s.expect(b, "The power supply is too weak")
	if err := s.Host.Write(alarm, "0\n"); err != nil {
		t.Fatal(err)
	}
	s.expect(b)
	if got := b.health(); !slices.Equal(got, []string{"The power supply is too weak"}) {
		t.Errorf("problems = %q", got)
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
	kill("photos-web", "python3")
	kill("photos-web", "python3")
	s.expect(b, "No memory was left for Photos")

	// More of them within an hour are one message.
	kill("photos-web", "python3")
	s.expect(b)
	kill("recipes-web", "node")
	s.expect(b)
	known, err := store.OptionalFact[map[string]any](t.Context(), s.Store, "told", "@node")
	if err != nil {
		t.Fatal(err)
	}
	known["kills"].(map[string]any)["at"] = time.Now().Add(-61 * time.Minute)
	if err := s.Store.SaveFact(t.Context(), "told", "@node", known); err != nil {
		t.Fatal(err)
	}
	s.expect(b, "No memory was left for Photos and Recipes")

	// The node counts from the beginning after a restart.
	if err := s.Host.Write("proc/sys/kernel/random/boot_id", "another\n"); err != nil {
		t.Fatal(err)
	}
	if err := s.Host.Write("proc/vmstat", "oom_kill 0\n"); err != nil {
		t.Fatal(err)
	}
	s.expect(b)
}

func TestAttackedWithoutPatch(t *testing.T) {
	s, b := withMessages(t)
	muted := &nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"hardware", "problems", "jobs", "release"}}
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
	s.life.kill() // Another agent does not wait before it tries again.
	if err := s.startAgent(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	s.expect(b, "1 vulnerability is attacked, and has no patch yet")
	s.overdue(t, 25*time.Hour, "scan")
	s.tick(b, "scan")
	s.expect(b)
}
