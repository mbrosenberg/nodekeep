// Package host reads resource usage of the local Linux host.
package host

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

// sampleInterval is the shortest period over which CPU usage is measured.
const sampleInterval = 200 * time.Millisecond

// maxSampleAge is the longest such period. After a longer break, usage is
// measured anew, because an average over hours says nothing about the present.
const maxSampleAge = time.Minute

// Status is a snapshot of the host.
type Status struct {
	Hostname      string
	OSName        string
	KernelVersion string
	Architecture  string
	Uptime        time.Duration
	Load          [3]float64
	CPUPercent    float64
	CPUCount      int
	Memory        Memory
	Swaps         []Swap
	Root          Filesystem
	// Temperature of the processor in degrees Celsius, or nil without a sensor.
	Temperature *float64
	ObservedAt  time.Time
}

// Memory describes physical memory and swap, in bytes.
type Memory struct {
	Total, Available, SwapTotal, SwapFree uint64
}

// Swap describes one swap area, in bytes.
type Swap struct {
	Path        string
	Total, Used uint64
	Zram        bool
}

// Filesystem describes one mounted filesystem, in bytes. Available excludes
// blocks reserved for root.
type Filesystem struct {
	Total, Available uint64
}

// cpuTimes are cumulative CPU times in clock ticks.
type cpuTimes struct {
	busy, total uint64
	count       int
}

// Collector takes snapshots. It is safe for concurrent use.
type Collector struct {
	files  fs.FS
	statfs func(path string) (Filesystem, error)

	mu       sync.Mutex
	previous cpuTimes
	sampled  time.Time
	percent  float64
}

// NewCollector returns a collector for the local host.
func NewCollector() *Collector {
	return &Collector{files: os.DirFS("/"), statfs: Statfs}
}

// Collect takes a snapshot. CPU usage covers the time since the previous call.
// The first call, and the first one after a break, blocks briefly to measure one
// interval.
func (c *Collector) Collect(ctx context.Context) (Status, error) {
	status := Status{Architecture: runtime.GOARCH}
	var err error
	if status.CPUPercent, status.CPUCount, err = c.cpu(ctx); err != nil {
		return Status{}, err
	}
	if status.Memory, err = c.Memory(); err != nil {
		return Status{}, err
	}
	if status.Load, err = c.load(); err != nil {
		return Status{}, err
	}
	if status.Uptime, err = c.uptime(); err != nil {
		return Status{}, err
	}
	if status.Swaps, err = c.swaps(); err != nil {
		return Status{}, err
	}
	if status.Root, err = c.statfs("/"); err != nil {
		return Status{}, fmt.Errorf("inspect root filesystem: %w", err)
	}
	if status.Hostname, err = c.line("proc/sys/kernel/hostname"); err != nil {
		return Status{}, err
	}
	if status.KernelVersion, err = c.line("proc/sys/kernel/osrelease"); err != nil {
		return Status{}, err
	}
	status.OSName = c.osName()
	if text, err := c.line("sys/class/thermal/thermal_zone0/temp"); err == nil {
		if value, err := strconv.ParseFloat(text, 64); err == nil {
			value /= 1000
			status.Temperature = &value
		}
	}
	status.ObservedAt = time.Now().UTC()
	return status, nil
}

// Disk returns the space of the root filesystem.
func (c *Collector) Disk() (Filesystem, error) { return c.statfs("/") }

// Kernel returns the version of the kernel that runs, such as "6.12.57+deb13-arm64".
func (c *Collector) Kernel() (string, error) { return c.line("proc/sys/kernel/osrelease") }

// Name returns the host name, and the name of the operating system. They are empty if
// they cannot be read.
func (c *Collector) Name() (hostname, system string) {
	hostname, _ = c.line("proc/sys/kernel/hostname")
	return hostname, c.osName()
}

func (c *Collector) line(name string) (string, error) {
	data, err := fs.ReadFile(c.files, name)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// cpu returns the usage since the previous sample and the number of CPUs.
func (c *Collector) cpu(ctx context.Context) (float64, int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sampled.IsZero() || time.Since(c.sampled) > maxSampleAge {
		first, err := c.cpuTimes()
		if err != nil {
			return 0, 0, err
		}
		c.previous, c.sampled = first, time.Now()
		if err := wait.For(ctx, sampleInterval); err != nil {
			c.sampled = time.Time{}
			return 0, 0, err
		}
	} else if time.Since(c.sampled) < sampleInterval {
		// Too short to measure; callers in quick succession share a result.
		return c.percent, c.previous.count, nil
	}

	current, err := c.cpuTimes()
	if err != nil {
		return 0, 0, err
	}
	c.percent = usage(c.previous, current)
	c.previous, c.sampled = current, time.Now()
	return c.percent, current.count, nil
}

func usage(from, to cpuTimes) float64 {
	// The kernel may report slightly decreasing idle times, so guard both.
	if to.total <= from.total || to.busy <= from.busy {
		return 0
	}
	return min(100, 100*float64(to.busy-from.busy)/float64(to.total-from.total))
}

// cpuTimes parses /proc/stat.
func (c *Collector) cpuTimes() (cpuTimes, error) {
	data, err := fs.ReadFile(c.files, "proc/stat")
	if err != nil {
		return cpuTimes{}, err
	}
	var times cpuTimes
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "cpu") {
			continue
		}
		if fields[0] != "cpu" {
			times.count++
			continue
		}
		// Fields: user nice system idle iowait irq softirq steal guest guest_nice.
		// Guest time is already included in user time.
		if len(fields) < 5 {
			return cpuTimes{}, fmt.Errorf("parse /proc/stat: unexpected line %q", line)
		}
		for i, field := range fields[1:min(len(fields), 9)] {
			ticks, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return cpuTimes{}, fmt.Errorf("parse /proc/stat: %w", err)
			}
			times.total += ticks
			if i != 3 && i != 4 {
				times.busy += ticks
			}
		}
	}
	if times.total == 0 {
		return cpuTimes{}, fmt.Errorf("parse /proc/stat: no CPU times")
	}
	return times, nil
}

