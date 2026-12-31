package system

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

// settleTime is how long a service may take to find out that it cannot run.
const settleTime = 2 * time.Second

// State is what a service does.
type State int

// States of a service. What needs attention comes first.
const (
	Failed State = iota
	Starting
	Running
	Stopped
)

// Service is a program that systemd keeps running.
type Service struct {
	// Name is without ".service".
	Name, Description string
	State             State
	// Memory is zero if it is not known.
	Memory uint64
	// Since is when it has begun to be in this state. It can be zero.
	Since time.Time
	// File is where systemd has the service from. It is empty if there is no file any more.
	File string
	// StartsWithNode tells that it starts with the node, or as soon as somebody connects.
	StartsWithNode bool
	// Needing are the names of other services that do not run without it.
	Needing []string
	// sockets start the service as soon as somebody connects.
	sockets []string
	// once tells that it does something and ends, instead of keeping running.
	once bool
	// fixed tells that systemd cannot turn it off for good, because something else starts it.
	fixed bool
}

// Docker is the service without which no container runs.
const Docker = "docker"

// needed are services without which the node or Nodekeep does not work, next to those that
// only restart together with the node. Tailscale has a switch of its own, which keeps the user
// from being cut off.
var needed = regexp.MustCompile(`^(` + Docker + `|connman|dhcpcd.*|iwd|netplan-.*|nodekeep-.*|polkit|systemd-.*|tailscaled)$`)

// CanRestart reports whether the service can restart without the node.
func (s Service) CanRestart() bool {
	return s.Name == Docker || s.Name != "nodekeep-firewall" && !debian.RestartsWithNode(s.Name)
}

// CanStop reports whether the service keeps running, whether it then stays stopped until
// somebody starts it again, and whether the node works without it.
func (s Service) CanStop() bool {
	return s.CanRestart() && !s.once && !s.fixed && !needed.MatchString(s.Name)
}

// NeededBySystem says why the node, Nodekeep, or all apps do not work without a service, in a few
// words. It is empty if they do.
func NeededBySystem(name string) string {
	for _, item := range essential {
		if item.names.MatchString(name) {
			return item.why
		}
	}
	return ""
}

// essential are the services that nobody should even think of removing.
var essential = []struct {
	names *regexp.Regexp
	why   string
}{
	{regexp.MustCompile(`^(ssh|sshd|ssh@.*)$`), "For emergencies"},
	{regexp.MustCompile(`^` + Docker + `$`), "Every app"},
	{regexp.MustCompile(`^containerd$`), "Docker"},
	{regexp.MustCompile(`^nodekeep-.*$`), "Nodekeep"},
	{regexp.MustCompile(`^(systemd-timesyncd|chrony|ntp|ntpsec|openntpd)$`), "Certificates and backups"},
	{regexp.MustCompile(`^(NetworkManager.*|networking|ifup@.*|wpa_supplicant.*|dhcpcd.*|dhclient.*|iwd|connman|netplan-.*|systemd-(networkd|resolved)|nftables|iptables|ufw|firewalld|resolvconf|dnsmasq|unbound)$`), "The network"},
	{regexp.MustCompile(`^(lvm2-.*|dm-event|mdadm|mdmonitor|multipathd|iscsid|open-iscsi|zfs-.*|udisks2|cryptdisks.*|blk-availability)$`), "The disks"},
	{regexp.MustCompile(`^(getty@.*|serial-getty@.*|console-getty|container-getty@.*)$`), "A screen and a keyboard"},
	{regexp.MustCompile(`^user@.*$`), "Somebody who is signed in"},
	{regexp.MustCompile(`^(systemd-.*|dbus|dbus-broker|polkit|init|initrd-.*|emergency|rescue|apparmor)$`), "Debian"},
}

// TurnedOn reports whether somebody wants the service to run all the time.
func (s Service) TurnedOn() bool { return s.StartsWithNode && !s.fixed }

const serviceSuffix = ".service"

// Services returns those that run, that should run, or that somebody could start.
func (s *System) Services(ctx context.Context) ([]Service, error) {
	output, err := s.Runner.Output(ctx, command.Command{Args: []string{"systemctl", "list-unit-files", "--type=service", "--state=enabled,disabled", "--output=json"}})
	if err != nil {
		return nil, err
	}
	var files []struct {
		Name string `json:"unit_file"`
	}
	if err := json.Unmarshal(output, &files); err != nil {
		return nil, fmt.Errorf("read the list of services: %w", err)
	}
	names := []string{"*" + serviceSuffix} // Those that systemd knows without a file, or with another state.
	for _, file := range files {
		if !strings.HasSuffix(file.Name, "@"+serviceSuffix) {
			names = append(names, file.Name)
		}
	}
	services, err := s.show(ctx, names...)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(services, func(a, b Service) int {
		return cmp.Or(cmp.Compare(a.State, b.State), strings.Compare(a.Name, b.Name))
	})
	return slices.CompactFunc(services, func(a, b Service) bool { return a.Name == b.Name }), nil
}

