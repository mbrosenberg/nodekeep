package hardening

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
)

// Container is what the rules about Docker need to know.
type Container struct {
	Name string
	// Problems are its powers over the node and other containers, in words.
	Problems []string
}

// Node is the host that the rules look at.
type Node struct {
	// Root is in front of all paths. It is empty except in tests, where the files belong
	// to whoever runs them.
	Root     string
	Runner   command.Runner
	Packages debian.Packages
	// Containers returns those of the apps, without the services of Nodekeep.
	Containers func(ctx context.Context) ([]Container, error)

	// What one check has read already. Checks can run at the same time, so each of them has
	// a node of its own.
	ctx       context.Context
	sshd      map[string]string
	have      map[string]bool
	accounts  []User
	stored    map[string]string
	container string
	disk      *disk
}

// now returns the node without what an earlier check has read.
func (n *Node) now(ctx context.Context) *Node {
	return &Node{Root: n.Root, Runner: n.Runner, Packages: n.Packages, Containers: n.Containers, ctx: ctx}
}

func (n *Node) path(name string) string { return filepath.Join(n.Root, name) }

// read returns a file, and whether it exists.
func (n *Node) read(name string) (string, bool, error) {
	data, err := os.ReadFile(n.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return string(data), err == nil, err
}

func (n *Node) exists(name string) bool {
	_, err := os.Lstat(n.path(name))
	return err == nil
}

func (n *Node) glob(pattern string) []string {
	found, _ := filepath.Glob(n.path(pattern))
	for i := range found {
		found[i] = strings.TrimPrefix(found[i], n.Root)
	}
	return found
}

// isContainer reports whether the node shares its kernel with another one.
func (n *Node) isContainer() bool {
	if n.container == "" {
		n.container = "none" // It fails if there is none.
		if output, err := n.output("systemd-detect-virt", "--container"); err == nil {
			n.container = strings.TrimSpace(output)
		}
	}
	return n.container != "none"
}

func (n *Node) output(args ...string) (string, error) {
	output, err := n.Runner.Output(n.ctx, command.Command{Args: args})
	return string(output), err
}

// Owner is a user and a group. Any fits everybody.
type Owner struct {
	User  int `json:"user"`
	Group int `json:"group"`
}

// Any stands for every user or group.
const Any = -1

var root = Owner{}

func (o Owner) fits(other Owner) bool {
	return (o.User == Any || o.User == other.User) && (o.Group == Any || o.Group == other.Group)
}

// over returns the owner with the parts of another one that do not matter.
func (o Owner) over(other Owner) Owner {
	if o.User == Any {
		o.User = other.User
	}
	if o.Group == Any {
		o.Group = other.Group
	}
	return o
}

// Rights say who may do what with a file.
type Rights struct {
	Owner
	// Mode are the lowest twelve bits, as chmod knows them.
	Mode uint32 `json:"mode"`
}

func rightsOf(info fs.FileInfo) Rights {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return Rights{}
	}
	return Rights{Owner: Owner{int(stat.Uid), int(stat.Gid)}, Mode: stat.Mode & 0o7777}
}

// rights returns those of a file, a directory, or a socket. Links have none.
func (n *Node) rights(name string) (Rights, bool, error) {
	info, err := os.Lstat(n.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return Rights{}, false, nil
	}
	if err != nil {
		return Rights{}, false, err
	}
	return rightsOf(info), info.Mode()&fs.ModeSymlink == 0, nil
}

// packages returns those that are installed, or half removed, by name.
func (n *Node) packages() (map[string]bool, error) {
	if n.have == nil {
		names, err := n.Packages.Installed(n.ctx)
		if err != nil {
			return nil, err
		}
		n.have = names
	}
	return n.have, nil
}

func (n *Node) hasPackage(name string) bool {
	have, err := n.packages()
	return err == nil && have[name]
}

// ssh returns the settings of the SSH server that count, or nil if there is none.
func (n *Node) ssh() (map[string]string, error) {
	have, err := n.packages()
	if n.sshd != nil || err != nil || !have["openssh-server"] {
		return n.sshd, err
	}
	output, err := n.output("sshd", "-T")
	if err != nil {
		return nil, err
	}
	n.sshd = map[string]string{}
	for line := range strings.Lines(output) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if before := n.sshd[key]; before != "" { // It can be there more than once.
			value = before + " " + value
		}
		n.sshd[key] = value
	}
	return n.sshd, nil
}

