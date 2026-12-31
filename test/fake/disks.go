package fake

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// Disk is a disk of the node, with one partition at most.
type Disk struct {
	Name, Model, Serial, Bus string
	Rotates                  bool
	Size                     uint64
	// FileSystem is that of its partition. Without one, the disk is empty.
	FileSystem, Label, UUID string
	Used                    uint64
	// Damaged tells that the node cannot mount it, and Hopeless that no repair helps.
	Damaged, Hopeless bool
	// Checking tells that the node checks its file system right now.
	Checking bool
	// Open tells that a program has a file on it open, so that systemd cannot unmount it when
	// somebody pulls it.
	Open bool
	// On is the name of the disk of which this is another partition.
	On string

	unplugged bool
	// at is where the partition of the system is, which is always mounted.
	at string
}

func disks() []*Disk {
	return []*Disk{
		{Name: "nvme0n1", Model: "Example NVMe 256", Serial: "EX-256-01", Bus: "nvme", Size: 256060514304, FileSystem: "ext4", Label: "root", UUID: "5a1e0f6c-0000-4000-8000-000000000001", at: "/"},
		{Name: "mmcblk0", Size: 31914983424, Serial: "0x1f2e3d4c"},
		{Name: "sda", Model: "Example Portable", Serial: "EX-1000-07", Bus: "usb", Rotates: true, Size: 1000204886016, FileSystem: "ext4", Label: "backup", UUID: "5a1e0f6c-0000-4000-8000-0000000000aa", Used: 214 << 30},
	}
}

// none is the file system of a partition without one.
const none = "none"

func (d *Disk) partition() string {
	if d.On != "" {
		return d.Name
	}
	if d.Bus == "nvme" || d.Bus == "" {
		return d.Name + "p1"
	}
	return d.Name + "1"
}

// start is what the beginning of the partition says. Each new file system is another one.
func (d *Disk) start() []byte {
	data := make([]byte, 128<<10)
	copy(data[4096:], d.UUID)
	if d.FileSystem == "ext4" {
		const block = 4096
		about := data[1024:]
		binary.LittleEndian.PutUint16(about[0x38:], 0xef53)
		binary.LittleEndian.PutUint32(about[0x4:], uint32(d.Size/block))          //nolint:gosec // The disks of a home are smaller.
		binary.LittleEndian.PutUint32(about[0xc:], uint32((d.Size-d.Used)/block)) //nolint:gosec // The same.
		binary.LittleEndian.PutUint32(about[0x18:], 2)
	}
	return data
}

// Plug connects a disk, also one that was there before.
func (h *Host) Plug(disk Disk) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.disks = append(slices.DeleteFunc(h.disks, func(d *Disk) bool { return d.Name == disk.Name }), &disk)
	return h.appear(&disk)
}

// appear makes the files that the kernel and udev make for a disk. The caller holds h.mu.
func (h *Host) appear(d *Disk) error {
	dev := filepath.Join(h.Root, "dev")
	id := filepath.Join(dev, "disk/by-uuid")
	failed := errors.Join(os.MkdirAll(id, 0o700), os.WriteFile(filepath.Join(dev, d.Name), []byte("the table of "+d.UUID), 0o600))
	if d.FileSystem == "" {
		return failed
	}
	failed = errors.Join(failed, os.WriteFile(filepath.Join(dev, d.partition()), d.start(), 0o600))
	if d.UUID == "" {
		return failed
	}
	link := filepath.Join(id, d.UUID)
	_ = os.Remove(link)
	return errors.Join(failed, os.Symlink("../../"+d.partition(), link))
}

// Unplug pulls a disk. Systemd unmounts it then.
func (h *Host) Unplug(name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := h.disk(name)
	if d == nil {
		return fmt.Errorf("there is no disk %s", name)
	}
	d.unplugged = true
	dev := filepath.Join(h.Root, "dev")
	err := errors.Join(os.Remove(filepath.Join(dev, d.partition())), os.Remove(filepath.Join(dev, "disk/by-uuid", d.UUID)))
	if d.Open {
		return err
	}
	for folder, source := range h.mounts() {
		if source == "/dev/"+d.partition() {
			err = errors.Join(err, h.hide(folder, d))
		}
	}
	return errors.Join(err, h.remount(func(source, _ string) bool { return source == "/dev/"+d.partition() }, ""))
}

