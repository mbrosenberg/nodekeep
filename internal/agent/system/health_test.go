package system

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

func everyDisk(string) bool { return true }

// smart is a node with one disk, about which smartctl says something.
type smart struct {
	command.Runner
	answer string
	code   int
	calls  int
}

func (r *smart) Output(_ context.Context, c command.Command) ([]byte, error) {
	if c.Args[0] == "lsblk" {
		return []byte(`{"blockdevices":[{"name":"sda","path":"/dev/sda","type":"disk","size":1000,"model":"Example","serial":"A1"}]}`), nil
	}
	if !slices.Contains(c.Args, "--nocheck=standby") {
		return nil, errors.New("this wakes a sleeping disk")
	}
	r.calls++
	if r.code != 0 {
		return []byte(r.answer), &command.ExitError{Code: r.code, Output: []byte(r.answer)}
	}
	return []byte(r.answer), nil
}

func TestConditionOfDisks(t *testing.T) {
	number := func(value uint64) *uint64 { return &value }
	for name, test := range map[string]struct {
		answer           string
		code             int
		healthy          bool
		answered, asleep bool
		reason           string
		damaged          *uint64
	}{
		"good, with other numbers behind the count": {
			answer:  `{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":5,"name":"Reallocated_Sector_Ct","when_failed":"","raw":{"value":4295032840,"string":"8 (0 1)"}},{"id":197,"name":"Current_Pending_Sector","when_failed":"","raw":{"value":2,"string":"2"}}]}}`,
			healthy: true, answered: true, damaged: number(10),
		},
		"damaged": {
			answer: `{"smart_status":{"passed":false},"ata_smart_attributes":{"table":[{"id":5,"name":"Reallocated_Sector_Ct","when_failed":"now","raw":{"value":214,"string":"214"}}]}}`, code: 24,
			answered: true, reason: "It reports 214 damaged sectors.", damaged: number(214),
		},
		"another value is too bad": {
			answer: `{"smart_status":{"passed":false},"ata_smart_attributes":{"table":[{"id":10,"name":"Spin_Retry_Count","when_failed":"now","raw":{"value":7,"string":"7"}},{"id":3,"name":"Spin_Up_Time","when_failed":"past","raw":{"value":7,"string":"7"}}]}}`, code: 8,
			answered: true, reason: "These values are too bad: Spin Retry Count.",
		},
		"without a reason":              {answer: `{"smart_status":{"passed":false}}`, code: 8, answered: true, reason: "It says so itself, but not why."},
		"NVMe without spare memory":     {answer: `{"smart_status":{"passed":false},"nvme_smart_health_information_log":{"critical_warning":5,"percentage_used":104,"media_errors":0}}`, code: 8, answered: true, reason: "It has hardly any spare memory left. Its memory is not reliable any more.", damaged: number(0)},
		"NVMe that is only too hot now": {answer: `{"smart_status":{"passed":false},"nvme_smart_health_information_log":{"critical_warning":2,"percentage_used":4,"media_errors":0}}`, code: 8, healthy: true, answered: true, damaged: number(0)},
		"SAS":                           {answer: `{"smart_status":{"passed":true},"scsi_grown_defect_list":3}`, healthy: true, answered: true, damaged: number(3)},
		"it sleeps":                     {answer: `{"smartctl":{"messages":[{"string":"Device is in STANDBY mode, exit(2)","severity":"information"}],"exit_status":2}}`, code: 2, asleep: true},
		"it cannot be opened":           {answer: `{"smartctl":{"messages":[{"string":"Smartctl open device: /dev/sda failed","severity":"error"}],"exit_status":2}}`, code: 2},
		"an enclosure without SMART":    {answer: `{"smartctl":{"messages":[{"string":"/dev/sda: Unknown USB bridge","severity":"error"}],"exit_status":1}}`, code: 1},
		"nonsense":                      {answer: "Segmentation fault", code: 139},
	} {
		s := &System{Root: t.TempDir(), Runner: &smart{answer: test.answer, code: test.code}}
		disks, err := s.Disks(t.Context(), everyDisk)
		if err != nil || len(disks) != 1 {
			t.Fatalf("%s: %v, %v", name, disks, err)
		}
		got := disks[0]
		if (got.Healthy != nil) != test.answered || got.Healthy != nil && *got.Healthy != test.healthy || got.Answered != test.answered || got.Asleep != test.asleep || got.Reason != test.reason {
			t.Errorf("%s: %+v", name, got)
		}
		if (got.Damaged == nil) != (test.damaged == nil) || got.Damaged != nil && *got.Damaged != *test.damaged {
			t.Errorf("%s: damaged = %v", name, got.Damaged)
		}
	}
}