// Service returns one service.
func (s *System) Service(ctx context.Context, name string) (Service, error) {
	if validService.MatchString(name) {
		services, err := s.show(ctx, name+serviceSuffix)
		if err != nil {
			return Service{}, err
		}
		if len(services) == 1 && services[0].Name == name {
			return services[0], nil
		}
	}
	return Service{}, errNoService
}

var errNoService = fault.New("The node has no such service.")

// validService excludes options and patterns.
var validService = regexp.MustCompile(`^[\w][\w.@:\\-]*$`)

func (s *System) show(ctx context.Context, units ...string) ([]Service, error) {
	all, err := s.properties(ctx, units...)
	var services []Service
	for _, values := range all {
		if service, ok := readService(values); ok {
			services = append(services, service)
		}
	}
	return services, err
}

// properties returns what systemd knows about some units.
func (s *System) properties(ctx context.Context, units ...string) ([]map[string]string, error) {
	args := append([]string{"systemctl", "show", "--timestamp=unix", "--property=Id,Type,Description,LoadState,ActiveState,UnitFileState,MemoryCurrent,StateChangeTimestamp,TriggeredBy,FragmentPath,RequiredBy,BoundBy,RequisiteOf", "--"}, units...)
	output, err := s.output(ctx, args...)
	if err != nil {
		return nil, err
	}
	var all []map[string]string
	for block := range strings.SplitSeq(output, "\n\n") {
		values := map[string]string{}
		for line := range strings.Lines(block) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			values[key] = value
		}
		all = append(all, values)
	}
	return all, nil
}

// state returns what a service does, also if Services leaves it out.
func (s *System) state(ctx context.Context, service Service) (State, error) {
	all, err := s.properties(ctx, service.Name+serviceSuffix)
	if err != nil {
		return Stopped, err
	}
	for _, values := range all {
		if now, _ := readService(values); now.Name == service.Name {
			return now.State, nil
		}
	}
	return Stopped, nil
}

// readService leaves out what is no program that keeps running, unless it has a problem.
func readService(values map[string]string) (Service, bool) {
	service := Service{Name: strings.TrimSuffix(values["Id"], serviceSuffix), Description: values["Description"], once: values["Type"] == "oneshot"}
	switch values["ActiveState"] {
	case "active", "reloading":
		service.State = Running
	case "failed":
		service.State = Failed
	case "activating":
		service.State = Starting
	default:
		service.State = Stopped
	}
	file := values["UnitFileState"]
	service.fixed = file != "enabled" && file != "disabled"
	switch {
	case service.State == Failed:
	case values["LoadState"] != "loaded", service.once:
		return service, false
	case service.State == Stopped && (service.fixed || strings.HasPrefix(service.Name, "systemd-")):
		return service, false
	}
	service.Memory, _ = strconv.ParseUint(values["MemoryCurrent"], 10, 64) // "[not set]"
	if seconds, err := strconv.ParseInt(strings.TrimPrefix(values["StateChangeTimestamp"], "@"), 10, 64); err == nil && seconds > 0 {
		service.Since = time.Unix(seconds, 0)
	}
	service.File = values["FragmentPath"]
	// Something else starts what systemd cannot turn on or off.
	service.StartsWithNode = strings.HasPrefix(file, "enabled") || service.fixed && service.State == Running
	for unit := range strings.FieldsSeq(values["RequiredBy"] + " " + values["BoundBy"] + " " + values["RequisiteOf"]) {
		if name, ok := strings.CutSuffix(unit, serviceSuffix); ok && !slices.Contains(service.Needing, name) {
			service.Needing = append(service.Needing, name)
		}
	}
	for unit := range strings.FieldsSeq(values["TriggeredBy"]) {
		if strings.HasSuffix(unit, ".socket") {
			service.sockets = append(service.sockets, unit)
		}
	}
	return service, true
}

// RestartService restarts a service.
func (s *System) RestartService(ctx context.Context, service Service) error {
	if err := s.systemctl(ctx, "restart", service.Name+serviceSuffix); err != nil {
		return err
	}
	return s.runs(ctx, service)
}

// StartService starts a service, now and with the node.
func (s *System) StartService(ctx context.Context, service Service) error {
	if err := s.systemctl(ctx, append([]string{"enable", "--now", service.Name + serviceSuffix}, service.sockets...)...); err != nil {
		return err
	}
	return s.runs(ctx, service)
}

