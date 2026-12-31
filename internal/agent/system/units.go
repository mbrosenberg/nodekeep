package system

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Socket is where programs of the node wait for others, or talk to them.
type Socket struct {
	// Service is the one that it belongs to. It is empty for a program that is no service, such as
	// one in a container.
	Service  string
	Port     uint16
	Protocol string // "tcp" or "udp"
	// Local tells that only programs of the node itself reach it.
	Local bool
	// Connected tells that somebody uses it right now.
	Connected bool
}

var socketProgram = regexp.MustCompile(`pid=(\d+)`)

// Sockets returns the sockets of all services, also those where systemd waits for somebody before it
// starts one.
func (s *System) Sockets(ctx context.Context, services []Service) ([]Socket, error) {
	output, err := s.output(ctx, "ss", "--no-header", "--all", "--numeric", "--processes", "--tcp", "--udp")
	if err != nil {
		return nil, err
	}
	var sockets []Socket
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) < 6 || !slices.Contains([]string{"LISTEN", "UNCONN", "ESTAB"}, fields[1]) {
			continue
		}
		socket, ok := readSocket(fields[4])
		if !ok {
			continue
		}
		socket.Protocol, socket.Connected = fields[0], fields[1] == "ESTAB"
		for _, program := range socketProgram.FindAllStringSubmatch(line, -1) {
			if socket.Service = s.serviceOf(program[1]); socket.Service != "" {
				break
			}
		}
		if socket.Service != "" {
			sockets = append(sockets, socket)
		}
	}
	waiting, err := s.waiting(ctx, services)
	return append(sockets, waiting...), err
}

func readSocket(address string) (Socket, bool) {
	host, number, err := net.SplitHostPort(address)
	port, err2 := strconv.ParseUint(number, 10, 16)
	host, _, _ = strings.Cut(host, "%")
	return Socket{Port: uint16(port), Local: net.ParseIP(host).IsLoopback()}, err == nil && err2 == nil
}

// serviceOf returns the service that a process belongs to, or nothing.
func (s *System) serviceOf(process string) string {
	for line := range strings.Lines(s.line(filepath.Join("/proc", process, "cgroup"))) {
		_, group, _ := strings.Cut(strings.TrimSpace(line), "::")
		for part := range strings.SplitSeq(group, "/") {
			if name, ok := strings.CutSuffix(part, serviceSuffix); ok {
				return name
			}
		}
	}
	return ""
}

// waiting returns the ports on which systemd itself waits, to start a service then.
func (s *System) waiting(ctx context.Context, services []Service) ([]Socket, error) {
	owners := map[string]string{}
	args := []string{"systemctl", "show", "--property=Id,Listen,ActiveState", "--"}
	for _, service := range services {
		for _, unit := range service.sockets {
			owners[unit] = service.Name
			args = append(args, unit)
		}
	}
	if len(owners) == 0 {
		return nil, nil
	}
	output, err := s.output(ctx, args...)
	if err != nil {
		return nil, err
	}
	var sockets []Socket
	for block := range strings.SplitSeq(output, "\n\n") {
		owner, active, addresses := "", false, []string{}
		for line := range strings.Lines(block) {
			switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key {
			case "Id":
				owner = owners[value]
			case "ActiveState":
				active = value == "active"
			case "Listen": // Such as "0.0.0.0:111 (Stream)", once for each address.
				addresses = append(addresses, value)
			}
		}
		for _, address := range addresses {
			where, kind, _ := strings.Cut(address, " ")
			protocol := map[string]string{"(Stream)": "tcp", "(Datagram)": "udp"}[kind]
			if socket, ok := readSocket(where); ok && active && owner != "" && protocol != "" {
				socket.Service, socket.Protocol = owner, protocol
				sockets = append(sockets, socket)
			}
		}
	}
	return sockets, nil
}