// Change changes a disk, for example how damaged it is.
func (h *Host) Change(name string, change func(*Disk)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	change(h.disk(name))
}

// repair does what the programs do that repair a file system.
func (h *Host) repair(args []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := slices.IndexFunc(h.disks, func(d *Disk) bool { return strings.HasSuffix(args[len(args)-1], "/"+d.UUID) && !d.unplugged })
	switch {
	case i < 0:
		return &command.ExitError{Code: 8, Output: []byte("No such file or directory")}
	case h.disks[i].Hopeless:
		return &command.ExitError{Code: 4, Output: []byte("Bad magic number in super-block")}
	}
	h.disks[i].Damaged = false
	return &command.ExitError{Code: 1, Output: []byte("FILE SYSTEM WAS MODIFIED")}
}

// checks answers whether the node checks the file system of a disk, as the name of the unit
// says. The caller holds h.mu.
func (h *Host) checks(unit string) []byte {
	unit = strings.ReplaceAll(unit, `\x2d`, "-")
	if slices.ContainsFunc(h.disks, func(d *Disk) bool { return d.Checking && !d.unplugged && strings.Contains(unit, d.UUID) }) {
		return []byte("activating\n")
	}
	return []byte("inactive\n")
}

// Replug brings a disk back.
func (h *Host) Replug(name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := h.disk(name)
	if d == nil {
		return fmt.Errorf("there is no disk %s", name)
	}
	d.unplugged = false
	if d.Open { // Linux does not give its name away as long as somebody uses the old one.
		d.Name += "x"
	}
	return h.appear(d)
}

func (h *Host) disk(name string) *Disk {
	i := slices.IndexFunc(h.disks, func(d *Disk) bool { return d.Name == name || d.partition() == name })
	if i < 0 {
		return nil
	}
	return h.disks[i]
}

// mounts returns where the devices of the node are mounted, by the folder. The caller holds
// h.mu.
func (h *Host) mounts() map[string]string {
	data, _ := os.ReadFile(filepath.Join(h.Root, "proc/self/mounts"))
	found := map[string]string{}
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) > 1 {
			found[fields[1]] = fields[0]
		}
	}
	return found
}

// remount takes some mounts away, and adds a line.
func (h *Host) remount(gone func(source, folder string) bool, added string) error {
	name := filepath.Join(h.Root, "proc/self/mounts")
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	var text strings.Builder
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); !gone(fields[0], fields[1]) {
			text.WriteString(line)
		}
	}
	return os.WriteFile(name, []byte(text.String()+added), 0o600)
}

// lost reports whether a folder is on a disk that is missing.
func (h *Host) lost(folder string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for at, source := range h.mounts() {
		if source == "nodekeep-missing" && (folder == at || strings.HasPrefix(folder, at+"/")) {
			return true
		}
	}
	return false
}

// listDisks answers like lsblk.
func (h *Host) listDisks() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	mounts := h.mounts()
	list := []map[string]any{{"name": "zram0", "path": "/dev/zram0", "type": "disk", "size": 2147483648, "mountpoints": []string{"[SWAP]"}}}
	parts := map[string][]map[string]any{} // by the names of their disks
	for i, d := range h.disks {
		if d.unplugged || d.FileSystem == "" {
			continue
		}
		at := []string{}
		for folder, source := range mounts {
			if source == "/dev/"+d.partition() {
				at = append(at, folder)
			}
		}
		if d.at != "" {
			at = append(at, d.at)
		}
		on := cmp.Or(d.On, d.Name)
		parts[on] = append(parts[on], map[string]any{
			"name": d.partition(), "path": "/dev/" + d.partition(), "type": "part", "size": d.Size - 1<<20, "start": 2048 * (len(parts[on]) + 1), "mountpoints": at, "fstype": strings.TrimPrefix(d.FileSystem, none), "label": d.Label, "uuid": d.UUID, "maj:min": "8:" + strconv.Itoa(16*i+1),
		})
	}
	for i, d := range h.disks {
		if d.unplugged || d.On != "" {
			continue
		}
		item := map[string]any{
			"name": d.Name, "path": "/dev/" + d.Name, "type": "disk", "size": d.Size, "model": d.Model, "serial": d.Serial, "tran": d.Bus, "rota": d.Rotates, "mountpoints": []any{nil}, "maj:min": "8:" + strconv.Itoa(16*i),
		}
		if len(parts[d.Name]) > 0 {
			item["children"] = parts[d.Name]
		}
		list = append(list, item)
	}
	return json.Marshal(map[string]any{"blockdevices": list})
}

