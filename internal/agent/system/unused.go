package system

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	// smallest is how large a disk has to be to be worth it. Everything below is a part of the
	// start of a computer, or a very old card.
	smallest = 1 << 30
	// startSize is how much of a disk and of its partitions tells whether they are still the
	// same. It has the partition table, and what each file system knows of itself.
	startSize = 128 << 10
	swapMount = "[SWAP]"

	cannotRead   = "Nodekeep cannot read it."
	usedAsMemory = "The node uses it as memory."
)

// keepable are the file systems that the node can write well.
var keepable = []string{"btrfs", "exfat", "ext4", "xfs"}

// erasable are what may be on a disk that somebody erases. Everything else can be a part of
// something that Nodekeep does not see. The empty text stands for nothing that is known.
var erasable = append([]string{"", "apfs", "ext2", "ext3", "f2fs", "hfs", "hfsplus", "iso9660", "jfs", "ntfs", "reiserfs", "squashfs", "swap", "udf", "ufs", "vfat"}, keepable...)

// view is what the node knows about its disks at one moment.
type view struct {
	*System
	devices  []block
	reserved map[string]string
	// groups are the disks that are combined. shared has the paths of what they have together.
	groups []Disk
	shared map[string]bool
	// starts are the first bytes of disks and partitions, by their paths.
	starts map[string][]byte
	// claims are the disks that the configuration of the node names.
	claims []claim
}

// claim is why a disk is in use, although nobody may have mounted it right now. what is its
// device, or for example "UUID=...". where says which file has the claim.
type claim struct{ what, why, where string }

func (s *System) look(devices []block, reserved map[string]string) *view {
	v := &view{System: s, devices: devices, reserved: reserved, claims: s.claims(), shared: map[string]bool{}, starts: map[string][]byte{}}
	for what, why := range reserved {
		if strings.HasPrefix(what, "/") {
			v.claims = append(v.claims, claim{what: what, why: why})
		}
	}
	v.combine()
	return v
}

// claims reads what the user has told the node about disks.
func (s *System) claims() []claim {
	var claims []claim
	for _, fields := range s.table("/etc/fstab") {
		why := "The node mounts it at " + fields[1] + ", as /etc/fstab says."
		if len(fields) > 2 && fields[2] == "swap" {
			why = usedAsMemory
		}
		claims = append(claims, claim{fields[0], why, "/etc/fstab"})
	}
	for _, fields := range s.table("/etc/crypttab") {
		claims = append(claims, claim{fields[1], "It is encrypted, as /etc/crypttab says.", "/etc/crypttab"})
	}
	for kind, why := range map[string]string{"mount": "The node mounts it", "swap": "The node uses it as memory"} {
		units, _ := filepath.Glob(s.path(unitsDir + "/*." + kind))
		for _, unit := range units {
			data, _ := os.ReadFile(unit)
			if found := mountedByUnit.FindSubmatch(data); found != nil {
				where := "the unit " + filepath.Base(unit)
				claims = append(claims, claim{string(found[1]), why + ", as " + where + " says.", where})
			}
		}
	}
	return claims
}

var mountedByUnit = regexp.MustCompile(`(?m)^What=(.*\S)`)

// table returns the fields of the lines of a file, without comments.
func (s *System) table(path string) [][]string {
	data, _ := os.ReadFile(s.path(path))
	var lines [][]string
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) > 1 && !strings.HasPrefix(fields[0], "#") {
			for i := range fields {
				fields[i] = mountEscapes.Replace(fields[i])
			}
			lines = append(lines, fields)
		}
	}
	return lines
}

