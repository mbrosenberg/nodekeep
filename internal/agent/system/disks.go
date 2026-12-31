package system

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
	// Title is for example "NVMe disk".
	Title, Model, Serial string
	Size                 uint64
	Mounts               []Mount
	// Healthy is nil if the disk does not say it.
	Healthy *bool
	// Worn is how much of its life is used, in percent, and Temperature in degrees Celsius.
	Worn, Temperature *int
	// ID stands for this disk with exactly what is on it now. It is empty if nobody may erase it.
	ID string
	// Parts are the file systems on a disk that nobody uses.
	Parts []Part
	// Problem says why nobody can use the disk here.
	Problem string
	// UUIDs are those of all file systems on it.
	UUIDs []string
}

// System reports whether the node has started from the disk, or needs it to run.
func (d Disk) System() bool {
	return slices.ContainsFunc(d.Mounts, func(m Mount) bool { return ofSystem(m.Path) })
}

func ofSystem(path string) bool {
	return slices.Contains([]string{"/", "/boot", "/boot/efi", "/boot/firmware", "/usr", "/var"}, path)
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

func (b block) title() string {
	switch {
	case strings.HasPrefix(b.Name, "nvme"):
		return "NVMe disk"
	case strings.HasPrefix(b.Name, "mmcblk"):
		return "SD card"
	case b.Bus == "usb":
		return "USB disk"
	case b.Rotates && b.Bus == "sata":
		return "Hard disk"
	case b.Bus == "sata":
		return "SSD"
	}
	return "Disk"
}

func (s *System) measure(path string) (Mount, error) {
	disk, err := host.Statfs(s.path(path))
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
	var collect func(part block)
	collect = func(part block) {
		mounted = append(mounted, part.Mounts...)
		for _, child := range part.Children {
			collect(child)
		}
	}
	for _, device := range devices {
		collect(device)
	}
	taken := map[string]bool{}
	for _, folder := range append([]string{"/", "/boot", "/boot/firmware", "/home", "/var"}, used...) {
		for ; folder != "/" && !slices.Contains(mounted, folder); folder = filepath.Dir(folder) {
		}
		taken[folder] = true
	}
	var systems []FileSystem
	var visit func(disk, part block)
	visit = func(disk, part block) {
		// Each disk of a RAID has the same file system on it.
		known := slices.ContainsFunc(systems, func(f FileSystem) bool { return f.UUID == part.UUID })
		if slices.Contains(keepable, part.FileSystem) && part.UUID != "" && !known && !slices.ContainsFunc(part.Mounts, func(path string) bool { return taken[path] }) {
			systems = append(systems, FileSystem{UUID: part.UUID, Title: strings.TrimSpace(disk.title() + " " + cmp.Or(part.Label, disk.model())), Size: part.Size})
		}
		for _, child := range part.Children {
			visit(disk, child)
		}
	}
	for _, device := range devices {
		visit(device, device)
	}
	return systems, nil
}

// Disks returns those of the node, and how healthy they are. reserved are the UUIDs of file
// systems, and the paths of devices, that nobody may erase or use, each with the reason.
func (s *System) Disks(ctx context.Context, reserved map[string]string) ([]Disk, error) {
	devices, err := s.devices(ctx)
	if err != nil {
		return nil, err
	}
	disks := s.look(devices, reserved).disks(ctx)
	var jobs sync.WaitGroup
	for i, device := range devices { // Some take a while to answer.
		jobs.Go(func() { s.examine(ctx, device, &disks[i]) })
	}
	jobs.Wait()
	return disks, nil
}

// Layout returns the same as Disks, without a word about how healthy they are.
func (s *System) Layout(ctx context.Context, reserved map[string]string) ([]Disk, error) {
	devices, err := s.devices(ctx)
	if err != nil {
		return nil, err
	}
	return s.look(devices, reserved).disks(ctx), nil
}

func (s *System) devices(ctx context.Context) ([]block, error) {
	output, err := s.output(ctx, "lsblk", "--json", "--bytes", "--output", "NAME,PATH,TYPE,SIZE,VENDOR,MODEL,SERIAL,WWN,TRAN,ROTA,RO,MOUNTPOINTS,FSTYPE,LABEL,UUID,PARTUUID,PARTTYPE,START,MAJ:MIN")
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
			disk.Title, disk.Worn, disk.Healthy = "eMMC", &worn, &healthy
		}
		return
	}
	output, err := s.Runner.Output(ctx, command.Command{Args: []string{"smartctl", "--json", "--health", "--attributes", "--nocheck=standby", device.Path}})
	var exit *command.ExitError
	if errors.As(err, &exit) { // It tells of problems with its exit code.
		output = exit.Output
	}
	var report struct {
		Status      *struct{ Passed bool } `json:"smart_status"`
		Temperature *struct{ Current int } `json:"temperature"`
		NVMe        *struct {
			Used *int `json:"percentage_used"`
		} `json:"nvme_smart_health_information_log"`
		Endurance *struct {
			Used *int `json:"current_percent"`
		} `json:"endurance_used"`
	}
	if json.Unmarshal(output, &report) != nil {
		return
	}
	if report.Status != nil {
		disk.Healthy = &report.Status.Passed
	}
	if report.Temperature != nil && report.Temperature.Current > 0 {
		disk.Temperature = &report.Temperature.Current
	}
	if report.Endurance != nil {
		disk.Worn = report.Endurance.Used
	} else if report.NVMe != nil {
		disk.Worn = report.NVMe.Used
	}
}

const (
	// keptLog is how much of the log of the node a clean-up leaves.
	keptLog      = 100 << 20
	downloadsDir = "/var/cache/apt/archives"
)

// Downloads returns the size of the packages that apt keeps although they are installed.
func (s *System) Downloads() uint64 { return SizeOf(s.path(downloadsDir)) }

// SizeOf returns the size of all files in a directory.
func SizeOf(dir string) uint64 {
	var size uint64
	_ = filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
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