func TestNamesOfDisks(t *testing.T) {
	const listed = `{"blockdevices":[
		{"name":"nvme0n1","path":"/dev/nvme0n1","type":"disk","size":9,"model":"System","wwn":"eui.1","children":[{"name":"a","label":"rootfs","mountpoints":["/"]}]},
		{"name":"sda","path":"/dev/sda","type":"disk","size":9,"model":"Twin","serial":"0123","children":[{"name":"sda1","label":"media"}]},
		{"name":"sdb","path":"/dev/sdb","type":"disk","size":9,"model":"Twin","serial":"0123"}]}`
	s, runner := newSystem(t, nil, map[string]string{"lsblk": listed})
	disks, err := s.Disks(t.Context(), func(id string) bool { return strings.HasPrefix(id, "eui.1") })
	if err != nil || len(disks) != 3 {
		t.Fatalf("disks = %v, %v", disks, err)
	}
	// Enclosures can give all disks the same number.
	if disks[0].ID != "eui.1-System-9" || disks[1].ID == disks[2].ID {
		t.Errorf("IDs = %q, %q, %q", disks[0].ID, disks[1].ID, disks[2].ID)
	}
	if disks[0].Label != "" || disks[1].Label != "media" || disks[2].Label != "" {
		t.Errorf("labels = %q, %q, %q", disks[0].Label, disks[1].Label, disks[2].Label)
	}
	if asked := slices.DeleteFunc(slices.Clone(runner.calls), func(call string) bool { return !strings.HasPrefix(call, "smartctl") }); len(asked) != 1 {
		t.Errorf("asked = %q", asked)
	}
}

