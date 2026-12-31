// Package system looks after the node itself: its name, its address, who may sign in, its
// services, and its disks.
package system

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// System is the node.
type System struct {
	Runner command.Runner
	// Root is in front of all paths. It is empty except in tests.
	Root string
	// Statfs measures the file system of a path. It is nil except in tests, which have disks of
	// their own.
	Statfs func(path string) (host.Filesystem, error)
	// Read reads a part of a file whose folder goes to another disk. It is nil except in tests, which
	// have disks that fail.
	Read func(file *os.File, data []byte, at int64) (int, error)
	// StartTime is how long the network may take after a start of the node.
	StartTime time.Duration
}

func (s *System) path(name string) string { return filepath.Join(s.Root, name) }

func commandOf(args ...string) command.Command { return command.Command{Args: args} }

func (s *System) output(ctx context.Context, args ...string) (string, error) {
	output, err := s.Runner.Output(ctx, commandOf(args...))
	return strings.TrimSpace(string(output)), err
}

// line returns the content of a small file, or an empty text.
func (s *System) line(name string) string { return content(s.path(name)) }

// content is like line for a file whose path has the root in front already.
func content(path ...string) string {
	data, _ := os.ReadFile(filepath.Join(path...))
	return strings.Trim(strings.TrimSpace(string(data)), "\x00")
}

// write replaces a file, or creates it. A file that exists keeps its permissions.
func (s *System) write(name, content string) error {
	path := s.path(name)
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return atomicfile.Write(path, content, mode)
}

// Model returns the name of the computer, such as "Raspberry Pi 5 Model B Rev 1.0". It is
// empty if nobody knows it.
func (s *System) Model() string {
	return cmp.Or(s.line("/proc/device-tree/model"), strings.TrimSpace(s.line("/sys/class/dmi/id/sys_vendor")+" "+s.line("/sys/class/dmi/id/product_name")))
}

// Boot identifies the time since the last start of the node. A container has the kernel of
// its host, but a first process of its own.
func (s *System) Boot() string {
	stat := s.line("/proc/1/stat")
	// The name of the program is in parentheses, and can contain spaces.
	fields := strings.Fields(stat[strings.LastIndex(stat, ")")+1:])
	started := ""
	if len(fields) > 19 {
		started = fields[19]
	}
	return s.line("/proc/sys/kernel/random/boot_id") + "/" + started
}

// Started returns when the node has started.
func (s *System) Started() time.Time {
	data, _ := os.ReadFile(s.path("/proc/stat"))
	for line := range strings.Lines(string(data)) {
		if text, ok := strings.CutPrefix(line, "btime "); ok {
			if seconds, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil {
				return time.Unix(seconds, 0)
			}
		}
	}
	return time.Time{}
}

// Restart restarts the node, or turns it off.
func (s *System) Restart(ctx context.Context, off bool) error {
	verb := "reboot"
	if off {
		verb = "poweroff"
	}
	_, err := s.output(ctx, "systemctl", verb)
	return err
}

var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// CheckName says what is wrong with a name for the node.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fault.New("The name of the node can have lowercase letters, digits, and hyphens in between.")
	}
	return nil
}

// Name returns the name that the node has after its next restart too.
func (s *System) Name() string { return s.line("/etc/hostname") }

// SetName gives the node another name.
func (s *System) SetName(ctx context.Context, name string) error {
	if err := s.keepFromCloudInit(); err != nil {
		return err
	}
	old := s.Name()
	if _, err := s.output(ctx, "hostnamectl", "set-hostname", name); err != nil {
		return err
	}
	// Without it, sudo waits for the DNS server each time.
	data, err := os.ReadFile(s.path("/etc/hosts"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	const own = "127.0.1.1"
	var lines []string
	found := false
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSuffix(line, "\n") + "\n" // The last one can come without it.
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == own {
			if found {
				continue
			}
			names := []string{own, name}
			for _, other := range fields[1:] {
				if short, _, _ := strings.Cut(other, "."); short != old && other != name {
					names = append(names, other)
				}
			}
			line, found = strings.Join(names, " ")+"\n", true
		}
		lines = append(lines, line)
	}
	if !found {
		lines = append(lines, own+" "+name+"\n")
	}
	return s.write("/etc/hosts", strings.Join(lines, ""))
}

// keepFromCloudInit tells the program that sets up new machines, such as those of Raspberry
// Pi OS, that the name and the network are not its business any more.
func (s *System) keepFromCloudInit() error {
	if _, err := os.Stat(s.path("/etc/cloud/cloud.cfg")); err != nil {
		return nil //nolint:nilerr // It is not there.
	}
	return s.write("/etc/cloud/cloud.cfg.d/99-nodekeep.cfg", "# From Nodekeep, which manages both.\npreserve_hostname: true\nmanage_etc_hosts: false\nnetwork: {config: disabled}\n")
}

// TimeZone returns the time zone, such as "Europe/Zurich".
func (s *System) TimeZone() string {
	target, _ := os.Readlink(s.path("/etc/localtime"))
	if _, zone, ok := strings.Cut(target, "/zoneinfo/"); ok {
		return zone
	}
	return cmp.Or(s.line("/etc/timezone"), "UTC")
}

// FindTimeZone returns the name under which the node knows a time zone. Browsers still offer
// older names, such as "Asia/Calcutta", for which Debian has no file.
func (s *System) FindTimeZone(zone string) (string, error) {
	exists := func(name string) bool {
		_, err := time.LoadLocation(name)
		return err == nil && name != "" && name != "Local"
	}
	if exists(zone) {
		return zone, nil
	}
	data, _ := os.ReadFile(s.path("/usr/share/zoneinfo/tzdata.zi"))
	for line := range strings.Lines(string(data)) {
		if link := strings.Fields(line); len(link) == 3 && link[0] == "L" && link[2] == zone && exists(link[1]) {
			return link[1], nil
		}
	}
	return "", fault.New("There is no such time zone.")
}

// SetTimeZone changes the time zone.
func (s *System) SetTimeZone(ctx context.Context, zone string) error {
	_, err := s.output(ctx, "timedatectl", "set-timezone", zone)
	return err
}