// combine finds what is on several disks at once.
func (v *view) combine() {
	on := map[string]map[string]bool{} // the disks of each block, by paths
	for _, device := range v.devices {
		for _, part := range device.all() {
			if on[part.Path] == nil {
				on[part.Path] = map[string]bool{}
			}
			on[part.Path][device.Path] = true
		}
	}
	several := map[string][]block{} // the parts of a file system with disks of its own
	pools := map[string]bool{}
	for _, device := range v.devices {
		for _, part := range device.all() {
			switch {
			case v.shared[part.Path]:
			case len(on[part.Path]) > 1:
				group := Disk{Title: "RAID", Model: part.Name, Size: part.Size, Mounts: part.mounts(v.measure, nil), Systems: map[string]uint64{}}
				if !strings.HasPrefix(part.Type, "raid") {
					group.Title = "Combined disks"
				}
				for _, below := range part.all() {
					v.shared[below.Path] = true
					if below.UUID != "" {
						group.Systems[below.UUID] = below.Size
					}
				}
				v.groups = append(v.groups, group)
			case part.FileSystem == "btrfs" && v.btrfsDisks(part) > 1:
				v.shared[part.Path] = true
				several[part.UUID] = append(several[part.UUID], part)
			case part.FileSystem == "zfs_member" && part.Label != "":
				pools[part.Label] = true
			}
		}
	}
	for _, uuid := range slices.Sorted(maps.Keys(several)) {
		group := Disk{Title: "Combined disks", Model: "btrfs", Systems: map[string]uint64{uuid: 0}}
		for _, part := range several[uuid] {
			group.Systems[uuid] += part.Size
			for _, mount := range part.mounts(v.measure, nil) {
				if !slices.Contains(group.Mounts, mount) {
					group.Mounts = append(group.Mounts, mount)
				}
			}
		}
		v.groups = append(v.groups, group)
	}
	for _, name := range slices.Sorted(maps.Keys(pools)) {
		v.groups = append(v.groups, Disk{Title: "ZFS pool", Model: name, Mounts: v.poolMounts(name)})
	}
	// Those that nobody has mounted are only a part of what their disks say.
	v.groups = slices.DeleteFunc(v.groups, func(group Disk) bool { return len(group.Mounts) == 0 })
	for i := range v.groups {
		v.groups[i].Size = cmp.Or(v.groups[i].Size, v.groups[i].Mounts[0].Total)
	}
}

// poolMounts returns where a ZFS pool is mounted. Of its many file systems, one is enough.
func (v *view) poolMounts(pool string) []Mount {
	where := ""
	table, _ := v.MountTable()
	for _, mount := range table {
		if mount.kind == "zfs" && mount.space() == pool && (where == "" || len(mount.path) < len(where)) {
			where = mount.path
		}
	}
	if mount, err := v.measure(where); where != "" && err == nil {
		return []Mount{mount}
	}
	return nil
}

// start returns the first bytes of a disk or a partition. It has none if nobody can read them.
func (v *view) start(path string) []byte {
	if data, ok := v.starts[path]; ok {
		return data
	}
	v.starts[path] = readStart(v.path(path))
	return v.starts[path]
}

func readStart(path string) []byte {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	data := make([]byte, startSize)
	n, _ := io.ReadFull(file, data)
	return data[:n]
}

// disks returns all devices in their order, then partitions that nobody uses, and then what is
// combined.
func (v *view) disks(ctx context.Context) []Disk {
	var disks []Disk
	names := ids(v.devices)
	for i, device := range v.devices {
		disk := v.disk(ctx, device)
		disk.ID = names[i]
		disks = append(disks, disk)
	}
	return slices.Concat(disks, v.partitions(), v.groups)
}

// disk describes a disk, and tells whether somebody could use it.
func (v *view) disk(ctx context.Context, device block) Disk {
	disk := device.disk("")
	disk.Mounts = device.mounts(v.measure, v.shared)
	used := false
	for _, part := range device.all() {
		used = used || len(mountsOf(part)) > 0
		if part.UUID != "" {
			disk.Systems[part.UUID] = part.Size
		}
		if disk.Problem == "" {
			disk.Problem = v.problem(part)
		}
	}
	switch {
	case len(disk.Mounts) > 0:
		// What else is on it does not matter to somebody who looks at what is used.
		disk.Problem = ""
	case disk.Problem == "" && used:
		disk.Problem = "The node uses it."
	case disk.Problem == "" && device.Size < smallest:
		disk.Problem = "It is too small."
	case disk.Problem == "" && len(v.start(device.Path)) == 0:
		disk.Problem = cannotRead
	case disk.Problem == "":
		if disk.Problem = v.hidden(ctx, device); disk.Problem == "" {
			disk.Fingerprint, disk.Parts = v.fingerprint(device), v.parts(device)
		}
	}
	return disk
}

