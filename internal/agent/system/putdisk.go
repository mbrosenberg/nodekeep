package system

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// ErrOtherDisk is why nobody can erase a disk that is not the one of the plan any more.
var ErrOtherDisk = fault.New("This disk is not as it was when the page showed it. Nothing was erased. Look at the page again.")

// errInUse is why nobody can erase a disk that a program has for itself.
var errInUse = fault.New("Something on the node uses this disk, so nothing was erased.")

// FindDisk returns the disk that an ID stands for, if somebody may erase it.
func (s *System) FindDisk(ctx context.Context, id string, reserved map[string]string) (Disk, error) {
	_, disk, err := s.findDisk(ctx, id, reserved)
	return disk, err
}

func (s *System) findDisk(ctx context.Context, id string, reserved map[string]string) (block, Disk, error) {
	devices, err := s.devices(ctx)
	if err != nil {
		return block{}, Disk{}, err
	}
	view := s.look(devices, reserved)
	var found []block
	var disk Disk
	for _, device := range devices {
		if one := view.disk(ctx, device); id != "" && one.ID == id {
			found, disk = append(found, device), one
		}
	}
	switch len(found) {
	case 0:
		return block{}, Disk{}, ErrOtherDisk
	case 1:
		return found[0], disk, nil
	}
	return block{}, Disk{}, fault.New("Nodekeep cannot tell two disks of this node apart. Disconnect one of them.")
}

// FindPart returns the file system with a UUID, and its disk, if somebody could use it as it is.
func (s *System) FindPart(ctx context.Context, uuid string, reserved map[string]string) (Disk, Part, error) {
	devices, err := s.devices(ctx)
	if err != nil {
		return Disk{}, Part{}, err
	}
	view := s.look(devices, reserved)
	disks := view.partitions()
	for _, device := range devices {
		disks = append(disks, view.disk(ctx, device))
	}
	for _, disk := range disks {
		if i := slices.IndexFunc(disk.Parts, func(part Part) bool { return uuid != "" && part.UUID == uuid }); i >= 0 {
			return disk, disk.Parts[i], nil
		}
	}
	for _, disk := range disks { // It says better why not.
		if slices.Contains(disk.UUIDs, uuid) && disk.Problem != "" {
			return Disk{}, Part{}, fault.New("Nobody can use this disk here. " + disk.Problem)
		}
	}
	return Disk{}, Part{}, fault.New("This disk is not there any more, or something uses it already. Look at the page again.")
}

// FileSystemTools are the packages with the programs that make each kind of file system.
var FileSystemTools = map[string][]string{
	"ext4":  {"fdisk", "e2fsprogs"},
	"btrfs": {"fdisk", "e2fsprogs", "btrfs-progs"},
	"xfs":   {"fdisk", "e2fsprogs", "xfsprogs"},
}

// eraseTimeout is how long a large and slow disk may take for one program.
const eraseTimeout = 30 * time.Minute