// sshWritten returns the settings that the files of the SSH server have.
func (n *Node) sshWritten() (map[string]bool, error) {
	written := map[string]bool{}
	for _, file := range append(n.glob("/etc/ssh/sshd_config.d/*.conf"), "/etc/ssh/sshd_config") {
		content, _, err := n.read(file)
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(content) {
			key, _, ok := cutSetting(line)
			if strings.EqualFold(key, "Match") { // The rest is for some people only.
				break
			}
			if ok {
				written[strings.ToLower(key)] = true
			}
		}
	}
	return written, nil
}

// records returns the lines of a file whose fields have colons in between.
func (n *Node) records(name string, fields int) ([][]string, error) {
	content, _, err := n.read(name)
	var records [][]string
	for line := range strings.Lines(content) {
		if record := strings.Split(strings.TrimSpace(line), ":"); len(record) == fields {
			records = append(records, record)
		}
	}
	return records, err
}

// User is an account of the node.
type User struct {
	Name, Home, Shell string
	Owner
}

// firstPerson is above the numbers of all users that belong to Debian itself.
const firstPerson = 1000

// Person reports whether somebody signs in with the account.
func (u User) Person() bool { return u.User >= firstPerson && u.User < 60000 && u.login() }

func (u User) login() bool {
	return !strings.HasSuffix(u.Shell, "/nologin") && !strings.HasSuffix(u.Shell, "/false") && u.Shell != ""
}

func (n *Node) users() ([]User, error) {
	if n.accounts != nil {
		return n.accounts, nil
	}
	records, err := n.records("/etc/passwd", 7)
	if err != nil {
		return nil, err
	}
	for _, fields := range records {
		uid, uidErr := strconv.Atoi(fields[2])
		gid, gidErr := strconv.Atoi(fields[3])
		if uidErr == nil && gidErr == nil {
			n.accounts = append(n.accounts, User{Name: fields[0], Home: fields[5], Shell: fields[6], Owner: Owner{uid, gid}})
		}
	}
	return n.accounts, nil
}

type group struct {
	name    string
	id      int
	members []string
}

func (n *Node) groups() ([]group, error) {
	records, err := n.records("/etc/group", 4)
	var groups []group
	for _, fields := range records {
		if id, err := strconv.Atoi(fields[2]); err == nil {
			groups = append(groups, group{fields[0], id, strings.FieldsFunc(fields[3], func(r rune) bool { return r == ',' })})
		}
	}
	return groups, err
}

func (n *Node) group(name string) (group, bool) {
	groups, err := n.groups()
	i := slices.IndexFunc(groups, func(g group) bool { return g.name == name })
	if err != nil || i < 0 {
		return group{}, false
	}
	return groups[i], true
}

// keyHolders returns the people who can sign in with an SSH key.
func (n *Node) keyHolders() ([]User, error) {
	users, err := n.users()
	if err != nil {
		return nil, err
	}
	var holders []User
	for _, user := range users {
		if !user.Person() {
			continue
		}
		for _, file := range []string{"authorized_keys", "authorized_keys2"} {
			content, _, err := n.read(filepath.Join(user.Home, ".ssh", file))
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(strings.Split(content, "\n"), func(line string) bool {
				line = strings.TrimSpace(line)
				return line != "" && !strings.HasPrefix(line, "#")
			}) {
				holders = append(holders, user)
				break
			}
		}
	}
	return holders, nil
}

// administrators returns the people who can become root.
func (n *Node) administrators() ([]string, error) {
	users, err := n.users()
	if err != nil {
		return nil, err
	}
	sudo, _ := n.group("sudo")
	var names []string
	for _, user := range users {
		if user.Person() && (slices.Contains(sudo.members, user.Name) || user.Group == sudo.id && sudo.id != 0) {
			names = append(names, user.Name)
		}
	}
	return names, nil
}

type unitState struct {
	Load, File string
	Active     bool
	// Refused tells that the service itself has decided not to start here, for example
	// because the host sets the time of a container.
	Refused bool
}

