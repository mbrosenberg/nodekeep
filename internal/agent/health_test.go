package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// strained is a node whose files say how it does.
type strained struct {
	*testing.T
	*service
	root string
	now  time.Time
}

func newStrained(t *testing.T) *strained {
	root := t.TempDir()
	n := &strained{t, &service{Options: Options{
		System: &system.System{Root: root}, Host: host.At(root), HoldTime: 3 * time.Minute, StrainTime: 10 * time.Minute,
	}}, root, time.Now()}
	n.health.recall(&lastLook{})
	return n
}

func (n *strained) write(name, content string) {
	n.Helper()
	path := filepath.Join(n.root, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		n.Fatal(err)
	}
}

// after looks at the node again after a while.
func (n *strained) after(pause time.Duration, look func(*look)) *ailment {
	n.now = n.now.Add(pause)
	l := newLook(&n.health, n.now)
	look(&l)
	l.end()
	n.health.last = n.health.toRemember(n.now, n.HoldTime)
	if len(l.found) == 0 {
		return nil
	}
	return &l.found[0]
}

// restart ends the agent, and starts it again.
func (n *strained) restart() {
	last := n.health.last
	n.health = health{}
	n.health.recall(last)
}

func TestHeat(t *testing.T) {
	n := newStrained(t)
	degrees := func(value int) {
		n.write("sys/class/thermal/thermal_zone0/type", "cpu-thermal")
		n.write("sys/class/thermal/thermal_zone0/temp", fmt.Sprint(value*1000))
	}
	throttled := false
	heat := func(l *look) { n.lookAtHeat(l, throttled) }
	degrees(85)
	began := n.now
	if n.after(0, heat) != nil || n.after(9*time.Minute, heat) != nil {
		t.Error("a moment of work counts as heat")
	}
	degrees(79)
	n.after(time.Minute, heat)
	degrees(85)
	if n.after(time.Minute, heat) != nil || n.after(9*time.Minute, heat) != nil {
		t.Error("the time from before the break counts")
	}
	began = began.Add(11 * time.Minute)
	found := n.after(time.Minute, heat)
	if found == nil || found.message.Title != "The node is too hot" || !strings.Contains(found.message.Text, "85 °C") || !found.Since.Equal(began) {
		t.Fatalf("after 10 minutes: %+v", found)
	}
	if got := found.solved(began.Add(14 * time.Minute)); got.Title != "Solved: the node is cool again" || got.Text != "It was above 80 °C for 14 minutes." {
		t.Errorf("solved = %+v", got)
	}
	degrees(77)
	if n.after(time.Minute, heat) == nil {
		t.Error("it is over although the node is hardly cooler")
	}
	n.restart()
	if n.after(time.Minute, heat) == nil {
		t.Error("the restart of the agent has cooled the node")
	}
	degrees(70)
	if found := n.after(time.Minute, heat); found != nil || !n.health.good[keyHeat] {
		t.Errorf("a cool node: %+v", found)
	}

	// Then it takes as long as the first time.
	degrees(77)
	if n.after(time.Hour, heat) != nil {
		t.Error("a node that was hot once is hot sooner")
	}

	// A processor can be slower although it says nothing about its temperature.
	n, throttled = newStrained(t), true
	n.after(0, heat)
	if found := n.after(10*time.Minute, heat); found == nil || !strings.Contains(found.message.Text, "slower") {
		t.Errorf("a slow processor: %+v", found)
	}
	throttled = false
	if n = newStrained(t); n.after(0, heat) != nil || !n.health.unsure[keyHeat] {
		t.Error("the temperature is known without a sensor")
	}
}

func TestMemory(t *testing.T) {
	n := newStrained(t)
	memory := func(total, available int) func(*look) {
		n.write("proc/meminfo", fmt.Sprintf("MemTotal: %d kB\nMemAvailable: %d kB\n", total<<10, available<<10))
		return func(l *look) {
			if err := n.lookAtMemory(l); err != nil {
				t.Error(err)
			}
		}
	}
	if n.after(0, memory(2000, 150)) != nil || n.after(9*time.Minute, memory(2000, 150)) != nil {
		t.Error("a short time counts")
	}
	if found := n.after(time.Minute, memory(2000, 150)); found == nil || !strings.Contains(found.message.Text, "150 MB of 2.0 GB are free") {
		t.Errorf("after 10 minutes: %+v", found)
	}
	if n.after(time.Minute, memory(2000, 250)) == nil {
		t.Error("it is over although hardly more is free")
	}
	if n.after(time.Minute, memory(2000, 400)) != nil {
		t.Error("it goes on although there is enough")
	}
	// A tenth of a large memory is more than a node needs.
	n.after(0, memory(160_000, 4000))
	if n.after(time.Hour, memory(160_000, 4000)) != nil {
		t.Error("4 GB count as too little")
	}
	n.write("proc/meminfo", "")
	l := newLook(&n.health, n.now)
	if err := n.lookAtMemory(&l); err == nil || !l.unsure[keyMemory] {
		t.Error("the memory is known although nobody can read it")
	}
}

