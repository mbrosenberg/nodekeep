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
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// ErrOtherDisk is why nobody can erase a disk that is not the one of the plan any more.
var ErrOtherDisk = fault.New("This disk is not as it was when the page showed it. Nothing was erased. Look at the page again.")

// errInUse is why nobody can erase a disk that a program has for itself.
var errInUse = fault.New("Something on the node uses this disk, so nothing was erased.")

// FindDisk returns the disk that a fingerprint stands for, if somebody may erase it.
func (s *System) FindDisk(ctx context.Context, fingerprint string, reserved map[string]string) (Disk, error) {
	_, disk, err := s.findDisk(ctx, fingerprint, reserved)
	return disk, err
}

func (s *System) findDisk(ctx context.Context, fingerprint string, reserved map[string]string) (block, Disk, error) {
	devices, err := s.devices(ctx)
	if err != nil {
		return block{}, Disk{}, err
	}
	view := s.look(devices, reserved)
	var found []block
	var disk Disk
	for _, device := range devices {
		if one := view.disk(ctx, device); fingerprint != "" && one.Fingerprint == fingerprint {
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
		if _, there := disk.Systems[uuid]; there && disk.Problem != "" {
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

// Erase makes one new file system on the whole disk that a fingerprint stands for, and returns its
// UUID. It writes nothing unless the disk is still exactly the one with this fingerprint. The label is
// cut where the file system has no room for it.
func (s *System) Erase(ctx context.Context, fingerprint string, reserved map[string]string, kind, label string, log func(string)) (uuid string, err error) {
	if FileSystemTools[kind] == nil {
		return "", fault.New("Nodekeep makes the file systems ext4, btrfs, and xfs.")
	}
	device, _, err := s.findDisk(ctx, fingerprint, reserved)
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
	again, _, err := s.findDisk(ctx, fingerprint, reserved)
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
	// checkWait is how long it waits for the check of a file system, which goes on after that.
	checkWait = "2min"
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
	if name == VolumesFolder {
		return fault.New("Nodekeep needs this name itself. Choose another one.")
	}
	return nil
}

// VolumesFolder is the folder of a disk with the volumes that Nodekeep has brought there. What
// begins with a dot in it is on its way, or the old copy of what has gone somewhere else.
const VolumesFolder = "nodekeep-volumes"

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

// checkUnit checks the file system before systemd mounts it.
func (d PlacedDisk) checkUnit() string { return "systemd-fsck@" + d.deviceUnit() + ".service" }

// units returns the files that tell systemd what to do with the disk, by their paths.
func (d PlacedDisk) units() map[string]string {
	check := ""
	if d.FileSystem == "ext4" { // The others look after themselves.
		check = "Requires=" + d.checkUnit() + "\nAfter=" + d.checkUnit() + "\n"
	}
	return map[string]string{
		// With nofail, the node starts without the disk too.
		filepath.Join(unitsDir, d.mountUnit()): `# From Nodekeep, which manages this disk.
[Unit]
Description=The disk ` + d.Name + ` of Nodekeep
Before=docker.service
JobTimeoutSec=` + checkWait + `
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
		// empty folder below, and they could take their files for deleted. Only the classic call may
		// mount it: after the newer ones, mount looks at the folder again. If the kernel keeps an audit,
		// that look asks for an answer, and only mount itself could give it.
		filepath.Join(unitsDir, d.guardUnit()): `# From Nodekeep, which manages this disk.
[Unit]
Description=Keeps everything out of ` + d.Folder() + ` while its disk is missing
After=` + d.mountUnit() + `
Before=docker.service
ConditionPathIsMountPoint=!` + d.Folder() + `

[Service]
Type=oneshot
TimeoutStartSec=30s
Environment=LIBMOUNT_FORCE_MOUNT2=always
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

// DiskState tells whether the files of a disk are there.
type DiskState int

// States of a disk that the node should have mounted.
const (
	DiskMissing DiskState = iota
	// DiskChecking is one whose file system the node still checks.
	DiskChecking
	// DiskConnected is one that the node has not mounted.
	DiskConnected
	DiskMounted
)

// DiskState looks for a disk.
func (s *System) DiskState(ctx context.Context, d PlacedDisk) DiskState {
	if source := s.mountedAt(d.Folder()); source != "" && source != missingSource && !s.dead(source) {
		return DiskMounted
	}
	if _, err := os.Stat(s.path(d.device())); err != nil {
		return DiskMissing
	}
	if d.FileSystem == "ext4" {
		if state, err := s.output(ctx, "systemctl", "show", "--property=ActiveState", "--value", d.checkUnit()); err == nil && state == "activating" {
			return DiskChecking
		}
	}
	return DiskConnected
}

func (s *System) mountedAt(folder string) string {
	table, _ := s.MountTable()
	source := ""
	for _, mount := range table {
		if mount.path == folder {
			source = mount.source
		}
	}
	return source
}

// dead reports whether the device of a mount is gone. Such a mount stays as long as a program
// has something open there, and the same disk then comes back as another device.
func (s *System) dead(source string) bool {
	if !strings.HasPrefix(source, "/dev/") {
		return false
	}
	_, err := os.Stat(s.path(source))
	return errors.Is(err, fs.ErrNotExist)
}

// detach takes a dead mount away from the folder of a disk. Whoever still has something open
// there keeps it, and gets errors.
func (s *System) detach(ctx context.Context, d PlacedDisk) error {
	for source := s.mountedAt(d.Folder()); s.dead(source); {
		if _, err := s.output(ctx, "umount", "--lazy", d.Folder()); err != nil {
			return err
		}
		now := s.mountedAt(d.Folder())
		if now == source {
			return fault.Newf("The node cannot take the old disk away from %s. Restart the node.", d.Folder())
		}
		source = now
	}
	return nil
}

// OffDisk returns where a folder on a disk really is if a link leads away from the disk. Whoever
// has had the disk can have put it there. It is empty if the folder is where it should be.
func (s *System) OffDisk(d PlacedDisk, folder string) string {
	if target := host.Follow(s.Root, folder, func(string) {}); !host.Within(target, d.Folder()) {
		return target
	}
	return ""
}

// CheckDiskFolder makes sure that nothing is in the way of a disk with a name.
func (s *System) CheckDiskFolder(name string) error {
	folder := DiskFolder(name)
	entries, err := os.ReadDir(s.path(folder))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil || len(entries) > 0 || s.mountedAt(folder) != "":
		return fault.Newf("There is something at %s already. Move it away, or choose another name.", folder)
	}
	return nil
}

// Errors of Mount.
var (
	// ErrChecking is why a disk is not mounted yet. Somebody has to mount it later.
	ErrChecking = fault.New("The node still checks the file system of the disk, which can take hours.")
	// ErrDamaged is why it cannot be mounted.
	ErrDamaged = fault.New("The node cannot mount the disk. Its file system may be damaged. The log of the node says more.")
)

// Mount mounts a disk now, and at each start of the node. It can be repeated.
func (s *System) Mount(ctx context.Context, d PlacedDisk) error {
	if err := errors.Join(s.detach(ctx, d), s.installDisk(ctx, d)); err != nil {
		return err
	}
	switch s.DiskState(ctx, d) {
	case DiskMounted:
		return nil
	case DiskMissing:
		return fault.New("The disk is not connected.")
	case DiskChecking:
		return errors.Join(ErrChecking, s.guard(ctx, d))
	case DiskConnected:
	}
	// For systemd, whatever is or was mounted at the folder is the unit, also what stands for a
	// missing disk.
	if err := s.systemctl(ctx, "stop", d.mountUnit()); err != nil {
		return err
	}
	err := s.systemctl(ctx, "start", d.mountUnit())
	switch state := s.DiskState(ctx, d); {
	case err == nil && state == DiskMounted:
		return nil
	case state == DiskChecking: // The unit does not wait for the end of a long check.
		return errors.Join(ErrChecking, s.guard(ctx, d))
	}
	slog.Error("cannot mount a disk", "disk", d.Name, "error", err)
	return errors.Join(ErrDamaged, s.guard(context.WithoutCancel(ctx), d))
}

// repairs are the programs that repair the file systems, with their packages. The kernel does
// for btrfs what is safe, so that has none.
var repairs = map[string]struct {
	pack string
	args []string
}{
	"ext4":  {"e2fsprogs", []string{"e2fsck", "-f", "-y"}},
	"xfs":   {"xfsprogs", []string{"xfs_repair"}},
	"exfat": {"exfatprogs", []string{"fsck.exfat", "-y"}},
}

// RepairTools returns the packages that Repair needs for a file system.
func RepairTools(fileSystem string) []string {
	if repair, ok := repairs[fileSystem]; ok {
		return []string{repair.pack}
	}
	return nil
}

// repairTimeout is how long the check of a large and slow disk may take.
const repairTimeout = 24 * time.Hour

// Repair checks the file system of a disk that is not mounted, and repairs what it can.
func (s *System) Repair(ctx context.Context, d PlacedDisk) error {
	repair, ok := repairs[d.FileSystem]
	if !ok {
		return nil
	}
	_, err := s.Runner.Output(ctx, command.Command{Args: append(slices.Clone(repair.args), d.device()), Timeout: repairTimeout})
	if command.ExitCode(err) == 1 && d.FileSystem != "xfs" { // It has repaired something.
		return nil
	}
	if err != nil {
		slog.Error("cannot repair a disk", "disk", d.Name, "error", err)
		return fault.New("Nobody can repair the file system of this disk here. Use another disk with the same name, and restore the backups.")
	}
	return nil
}

// Guard keeps everything out of the folder of a disk that is not mounted.
func (s *System) Guard(ctx context.Context, d PlacedDisk) error {
	if err := s.detach(ctx, d); err != nil {
		return err
	}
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
	if err := s.detach(ctx, d); err != nil {
		return err
	}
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