// Erase makes one new file system on the whole disk that an ID stands for, and returns its
// UUID. It writes nothing unless the disk is still exactly the one with this ID. The label is
// cut where the file system has no room for it.
func (s *System) Erase(ctx context.Context, id string, reserved map[string]string, kind, label string, log func(string)) (uuid string, err error) {
	if FileSystemTools[kind] == nil {
		return "", fault.New("Nodekeep makes the file systems ext4, btrfs, and xfs.")
	}
	device, _, err := s.findDisk(ctx, id, reserved)
	if err != nil {
		return "", err
	}
	// As long as this is open, no other disk can get the same name, also if somebody pulls this
	// one and connects another. So whatever is checked below holds until the end.
	held, err := os.Open(s.path(device.Path))
	if err != nil {
		return "", ErrOtherDisk
	}
	defer held.Close()
	if err := checkNumber(held, device.Number); err != nil {
		return "", err
	}
	// The kernel allows this only if nobody else has the disk, or a part of it. That finds also
	// what lsblk does not know, such as a mount that only a container has.
	alone, err := os.OpenFile(s.path(device.Path), os.O_RDONLY|syscall.O_EXCL, 0)
	if errors.Is(err, unix.EBUSY) {
		return "", errInUse
	}
	if err != nil {
		return "", err
	}
	if err := alone.Close(); err != nil {
		return "", err
	}
	again, _, err := s.findDisk(ctx, id, reserved)
	if err != nil {
		return "", err
	}
	if again.Path != device.Path || again.Number != device.Number {
		return "", ErrOtherDisk
	}

	run := func(stdin string, args ...string) error {
		_, err := s.Runner.Output(ctx, command.Command{Args: args, Stdin: stdin, Timeout: eraseTimeout})
		return err
	}
	log("Make a new partition table on " + device.Path)
	if err := run("label: gpt\ntype=linux\n", "sfdisk", "--quiet", "--lock=yes", "--wipe=always", "--wipe-partitions=always", device.Path); err != nil {
		return "", err
	}
	if err := run("", "udevadm", "settle"); err != nil {
		return "", err
	}
	devices, err := s.devices(ctx)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(devices, func(other block) bool { return other.Path == device.Path && other.Number == device.Number })
	if i < 0 || len(devices[i].Children) != 1 {
		return "", fault.New("The new partition did not appear. Disconnect the disk, connect it again, and try once more.")
	}
	part := devices[i].Children[0].Path
	uuid = newUUID()
	var program []string
	switch kind {
	case "ext4":
		// Root alone gets the last part of a disk, which needs not be five percent of a large one.
		program = []string{"mkfs.ext4", "-q", "-F", "-m", "1", "-L", label[:min(len(label), 16)], "-U", uuid, part}
	case "btrfs":
		program = []string{"mkfs.btrfs", "-q", "-f", "-L", label, "-U", uuid, part}
	case "xfs":
		program = []string{"mkfs.xfs", "-q", "-f", "-L", label[:min(len(label), 12)], "-m", "uuid=" + uuid, part}
	}
	log("Make the file system " + kind + " on " + part)
	if err := run("", program...); err != nil {
		return "", err
	}
	return uuid, run("", "udevadm", "settle")
}

// checkNumber makes sure that a file is the device with a number such as "8:0".
func checkNumber(file *os.File, number string) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&fs.ModeDevice == 0 {
		return nil // Only a test has an ordinary file here.
	}
	if fmt.Sprintf("%d:%d", unix.Major(stat.Rdev), unix.Minor(stat.Rdev)) != number { //nolint:unconvert // It has another type on some computers.
		return ErrOtherDisk
	}
	return nil
}

func newUUID() string {
	var data [16]byte
	_, _ = rand.Read(data[:]) // It never fails.
	data[6], data[8] = data[6]&0x0f|0x40, data[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", data[:4], data[4:6], data[6:8], data[8:10], data[10:])
}

// PlacedDisk is a file system that the node mounts at a folder of its own.
type PlacedDisk struct{ Name, UUID, FileSystem string }

const (
	disksDir = "/srv"
	unitsDir = "/etc/systemd/system"
	// missingSource is what the node mounts in place of a disk that is not there. Whoever looks
	// into it gets an error.
	missingSource = "nodekeep-missing"
	// deviceWait is how long the start of the node waits for a disk.
	deviceWait = "30s"
)

var (
	validUUID     = regexp.MustCompile(`^[0-9A-Fa-f][0-9A-Fa-f-]{3,35}$`)
	validDiskName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,18}[a-z0-9])?$`)
)

// CheckDiskName says what is wrong with a name for a disk.
func CheckDiskName(name string) error {
	if !validDiskName.MatchString(name) {
		return fault.New("The name can have up to 20 lowercase letters, digits, and hyphens in between.")
	}
	return nil
}

// DiskFolder returns where the disk with a name is.
func DiskFolder(name string) string { return disksDir + "/" + name }

// Folder is where the files of the disk are.
func (d PlacedDisk) Folder() string { return DiskFolder(d.Name) }

// mountUnit is what systemd calls the mount. A unit has a hyphen in place of each slash.
func (d PlacedDisk) mountUnit() string { return "srv-" + escapeUnit(d.Name) + ".mount" }

// guardUnit keeps everything out of the folder while the disk is missing.
func (d PlacedDisk) guardUnit() string { return "nodekeep-disk-" + d.Name + ".service" }

func (d PlacedDisk) device() string { return "/dev/disk/by-uuid/" + d.UUID }

func (d PlacedDisk) deviceUnit() string { return `dev-disk-by\x2duuid-` + escapeUnit(d.UUID) }

func escapeUnit(name string) string { return strings.ReplaceAll(name, "-", `\x2d`) }

// units returns the files that tell systemd what to do with the disk, by their paths.
func (d PlacedDisk) units() map[string]string {
	check := ""
	if d.FileSystem == "ext4" { // The others look after themselves.
		unit := "systemd-fsck@" + d.deviceUnit() + ".service"
		check = "Requires=" + unit + "\nAfter=" + unit + "\n"
	}
	return map[string]string{
		// With nofail, the node starts without the disk too.
		filepath.Join(unitsDir, d.mountUnit()): `# From Nodekeep, which manages this disk.
