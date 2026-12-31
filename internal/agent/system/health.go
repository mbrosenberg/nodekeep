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

// content returns the content of a small file, or an empty text.
func content(path ...string) string {
	data, _ := os.ReadFile(filepath.Join(path...))
	return strings.TrimSpace(string(data))
}

// What the firmware of a Raspberry Pi says. It keeps the second bit until somebody has asked
// for it, which the kernel can do as well.
const (
	lowVoltage    = 1 << 0
	throttled     = 1 << 2
	hadLowVoltage = 1 << 16
)

// Strained tells whether a Raspberry Pi gets too little voltage, and whether its processor runs
// slower because of the heat. Other computers never say so.
func (s *System) Strained() (power, heat bool) {
	monitors, _ := filepath.Glob(s.path("/sys/class/hwmon/hwmon*"))
	for _, monitor := range monitors {
		if content(monitor, "name") == "rpi_volt" {
			power = content(monitor, "in0_lcrit_alarm") == "1"
		}
	}
	for _, pattern := range []string{"/sys/devices/platform/*/*/get_throttled", "/sys/devices/platform/*/get_throttled"} {
		files, _ := filepath.Glob(s.path(pattern))
		for _, file := range files {
			state, _ := strconv.ParseUint(strings.TrimPrefix(content(file), "0x"), 16, 64)
			power, heat = power || state&(lowVoltage|hadLowVoltage) != 0, heat || state&throttled != 0
		}
	}
	return power, heat
}

// Mounts returns the file systems on the disks that can get full, each one once. Those over the
// network are not among them, because the node would wait for a server that does not answer.
// Neither is the one that the node starts from, which only Debian fills, nor what is only
// mounted for a moment, such as the disk for the backups.
func (s *System) Mounts() ([]Mount, error) {
	data, err := os.ReadFile(s.path("/proc/self/mounts"))
	if err != nil {
		return nil, err
	}
	var order []string
	fullest := map[string]Mount{}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		source, path, kind, options := fields[0], mountEscapes.Replace(fields[1]), fields[2], strings.Split(fields[3], ",")
		pool := kind == "zfs"
		if !pool && !strings.HasPrefix(source, "/dev/") || strings.HasPrefix(source, "/dev/loop") || host.Within(path, "/boot") || host.Within(path, "/run") ||
			slices.Contains(options, "ro") || slices.Contains([]string{"devtmpfs", "erofs", "iso9660", "squashfs", "udf"}, kind) {
			continue
		}
		if pool { // Its file systems share the space.
			source, _, _ = strings.Cut(source, "/")
		}
		mount, err := s.measure(path)
		if err != nil || mount.Total == 0 {
			continue
		}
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

// mountEscapes writes the special characters of a path as they are.
var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// Part returns how much is used, from 0 to 1.
func (m Mount) Part() float64 { return float64(m.Used) / float64(max(m.Total, 1)) }

// Free returns how much space is left.
func (m Mount) Free() uint64 { return m.Total - m.Used }

// harmless are services whose failure means nothing for the node: those that only wait or tidy
// up, consoles that a computer does not have, and what belongs to a session.
var harmless = regexp.MustCompile(`^(apt-daily.*|.*getty@.*|console-getty|console-setup|e2scrub.*|fwupd.*|keyboard-setup|man-db|motd-news|packagekit.*|plymouth.*|run-.*|session-.*|smartmontools|smartd|systemd-binfmt|systemd-vconsole-setup|user@.*|user-runtime-dir@.*|.*-wait-online(@.*)?)$`)

// watched are services that Nodekeep watches in another way.
var watched = regexp.MustCompile(`^(` + Docker + `|nodekeep-.*|tailscaled)$`)

// FailedServices returns the names of those that somebody should know of.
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
		if name := strings.TrimSuffix(unit.Unit, serviceSuffix); !harmless.MatchString(name) && !watched.MatchString(name) {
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

// Kill is a program that the kernel has stopped, because no memory was left.
type Kill struct {
	Program string
	// Container is the ID of the container that it was in, or else Service the one of systemd.
	Container, Service string
	// Limited tells that only the limit of the container or service was reached.
	Limited bool
}

// maxKills bounds how many of them somebody hears about.
const maxKills = 20

// LastKills returns the last ones since the start of the node, as the log knows them.
func (s *System) LastKills(ctx context.Context, number uint64) ([]Kill, error) {
	var kills []Kill
	err := s.Runner.Stream(ctx, command.Command{Args: []string{
		"journalctl", "--dmesg", "--no-pager", "--output=cat", "--grep=^oom-kill:", "--lines=" + strconv.FormatUint(min(number, maxKills), 10),
	}, Timeout: time.Minute}, func(line string) {
		if !strings.HasPrefix(line, "oom-kill:") {
			return
		}
		kill := Kill{Limited: strings.Contains(line, "constraint=CONSTRAINT_MEMCG")}
		if found := killedProgram.FindStringSubmatch(line); found != nil {
			kill.Program = found[1]
		}
		if found := killedContainer.FindStringSubmatch(line); found != nil {
			kill.Container = found[1]
		} else if found := killedService.FindStringSubmatch(line); found != nil {
			kill.Service = found[1]
		}
		kills = append(kills, kill)
	})
	return kills, err
}

var (
	killedProgram   = regexp.MustCompile(`,task=(.*),pid=`)
	killedContainer = regexp.MustCompile(`,task_memcg=[^,]*(?:docker-|/docker/)([0-9a-f]{64})`)
	killedService   = regexp.MustCompile(`,task_memcg=[^,]*/([^/,]+)\.service`)
)
