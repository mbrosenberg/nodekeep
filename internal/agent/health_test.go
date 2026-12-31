package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	return &strained{t, &service{Options: Options{
		System: &system.System{Root: root}, Host: host.At(root), HoldTime: 3 * time.Minute, StrainTime: 10 * time.Minute,
	}}, root, time.Now()}
}

func (n *strained) write(name, content string) {
	n.Helper()
	path := filepath.Join(n.root, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		n.Fatal(err)
	}
}

// after looks at the node again after a while. told are the keys that the user knows.
func (n *strained) after(pause time.Duration, look func(*look), told ...string) *ailment {
	n.now = n.now.Add(pause)
	l := lookOf(&n.health, n.now, told...)
	look(&l)
	n.health.ailments, n.health.good, n.health.unsure = l.found, l.good, l.unsure
	if len(l.found) == 0 {
		return nil
	}
	return &l.found[0]
}

func lookOf(h *health, now time.Time, told ...string) look {
	known := map[string]lasting{}
	for _, key := range told {
		known[key] = lasting{}
	}
	return newLook(h, now, known)
}

func TestHeat(t *testing.T) {
	n := newStrained(t)
	degrees := func(value int) {
		n.write("sys/class/thermal/thermal_zone0/type", "cpu-thermal")
		n.write("sys/class/thermal/thermal_zone0/temp", fmt.Sprint(value*1000))
	}
	heat := func(l *look) {
		if err := n.lookAtHeat(l); err != nil {
			t.Error(err)
		}
	}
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
	degrees(70)
	if found := n.after(time.Minute, heat); found != nil || !n.health.good[keyHeat] {
		t.Errorf("a cool node: %+v", found)
	}

	// After a restart, the agent knows only what it has told.
	n.health = health{}
	degrees(77)
	if n.after(0, heat, keyHeat) == nil {
		t.Error("the restart of the agent has cooled the node")
	}

	// A processor can be slower although it says nothing about its temperature.
	n = newStrained(t)
	n.write("sys/devices/platform/soc/soc:firmware/get_throttled", "4")
	n.after(0, heat)
	if found := n.after(10*time.Minute, heat); found == nil || !strings.Contains(found.message.Text, "slower") {
		t.Errorf("a slow processor: %+v", found)
	}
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
	l := lookOf(&n.health, n.now)
	if err := n.lookAtMemory(&l); err == nil || !l.unsure[keyMemory] {
		t.Error("the memory is known although nobody can read it")
	}
}

func TestPower(t *testing.T) {
	n := newStrained(t)
	weak := func(l *look) { n.lookAtPower(l, true) }
	strong := func(l *look) { n.lookAtPower(l, false) }
	if n.after(0, weak) != nil || n.after(time.Minute, strong) != nil {
		t.Error("a moment counts")
	}
	if n.after(2*time.Hour, weak) != nil {
		t.Error("two moments that are far apart count")
	}
	if n.after(5*time.Minute, weak) == nil || n.after(23*time.Hour, strong) == nil {
		t.Error("the power supply is still the same")
	}
	if n.after(time.Hour, strong) != nil || !n.health.good[keyPower] {
		t.Error("it is still too weak after a day without a problem")
	}
	// The agent restarts, and the day begins anew.
	n.health = health{}
	if n.after(0, strong, keyPower) == nil || n.after(23*time.Hour, strong, keyPower) == nil || n.after(time.Hour, strong) != nil {
		t.Error("the restart of the agent has changed something")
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
		return disk.state(now)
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
	disk.Worn = &worn
	if state, reason := disk.state(start); state != weak || reason != "It has used 91 % of its life." {
		t.Errorf("a worn disk: %v, %q", state, reason)
	}
	bad := false
	disk.Healthy, disk.Reason = &bad, "It reports 214 damaged sectors."
	if state, reason := disk.state(start); state != nodekeepv1.DiskHealth_DISK_HEALTH_FAILING || reason != disk.Reason {
		t.Errorf("a failing disk: %v, %q", state, reason)
	}

	// Its data is that of the apps with a folder on it, or with a volume if Docker is on it.
	debian := knownDisk{ID: "b", Mounts: []string{"/", "/boot/firmware"}}
	apps := []workload{
		{title: "Photos", containers: []docker.Container{{Folders: []string{"/srv/media/photos"}, Volumes: []string{"photos_data"}}}},
		{title: "Films", containers: []docker.Container{{Folders: []string{"/srv/media"}}}},
		{title: "Wiki", containers: []docker.Container{{Volumes: []string{"wiki_data"}, Folders: []string{"/srv/mediathek"}}}},
		{title: "Notes", containers: []docker.Container{{}}},
	}
	all := []knownDisk{debian, disk}
	if got := disk.contents(apps, all); got != " Photos and Films keep data on it." {
		t.Errorf("on the disk: %q", got)
	}
	if got := debian.contents(apps, all); got != " Photos and Wiki keep data on it." {
		t.Errorf("on the system disk: %q", got)
	}
	if got := disk.contents(nil, all); got != " It is mounted at /srv/media." {
		t.Errorf("on a disk without apps: %q", got)
	}
	if disk.name() != "The disk “Example”" || debian.name() != systemDisk {
		t.Errorf("names = %q, %q", disk.name(), debian.name())
	}
}
