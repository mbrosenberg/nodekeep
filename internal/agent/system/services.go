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
)

// settleTime is how long a service may take to find out that it cannot run.
const settleTime = 2 * time.Second

// State is what a service does.
type State string

// States of a service.
const (
	Failed   State = "failed"
	Starting State = "starting"
	Running  State = "running"
	Stopped  State = "stopped"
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
	// sockets start the service as soon as somebody connects.
	sockets []string
}

// Docker is the service without which no container runs.
const Docker = "docker"

// needed are services without which the node or Nodekeep does not work, next to those that
// only restart together with the node.
var needed = regexp.MustCompile(`^(` + Docker + `|nodekeep-.*|polkit|systemd-.*)$`)

// CanRestart reports whether the service can restart without the node.
func (s Service) CanRestart() bool {
	return s.Name == Docker || s.Name != "nodekeep-firewall" && !debian.RestartsWithNode(s.Name)
}

// CanStop reports whether the node works without the service.
func (s Service) CanStop() bool { return s.CanRestart() && !needed.MatchString(s.Name) }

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
	order := []State{Failed, Starting, Running, Stopped}
	slices.SortFunc(services, func(a, b Service) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.State), slices.Index(order, b.State)), strings.Compare(a.Name, b.Name))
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
	return Service{}, fault.New("The node has no such service.")
}

// validService excludes options and patterns.
var validService = regexp.MustCompile(`^[\w][\w.@:\\-]*$`)

func (s *System) show(ctx context.Context, units ...string) ([]Service, error) {
	args := append([]string{"systemctl", "show", "--timestamp=unix", "--property=Id,Type,Description,LoadState,ActiveState,UnitFileState,MemoryCurrent,StateChangeTimestamp,TriggeredBy", "--"}, units...)
	output, err := s.output(ctx, args...)
	if err != nil {
		return nil, err
	}
	var services []Service
	for block := range strings.SplitSeq(output, "\n\n") {
		values := map[string]string{}
		for line := range strings.Lines(block) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			values[key] = value
		}
		if service, ok := readService(values); ok {
			services = append(services, service)
		}
	}
	return services, nil
}

// readService leaves out what is no program that keeps running, unless it has a problem.
func readService(values map[string]string) (Service, bool) {
	service := Service{Name: strings.TrimSuffix(values["Id"], serviceSuffix), Description: values["Description"]}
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
	switch file := values["UnitFileState"]; {
	case service.State == Failed:
	case values["LoadState"] != "loaded", values["Type"] == "oneshot":
		return service, false
	case service.State == Stopped && (file != "enabled" && file != "disabled" || strings.HasPrefix(service.Name, "systemd-")):
		return service, false
	}
	service.Memory, _ = strconv.ParseUint(values["MemoryCurrent"], 10, 64) // "[not set]"
	if seconds, err := strconv.ParseInt(strings.TrimPrefix(values["StateChangeTimestamp"], "@"), 10, 64); err == nil && seconds > 0 {
		service.Since = time.Unix(seconds, 0)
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
	return s.systemctl(ctx, append([]string{"disable", "--now", service.Name + serviceSuffix}, service.sockets...)...)
}

func (s *System) systemctl(ctx context.Context, args ...string) error {
	_, err := s.Runner.Output(ctx, command.Command{Args: append([]string{"systemctl"}, args...), Timeout: 3 * time.Minute})
	return err
}

// runs reports an error if the service has ended again.
func (s *System) runs(ctx context.Context, service Service) error {
	select {
	case <-time.After(settleTime):
	case <-ctx.Done():
		return ctx.Err()
	}
	now, err := s.Service(ctx, service.Name)
	if err != nil {
		return err
	}
	if now.State != Running && now.State != Starting {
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
}

// maxEntry bounds what journalctl writes for one line of the log.
const maxEntry = 64 << 10

// problemPriority is that of a warning. What is worse has a lower one.
const problemPriority = 4

// Log calls yield for the last lines of the log, and for each new one until ctx is done.
// Without a service, it is that of the whole node.
func (s *System) Log(ctx context.Context, service string, tail int, yield func(Entry)) error {
	args := []string{"journalctl", "--follow", "--lines=" + strconv.Itoa(tail), "--no-pager", "--output=json", "--output-fields=MESSAGE,PRIORITY,SYSLOG_IDENTIFIER"}
	if service != "" {
		if !validService.MatchString(service) {
			return fault.New("The node has no such service.")
		}
		args = append(args, "--unit="+service+serviceSuffix)
	}
	return s.Runner.Stream(ctx, command.Command{Args: args, Timeout: 24 * time.Hour, MaxLine: maxEntry}, func(line string) {
		var record struct {
			Time     string          `json:"__REALTIME_TIMESTAMP"`
			Priority string          `json:"PRIORITY"`
			Program  string          `json:"SYSLOG_IDENTIFIER"`
			Message  json.RawMessage `json:"MESSAGE"`
		}
		if json.Unmarshal([]byte(line), &record) != nil {
			return // Such as a line that was cut.
		}
		entry := Entry{Program: record.Program}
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