// NetworkFolders returns the folders of the node whose files are on another computer that offers them
// with NFS, also if they are not mounted right now.
func (s *System) NetworkFolders() ([]string, error) {
	mounts, err := s.MountTable()
	if err != nil {
		return nil, err
	}
	var folders []string
	for _, mount := range mounts {
		if isNFS(mount.kind) {
			folders = append(folders, mount.path)
		}
	}
	for _, line := range s.table("/etc/fstab") {
		if len(line) > 2 && isNFS(line[2]) {
			folders = append(folders, line[1])
		}
	}
	units, err := filepath.Glob(s.path("/etc/systemd/system/*.mount"))
	if err != nil {
		return nil, err
	}
	for _, unit := range units {
		where, kind := "", ""
		for line := range strings.Lines(content(unit)) {
			switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); strings.TrimSpace(key) {
			case "Where":
				where = strings.TrimSpace(value)
			case "Type":
				kind = strings.TrimSpace(value)
			}
		}
		if isNFS(kind) {
			folders = append(folders, where)
		}
	}
	slices.Sort(folders)
	return slices.Compact(folders), nil
}

func isNFS(kind string) bool { return kind == "nfs" || kind == "nfs4" }

// UnitState is how systemd starts a unit, and whether it runs.
type UnitState struct {
	Name string `json:"name"`
	// File is what "systemctl is-enabled" says, such as "enabled" or "masked".
	File   string `json:"file"`
	Active bool   `json:"active"`
}

// UnitStates returns the state of some units, as far as systemd knows them.
func (s *System) UnitStates(ctx context.Context, units []string) ([]UnitState, error) {
	if len(units) == 0 {
		return nil, nil
	}
	all, err := s.properties(ctx, units...)
	var states []UnitState
	for _, values := range all {
		// An older name of the same unit has the state of that one, and is no unit of its own.
		if slices.Contains(units, values["Id"]) && values["LoadState"] != "not-found" {
			states = append(states, UnitState{values["Id"], values["UnitFileState"], slices.Contains([]string{"active", "activating", "reloading"}, values["ActiveState"])})
		}
	}
	slices.SortFunc(states, func(a, b UnitState) int { return strings.Compare(a.Name, b.Name) })
	return slices.CompactFunc(states, func(a, b UnitState) bool { return a.Name == b.Name }), err
}

// StopUnits stops some units until something starts them again.
func (s *System) StopUnits(ctx context.Context, states []UnitState) error {
	names := unitNames(states, func(UnitState) bool { return true })
	if len(names) == 0 {
		return nil
	}
	return s.systemctl(ctx, append([]string{"stop"}, names...)...)
}

// ForgetFailures lets systemd forget that units have failed. Otherwise, it lists them for ever once
// their files are gone.
func (s *System) ForgetFailures(ctx context.Context, states []UnitState) {
	for _, state := range states { // It fails for a unit that has not.
		_ = s.systemctl(ctx, "reset-failed", state.Name)
	}
}

// SetUnits brings units back to the state that they had. The errors are about those that do not run,
// or do not start with the node.
func (s *System) SetUnits(ctx context.Context, states []UnitState) error {
	problems := []error{s.systemctl(ctx, "daemon-reload")}
	set := func(verb string, is func(UnitState) bool) {
		if names := unitNames(states, is); len(names) > 0 {
			problems = append(problems, s.systemctl(ctx, append([]string{verb}, names...)...))
		}
	}
	hasFile := func(file string) func(UnitState) bool { return func(u UnitState) bool { return u.File == file } }
	set("stop", func(u UnitState) bool { return !u.Active })
	set("disable", hasFile("disabled")) // It can take others along that belong to the unit.
	set("enable", hasFile("enabled"))
	set("mask", hasFile("masked"))
	// A socket gives its service what it needs, so it comes first.
	set("start", func(u UnitState) bool { return u.Active && !strings.HasSuffix(u.Name, serviceSuffix) })
	set("start", func(u UnitState) bool { return u.Active && strings.HasSuffix(u.Name, serviceSuffix) })
	return errors.Join(problems...)
}

func unitNames(states []UnitState, is func(UnitState) bool) []string {
	var names []string
	for _, state := range states {
		if is(state) {
			names = append(names, state.Name)
		}
	}
	return names
}

// Files returns the paths that match a pattern on the node.
func (s *System) Files(pattern string) []string {
	found, _ := filepath.Glob(s.path(pattern))
	for i, name := range found {
		found[i] = strings.TrimPrefix(name, s.Root)
	}
	return found
}

// Text returns the content of a file of the node. It is empty if there is no such file.
func (s *System) Text(name string) (string, error) {
	data, err := os.ReadFile(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return string(data), err
}
