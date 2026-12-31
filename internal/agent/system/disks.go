package system

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Disk is a disk of the node, an SD card, or several disks that are combined, such as a RAID.
type Disk struct {
	// ID stays the same if the disk gets another place on the node. Disks that are combined have none.
	ID string
	// Title is for example "NVMe disk", and Label what the user has called it, if anything. Serial
	// is the number that is printed on it.
	Title, Model, Label, Serial string
	Size                        uint64
	// Speed is about how many bytes a disk of this kind reads or writes in a second.
	Speed  uint64
	Mounts []Mount
	Condition
	// Answered tells that the disk has said how it is, and Asleep that nobody has asked it,
	// because that would wake it.
	Answered, Asleep bool

	// Fingerprint stands for this disk with exactly what is on it now. It is empty if nobody may
	// erase it.
	Fingerprint string
	// Parts are the file systems on a disk that nobody uses.
	Parts []Part
	// Problem says why nobody can use the disk here.
	Problem string
	// Systems are the sizes of all file systems on it, by their UUIDs.
	Systems map[string]uint64
}

// System reports whether the node has started from the disk, or needs it to run.
func (d Disk) System() bool {
	return slices.ContainsFunc(d.Mounts, func(m Mount) bool { return ofSystem(m.Path) })
}

func ofSystem(path string) bool {
	return slices.Contains([]string{"/", "/boot", "/boot/efi", "/boot/firmware", "/usr", "/var"}, path)
}

