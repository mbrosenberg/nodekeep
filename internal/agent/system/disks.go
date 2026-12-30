package system

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Disk is a disk of the node, or an SD card.
type Disk struct {
	// Title is for example "NVMe disk".
	Title, Model string
	Size         uint64
	Mounts       []Mount
	// Healthy is nil if the disk does not say it.
	Healthy *bool
	// Worn is how much of its life is used, in percent, and Temperature in degrees Celsius.
	Worn, Temperature *int
}

// Mount is a file system of a disk.
type Mount struct {
	Path        string
	Used, Total uint64
}

type block struct {
	Name, Path, Type string
	Size             uint64
	Model            string
	Bus              string   `json:"tran"`
	Rotates          bool     `json:"rota"`
	Mounts           []string `json:"mountpoints"`
	Children         []block
}

// mounts returns the file systems on a disk and all its parts. The same one can be mounted
// at several places.
func (b block) mounts(measure func(string) (Mount, error)) []Mount {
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
		mounts = append(mounts, child.mounts(measure)...)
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
	var stat unix.Statfs_t
	if err := unix.Statfs(s.path(path), &stat); err != nil {
		return Mount{}, err
	}
	size := uint64(stat.Bsize)
	return Mount{Path: path, Total: stat.Blocks * size, Used: (stat.Blocks - stat.Bfree) * size}, nil
}

// Disks returns those of the node.
func (s *System) Disks(ctx context.Context) ([]Disk, error) {
	output, err := s.output(ctx, "lsblk", "--json", "--bytes", "--output", "NAME,PATH,TYPE,SIZE,MODEL,TRAN,ROTA,MOUNTPOINTS")
	if err != nil {
		return nil, err
	}
	var list struct {
		Devices []block `json:"blockdevices"`
	}
	if err := json.Unmarshal([]byte(output), &list); err != nil {
		return nil, fmt.Errorf("read the list of disks: %w", err)
	}
	var disks []Disk
	for _, device := range list.Devices {
		if device.Type != "disk" || device.Size == 0 || strings.HasPrefix(device.Name, "zram") || strings.HasPrefix(device.Name, "mmcblk") && strings.Contains(device.Name, "boot") {
			continue
		}
		disk := Disk{Title: device.title(), Model: strings.TrimSpace(device.Model), Size: device.Size, Mounts: device.mounts(s.measure)}
		s.examine(ctx, device, &disk)
		disks = append(disks, disk)
	}
	return disks, nil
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
func (s *System) Downloads() uint64 {
	files, _ := filepath.Glob(s.path(downloadsDir + "/*.deb"))
	return sizeOf(files)
}

// SizeOf returns the size of all files in a directory.
func (s *System) SizeOf(dir string) uint64 {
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

func sizeOf(files []string) uint64 {
	var size uint64
	for _, file := range files {
		if info, err := os.Stat(file); err == nil {
			size += uint64(info.Size())
		}
	}
	return size
}

// RemoveDownloads deletes them.
func (s *System) RemoveDownloads(ctx context.Context) error {
	_, err := s.output(ctx, "apt-get", "clean")
	return err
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