func TestTemperature(t *testing.T) {
	zone := func(number, kind, value string) map[string]string {
		dir := "/sys/class/thermal/thermal_zone" + number
		return map[string]string{dir + "/type": kind + "\n", dir + "/temp": value + "\n"}
	}
	for name, test := range map[string]struct {
		files []map[string]string
		want  float64
	}{
		"Raspberry Pi":        {[]map[string]string{zone("0", "cpu-thermal", "48312")}, 48.312},
		"the board is first":  {[]map[string]string{zone("0", "acpitz", "27800"), zone("1", "x86_pkg_temp", "61000")}, 61},
		"AMD":                 {[]map[string]string{zone("0", "acpitz", "16800"), {"/sys/class/hwmon/hwmon3/name": "k10temp\n", "/sys/class/hwmon/hwmon3/temp1_input": "55500\n"}}, 55.5},
		"only the board":      {[]map[string]string{zone("0", "acpitz", "27800")}, 27.8},
		"none":                {nil, 0},
		"one that is off now": {[]map[string]string{zone("0", "cpu-thermal", "")}, 0},
	} {
		s, _ := newSystem(t, nil, nil)
		for _, files := range test.files {
			for path, content := range files {
				if err := s.write(path, content); err != nil {
					t.Fatal(err)
				}
			}
		}
		if got := s.Temperature(); (got == nil) != (test.want == 0) || got != nil && *got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestStrained(t *testing.T) {
	const firmware = "/sys/devices/platform/soc/soc:firmware/get_throttled"
	for name, test := range map[string]struct {
		files       map[string]string
		power, heat bool
	}{
		"another computer":          {nil, false, false},
		"enough voltage":            {map[string]string{"/sys/class/hwmon/hwmon2/name": "rpi_volt\n", "/sys/class/hwmon/hwmon2/in0_lcrit_alarm": "0\n", firmware: "0\n"}, false, false},
		"too little voltage":        {map[string]string{"/sys/class/hwmon/hwmon2/name": "rpi_volt\n", "/sys/class/hwmon/hwmon2/in0_lcrit_alarm": "1\n"}, true, false},
		"another sensor":            {map[string]string{"/sys/class/hwmon/hwmon2/name": "nvme\n", "/sys/class/hwmon/hwmon2/in0_lcrit_alarm": "1\n"}, false, false},
		"it had too little voltage": {map[string]string{firmware: "50000\n"}, true, false},
		"it is slower from heat":    {map[string]string{firmware: "e0006\n"}, false, true},
		// A Raspberry Pi 3 has this limit at 60 °C already.
		"the soft limit": {map[string]string{firmware: "80008\n"}, false, false},
	} {
		s, _ := newSystem(t, test.files, nil)
		if power, heat := s.Strained(); power != test.power || heat != test.heat {
			t.Errorf("%s: power %t, heat %t", name, power, heat)
		}
	}
}

func TestMounts(t *testing.T) {
	s, _ := newSystem(t, map[string]string{"/proc/self/mounts": `sysfs /sys sysfs rw 0 0
/dev/nvme0n1p2 / ext4 rw,relatime 0 0
/dev/nvme0n1p1 /boot/firmware vfat rw 0 0
/dev/nvme0n1p2 /srv/link ext4 rw 0 0
/dev/loop3 /snap/core squashfs ro 0 0
/dev/loop4 /mnt/image ext4 rw 0 0
/dev/sr0 /media/disc iso9660 ro 0 0
/dev/sdb1 /mnt/frozen ext4 ro,relatime 0 0
/dev/sdc1 /run/nodekeep/work-1/disk ext4 rw 0 0
/dev/sda1 /srv/my\040media ext4 rw 0 0
/dev/sdd1 /srv/gone ext4 rw 0 0
overlay /var/lib/docker/overlay2/x/merged overlay rw 0 0
tmpfs /tmp tmpfs rw 0 0
nas:/films /mnt/films nfs4 rw 0 0
tank /tank zfs rw 0 0
tank/photos /tank/photos zfs rw 0 0
broken
`}, nil)
	var asked []string
	s.Statfs = func(path string) (host.Filesystem, error) {
		asked = append(asked, path)
		switch path {
		case "/srv/gone":
			return host.Filesystem{}, errors.New("input/output error")
		case "/tank/photos":
			return host.Filesystem{Total: 100, Available: 5}, nil
		}
		return host.Filesystem{Total: 100, Available: 60}, nil
	}
	mounts, err := s.Mounts()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, mount := range mounts {
		got = append(got, mount.Path)
	}
	if want := []string{"/", "/srv/my media", "/tank/photos"}; !slices.Equal(got, want) {
		t.Errorf("mounts = %q, want %q", got, want)
	}
	if mounts[2].Free() != 5 || mounts[2].Part() != 0.95 {
		t.Errorf("mount = %+v", mounts[2])
	}
	if slices.Contains(asked, "/mnt/films") {
		t.Error("a server that does not answer would hold up the agent")
	}
}

func TestFailedServices(t *testing.T) {
	s, _ := newSystem(t, nil, map[string]string{"systemctl list-units": `[{"unit":"smbd.service"},{"unit":"docker.service"},{"unit":"nodekeep-firewall.service"},{"unit":"tailscaled.service"},
		{"unit":"systemd-networkd-wait-online.service"},{"unit":"NetworkManager-wait-online.service"},{"unit":"serial-getty@ttyS0.service"},{"unit":"getty@tty1.service"},{"unit":"user@1000.service"},
		{"unit":"smartmontools.service"},{"unit":"run-r12.service"},{"unit":"systemd-fsck@dev-sda1.service"},{"unit":"cron.service"}]`})
	got, err := s.FailedServices(t.Context())
	if want := []string{"cron", "smbd", "systemd-fsck@dev-sda1"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("FailedServices() = %q, %v, want %q", got, err, want)
	}
	s, _ = newSystem(t, nil, map[string]string{"systemctl list-units": "[]"})
	if got, err := s.FailedServices(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("FailedServices() = %q, %v on a node without a problem", got, err)
	}
}

func TestKills(t *testing.T) {
	id := strings.Repeat("0a", 32)
	s, runner := newSystem(t, map[string]string{"/proc/vmstat": "nr_free_pages 12\noom_kill 3\noom_reaper 4\n"}, map[string]string{"journalctl": `oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=docker-` + id + `.scope,mems_allowed=0,oom_memcg=/system.slice/docker-` + id + `.scope,task_memcg=/system.slice/docker-` + id + `.scope,task=python3,pid=77,uid=0
oom-kill:constraint=CONSTRAINT_NONE,nodemask=(null),cpuset=/,mems_allowed=0,global_oom,task_memcg=/system.slice/smbd.service,task=smbd, the server,pid=78,uid=0
-- No entries --
`})
	if number, err := s.Kills(); number != 3 || err != nil {
		t.Errorf("Kills() = %d, %v", number, err)
	}
	got, err := s.LastKills(t.Context(), 1000)
	if want := []Kill{{Program: "python3", Container: id, Limited: true}, {Program: "smbd, the server", Service: "smbd"}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("LastKills() = %+v, %v, want %+v", got, err, want)
	}
	if !strings.HasSuffix(runner.calls[0], "--lines=20") {
		t.Errorf("calls = %q", runner.calls)
	}
	s, _ = newSystem(t, map[string]string{"/proc/vmstat": "nr_free_pages 12\n"}, nil)
	if number, err := s.Kills(); number != 0 || err != nil {
		t.Errorf("Kills() = %d, %v with an old kernel", number, err)
	}
}