// Condition is how a disk says that it is.
type Condition struct {
	// Healthy is nil if the disk does not say it. Reason says why it is not.
	Healthy *bool  `json:"healthy,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// Worn is how much of its life is used, in percent, and Temperature in degrees Celsius.
	Worn        *int `json:"worn,omitempty"`
	Temperature *int `json:"temperature,omitempty"`
	// Damaged is how many of its sectors cannot be read any more, or were replaced by others.
	Damaged *uint64 `json:"damaged,omitempty"`
}

// Mount is a file system of a disk.
type Mount struct {
	Path        string
	Used, Total uint64
}

// Part is a file system that is not mounted, or a partition without one that is known.
type Part struct {
	FileSystem, Label string
	// UUID is empty if the node cannot use the file system as it is.
	UUID string
	Size uint64
	// Used is nil if nobody knows it.
	Used *uint64
}

type block struct {
	Name, Path, Type string
	Size             uint64
	Vendor, Model    string
	Serial, WWN      string
	Bus              string   `json:"tran"`
	Rotates          bool     `json:"rota"`
	ReadOnly         bool     `json:"ro"`
	Mounts           []string `json:"mountpoints"`
	FileSystem       string   `json:"fstype"`
	Label, UUID      string
	PartUUID         string
	PartLabel        string
	PartType         string
	Start            uint64
	Number           string `json:"maj:min"`
	Children         []block
}

// all returns the block itself and everything on it.
func (b block) all() []block {
	list := []block{b}
	for _, child := range b.Children {
		list = append(list, child.all()...)
	}
	return list
}

// leaves returns what has no other blocks on it: the partitions, or the disk itself.
func (b block) leaves() []block {
	return slices.DeleteFunc(b.all(), func(part block) bool { return len(part.Children) > 0 })
}

func (b block) model() string {
	model := strings.TrimSpace(b.Model)
	if vendor := strings.TrimSpace(b.Vendor); vendor != "" && vendor != "ATA" && !strings.HasPrefix(vendor, "0x") && !strings.HasPrefix(model, vendor) {
		return strings.TrimSpace(vendor + " " + model)
	}
	return model
}

// mounts returns the file systems on a disk and all its parts, except for those of others. The
// same one can be mounted at several places.
func (b block) mounts(measure func(string) (Mount, error), others map[string]bool) []Mount {
	if others[b.Path] {
		return nil
	}
	var mounts []Mount
	var shortest string
	for _, path := range b.Mounts {
		if strings.HasPrefix(path, "/") && (shortest == "" || len(path) < len(shortest)) {
			shortest = path
		}
	}
	if shortest != "" {
		if mount, err := measure(shortest); err == nil {
			mounts = append(mounts, mount)
		}
	}
	for _, child := range b.Children {
		mounts = append(mounts, child.mounts(measure, others)...)
	}
	return mounts
}

// kind returns what the disk is called, and about how many bytes such a disk reads or writes in a
// second.
func (b block) kind() (title string, speed uint64) {
	switch {
	case strings.HasPrefix(b.Name, "nvme"):
		return "NVMe disk", 500 << 20
	case strings.HasPrefix(b.Name, "mmcblk"):
		return "SD card", 40 << 20
	case b.Bus == "usb":
		return "USB disk", 100 << 20
	case b.Rotates && b.Bus == "sata":
		return "Hard disk", 100 << 20
	case b.Bus == "sata":
		return "SSD", 300 << 20
	}
	return "Disk", 100 << 20
}

// id returns a name that only this disk has. Some enclosures give all their disks the same
// serial number.
func (b block) id() string {
	return strings.Join(strings.Fields(cmp.Or(b.WWN, b.Serial, b.Name)+" "+b.Model+" "+strconv.FormatUint(b.Size, 10)), "-")
}

// ids returns the names of all disks. If two have the same, the place where each is counts too.
func ids(devices []block) []string {
	list, times := make([]string, len(devices)), map[string]int{}
	for i, device := range devices {
		list[i] = device.id()
		times[list[i]]++
	}
	for i, device := range devices {
		if times[list[i]] > 1 {
			list[i] += "-" + device.Name
		}
	}
	return list
}

// disk describes the device itself, with nothing that is on it.
func (b block) disk(id string) Disk {
	title, speed := b.kind()
	return Disk{ID: id, Title: title, Speed: speed, Model: b.model(), Label: b.label(), Serial: strings.TrimSpace(b.Serial), Size: b.Size, Systems: map[string]uint64{}}
}

// label returns what the user has called the disk. Only a file system that is in use says so: the
// parts of a RAID have the name of the node, and a stick that somebody has plugged in can have
// any name. Those of the disk that the node starts from say nothing.
func (b block) label() string {
	if b.holds("/") {
		return ""
	}
	name := ""
	if slices.ContainsFunc(b.Mounts, func(path string) bool { return strings.HasPrefix(path, "/") }) {
		name = b.Label
	}
	for _, child := range b.Children {
		name = cmp.Or(name, child.label())
	}
	return name
}

// holds reports whether something on the disk is mounted at a path.
func (b block) holds(path string) bool {
	return slices.Contains(b.Mounts, path) || slices.ContainsFunc(b.Children, func(child block) bool { return child.holds(path) })
}

// Measure returns how full the file system of a path is.
func (s *System) Measure(path string) (Mount, error) {
	measure := s.Statfs
	if measure == nil {
		measure = func(path string) (host.Filesystem, error) { return host.Statfs(s.path(path)) }
	}
	disk, err := measure(path)
	return Mount{Path: path, Total: disk.Total, Used: disk.Total - disk.Available}, err
}

// FileSystem is one that has room for more than the node itself.
type FileSystem struct {
	UUID, Title string
	Size        uint64
}

// FileSystems returns those that the node could use, but not those that it has started from,
// and not those with one of the folders in used.
func (s *System) FileSystems(ctx context.Context, used ...string) ([]FileSystem, error) {
	devices, err := s.devices(ctx)
	if err != nil {
		return nil, err
	}
	var mounted []string
	for _, device := range devices {
		for _, part := range device.all() {
			mounted = append(mounted, part.Mounts...)
		}
	}
	taken := map[string]bool{}
	for _, folder := range append([]string{"/", "/boot", "/boot/firmware", "/home", "/var"}, used...) {
		for ; folder != "/" && !slices.Contains(mounted, folder); folder = filepath.Dir(folder) {
		}
		taken[folder] = true
	}
	var systems []FileSystem
	for _, device := range devices {
		for _, part := range device.all() {
			// Each disk of a RAID has the same file system on it.
			known := slices.ContainsFunc(systems, func(f FileSystem) bool { return f.UUID == part.UUID })
			if slices.Contains(keepable, part.FileSystem) && part.UUID != "" && !known && !slices.ContainsFunc(part.Mounts, func(path string) bool { return taken[path] }) {
				title, _ := device.kind()
				systems = append(systems, FileSystem{UUID: part.UUID, Title: strings.TrimSpace(title + " " + cmp.Or(part.Label, device.model())), Size: part.Size})
			}
		}
	}
	return systems, nil
}

// Disks returns those of the node. It asks those that ask chooses by their ID how they are,
// unless they sleep.
func (s *System) Disks(ctx context.Context, ask func(id string) bool) ([]Disk, error) {
	devices, err := s.devices(ctx)
	if err != nil {
		return nil, err
	}
	disks, names := make([]Disk, len(devices)), ids(devices)
	var jobs sync.WaitGroup
	for i, device := range devices { // Some take a while to answer.
		disks[i] = device.disk(names[i])
		disks[i].Mounts = device.mounts(s.Measure, nil)
		if ask(names[i]) {
			jobs.Go(func() { s.examine(ctx, device, &disks[i]) })
		}
	}
	jobs.Wait()
	return disks, nil
}

// Layout returns the disks, and tells for each of them whether somebody could use it. It says
// nothing about how healthy they are. After the disks come partitions that nobody uses, and what
// is on several disks at once. reserved are the UUIDs of file systems, and the paths of devices,
// that nobody may erase or use, each with the reason.
func (s *System) Layout(ctx context.Context, reserved map[string]string) ([]Disk, error) {
	devices, err := s.devices(ctx)
	if err != nil {
		return nil, err
	}
	return s.look(devices, reserved).disks(ctx), nil
}

func (s *System) devices(ctx context.Context) ([]block, error) {
	output, err := s.output(ctx, "lsblk", "--json", "--bytes", "--output", "NAME,PATH,TYPE,SIZE,VENDOR,MODEL,SERIAL,WWN,TRAN,ROTA,RO,MOUNTPOINTS,FSTYPE,LABEL,UUID,PARTUUID,PARTLABEL,PARTTYPE,START,MAJ:MIN")
	if err != nil {
		return nil, err
	}
	var list struct {
		Devices []block `json:"blockdevices"`
	}
	if err := json.Unmarshal([]byte(output), &list); err != nil {
		return nil, fmt.Errorf("read the list of disks: %w", err)
	}
	var devices []block
	for _, device := range list.Devices {
		if device.Type != "disk" || device.Size == 0 || strings.HasPrefix(device.Name, "zram") || strings.HasPrefix(device.Name, "mmcblk") && strings.Contains(device.Name, "boot") {
			continue
		}
		devices = append(devices, device)
	}
	return devices, nil
}

// examine asks a disk how it is. Many do not know it, such as SD cards.
func (s *System) examine(ctx context.Context, device block, disk *Disk) {
	if strings.HasPrefix(device.Name, "mmcblk") {
		// A chip on the board says in steps of ten percent how worn its two kinds of memory are.
		var a, b int
		if _, err := fmt.Sscanf(s.line("/sys/block/"+device.Name+"/device/life_time"), "0x%x 0x%x", &a, &b); err == nil && max(a, b) > 0 {
			worn, healthy := min((max(a, b)-1)*10, 100), max(a, b) <= 10
			disk.Title, disk.Answered, disk.Worn, disk.Healthy = "eMMC", true, &worn, &healthy
			if !healthy {
				disk.Reason = "It has used up its life."
			}
		}
		return
	}
	output, err := s.Runner.Output(ctx, command.Command{Args: []string{"smartctl", "--json", "--health", "--attributes", "--nocheck=standby", device.Path}})
	var exit *command.ExitError
	if errors.As(err, &exit) { // It tells of problems with its exit code.
		output = exit.Output
	}
	var report smartReport
	if json.Unmarshal(output, &report) != nil {
		return
	}
	disk.Condition = report.condition()
	disk.Answered = disk.Condition != Condition{}
	// It ends with the same code if it cannot open the disk, but that is an error.
	disk.Asleep = !disk.Answered && command.ExitCode(err) == smartAsleep &&
		!slices.ContainsFunc(report.Smartctl.Messages, func(message smartMessage) bool { return message.Severity == "error" })
}

// smartAsleep is how smartctl ends if a disk sleeps.
const smartAsleep = 2

// smartReport is what smartctl says about a disk.
type smartReport struct {
	Smartctl struct{ Messages []smartMessage }
	Status   *struct{ Passed bool } `json:"smart_status"`
	// Attributes are those of a disk with SATA.
	Attributes struct{ Table []smartAttribute } `json:"ata_smart_attributes"`
	// Grown is how many sectors of a disk with SAS were replaced.
	Grown       *uint64                `json:"scsi_grown_defect_list"`
	Temperature *struct{ Current int } `json:"temperature"`
	NVMe        *struct {
		Warning int     `json:"critical_warning"`
		Used    *int    `json:"percentage_used"`
		Errors  *uint64 `json:"media_errors"`
	} `json:"nvme_smart_health_information_log"`
	Endurance *struct {
		Used *int `json:"current_percent"`
	} `json:"endurance_used"`
}

type smartMessage struct{ Severity string }

type smartAttribute struct {
	ID         int
	Name       string
	WhenFailed string `json:"when_failed"`
	Raw        struct{ String string }
}

// Attributes of sectors that were replaced, and of those that cannot be read and wait for that.
const (
	replacedSectors = 5
	waitingSectors  = 197
)

// The bits of the warning of an NVMe disk.
const (
	nvmeNoSpare = 1 << iota
	nvmeTemperature
	nvmeUnreliable
	nvmeReadOnly
)

func (r smartReport) condition() Condition {
	var result Condition
	var failed []string
	for _, attribute := range r.Attributes.Table {
		if attribute.WhenFailed == "now" {
			failed = append(failed, strings.ReplaceAll(attribute.Name, "_", " "))
		}
		if attribute.ID != replacedSectors && attribute.ID != waitingSectors {
			continue
		}
		// Some disks put more numbers behind the first one.
		first, _, _ := strings.Cut(attribute.Raw.String, " ")
		if number, err := strconv.ParseUint(first, 10, 64); err == nil {
			if result.Damaged != nil {
				number += *result.Damaged
			}
			result.Damaged = &number
		}
	}
	if r.Grown != nil {
		result.Damaged = r.Grown
	}
	if r.Temperature != nil && r.Temperature.Current > 0 {
		result.Temperature = &r.Temperature.Current
	}
	warning := 0
	if r.NVMe != nil {
		warning, result.Worn, result.Damaged = r.NVMe.Warning, r.NVMe.Used, r.NVMe.Errors
	}
	if r.Endurance != nil {
		result.Worn = r.Endurance.Used
	}
	if r.Status == nil {
		return result
	}
	// A disk that is only too hot now is not about to fail.
	healthy := r.Status.Passed || warning == nvmeTemperature
	result.Healthy = &healthy
	if healthy {
		return result
	}
	var reasons []string
	if result.Damaged != nil && *result.Damaged > 0 {
		number := math.MaxInt32
		if damaged := *result.Damaged; damaged <= math.MaxInt32 {
			number = int(damaged)
		}
		reasons = append(reasons, "It reports "+text.Count(number, "damaged sector", "damaged sectors")+".")
	}
	if warning&nvmeNoSpare != 0 {
		reasons = append(reasons, "It has hardly any spare memory left.")
	}
	if warning&nvmeUnreliable != 0 {
		reasons = append(reasons, "Its memory is not reliable any more.")
	}
	if warning&nvmeReadOnly != 0 {
		reasons = append(reasons, "Nothing can be written to it any more.")
	}
	if len(failed) > 0 && len(reasons) == 0 {
		reasons = append(reasons, "These values are too bad: "+strings.Join(failed, ", ")+".")
	}
	result.Reason = cmp.Or(strings.Join(reasons, " "), "It says so itself, but not why.")
	return result
}

const (
	// keptLog is how much of the log of the node a clean-up leaves.
	keptLog      = 100 << 20
	downloadsDir = "/var/cache/apt/archives"
)

// Downloads returns the size of the packages that apt keeps although they are installed.
func (s *System) Downloads() uint64 { return SizeOf(s.path(downloadsDir)) }

// SizeOf returns the size of all files in a directory, except for those in some folders of it.
func SizeOf(dir string, except ...string) uint64 {
	var size uint64
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() && slices.Contains(except, path) {
			return filepath.SkipDir
		}
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				size += uint64(info.Size())
			}
		}
		return nil // Some files are gone in the meantime.
	})
	return size
}

var journalSize = regexp.MustCompile(`take up ([0-9.]+)([BKMGT])`)

// LogSize returns the size of the log of the node.
func (s *System) LogSize(ctx context.Context) (uint64, error) {
	output, err := s.output(ctx, "journalctl", "--disk-usage")
	if err != nil {
		return 0, err
	}
	found := journalSize.FindStringSubmatch(output)
	if found == nil {
		return 0, errors.New("journalctl has given an unexpected answer")
	}
	number, err := strconv.ParseFloat(found[1], 64)
	return uint64(number * float64(uint64(1)<<(10*strings.Index("BKMGT", found[2])))), err
}

// OldLog returns how much of a log a clean-up removes.
func OldLog(size uint64) uint64 { return size - min(size, keptLog) }

// ShortenLog removes the oldest lines of the log of the node.
func (s *System) ShortenLog(ctx context.Context) error {
	_, err := s.output(ctx, "journalctl", "--rotate", "--vacuum-size="+strconv.Itoa(keptLog))
	return err
}

// KeptLog tells how much of the log stays.
var KeptLog = text.Size(keptLog)