// StopService stops a service. It does not start with the node any more either.
func (s *System) StopService(ctx context.Context, service Service) error {
	if err := s.systemctl(ctx, append([]string{"disable", "--now", service.Name + serviceSuffix}, service.sockets...)...); err != nil {
		return err
	}
	// One that has failed before, or that ends with an error, would count as failed for ever.
	if now, err := s.state(ctx, service); err != nil || now != Failed {
		return err
	}
	return s.systemctl(ctx, "reset-failed", service.Name+serviceSuffix)
}

func (s *System) systemctl(ctx context.Context, args ...string) error {
	_, err := s.Runner.Output(ctx, command.Command{Args: append([]string{"systemctl"}, args...), Timeout: 3 * time.Minute})
	return err
}

// runs reports an error if the service has ended again, unless that is all it does.
func (s *System) runs(ctx context.Context, service Service) error {
	if err := wait.For(ctx, settleTime); err != nil {
		return err
	}
	now, err := s.state(ctx, service)
	if err != nil {
		return err
	}
	if now == Failed || now == Stopped && !service.once {
		return errors.New(service.Name + " has ended again at once. Its log says why")
	}
	return nil
}

// Entry is a line of the log of the node.
type Entry struct {
	Time    time.Time
	Program string
	Text    string
	Problem bool
	// Cursor is its place in the log.
	Cursor string
}

// LogQuery chooses lines of the log of the node.
type LogQuery struct {
	// Service is the only one whose lines count, unless it is empty.
	Service string
	// Problems leaves out what is not even a warning.
	Problems bool
	// Since leaves out what is older, unless it is zero.
	Since time.Time
}

// maxEntry bounds what journalctl writes for one line of the log.
const maxEntry = 64 << 10

// problemPriority is that of a warning. What is worse has a lower one.
const problemPriority = 4

// OldLog calls yield for the lines that the log has, the newest first, until it returns false.
func (s *System) OldLog(ctx context.Context, q LogQuery, yield func(Entry) bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	enough := false
	err := s.readLog(ctx, q, []string{"--reverse"}, func(entry Entry) {
		if !enough && !yield(entry) {
			enough = true
			cancel()
		}
	})
	if enough {
		return nil
	}
	return err
}

// NewLog calls yield for each line that the log gets after the one with the cursor, until ctx
// is done. Without a cursor, it begins at the time of the query.
func (s *System) NewLog(ctx context.Context, q LogQuery, cursor string, yield func(Entry)) error {
	args := []string{"--follow", "--no-tail"}
	if cursor != "" {
		args, q.Since = append(args, "--after-cursor="+cursor), time.Time{}
	}
	return s.readLog(ctx, q, args, yield)
}

func (s *System) readLog(ctx context.Context, q LogQuery, args []string, yield func(Entry)) error {
	// Without "--all", a line with more than 4 KB comes without its text.
	args = append([]string{"journalctl", "--all", "--no-pager", "--output=json", "--output-fields=MESSAGE,PRIORITY,SYSLOG_IDENTIFIER"}, args...)
	if q.Service != "" {
		if !validService.MatchString(q.Service) {
			return errNoService
		}
		args = append(args, "--unit="+q.Service+serviceSuffix)
	}
	if q.Problems {
		args = append(args, "--priority="+strconv.Itoa(problemPriority))
	}
	if !q.Since.IsZero() {
		args = append(args, "--since=@"+strconv.FormatInt(q.Since.Unix(), 10))
	}
	return s.Runner.Stream(ctx, command.Command{Args: args, Timeout: 24 * time.Hour, MaxLine: maxEntry}, func(line string) {
		var record struct {
			Time     string          `json:"__REALTIME_TIMESTAMP"`
			Cursor   string          `json:"__CURSOR"`
			Priority string          `json:"PRIORITY"`
			Program  string          `json:"SYSLOG_IDENTIFIER"`
			Message  json.RawMessage `json:"MESSAGE"`
		}
		if json.Unmarshal([]byte(line), &record) != nil {
			return // Such as a line that was cut.
		}
		entry := Entry{Program: record.Program, Cursor: record.Cursor}
		if json.Unmarshal(record.Message, &entry.Text) != nil {
			var raw []byte // A text with special characters is a list of numbers.
			if json.Unmarshal(record.Message, &raw) != nil {
				return
			}
			entry.Text = string(raw)
		}
		micros, _ := strconv.ParseInt(record.Time, 10, 64)
		entry.Time = time.UnixMicro(micros)
		priority, err := strconv.Atoi(record.Priority)
		entry.Problem = err == nil && priority <= problemPriority
		yield(entry)
	})
}