func (s unitState) exists() bool { return s.Load != "" && s.Load != "not-found" }

// The states of a service, in words.
const (
	unitOn     = "runs"
	unitOff    = "off"
	unitLocked = "locked"
	runsOnly   = "runs, but does not start with the node"
	startsOnly = "starts with the node"
)

func (s unitState) String() string {
	switch {
	case s.File == "masked":
		return unitLocked
	case s.Active && s.File != "disabled":
		return unitOn
	case s.Active:
		return runsOnly
	case s.File == "enabled":
		return startsOnly
	}
	return unitOff
}

// units returns the states of services, by name.
func (n *Node) units(names ...string) (map[string]unitState, error) {
	output, err := n.output(append([]string{"systemctl", "show", "--property", "LoadState,UnitFileState,ActiveState,ConditionResult,ConditionTimestampMonotonic"}, names...)...)
	if err != nil {
		return nil, err
	}
	states := map[string]unitState{}
	// They come in the order of the names. An alias has another name in the answer.
	for i, block := range strings.Split(strings.TrimSpace(output), "\n\n") {
		if i >= len(names) {
			break
		}
		var state unitState
		tried := false
		for line := range strings.Lines(block) {
			switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key {
			case "LoadState":
				state.Load = value
			case "UnitFileState":
				state.File = value
			case "ActiveState":
				state.Active = value == "active" || value == "activating" || value == "reloading"
			case "ConditionResult":
				state.Refused = value == "no"
			case "ConditionTimestampMonotonic":
				tried = value != "0"
			}
		}
		state.Refused = state.Refused && tried
		states[names[i]] = state
	}
	return states, nil
}

// kernelNames returns the files below /proc/sys for a name like
// "net.ipv4.conf.*.accept_redirects".
func (n *Node) kernelNames(name string) ([]string, error) {
	// Only this part of the kernel has interfaces, whose names can have a dot.
	path := strings.ReplaceAll(name, ".", "/")
	if !strings.Contains(path, "*") {
		if !n.exists("/proc/sys/" + path) {
			return nil, nil
		}
		return []string{path}, nil
	}
	var found []string
	for _, file := range n.glob("/proc/sys/" + path) {
		// The bridge handles the packets of its ports. Docker makes and removes them all the
		// time, one for each network of a container.
		if n.exists("/sys/class/net/" + filepath.Base(filepath.Dir(file)) + "/brport") {
			continue
		}
		found = append(found, strings.TrimPrefix(file, "/proc/sys/"))
	}
	return found, nil
}

// storedKernelValue returns the value that a setting of the kernel gets at the next start,
// or an empty string.
func (n *Node) storedKernelValue(name string) (string, error) {
	if n.stored == nil {
		n.stored = map[string]string{}
		// A file in an earlier directory replaces those with its name in the others. The
		// files count in the order of their names, whatever their directory.
		files := map[string]string{}
		for _, dir := range []string{"/usr/lib/sysctl.d", "/usr/local/lib/sysctl.d", "/run/sysctl.d", "/etc/sysctl.d"} {
			for _, file := range n.glob(dir + "/*.conf") {
				files[filepath.Base(file)] = file
			}
		}
		for _, base := range slices.Sorted(maps.Keys(files)) {
			content, _, err := n.read(files[base])
			if err != nil {
				return "", err
			}
			for line := range strings.Lines(content) {
				key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
				if !ok || strings.HasPrefix(key, "#") || strings.HasPrefix(key, ";") {
					continue
				}
				key = strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(key), "-"), "/", ".")
				n.stored[key] = strings.TrimSpace(value)
			}
		}
	}
	return n.stored[name], nil
}

// mount returns the options of the file system at a path, or nil if it has none of its own.
func (n *Node) mount(path string) (kind string, options []string, err error) {
	content, _, err := n.read("/proc/self/mounts")
	for line := range strings.Lines(content) {
		// The last one is on top of the others.
		if fields := strings.Fields(line); len(fields) >= 4 && fields[1] == path {
			kind, options = fields[2], strings.Split(fields[3], ",")
		}
	}
	return kind, options, err
}