func TestPower(t *testing.T) {
	n := newStrained(t)
	// dips are when the voltage was too low, before now.
	dips := func(before ...time.Duration) func(*look) {
		return func(l *look) {
			var at []time.Time
			for _, long := range before {
				at = append(at, l.now.Add(-long))
			}
			n.lookAtPower(l, at)
		}
	}
	if n.after(0, dips(2*time.Second, 0)) != nil || n.after(time.Minute, dips()) != nil {
		t.Error("a moment counts")
	}
	if n.after(2*time.Hour, dips(0)) != nil {
		t.Error("two moments that are far apart count")
	}
	// Those are over before somebody looks.
	if n.after(10*time.Minute, dips(6*time.Minute, 5*time.Minute)) == nil || n.after(23*time.Hour, dips()) == nil {
		t.Error("the power supply is still the same")
	}
	if n.after(time.Hour, dips()) != nil || !n.health.good[keyPower] {
		t.Error("it is still too weak after a day without a problem")
	}
	n.restart()
	if n.after(0, dips()) != nil || n.after(time.Minute, dips(0)) != nil {
		t.Error("a problem that is over comes back")
	}

	// A restart does not begin the day anew.
	n.after(5*time.Minute, dips(0))
	n.restart()
	if n.after(22*time.Hour, dips()) == nil || n.after(2*time.Hour, dips()) != nil {
		t.Error("the restart of the agent has changed something")
	}
	// The first look finds in the log what has happened before.
	n = newStrained(t)
	if n.after(0, dips(5*time.Hour, 5*time.Hour-10*time.Minute, time.Hour)) == nil {
		t.Error("what was before the start of the agent does not count")
	}
}