// hidden says why nobody may touch a disk, because of what lsblk does not show. If a disk has
// the marks of two things, such as an old file system and a RAID, lsblk shows neither.
func (v *view) hidden(ctx context.Context, device block) string {
	args := []string{"wipefs", "--json"}
	for _, part := range device.all() {
		args = append(args, part.Path)
	}
	output, err := v.output(ctx, args...)
	if err != nil {
		return cannotRead
	}
	var marks struct {
		Signatures []struct{ Type, Label string }
	}
	if strings.TrimSpace(output) == "" {
		return ""
	}
	if err := json.Unmarshal([]byte(output), &marks); err != nil {
		return cannotRead
	}
	for _, mark := range marks.Signatures {
		if slices.Contains([]string{"gpt", "dos", "PMBR"}, mark.Type) {
			continue // Partition tables. lsblk knows what is in them.
		}
		if problem := v.problem(block{Type: "part", FileSystem: mark.Type, Label: mark.Label}); problem != "" {
			return problem
		}
	}
	return ""
}

// mountsOf returns where a block is mounted, without the empty places that lsblk has.
func mountsOf(b block) []string {
	return slices.DeleteFunc(slices.Clone(b.Mounts), func(path string) bool { return path == "" })
}

// problem says why nobody may touch a disk, because of one part of it. It says nothing about
// one that is mounted.
func (v *view) problem(part block) string {
	switch kind := part.FileSystem; {
	case part.ReadOnly:
		return "It can only be read."
	case slices.Contains(part.Mounts, swapMount):
		return usedAsMemory
	case strings.HasSuffix(kind, "_raid_member"), strings.HasPrefix(part.Type, "raid"):
		return "It is a part of a RAID."
	case kind == "LVM2_member", part.Type == "lvm":
		return "It is a part of a group of LVM."
	case kind == "zfs_member":
		return "It is a part of the ZFS pool " + part.Label + "."
	case kind == "crypto_LUKS", kind == "BitLocker", part.Type == "crypt":
		return "It is encrypted."
	case kind == "btrfs" && v.btrfsDisks(part) > 1:
		return "It is a part of a btrfs file system on several disks."
	case !slices.Contains(erasable, kind), part.Type != "disk" && part.Type != "part":
		return "Nodekeep does not know what is on it."
	case part.UUID != "" && v.reserved[part.UUID] != "":
		return v.reserved[part.UUID]
	}
	if len(mountsOf(part)) == 0 {
		return v.claimed(part)
	}
	return ""
}

// claimed says why the node needs a block, as its configuration says. If the configuration names
// a disk in a way that Nodekeep does not know, that could be any of them.
func (v *view) claimed(part block) string {
	unknown := ""
	for _, claim := range v.claims {
		kind, value, _ := strings.Cut(claim.what, "=")
		value = strings.Trim(value, `"`)
		same, device := false, claim.what
		switch kind {
		case "UUID":
			same = strings.EqualFold(value, part.UUID)
		case "LABEL":
			same = value == part.Label
		case "PARTUUID":
			same = strings.EqualFold(value, part.PartUUID)
		case "PARTLABEL":
			same = value == part.PartLabel
		case "ID":
			device = "/dev/disk/by-id/" + value
			fallthrough
		default:
			target, _ := os.Readlink(v.path(device))
			same = device == part.Path || filepath.Base(target) == part.Name
			if kind != "ID" && kind != claim.what && diskKey.MatchString(kind) {
				unknown = "It could be the disk " + claim.what + " in " + claim.where + ", which Nodekeep cannot tell."
			}
		}
		if same {
			return claim.why
		}
	}
	return unknown
}

// diskKey is how something begins that names a disk by what it is, such as "UUID=...".
var diskKey = regexp.MustCompile(`^[A-Z_]+$`)

// parts returns what is on a disk that nobody uses.
func (v *view) parts(device block) []Part {
	var parts []Part
	for _, leaf := range device.leaves() {
		if leaf.FileSystem == "" && leaf.Type == "disk" {
			continue // It is empty, as far as anybody knows.
		}
		part := Part{FileSystem: leaf.FileSystem, Label: leaf.Label, Size: leaf.Size, Used: usedOf(leaf, v.start(leaf.Path))}
		if slices.Contains(keepable, leaf.FileSystem) && validUUID.MatchString(leaf.UUID) && v.unique(leaf.UUID) {
			part.UUID = leaf.UUID
		}
		parts = append(parts, part)
	}
	return parts
}

// unique reports whether only one file system has a UUID. The node could not tell copies apart.
func (v *view) unique(uuid string) bool {
	paths := map[string]bool{}
	for _, device := range v.devices {
		for _, part := range device.all() {
			if part.UUID == uuid {
				paths[part.Path] = true
			}
		}
	}
	return len(paths) == 1
}