// Memory returns the current memory usage.
func (c *Collector) Memory() (Memory, error) {
	data, err := fs.ReadFile(c.files, "proc/meminfo")
	if err != nil {
		return Memory{}, err
	}
	var memory Memory
	targets := map[string]*uint64{
		"MemTotal": &memory.Total, "MemAvailable": &memory.Available,
		"SwapTotal": &memory.SwapTotal, "SwapFree": &memory.SwapFree,
	}
	for line := range strings.Lines(string(data)) {
		key, value, _ := strings.Cut(line, ":")
		target, ok := targets[key]
		if !ok {
			continue
		}
		kib, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), " kB"), 10, 64)
		if err != nil {
			return Memory{}, fmt.Errorf("parse /proc/meminfo: %w", err)
		}
		*target = kib << 10
	}
	if memory.Total == 0 {
		return Memory{}, fmt.Errorf("parse /proc/meminfo: MemTotal is missing")
	}
	return memory, nil
}

func (c *Collector) load() ([3]float64, error) {
	var load [3]float64
	line, err := c.line("proc/loadavg")
	if err != nil {
		return load, err
	}
	if _, err := fmt.Sscan(line, &load[0], &load[1], &load[2]); err != nil {
		return load, fmt.Errorf("parse /proc/loadavg: %w", err)
	}
	return load, nil
}

func (c *Collector) uptime() (time.Duration, error) {
	line, err := c.line("proc/uptime")
	if err != nil {
		return 0, err
	}
	var seconds float64
	if _, err := fmt.Sscan(line, &seconds); err != nil {
		return 0, fmt.Errorf("parse /proc/uptime: %w", err)
	}
	return time.Duration(seconds * float64(time.Second)).Truncate(time.Second), nil
}

// swaps parses /proc/swaps: Filename, Type, Size, Used, Priority; sizes in KiB.
// Kernels built without swap support do not have the file.
func (c *Collector) swaps() ([]Swap, error) {
	data, err := fs.ReadFile(c.files, "proc/swaps")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var swaps []Swap
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Scan() // header
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 {
			continue
		}
		total, totalErr := strconv.ParseUint(fields[2], 10, 64)
		used, usedErr := strconv.ParseUint(fields[3], 10, 64)
		if totalErr != nil || usedErr != nil {
			return nil, fmt.Errorf("parse /proc/swaps: unexpected line %q", scanner.Text())
		}
		swaps = append(swaps, Swap{
			Path:  fields[0],
			Total: total << 10,
			Used:  used << 10,
			Zram:  strings.HasPrefix(path.Base(fields[0]), "zram"),
		})
	}
	return swaps, scanner.Err()
}

// osName returns the name of the system for people.
func (c *Collector) osName() string { return cmp.Or(Release(c.files)["PRETTY_NAME"], "Linux") }

// Release returns what os-release says about the system in files. The file is optional.
func Release(files fs.FS) map[string]string {
	values := map[string]string{}
	// /etc/os-release is usually a relative symlink to this file, and fs.FS
	// implementations may refuse to follow it.
	for _, name := range []string{"etc/os-release", "usr/lib/os-release"} {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			continue
		}
		for line := range strings.Lines(string(data)) {
			if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
				values[name] = strings.Trim(value, `"'`)
			}
		}
		break
	}
	return values
}

// Statfs measures the filesystem of a path.
func Statfs(path string) (Filesystem, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return Filesystem{}, err
	}
	size := uint64(stat.Bsize)
	return Filesystem{Total: stat.Blocks * size, Available: uint64(stat.Bavail) * size}, nil
}

// SystemDirs are the folders of the operating system.
var SystemDirs = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/proc", "/run", "/sbin", "/sys", "/usr"}

// Within reports whether a path is a folder, or in it.
func Within(path, folder string) bool {
	relative, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(relative)
}

// OnOtherDisk reports whether two paths are on different filesystems.
func OnOtherDisk(a, b string) (bool, error) {
	var first, second syscall.Stat_t
	if err := errors.Join(syscall.Stat(a, &first), syscall.Stat(b, &second)); err != nil {
		return false, err
	}
	return first.Dev != second.Dev, nil
}
