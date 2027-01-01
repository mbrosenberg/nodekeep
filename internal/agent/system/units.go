package system

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/sockets"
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

// Sockets returns the sockets of all services, also those where systemd waits for somebody before it
// starts one.
func (s *System) Sockets(ctx context.Context, services []Service) ([]Socket, error) {
	output, err := s.output(ctx, "ss", "--no-header", "--all", "--numeric", "--processes", "--tcp", "--udp")
	if err != nil {
		return nil, err
	}
	var found []Socket
	for _, item := range sockets.Read(output) {
		if !slices.Contains([]string{"LISTEN", "UNCONN", "ESTAB"}, item.State) {
			continue
		}
		for _, program := range item.Programs {
			if service := s.serviceOf(program.PID); service != "" {
				found = append(found, Socket{Service: service, Port: item.Port, Protocol: item.Protocol, Local: item.Local, Connected: item.State == "ESTAB"})
				break
			}
		}
	}
	waiting, err := s.waiting(ctx, services)
	return append(found, waiting...), err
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
	var found []Socket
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
			if port, local, ok := sockets.Address(where); ok && active && owner != "" && protocol != "" {
				found = append(found, Socket{Service: owner, Port: port, Protocol: protocol, Local: local})
			}
		}
	}
	return found, nil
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
		if len(line) > 2 && mountsNFS(line[0], line[2]) {
			folders = append(folders, line[1])
		}
	}
	for _, unit := range slices.Concat(s.Files("/etc/systemd/system/*.mount"), s.Files("/usr/local/lib/systemd/system/*.mount"), s.Files("/run/systemd/system/*.mount")) {
		text, err := s.Text(unit)
		if err != nil {
			return nil, err
		}
		what, where, kind := "", "", ""
		for line := range strings.Lines(text) {
			switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); strings.TrimSpace(key) {
			case "What":
				what = strings.TrimSpace(value)
			case "Where":
				where = strings.TrimSpace(value)
			case "Type":
				kind = strings.TrimSpace(value)
			}
		}
		if mountsNFS(what, kind) {
			folders = append(folders, where)
		}
	}
	slices.Sort(folders)
	return slices.Compact(folders), nil
}

func isNFS(kind string) bool { return kind == "nfs" || kind == "nfs4" }

// onComputer matches a folder of another computer, such as "nas:/films" or "[2001:db8::1]:/films".
var onComputer = regexp.MustCompile(`^(\[[^]]+]|[^/:\s]+):/`)

// mountsNFS also knows what has no type of its own. mount then takes NFS for such a source.
func mountsNFS(source, kind string) bool {
	return isNFS(kind) || (kind == "" || kind == "auto") && onComputer.MatchString(source)
}

// Unit is a unit of systemd, and the file that it comes from. The file is empty if there is none.
type Unit struct{ Name, File string }

// Needing returns the units that do not run without one of some others, which are not in the result.
func (s *System) Needing(ctx context.Context, units []string) ([]Unit, error) {
	if len(units) == 0 {
		return nil, nil
	}
	all, err := s.properties(ctx, units...)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, values := range all {
		for _, name := range needing(values) {
			if !slices.Contains(units, name) && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	if all, err = s.properties(ctx, names...); err != nil {
		return nil, err
	}
	var found []Unit
	for _, values := range all {
		if values["Id"] != "" {
			found = append(found, Unit{values["Id"], values["FragmentPath"]})
		}
	}
	return found, nil
}

// needing returns the units that systemd stops without the one with some properties.
func needing(values map[string]string) []string {
	return strings.Fields(values["RequiredBy"] + " " + values["BoundBy"] + " " + values["RequisiteOf"])
}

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
		found[i] = "/" + strings.TrimPrefix(strings.TrimPrefix(name, s.Root), "/") // The folder can be / itself.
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

// maxScript bounds what counts as a script.
const maxScript = 1 << 20

// notFiles are folders in which reading something can have an effect, or wait for ever.
var notFiles = []string{"/dev", "/proc", "/run", "/sys"}

// ofPackages are folders whose files come from packages.
var ofPackages = []string{"/bin", "/lib", "/sbin", "/usr/bin", "/usr/lib", "/usr/sbin", "/usr/share"}

// Script returns the content of a file that somebody has written on the node. It is empty if there
// is none, and for anything else, such as a program.
func (s *System) Script(name string) (string, error) {
	name = host.Follow(s.path("/"), name, func(string) {})
	if slices.ContainsFunc(slices.Concat(notFiles, ofPackages), func(folder string) bool { return host.Within(name, folder) }) {
		return "", nil
	}
	info, err := os.Lstat(s.path(name))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return "", nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxScript {
		return "", err
	}
	text, err := s.Text(name)
	if strings.Contains(text, "\x00") {
		return "", err
	}
	return text, err
}
