package system

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// Temperature returns that of the processor in degrees Celsius, or nil without a sensor.
func (s *System) Temperature() *float64 {
	zones, _ := filepath.Glob(s.path("/sys/class/thermal/thermal_zone*"))
	// Others can be about the board or the Wi-Fi.
	slices.SortStableFunc(zones, func(a, b string) int { return cmp.Compare(rankOfZone(a), rankOfZone(b)) })
	var sensors []string
	if len(zones) > 0 && rankOfZone(zones[0]) == 0 {
		sensors = append(sensors, filepath.Join(zones[0], "temp"))
	}
	// A processor of AMD has no zone.
	monitors, _ := filepath.Glob(s.path("/sys/class/hwmon/hwmon*"))
	for _, monitor := range monitors {
		if slices.Contains([]string{"k10temp", "zenpower"}, content(monitor, "name")) {
			sensors = append(sensors, filepath.Join(monitor, "temp1_input"))
		}
	}
	for _, zone := range zones {
		sensors = append(sensors, filepath.Join(zone, "temp"))
	}
	for _, sensor := range sensors {
		if value, err := strconv.ParseFloat(content(sensor), 64); err == nil && value > 0 {
			value /= 1000
			return &value
		}
	}
	return nil
}

var zonesOfProcessor = regexp.MustCompile(`cpu|x86_pkg_temp|soc|package`)

func rankOfZone(zone string) int {
	if zonesOfProcessor.MatchString(content(zone, "type")) {
		return 0
	}
	return 1
}

// What the firmware of a Raspberry Pi says. It keeps the second bit until somebody has asked
// for it, which the kernel can do as well.
const (
	lowVoltage    = 1 << 0
	throttled     = 1 << 2
	hadLowVoltage = 1 << 16
)

// WatchesPower reports whether the computer says when it gets too little voltage.
func (s *System) WatchesPower() bool { return s.voltageAlarm() != "" || len(s.throttleStates()) > 0 }

// voltageAlarm returns where the kernel says that the voltage is low, or nothing.
func (s *System) voltageAlarm() string {
	monitors, _ := filepath.Glob(s.path("/sys/class/hwmon/hwmon*"))
	for _, monitor := range monitors {
		if content(monitor, "name") == "rpi_volt" {
			return filepath.Join(monitor, "in0_lcrit_alarm")
		}
	}
	return ""
}

// throttleStates returns the files with what the firmware of a Raspberry Pi says.
func (s *System) throttleStates() []string {
	var files []string
	for _, pattern := range []string{"/sys/devices/platform/*/*/get_throttled", "/sys/devices/platform/*/get_throttled"} {
		found, _ := filepath.Glob(s.path(pattern))
		files = append(files, found...)
	}
	return files
}

// Strained tells when a Raspberry Pi has got too little voltage since a time, and whether its
// processor runs slower because of the heat. Other computers never say so.
func (s *System) Strained(ctx context.Context, since time.Time) (dips []time.Time, heat bool, err error) {
	alarm, states := s.voltageAlarm(), s.throttleStates()
	if alarm == "" && len(states) == 0 {
		return nil, false, nil
	}
	low := alarm != "" && content(alarm) == "1"
	for _, file := range states {
		state, _ := strconv.ParseUint(strings.TrimPrefix(content(file), "0x"), 16, 64)
		if state&(lowVoltage|hadLowVoltage) != 0 {
			low = true
		} else if state&throttled != 0 { // It is slower without enough voltage too.
			heat = true
		}
	}
	// The voltage is low for a moment, and the sensor forgets that after two seconds.
	err = s.kernelLog(ctx, "(?i)under-?voltage detected", func(at time.Time, _ string) { dips = append(dips, at) },
		"--boot=all", fmt.Sprintf("--since=@%d", since.Unix()))
	if low {
		dips = append(dips, time.Now())
	}
	return dips, heat, err
}

// kernelLog reads the lines of the kernel that fit a pattern.
func (s *System) kernelLog(ctx context.Context, pattern string, yield func(at time.Time, line string), options ...string) error {
	args := append([]string{"journalctl", "--no-pager", "--output=short-unix", "--grep=" + pattern}, options...)
	err := s.Runner.Stream(ctx, command.Command{Args: append(args, "_TRANSPORT=kernel"), Timeout: time.Minute}, func(line string) {
		head, message, _ := strings.Cut(line, " kernel: ") // Such as "1789000000.123456 nodekeep".
		seconds, _, _ := strings.Cut(head, " ")
		if at, err := strconv.ParseFloat(seconds, 64); err == nil {
			yield(time.UnixMicro(int64(at*1e6)), message)
		}
	})
	if command.ExitCode(err) == 1 { // There is no such line.
		return nil
	}
	return err
}

// Mounts returns the file systems on the disks that can get full, each one once. Those over the
// network are not among them, because the node would wait for a server that does not answer.
// Neither is the one that the node starts from, which only Debian fills, nor what is only
// mounted for a moment, such as the disk for the backups.
func (s *System) Mounts() ([]Mount, error) {
	table, err := s.MountTable()
	if err != nil {
		return nil, err
	}
	var order []string
	fullest := map[string]Mount{}
	for _, entry := range table {
		path, pool := entry.path, entry.kind == "zfs"
		if !pool && !strings.HasPrefix(entry.source, "/dev/") || strings.HasPrefix(entry.source, "/dev/loop") || host.Within(path, "/boot") || host.Within(path, "/run") ||
			slices.Contains(entry.options, "ro") || slices.Contains([]string{"devtmpfs", "erofs", "iso9660", "squashfs", "udf"}, entry.kind) {
			continue
		}
		mount, err := s.Measure(path)
		if err != nil || mount.Total == 0 {
			continue
		}
		source := entry.space()
		before, known := fullest[source]
		if !known {
			order = append(order, source)
		}
		if !known || mount.Part() > before.Part() || mount.Part() == before.Part() && len(path) < len(before.Path) {
			fullest[source] = mount
		}
	}
	mounts := make([]Mount, len(order))
	for i, source := range order {
		mounts[i] = fullest[source]
	}
	return mounts, nil
}