// format does what sfdisk and the programs for file systems do.
func (h *Host) format(args []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := h.disk(strings.TrimPrefix(args[len(args)-1], "/dev/"))
	if d == nil || d.unplugged {
		return errors.New(args[len(args)-1] + " does not exist")
	}
	_ = os.Remove(filepath.Join(h.Root, "dev/disk/by-uuid", d.UUID))
	kind, isFormat := strings.CutPrefix(args[0], "mkfs.")
	if !isFormat { // A new partition has no file system yet.
		d.FileSystem, d.Label, d.UUID, d.Used, d.Damaged = none, "", "", 0, false
		return h.appear(d)
	}
	d.FileSystem = kind
	for i, arg := range args {
		switch arg {
		case "-L":
			d.Label = args[i+1]
		case "-U":
			d.UUID = args[i+1]
		case "-m":
			if uuid, ok := strings.CutPrefix(args[i+1], "uuid="); ok {
				d.UUID = uuid
			}
		}
	}
	return h.appear(d)
}

// mountUnit starts or stops what mounts a disk, or what takes the place of a missing one. The
// caller holds h.mu.
func (h *Host) mountUnit(action, name string) error {
	if action != "start" && action != "stop" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(h.Root, "etc/systemd/system", name))
	if err != nil {
		return errors.New("Unit " + name + " not found.")
	}
	value := func(key string) string {
		_, rest, _ := strings.Cut(string(data), "\n"+key+"=")
		value, _, _ := strings.Cut(rest, "\n")
		return value
	}
	folder := strings.TrimPrefix(value("ConditionPathIsMountPoint"), "!")
	if folder != "" {
		if _, there := h.mounts()[folder]; there {
			return nil
		}
		return h.remount(func(string, string) bool { return false }, "nodekeep-missing "+folder+" fuse ro 0 0\n")
	}
	folder = value("Where")
	if action == "stop" {
		source := h.mounts()[folder]
		if err := h.remount(func(_, at string) bool { return at == folder }, ""); err != nil || !strings.HasPrefix(source, "/dev/") {
			return err
		}
		return h.hide(folder, h.disk(filepath.Base(source)))
	}
	target, err := os.Readlink(filepath.Join(h.Root, value("What")))
	if err != nil {
		return errors.New("Dependency failed for " + name + ".")
	}
	if d := h.disk(filepath.Base(target)); d.Damaged || d.Checking {
		return errors.New("Job for " + name + " failed.")
	}
	if err := h.show(folder, h.disk(filepath.Base(target))); err != nil {
		return err
	}
	return h.remount(func(string, string) bool { return false }, "/dev/"+filepath.Base(target)+" "+folder+" "+value("Type")+" rw 0 0\n")
}

// Unmounted returns where a file of a disk is while the disk is not mounted.
func (h *Host) Unmounted(uuid, file string) string {
	return filepath.Join(h.Root, "unmounted", uuid, file)
}

// hide keeps the files of a disk that is not mounted any more, and leaves an empty folder.
func (h *Host) hide(folder string, d *Disk) error {
	at, kept := filepath.Join(h.Root, folder), h.Unmounted(d.UUID, "")
	return errors.Join(os.RemoveAll(kept), os.MkdirAll(filepath.Dir(kept), 0o700), os.Rename(at, kept), os.Mkdir(at, 0o755))
}

// show brings the files of a disk back that hide has kept.
func (h *Host) show(folder string, d *Disk) error {
	at, kept := filepath.Join(h.Root, folder), h.Unmounted(d.UUID, "")
	if _, err := os.Stat(kept); err != nil {
		return nil // It was never mounted.
	}
	return errors.Join(os.Remove(at), os.Rename(kept, at))
}
