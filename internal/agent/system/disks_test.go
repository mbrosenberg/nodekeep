package system

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

const (
	photos  = "5a1e0f6c-0000-4000-8000-0000000000aa"
	recipes = "5a1e0f6c-0000-4000-8000-0000000000bb"
)

type fields = map[string]any

// device returns what lsblk says of a disk, with other fields and partitions.
func device(name string, more fields, children ...fields) fields {
	all := fields{"name": name, "path": "/dev/" + name, "type": "disk", "size": 2 << 40, "model": "Example", "serial": "S-" + name, "tran": "usb", "mountpoints": []any{nil}, "maj:min": "8:0", "start": nil, "children": children}
	for key, value := range more {
		all[key] = value
	}
	return all
}

func partition(name string, more fields) fields {
	all := device(name, fields{"type": "part", "size": 1 << 40, "serial": nil, "model": nil, "start": 2048})
	for key, value := range more {
		all[key] = value
	}
	return all
}

func listed(t *testing.T, devices ...fields) string {
	t.Helper()
	data, err := json.Marshal(fields{"blockdevices": devices})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// withDisks returns a node with some disks, whose first bytes are their names.
func withDisks(t *testing.T, files map[string]string, devices ...fields) (*System, *answers) {
	t.Helper()
	s, runner := newSystem(t, files, map[string]string{"lsblk": listed(t, devices...)})
	var write func(items []fields)
	write = func(items []fields) {
		for _, item := range items {
			path, _ := item["path"].(string)
			if _, ok := files[path]; !ok {
				if err := s.write(path, path); err != nil {
					t.Fatal(err)
				}
			}
			children, _ := item["children"].([]fields)
			write(children)
		}
	}
	write(devices)
	for _, folder := range []string{"/boot", "/mnt/films"} {
		if err := os.MkdirAll(s.path(folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return s, runner
}

func btrfsOn(disks uint64) string {
	data := make([]byte, startSize)
	copy(data[btrfsStart+0x40:], "_BHRfS_M")
	binary.LittleEndian.PutUint64(data[btrfsStart+0x78:], 7<<30)
	binary.LittleEndian.PutUint64(data[btrfsStart+0x88:], disks)
	return string(data)
}

func TestNobodyErases(t *testing.T) {
	ext4 := fields{"fstype": "ext4", "uuid": photos, "label": "photos", "partuuid": "0a1b-01"}
	for name, test := range map[string]struct {
		disk     fields
		files    map[string]string
		reserved map[string]string
		why      string
	}{
		"the disk of the system":               {disk: device("sda", nil, partition("sda1", fields{"mountpoints": []string{"/"}}), partition("sda2", nil))},
		"a disk with /boot":                    {disk: device("sda", nil, partition("sda1", fields{"mountpoints": []string{"/boot"}}))},
		"a disk with something mounted":        {disk: device("sda", nil, partition("sda1", ext4), partition("sda2", fields{"mountpoints": []string{"/mnt/films"}}))},
		"a disk that is mounted as a whole":    {disk: device("sda", fields{"mountpoints": []string{"/mnt/films"}})},
		"swap":                                 {disk: device("sda", nil, partition("sda1", fields{"fstype": "swap", "mountpoints": []string{"[SWAP]"}})), why: "as memory"},
		"a member of a RAID that runs":         {disk: device("sda", nil, partition("sda1", fields{"fstype": "linux_raid_member", "children": []fields{device("md0", fields{"type": "raid1"})}})), why: "RAID"},
		"a member of a RAID that does not run": {disk: device("sda", fields{"fstype": "isw_raid_member"}), why: "RAID"},
		"LVM":                                  {disk: device("sda", nil, partition("sda1", fields{"fstype": "LVM2_member"})), why: "LVM"},
		"ZFS":                                  {disk: device("sda", nil, partition("sda1", fields{"fstype": "zfs_member", "label": "tank"})), why: "ZFS pool tank"},
		"a locked disk":                        {disk: device("sda", fields{"fstype": "crypto_LUKS"}), why: "encrypted"},
		"an open encrypted disk":               {disk: device("sda", nil, partition("sda1", fields{"children": []fields{device("dm-0", fields{"type": "crypt", "fstype": "ext4"})}})), why: "encrypted"},
		"btrfs on several disks":               {disk: device("sda", nil, partition("sda1", fields{"fstype": "btrfs", "uuid": photos})), files: map[string]string{"/dev/sda1": btrfsOn(2)}, why: "several disks"},
		"what nobody knows":                    {disk: device("sda", fields{"fstype": "ceph_bluestore"}), why: "does not know"},
		"a disk that can only be read":         {disk: device("sda", fields{"ro": true}), why: "only be read"},
		"a partition that can only be read":    {disk: device("sda", nil, partition("sda1", fields{"ro": true})), why: "only be read"},
		"a small one":                          {disk: device("sda", fields{"size": 512 << 20}), why: "too small"},
		"one that does not answer":             {disk: device("sda", nil), files: map[string]string{"/dev/sda": ""}, why: "cannot read"},
		"a place of backups":                   {disk: device("sda", nil, partition("sda1", ext4)), reserved: map[string]string{photos: "Backups go to it."}, why: "Backups"},
		"a disk in fstab by its UUID":          {disk: device("sda", nil, partition("sda1", ext4)), files: map[string]string{"/etc/fstab": "UUID=" + photos + " /mnt/photos ext4 noauto 0 0\n"}, why: "/mnt/photos"},
		"a disk in fstab by its label":         {disk: device("sda", nil, partition("sda1", ext4)), files: map[string]string{"/etc/fstab": "# comment\nLABEL=\"photos\" /mnt/photos ext4 noauto 0 0\n"}, why: "/mnt/photos"},
		"a disk in fstab by its partition":     {disk: device("sda", nil, partition("sda1", ext4)), files: map[string]string{"/etc/fstab": "PARTUUID=0A1B-01 /mnt/photos ext4 noauto 0 0\n"}, why: "/mnt/photos"},
		"a disk in fstab by its device":        {disk: device("sda", nil, partition("sda1", ext4)), files: map[string]string{"/etc/fstab": "/dev/sda1 /mnt/photos ext4 noauto 0 0\n"}, why: "/mnt/photos"},
		"a disk in fstab by its name":          {disk: device("sda", nil, partition("sda1", fields{"fstype": "ext4", "partlabel": "photos"})), files: map[string]string{"/etc/fstab": "PARTLABEL=photos /mnt/photos ext4 noauto 0 0\n"}, why: "/mnt/photos"},
		"a label with a space":                 {disk: device("sda", nil, partition("sda1", fields{"fstype": "ext4", "label": "My photos"})), files: map[string]string{"/etc/fstab": "LABEL=My\\040photos /mnt/My\\040photos ext4 noauto 0 0\n"}, why: "/mnt/My photos"},
		"a disk in fstab in an unknown way":    {disk: device("sda", nil, partition("sda1", ext4)), files: map[string]string{"/etc/fstab": "SERIAL=x /mnt/photos ext4 noauto 0 0\n"}, why: "SERIAL=x in /etc/fstab"},
		"swap of a unit":                       {disk: device("sda", nil, partition("sda1", fields{"fstype": "swap"})), files: map[string]string{"/etc/systemd/system/dev-sda1.swap": "[Swap]\nWhat=/dev/sda1\n"}, why: "dev-sda1.swap"},
		"swap that is off":                     {disk: device("sda", nil, partition("sda1", fields{"fstype": "swap", "uuid": photos})), files: map[string]string{"/etc/fstab": "UUID=" + photos + " none swap sw 0 0\n"}, why: "as memory"},
		"a plain encrypted disk":               {disk: device("sda", nil, partition("sda1", fields{"partuuid": "0a1b-01"})), files: map[string]string{"/etc/crypttab": "safe PARTUUID=0a1b-01 none plain\n"}, why: "/etc/crypttab"},
		"a disk with a unit of the user":       {disk: device("sda", nil, partition("sda1", ext4)), files: map[string]string{"/etc/systemd/system/mnt-photos.mount": "[Mount]\nWhat=/dev/sda1\nWhere=/mnt/photos\n"}, why: "mnt-photos.mount"},
		"a disk that a volume has":             {disk: device("sda", nil, partition("sda1", ext4)), reserved: map[string]string{"/dev/sda1": "The volume films of Docker is on it."}, why: "films"},
	} {
		t.Run(name, func(t *testing.T) {
			s, runner := withDisks(t, test.files, test.disk)
			disks, err := s.Layout(t.Context(), test.reserved)
			if err != nil {
				t.Fatal(err)
			}
			for _, disk := range disks {
				if disk.Fingerprint != "" || len(disk.Parts) > 0 && disk.Title != "Partition of the USB disk" || !strings.Contains(disk.Problem, test.why) || (test.why == "") != (disk.Problem == "") {
					t.Errorf("disk = %+v", disk)
				}
			}
			// Somebody could still ask for it with the fingerprint of the same disk without the reason.
			view := s.look(nil, nil)
			devices, _ := s.devices(t.Context())
			if _, err := s.Erase(t.Context(), view.fingerprint(devices[0]), test.reserved, "ext4", "x", func(string) {}); !errors.Is(err, ErrOtherDisk) {
				t.Errorf("Erase() = %v", err)
			}
			if i := slices.IndexFunc(runner.calls, func(call string) bool { return strings.HasPrefix(call, "sfdisk") || strings.HasPrefix(call, "mkfs") }); i >= 0 {
				t.Errorf("it wrote: %s", runner.calls[i])
			}
		})
	}
}

func TestCombinedDisks(t *testing.T) {
	raid := func() []fields {
		return []fields{device("md0", fields{"type": "raid1", "fstype": "ext4", "uuid": photos, "mountpoints": []string{"/data"}})}
	}
	pool := partition("sdc1", fields{"fstype": "zfs_member", "label": "tank"})
	s, _ := withDisks(t, map[string]string{
		"/dev/sdd": btrfsOn(2), "/dev/sde": btrfsOn(2), "/proc/self/mounts": "tank/apps /tank/apps zfs rw 0 0\ntank /tank zfs rw 0 0\n", "/data/x": "", "/tank/x": "", "/pictures/x": "",
	},
		device("sda", nil, partition("sda1", fields{"fstype": "linux_raid_member", "children": raid()})), device("sdb", nil, partition("sdb1", fields{"fstype": "linux_raid_member", "children": raid()})),
		device("sdc", nil, pool), device("sdd", fields{"fstype": "btrfs", "uuid": recipes, "mountpoints": []string{"/pictures"}}), device("sde", fields{"fstype": "btrfs", "uuid": recipes}))
	disks, err := s.Layout(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, disk := range disks {
		line := disk.Title + " " + disk.Model + ":"
		for _, mount := range disk.Mounts {
			line += " " + mount.Path
		}
		got = append(got, strings.TrimSpace(line+" "+disk.Problem))
	}
	want := []string{
		"USB disk Example: It is a part of a RAID.", "USB disk Example: It is a part of a RAID.", "USB disk Example: It is a part of the ZFS pool tank.",
		"USB disk Example: It is a part of a btrfs file system on several disks.", "USB disk Example: It is a part of a btrfs file system on several disks.",
		"RAID md0: /data", "Combined disks btrfs: /pictures", "ZFS pool tank: /tank",
	}
	if !slices.Equal(got, want) {
		t.Errorf("disks = %q", got)
	}
	// A backup sees each of them once.
	systems, err := s.FileSystems(t.Context())
	if err != nil || len(systems) != 2 {
		t.Errorf("FileSystems() = %+v, %v", systems, err)
	}
}

func TestPartsOfDisks(t *testing.T) {
	ext4 := make([]byte, startSize)
	about := ext4[ext4Start:]
	for at, value := range map[int]uint32{0x4: 1000, 0xc: 400, 0x18: 2, 0x60: 0x80, 0x150: 1, 0x158: 0} {
		binary.LittleEndian.PutUint32(about[at:], value)
	}
	binary.LittleEndian.PutUint16(about[0x38:], 0xef53)
	xfs := make([]byte, 512)
	copy(xfs, "XFSB")
	binary.BigEndian.PutUint32(xfs[4:], 4096)
	binary.BigEndian.PutUint64(xfs[8:], 100)
	binary.BigEndian.PutUint64(xfs[144:], 90)
	exfat := make([]byte, 512)
	copy(exfat[3:], "EXFAT   ")
	exfat[112] = 50
	s, _ := withDisks(t, map[string]string{"/dev/sda1": string(ext4), "/dev/sda2": btrfsOn(1), "/dev/sda3": string(xfs), "/dev/sda4": string(exfat)},
		device("sda", nil, partition("sda1", fields{"fstype": "ext4", "uuid": "aaaa-1"}), partition("sda2", fields{"fstype": "btrfs", "uuid": "aaaa-2"}), partition("sda3", fields{"fstype": "xfs", "uuid": "aaaa-3"}),
			partition("sda4", fields{"fstype": "exfat", "uuid": "AAAA-4"}), partition("sda5", fields{"fstype": "ntfs", "uuid": "aaaa-5"}), partition("sda6", fields{"fstype": "ext4", "uuid": "aaaa-6"}), partition("sda7", nil)),
		device("sdb", fields{"fstype": "ext4", "uuid": "aaaa-6"}), device("sdc", nil), device("sdd", nil, partition("sdd1", fields{"mountpoints": []string{"/mnt/films"}}), partition("sdd2", fields{"fstype": "xfs", "uuid": "aaaa-7"}), partition("sdd3", fields{"fstype": "ntfs", "uuid": "aaaa-8"})))
	disks, err := s.Layout(t.Context(), nil)
	if err != nil || len(disks) != 5 {
		t.Fatalf("disks = %+v, %v", disks, err)
	}
	used := func(value uint64) *uint64 { return &value }
	want := []Part{
		{FileSystem: "ext4", UUID: "aaaa-1", Used: used((1<<32 + 600) * 4096)}, {FileSystem: "btrfs", UUID: "aaaa-2", Used: used(7 << 30)}, {FileSystem: "xfs", UUID: "aaaa-3", Used: used(10 * 4096)},
		{FileSystem: "exfat", UUID: "AAAA-4", Used: used(1 << 40 / 100 * 50)}, {FileSystem: "ntfs"}, {FileSystem: "ext4"}, {},
	}
	for i, part := range disks[0].Parts {
		if part.FileSystem != want[i].FileSystem || part.UUID != want[i].UUID || (part.Used == nil) != (want[i].Used == nil) || part.Used != nil && *part.Used != *want[i].Used {
			t.Errorf("part %d = %+v", i+1, part)
		}
	}
	if disks[0].Fingerprint == "" || disks[1].Fingerprint == "" || disks[2].Fingerprint == "" || len(disks[2].Parts) != 0 || disks[1].Parts[0].UUID != "" {
		t.Errorf("disks = %+v", disks)
	}
	if free := disks[4]; free.Fingerprint != "" || free.Title != "Partition of the USB disk" || len(free.Parts) != 1 || free.Parts[0].UUID != "aaaa-7" {
		t.Errorf("partition = %+v", free)
	}
	for uuid, ok := range map[string]bool{"aaaa-1": true, "aaaa-7": true, "aaaa-5": false, "aaaa-6": false, "aaaa-8": false, "": false} {
		if _, part, err := s.FindPart(t.Context(), uuid, nil); (err == nil) != ok || part.UUID != uuid && ok {
			t.Errorf("FindPart(%s) = %+v, %v", uuid, part, err)
		}
	}
	if _, _, err := s.FindPart(t.Context(), "aaaa-1", map[string]string{"aaaa-1": "Backups go to it."}); err == nil || !strings.Contains(err.Error(), "Backups go to it.") {
		t.Errorf("FindPart() = %v", err)
	}
}

// TestSameDisk changes everything by which somebody could take one disk for another.
func TestSameDisk(t *testing.T) {
	part := fields{"fstype": "ext4", "uuid": photos, "label": "photos", "partuuid": "0a1b-01"}
	fingerprint := func(files map[string]string, disk fields) string {
		s, _ := withDisks(t, files, disk)
		if disk["serial"] == nil {
			link := s.path("/dev/disk/by-path/" + files["place"])
			if err := errors.Join(os.MkdirAll(filepath.Dir(link), 0o700), os.Symlink("../../sda", link)); err != nil {
				t.Fatal(err)
			}
		}
		disks, err := s.Layout(t.Context(), nil)
		if err != nil || disks[0].Fingerprint == "" {
			t.Fatalf("disks = %+v, %v", disks, err)
		}
		return disks[0].Fingerprint
	}
	with := func(more fields) fields { return device("sda", more, partition("sda1", part)) }
	first := fingerprint(nil, with(nil))
	if other := fingerprint(nil, with(fields{"path": "/dev/sda", "maj:min": "8:16"})); other != first {
		t.Error("the same disk has another fingerprint after somebody has connected it again")
	}
	seen := map[string]string{first: "the disk itself"}
	for name, other := range map[string]string{
		"serial":           fingerprint(nil, with(fields{"serial": "S-2"})),
		"WWN":              fingerprint(nil, with(fields{"wwn": "0x5000"})),
		"size":             fingerprint(nil, with(fields{"size": 3 << 40})),
		"model":            fingerprint(nil, with(fields{"model": "Other"})),
		"partition table":  fingerprint(map[string]string{"/dev/sda": "another table"}, with(nil)),
		"content":          fingerprint(map[string]string{"/dev/sda1": "other files"}, with(nil)),
		"UUID":             fingerprint(nil, device("sda", nil, partition("sda1", fields{"fstype": "ext4", "uuid": recipes, "label": "photos", "partuuid": "0a1b-01"}))),
		"one more":         fingerprint(nil, device("sda", nil, partition("sda1", part), partition("sda2", nil))),
		"place":            fingerprint(map[string]string{"place": "usb-1"}, with(fields{"serial": nil})),
		"another place":    fingerprint(map[string]string{"place": "usb-2"}, with(fields{"serial": nil})),
		"start of the one": fingerprint(nil, device("sda", nil, partition("sda1", fields{"start": 4096, "fstype": "ext4", "uuid": photos, "label": "photos", "partuuid": "0a1b-01"}))),
	} {
		if same := seen[other]; same != "" {
			t.Errorf("another %s has the same fingerprint as %s", name, same)
		}
		seen[other] = name
	}
	twins, _ := withDisks(t, map[string]string{"/dev/sda": "x", "/dev/sdb": "x"}, device("sda", fields{"serial": "S"}), device("sdb", fields{"serial": "S"}))
	disks, err := twins.Layout(t.Context(), nil)
	if err != nil || disks[0].Fingerprint != disks[1].Fingerprint {
		t.Fatalf("disks = %+v, %v", disks, err)
	}
	if _, err := twins.Erase(t.Context(), disks[0].Fingerprint, nil, "ext4", "x", func(string) {}); err == nil || !strings.Contains(err.Error(), "apart") {
		t.Errorf("Erase() = %v", err)
	}
}

// swapped is a node on which something else happens before the second look at the disks.
type swapped struct {
	*answers
	looks int
	then  func()
}

func (r *swapped) Output(ctx context.Context, c command.Command) ([]byte, error) {
	if c.Args[0] == "lsblk" {
		if r.looks++; r.looks == 2 {
			r.then()
		}
	}
	return r.answers.Output(ctx, c)
}

func TestErase(t *testing.T) {
	empty := device("sda", nil)
	made := listed(t, device("sda", nil, partition("sda1", nil)))
	for kind, want := range map[string]string{
		"ext4":  "mkfs.ext4 -q -F -m 1 -L films-and-series -U UUID /dev/sda1",
		"btrfs": "mkfs.btrfs -q -f -L films-and-series UUID /dev/sda1",
		"xfs":   "mkfs.xfs -q -f -L films-and-se -m uuid=UUID /dev/sda1",
	} {
		s, runner := withDisks(t, nil, empty)
		disks, _ := s.Layout(t.Context(), nil)
		s.Runner = &swapped{answers: runner, looks: -1, then: func() { runner.outputs["lsblk"] = made }}
		uuid, err := s.Erase(t.Context(), disks[0].Fingerprint, nil, kind, "films-and-series", func(string) {})
		if err != nil || !validUUID.MatchString(uuid) || len(uuid) != 36 {
			t.Fatalf("Erase() = %q, %v", uuid, err)
		}
		if kind == "btrfs" {
			want = strings.Replace(want, " UUID", " -U UUID", 1)
		}
		calls := slices.DeleteFunc(runner.calls, func(call string) bool {
			return strings.HasPrefix(call, "lsblk") || strings.HasPrefix(call, "smartctl") || strings.HasPrefix(call, "wipefs")
		})
		if wanted := []string{"sfdisk --quiet --lock=yes --wipe=always --wipe-partitions=always /dev/sda", "udevadm settle", strings.Replace(want, "UUID", uuid, 1), "udevadm settle"}; !slices.Equal(calls, wanted) {
			t.Errorf("calls = %q", calls)
		}
	}
	s, _ := withDisks(t, nil, empty)
	disks, _ := s.Layout(t.Context(), nil)
	if _, err := s.Erase(t.Context(), disks[0].Fingerprint, nil, "ntfs", "x", func(string) {}); err == nil || errors.Is(err, ErrOtherDisk) {
		t.Errorf("Erase() = %v", err)
	}
}

// TestSwappedDisk pulls the disk right after the check, and connects another one.
func TestSwappedDisk(t *testing.T) {
	for name, other := range map[string]fields{
		"another disk": device("sda", fields{"serial": "S-2"}), "another name": device("sdb", fields{"serial": "S-sda"}), "somebody has mounted it": device("sda", fields{"mountpoints": []string{"/mnt"}}), "nothing": {"name": "sr0", "type": "rom"},
	} {
		s, runner := withDisks(t, map[string]string{"/dev/sdb": "/dev/sda"}, device("sda", nil))
		disks, _ := s.Layout(t.Context(), nil)
		s.Runner = &swapped{answers: runner, then: func() { runner.outputs["lsblk"] = listed(t, other) }}
		if _, err := s.Erase(t.Context(), disks[0].Fingerprint, nil, "ext4", "x", func(string) {}); !errors.Is(err, ErrOtherDisk) {
			t.Errorf("%s: Erase() = %v", name, err)
		}
		if last := runner.calls[len(runner.calls)-1]; strings.HasPrefix(last, "sfdisk") {
			t.Errorf("%s: it goes on with %s", name, last)
		}
	}
}

func TestHiddenMarks(t *testing.T) {
	for marks, why := range map[string]string{
		`{"signatures":[{"device":"sda","type":"gpt"},{"device":"sda1","type":"ext4"},{"device":"sda1","type":"linux_raid_member"}]}`: "RAID",
		`{"signatures":[{"device":"sda1","type":"zfs_member","label":"tank"}]}`:                                                       "ZFS pool tank",
		"fail": "cannot read", "{": "cannot read",
		`{"signatures":[{"device":"sda","type":"PMBR"},{"device":"sda1","type":"ntfs"}]}`: "", "": "",
	} {
		s, runner := withDisks(t, nil, device("sda", nil, partition("sda1", nil)))
		runner.outputs["wipefs --json /dev/sda /dev/sda1"] = marks
		disks, err := s.Layout(t.Context(), nil)
		if err != nil || (why == "") != (disks[0].Fingerprint != "") || !strings.Contains(disks[0].Problem, why) || (why == "") != (disks[0].Problem == "") {
			t.Errorf("%s: disks = %+v, %v", marks, disks, err)
		}
	}
}

func TestDiskNames(t *testing.T) {
	for name, ok := range map[string]bool{"media": true, "disk-2": true, "a": true, "": false, "-a": false, "a-": false, "Media": false, "../etc": false, "a/b": false, "a b": false, strings.Repeat("a", 21): false, "a.b": false, "a\n": false} {
		if err := CheckDiskName(name); (err == nil) != ok {
			t.Errorf("CheckDiskName(%q) = %v", name, err)
		}
	}
}

func TestSizeOf(t *testing.T) {
	dir := t.TempDir()
	for name, size := range map[string]int{"one": 10, "app/data/film": 100, "app/compose.yaml": 5, "app/database": 1} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700), os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if all, own := SizeOf(dir), SizeOf(dir, filepath.Join(dir, "app/data"), "/somewhere"); all != 116 || own != 16 {
		t.Errorf("sizes = %d, %d", all, own)
	}
}