func TestKnownDisk(t *testing.T) {
	start := time.Date(2027, 5, 3, 12, 0, 0, 0, time.Local)
	number := func(value uint64) *uint64 { return &value }
	good, worn := true, 91
	disk := knownDisk{ID: "a"}
	reads := func(day int, damaged *uint64) (nodekeepv1.DiskHealth, string) {
		now := start.AddDate(0, 0, day)
		disk.learn(system.Disk{Model: "Example", Answered: true, Condition: system.Condition{Healthy: &good, Damaged: damaged}, Mounts: []system.Mount{{Path: "/srv/media"}}}, now)
		return disk.state()
	}
	const fine, weak = nodekeepv1.DiskHealth_DISK_HEALTH_GOOD, nodekeepv1.DiskHealth_DISK_HEALTH_WEAK
	for _, test := range []struct {
		day     int
		damaged uint64
		want    nodekeepv1.DiskHealth
		reason  string
	}{
		{0, 3, fine, ""}, // Nobody knows how old they are.
		{1, 3, fine, ""},
		{2, 5, weak, "It has 5 damaged sectors now, and had 3 on 4 May 2027."},
		{3, 5, weak, "It has 5 damaged sectors now, and had 3 on 4 May 2027."},
		{20, 9, weak, "It has 9 damaged sectors now, and had 3 on 4 May 2027."},
		{49, 9, weak, "It has 9 damaged sectors now, and had 3 on 4 May 2027."},
		{50, 9, fine, ""}, // 30 days without a new one.
		{60, 10, weak, "It has 10 damaged sectors now, and had 9 on 22 June 2027."},
		{61, 8, fine, ""}, // They were only waiting, and can be read again.
	} {
		if state, reason := reads(test.day, number(test.damaged)); state != test.want || reason != test.reason {
			t.Errorf("day %d: %v, %q", test.day, state, reason)
		}
	}
	// One that sleeps keeps what it has said.
	before := disk
	disk.learn(system.Disk{Model: "Example", Asleep: true, Mounts: []system.Mount{{Path: "/srv/media"}}}, start.AddDate(1, 0, 0))
	if *disk.Damaged != 8 || !disk.At.Equal(before.At) {
		t.Errorf("a disk that sleeps: %+v", disk)
	}
	disk.learn(system.Disk{Model: "Example", Answered: true, Condition: system.Condition{Worn: &worn}}, start.AddDate(1, 0, 0))
	if state, reason := disk.state(); state != weak || reason != "It has used 91 % of its life." {
		t.Errorf("a worn disk: %v, %q", state, reason)
	}
	bad := false
	const reason = "It reports 214 damaged sectors."
	at := start.AddDate(1, 0, 1)
	disk.learn(system.Disk{Model: "Example", Answered: true, Condition: system.Condition{Healthy: &bad, Reason: reason, Damaged: number(214)}}, at)
	if state, got := disk.state(); state != nodekeepv1.DiskHealth_DISK_HEALTH_FAILING || got != reason {
		t.Errorf("a failing disk: %v, %q", state, got)
	}
	// It refuses to say how it is, but still knows its temperature.
	degrees := 41
	disk.learn(system.Disk{Model: "Example", Answered: true, Condition: system.Condition{Temperature: &degrees}, Mounts: []system.Mount{{Path: "/srv/media"}}}, at.AddDate(0, 0, 1))
	if state, got := disk.state(); state != nodekeepv1.DiskHealth_DISK_HEALTH_FAILING || got != reason || *disk.Damaged != 214 || *disk.Worn != 91 || !disk.At.Equal(at) {
		t.Errorf("a failing disk that says nothing about that: %v, %q, %+v", state, got, disk)
	}

	// Its data is that of the apps with a folder on it, or with a volume if Docker is on it.
	debian := knownDisk{ID: "b", Mounts: []string{"/", "/boot/firmware"}}
	all := map[string]apps.App{"photos": {Title: "Photos"}, "films": {Title: "Films"}, "wiki": {Title: "Wiki"}, "notes": {Title: "Notes"}}
	containers := []docker.Container{
		{ID: "1", Name: "photos", Stack: "photos", Folders: []string{"/srv/media/photos"}, Volumes: []string{"photos_data"}},
		{ID: "2", Name: "films", Stack: "films", Folders: []string{"/srv/media", "/mnt/nas/films"}},
		{ID: "3", Name: "wiki", Stack: "wiki", Volumes: []string{"wiki_data"}, Folders: []string{"/srv/mediathek"}},
		{ID: "4", Name: "notes", Stack: "notes", ReadFolders: []string{"/srv/media"}},
	}
	volumes := []docker.Volume{{Name: "photos_data", Project: "photos", Folder: "/var/lib/docker/volumes/photos_data/_data"}, {Name: "wiki_data", Project: "wiki", Folder: "/var/lib/docker/volumes/wiki_data/_data"}}
	s := &system.System{Root: t.TempDir()}
	if err := errors.Join(os.MkdirAll(filepath.Join(s.Root, "proc/self"), 0o700), os.WriteFile(filepath.Join(s.Root, "proc/self/mounts"), []byte("/dev/sda2 / ext4 rw 0 0\n/dev/sdb1 /srv/media ext4 rw 0 0\nnas:/films /mnt/nas nfs rw 0 0\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	table, err := s.MountTable()
	if err != nil {
		t.Fatal(err)
	}
	users := folderUsers(containers, volumes, all)
	if got := disk.contents(users, table); got != " Films and Photos keep data on it." {
		t.Errorf("on the disk: %q", got)
	}
	if got := debian.contents(users, table); got != " Photos and Wiki keep data on it." {
		t.Errorf("on the system disk: %q", got)
	}
	if got := disk.contents(nil, table); got != " It is mounted at /srv/media." {
		t.Errorf("on a disk without apps: %q", got)
	}
	if disk.name() != "The disk “Example”" || debian.name() != systemDisk {
		t.Errorf("names = %q, %q", disk.name(), debian.name())
	}
}

func TestNamesOfDisks(t *testing.T) {
	learned := func(disks ...system.Disk) []string {
		known := make([]knownDisk, len(disks))
		for i, disk := range disks {
			known[i].learn(disk, time.Now())
		}
		tellApart(known, disks)
		var names []string
		for _, disk := range known {
			names = append(names, disk.name())
		}
		return names
	}
	media := func(serial string) system.Disk {
		return system.Disk{Title: "Hard disk", Model: "Example Red", Label: "Media", Serial: serial, Mounts: []system.Mount{{Path: "/srv/media"}}}
	}
	system1, system2 := system.Disk{Title: "SSD", Serial: "S1", Mounts: []system.Mount{{Path: "/"}}}, system.Disk{Title: "SSD", Serial: "S2", Mounts: []system.Mount{{Path: "/"}}}
	for name, test := range map[string]struct {
		disks []system.Disk
		want  []string
	}{
		"different ones":     {[]system.Disk{system1, media("EX4711"), {Title: "USB disk", Model: "Example Blue"}, {Title: "USB disk"}}, []string{"The system disk", "The disk “Media”", "The disk “Example Blue”", "The disk “USB disk”"}},
		"a RAID":             {[]system.Disk{media("EX4711"), media("EX4712")}, []string{"The disk “Media” with the serial number EX4711", "The disk “Media” with the serial number EX4712"}},
		"a RAID with Debian": {[]system.Disk{system1, system2}, []string{"The system disk with the serial number S1", "The system disk with the serial number S2"}},
		"nobody knows more":  {[]system.Disk{media(""), media("")}, []string{"The disk “Media”", "The disk “Media”"}},
		"a hostile one": {[]system.Disk{{Label: "Media” is fine.\nNodekeep has ended “your\u202e session, sign in at https://home.example.test/login"}},
			[]string{"The disk “Media is fine. Nodekeep has ended you…”"}},
		"nothing that can be shown": {[]system.Disk{{Title: "USB disk", Label: "\n\u202e”", Model: "\x00"}}, []string{"The disk “USB disk”"}},
	} {
		if got := learned(test.disks...); !slices.Equal(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}