[Unit]
Description=The disk ` + d.Name + ` of Nodekeep
Before=docker.service
` + check + `
[Mount]
What=` + d.device() + `
Where=` + d.Folder() + `
Type=` + d.FileSystem + `
Options=nosuid,nodev,nofail

[Install]
WantedBy=multi-user.target
`,
		// What this mounts has no answer for anybody. Without it, Docker would start apps with the
		// empty folder below, and they could take their files for deleted.
		filepath.Join(unitsDir, d.guardUnit()): `# From Nodekeep, which manages this disk.
[Unit]
Description=Keeps everything out of ` + d.Folder() + ` while its disk is missing
After=` + d.mountUnit() + `
Before=docker.service
ConditionPathIsMountPoint=!` + d.Folder() + `

[Service]
Type=oneshot
ExecStart=/bin/sh -c "exec 3<>/dev/fuse && exec mount --internal-only --types fuse --options ro,fd=3,rootmode=40000,user_id=0,group_id=0 ` + missingSource + ` ` + d.Folder() + `"

[Install]
WantedBy=multi-user.target
`,
		filepath.Join(unitsDir, d.deviceUnit()+".device.d", "nodekeep.conf"): `# From Nodekeep, which manages this disk.
[Unit]
JobRunningTimeoutSec=` + deviceWait + `
`,
	}
}

type mounted struct{ source, path, kind string }

// mountTable returns what is mounted on the node. The last one at a place is on top.
func (s *System) mountTable() []mounted {
	data, _ := os.ReadFile(s.path("/proc/self/mounts"))
	var list []mounted
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) > 2 {
			list = append(list, mounted{fields[0], fields[1], fields[2]})
		}
	}
	return list
}

// DiskState tells whether the files of a disk are there.
type DiskState int

// States of a disk that the node should have mounted.
const (
	DiskMissing DiskState = iota
	// DiskConnected is one that the node has not mounted.
	DiskConnected
	DiskMounted
)

// DiskState looks for a disk.
func (s *System) DiskState(d PlacedDisk) DiskState {
	if source := s.mountedAt(d.Folder()); source != "" && source != missingSource {
		return DiskMounted
	}
	if _, err := os.Stat(s.path(d.device())); err != nil {
		return DiskMissing
	}
	return DiskConnected
}

func (s *System) mountedAt(folder string) (source string) {
	for _, mount := range s.mountTable() {
		if mount.path == folder {
			source = mount.source
		}
	}
	return source
}

// CheckDiskFolder makes sure that nothing is in the way of a disk with a name.
func (s *System) CheckDiskFolder(name string) error {
	folder := DiskFolder(name)
	entries, err := os.ReadDir(s.path(folder))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil || len(entries) > 0 || s.mountedAt(folder) != "":
		return fault.Newf("There is something at %s already. Choose another name.", folder)
	}
	return nil
}

// Mount mounts a disk now, and at each start of the node. It can be repeated.
func (s *System) Mount(ctx context.Context, d PlacedDisk) error {
	if err := s.installDisk(ctx, d); err != nil {
		return err
	}
	switch s.DiskState(d) {
	case DiskMounted:
		return nil
	case DiskMissing:
		return fault.New("The disk is not connected.")
	case DiskConnected:
	}
	if s.mountedAt(d.Folder()) == missingSource {
		// For systemd, whatever is mounted at the folder is the unit.
		if err := s.systemctl(ctx, "stop", d.mountUnit()); err != nil {
			return err
		}
	}
	if err := s.systemctl(ctx, "start", d.mountUnit()); err != nil || s.DiskState(d) != DiskMounted {
		slog.Error("cannot mount a disk", "disk", d.Name, "error", err)
		return errors.Join(fault.New("The node cannot mount the disk. Its file system may be damaged. The log of the node says more."), s.guard(context.WithoutCancel(ctx), d))
	}
	return nil
}

// Guard keeps everything out of the folder of a disk that is not mounted.
func (s *System) Guard(ctx context.Context, d PlacedDisk) error {
	if s.mountedAt(d.Folder()) != "" {
		return nil
	}
	if err := s.installDisk(ctx, d); err != nil {
		return err
	}
	return s.guard(ctx, d)
}

func (s *System) guard(ctx context.Context, d PlacedDisk) error {
	return s.systemctl(ctx, "start", d.guardUnit())
}

// installDisk makes the folder of a disk, and tells systemd about it.
func (s *System) installDisk(ctx context.Context, d PlacedDisk) error {
	if s.mountedAt(d.Folder()) == "" {
		if err := s.CheckDiskFolder(d.Name); err != nil {
			return err
		}
		if err := os.MkdirAll(s.path(d.Folder()), 0o755); err != nil {
			return err
		}
		// Nobody can write into the folder while the disk is not there, also not root.
		if _, err := s.output(ctx, "chattr", "+i", s.path(d.Folder())); err != nil {
			slog.Warn("cannot protect the empty folder of a disk", "folder", d.Folder(), "error", err)
		}
	}
	units, changed := d.units(), false
	for path, content := range units {
		if old, err := os.ReadFile(s.path(path)); err == nil && string(old) == content {
			continue
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(s.path(path)), 0o755), s.write(path, content)); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		if err := s.systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
	}
	return s.systemctl(ctx, "enable", "--quiet", d.mountUnit(), d.guardUnit())
}

// Unmount takes a disk out of use, whether it is there or not. It can be repeated.
func (s *System) Unmount(ctx context.Context, d PlacedDisk) error {
	if s.mountedAt(d.Folder()) != "" {
		if err := s.systemctl(ctx, "stop", d.mountUnit()); err != nil || s.mountedAt(d.Folder()) != "" {
			slog.Error("cannot unmount a disk", "disk", d.Name, "error", err)
			return fault.New("A program on the node still uses the disk. Close it, or whoever is signed in over SSH leaves its folder.")
		}
	}
	units := d.units()
	if _, err := os.Stat(s.path(filepath.Join(unitsDir, d.mountUnit()))); err == nil {
		if err := s.systemctl(ctx, "disable", "--quiet", d.mountUnit(), d.guardUnit()); err != nil {
			return err
		}
	}
	for path := range units {
		if err := os.Remove(s.path(path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	// The folder has only the file of Nodekeep, as a rule.
	_ = os.Remove(s.path(filepath.Join(unitsDir, d.deviceUnit()+".device.d")))
	if err := s.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if _, err := os.Stat(s.path(d.Folder())); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, err := s.output(ctx, "chattr", "-i", s.path(d.Folder())); err != nil {
		slog.Warn("cannot take the protection of a folder away", "folder", d.Folder(), "error", err)
	}
	return os.Remove(s.path(d.Folder()))
}

// StillUsed reports whether something has a disk open although the node has unmounted it, such
// as a container that sees all folders of the node.
func (s *System) StillUsed(d PlacedDisk) bool {
	file, err := os.OpenFile(s.path(d.device()), os.O_RDONLY|syscall.O_EXCL, 0)
	if err == nil {
		file.Close()
	}
	return errors.Is(err, unix.EBUSY)
}