type mounted struct {
	source, path, kind string
	options            []string
}

// space names what a file system shares its space with. That is the whole pool for ZFS.
func (m mounted) space() string {
	if m.kind == "zfs" {
		pool, _, _ := strings.Cut(m.source, "/")
		return pool
	}
	return m.source
}

// MountTable is what is mounted on the node at one moment. The last one at a place is on top.
type MountTable []mounted

// MountTable reads what is mounted right now.
func (s *System) MountTable() (MountTable, error) {
	data, err := os.ReadFile(s.path("/proc/self/mounts"))
	if err != nil {
		return nil, err
	}
	var table MountTable
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) > 3 {
			table = append(table, mounted{fields[0], mountEscapes.Replace(fields[1]), fields[2], strings.Split(fields[3], ",")})
		}
	}
	return table, nil
}

// Same reports whether a folder is on the file system that is mounted at a path. A folder on a
// server is on none of the node.
func (t MountTable) Same(folder, path string) bool {
	on, at := t.above(folder), t.above(path)
	return on != nil && at != nil && on.space() == at.space()
}

// above returns the mount that a folder is on.
func (t MountTable) above(folder string) *mounted {
	var found *mounted
	for i, mount := range t {
		if host.Within(folder, mount.path) && (found == nil || len(mount.path) >= len(found.path)) {
			found = &t[i]
		}
	}
	return found
}

// mountEscapes writes the special characters of a path as they are.
var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// Part returns how much is used, from 0 to 1.
func (m Mount) Part() float64 { return float64(m.Used) / float64(max(m.Total, 1)) }

// Free returns how much space is left.
func (m Mount) Free() uint64 { return m.Total - m.Used }

// harmless are services whose failure means nothing for the node: those that only wait or tidy
// up, consoles that a computer does not have, and what belongs to a session.
var harmless = regexp.MustCompile(`^(apt-daily.*|.*getty@.*|console-getty|console-setup|e2scrub.*|fwupd.*|keyboard-setup|man-db|motd-news|packagekit.*|plymouth.*|run-.*|session-.*|smartmontools|smartd|systemd-binfmt|systemd-vconsole-setup|user@.*|user-runtime-dir@.*|.*-wait-online(@.*)?)$`)

// FailedServices returns the names of those that somebody should know of. Docker is watched in
// another way.
func (s *System) FailedServices(ctx context.Context) ([]string, error) {
	output, err := s.output(ctx, "systemctl", "list-units", "--type=service", "--state=failed", "--output=json", "--no-pager")
	if err != nil {
		return nil, err
	}
	var units []struct{ Unit string }
	if err := json.Unmarshal([]byte(output), &units); err != nil {
		return nil, fmt.Errorf("read the list of services that have failed: %w", err)
	}
	var names []string
	for _, unit := range units {
		if name := strings.TrimSuffix(unit.Unit, serviceSuffix); name != Docker && !harmless.MatchString(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// Kills returns how many programs the kernel has stopped since the start of the node, because
// no memory was left.
func (s *System) Kills() (uint64, error) {
	data, err := os.ReadFile(s.path("/proc/vmstat"))
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(data)) {
		if number, ok := strings.CutPrefix(line, "oom_kill "); ok {
			return strconv.ParseUint(strings.TrimSpace(number), 10, 64)
		}
	}
	return 0, nil // The kernel is too old to count them.
}

// maxKills bounds how many of them somebody hears about.
const maxKills = 20

// Kill is a program that the kernel has stopped, because no memory was left.
type Kill struct {
	At      time.Time
	Program string
	// Container is the ID of the container that it was in, or else Service the one of systemd.
	Container, Service string
	// Limited tells that only the limit of the container or service was reached.
	Limited bool
}

// KernelBoot identifies the time since the last start of the kernel, as the log does.
func (s *System) KernelBoot() string {
	return strings.ReplaceAll(s.line("/proc/sys/kernel/random/boot_id"), "-", "")
}

// KillsOf returns the last ones since one of the starts of the kernel, as the log knows them. It
// returns all of them if number is zero.
func (s *System) KillsOf(ctx context.Context, boot string, number uint64) ([]Kill, error) {
	options := []string{"--boot=" + boot}
	if number > 0 {
		options = append(options, "--lines="+strconv.FormatUint(min(number, maxKills), 10))
	}
	var kills []Kill
	err := s.kernelLog(ctx, "^oom-kill:", func(at time.Time, line string) {
		kill := Kill{At: at, Limited: strings.Contains(line, "constraint=CONSTRAINT_MEMCG")}
		if found := killedProgram.FindStringSubmatch(line); found != nil {
			kill.Program = found[1]
		}
		if found := killedContainer.FindStringSubmatch(line); found != nil {
			kill.Container = found[1]
		} else if found := killedService.FindStringSubmatch(line); found != nil {
			kill.Service = found[1]
		}
		kills = append(kills, kill)
	}, options...)
	return kills, err
}

var (
	killedProgram   = regexp.MustCompile(`,task=(.*),pid=`)
	killedContainer = regexp.MustCompile(`,task_memcg=[^,]*(?:docker-|/docker/)([0-9a-f]{64})`)
	killedService   = regexp.MustCompile(`,task_memcg=[^,]*/([^/,]+)\.service`)
)