// partitions returns those that nobody uses, on disks of which something else is used already.
// Nobody can erase them, and nothing on the disk of the system is among them.
func (v *view) partitions() []Disk {
	var disks []Disk
	for _, device := range v.devices {
		var used, system bool
		for _, part := range device.all() {
			mounts := mountsOf(part)
			used = used || len(mounts) > 0
			system = system || slices.ContainsFunc(mounts, func(path string) bool { return path == swapMount || ofSystem(path) })
		}
		if !used || system {
			continue
		}
		for _, leaf := range device.leaves() {
			if leaf.Type != "part" || len(mountsOf(leaf)) > 0 || leaf.Size < smallest || v.problem(leaf) != "" {
				continue
			}
			if parts := v.parts(leaf); parts[0].UUID != "" {
				disk := device.disk("")
				disk.Title, disk.Size, disk.Parts, disk.Systems = "Partition of the "+disk.Title, leaf.Size, parts, map[string]uint64{leaf.UUID: leaf.Size}
				disks = append(disks, disk)
			}
		}
	}
	return disks
}

// fingerprint returns what stands for a disk with exactly what is on it. Without a serial number, the
// place where it is connected counts too.
func (v *view) fingerprint(device block) string {
	hash := sha256.New()
	serial := strings.TrimSpace(device.Serial) + " " + strings.TrimSpace(device.WWN)
	if serial == " " {
		serial = "at " + strings.Join(v.places(device.Name), " ")
	}
	fmt.Fprintf(hash, "%q %q %d\n", serial, device.model(), device.Size)
	for _, part := range device.all() {
		fmt.Fprintf(hash, "%s %d %d %q %q %q %q\n", part.Type, part.Start, part.Size, part.PartUUID, part.FileSystem, part.UUID, part.Label)
		hash.Write(v.start(part.Path))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// places returns the names of the connections of a disk to the computer.
func (v *view) places(name string) []string {
	const dir = "/dev/disk/by-path"
	links, _ := os.ReadDir(v.path(dir)) // They come in order.
	var places []string
	for _, link := range links {
		if target, err := os.Readlink(v.path(dir + "/" + link.Name())); err == nil && filepath.Base(target) == name {
			places = append(places, link.Name())
		}
	}
	return places
}

// The places of what file systems say about themselves.
const (
	btrfsStart = 64 << 10
	ext4Start  = 1024
)

func isBtrfs(start []byte) bool {
	return len(start) >= btrfsStart+0x90 && string(start[btrfsStart+0x40:btrfsStart+0x48]) == "_BHRfS_M"
}

// btrfsDisks returns on how many disks a btrfs file system is. It is zero if nobody knows.
func (v *view) btrfsDisks(part block) uint64 {
	start := v.start(part.Path)
	if !isBtrfs(start) {
		return 0
	}
	return binary.LittleEndian.Uint64(start[btrfsStart+0x88:])
}

// usedOf returns how much of a file system is in use, as its first bytes say. It is nil if they
// do not say it.
func usedOf(part block, start []byte) *uint64 {
	var used uint64
	switch little, big := binary.LittleEndian, binary.BigEndian; {
	case part.FileSystem == "ext4" && len(start) >= ext4Start+0x200 && little.Uint16(start[ext4Start+0x38:]) == 0xef53:
		about := start[ext4Start:]
		all, free, size := uint64(little.Uint32(about[0x4:])), uint64(little.Uint32(about[0xc:])), uint64(1024)<<little.Uint32(about[0x18:])
		if little.Uint32(about[0x60:])&0x80 != 0 { // It counts with 64 bits.
			all |= uint64(little.Uint32(about[0x150:])) << 32
			free |= uint64(little.Uint32(about[0x158:])) << 32
		}
		used = (all - min(free, all)) * size
	case part.FileSystem == "btrfs" && isBtrfs(start):
		used = little.Uint64(start[btrfsStart+0x78:])
	case part.FileSystem == "xfs" && len(start) >= 512 && bytes.HasPrefix(start, []byte("XFSB")):
		all, free := big.Uint64(start[8:]), big.Uint64(start[144:])
		used = (all - min(free, all)) * uint64(big.Uint32(start[4:]))
	case part.FileSystem == "exfat" && len(start) >= 512 && string(start[3:11]) == "EXFAT   " && start[112] <= 100:
		used = part.Size / 100 * uint64(start[112])
	default:
		return nil
	}
	return &used
}
