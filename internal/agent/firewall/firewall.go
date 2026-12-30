package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

const (
	// unit loads the rules when the node starts, before it has a network.
	unit     = "nodekeep-firewall.service"
	unitPath = "/etc/systemd/system/" + unit
	// wantedPath is there if the unit is enabled.
	wantedPath = "/etc/systemd/system/sysinit.target.wants/" + unit
	unitFile   = `# Nodekeep creates this file.
[Unit]
Description=Firewall of Nodekeep
DefaultDependencies=no
Wants=network-pre.target
Before=network-pre.target shutdown.target
Conflicts=shutdown.target
After=nftables.service
RequiresMountsFor=FILE
ConditionPathExists=FILE

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/sbin/nft --file FILE

[Install]
WantedBy=sysinit.target
`
	remove = "add table inet nodekeep\ndelete table inet nodekeep\n"
	// cutTime is how long connections to Traefik end when the firewall begins. A browser
	// tries again within that time.
	cutTime = 2 * time.Second
	// refusedLifetime is how long nftables remembers what it has refused, as in the script.
	refusedLifetime = 24 * time.Hour
	// BlockTime is how long an attacker stays out.
	BlockTime = 24 * time.Hour
)

// Firewall loads rules into the kernel. It is safe for concurrent use.
type Firewall struct {
	// File is what the node loads when it starts.
	File   string
	Runner command.Runner
	// Root is the directory with the files of the node. It is empty for this one.
	Root string
	// Bridges returns the names of the interfaces that Docker has for its networks.
	Bridges func(context.Context) ([]string, error)
	// Networks returns the networks of the node that count as home, next to the private ones.
	Networks func() []string

	mu sync.Mutex
	// trying is set while the kernel has rules that nobody has agreed to yet.
	trying bool
	// known is set once the kernel is sure to have the rules of the file.
	known bool
}

// Script returns the rules as nftables reads them.
func (f *Firewall) Script(ctx context.Context, rules []Rule) (string, error) {
	return f.script(ctx, rules, "")
}

func (f *Firewall) script(ctx context.Context, rules []Rule, extra string) (string, error) {
	bridges, err := f.bridges(ctx)
	var own []string
	if f.Networks != nil {
		own = f.Networks()
	}
	return script(rules, bridges, own, extra), err
}

var (
	dockerBridge = regexp.MustCompile(`^br-[0-9a-f]{12}$`)
	// plainName is a name that means nothing else to nftables.
	plainName = regexp.MustCompile(`^[\w.@:-]+$`)
)

// bridges returns the interfaces whose names do not say whether they belong to Docker.
func (f *Firewall) bridges(ctx context.Context) (bridges, error) {
	var found bridges
	var docker []string
	if f.Bridges != nil {
		var err error
		if docker, err = f.Bridges(ctx); err != nil {
			return found, err
		}
	}
	for _, name := range docker {
		if name != "docker0" && !strings.HasPrefix(name, "br-") && plainName.MatchString(name) {
			found.docker = append(found.docker, name)
		}
	}
	slices.Sort(found.docker)
	entries, _ := os.ReadDir(filepath.Join(f.Root, "/sys/class/net"))
	for _, entry := range entries {
		if name := entry.Name(); strings.HasPrefix(name, "br-") && !dockerBridge.MatchString(name) && !slices.Contains(docker, name) && plainName.MatchString(name) {
			found.others = append(found.others, name)
		}
	}
	return found, nil
}

// Try loads rules until Apply or Reset. If the node restarts meanwhile, it has the old
// ones. With begins, it ends the connections to Traefik first, which would otherwise go on
// even if nobody could open a new one.
func (f *Firewall) Try(ctx context.Context, rules []Rule, begins bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trying, f.known = true, false
	if begins {
		first, err := f.script(ctx, rules, cut)
		if err != nil {
			return err
		}
		if err := f.load(ctx, first); err != nil {
			return err
		}
		if err := wait.For(ctx, cutTime); err != nil {
			return err
		}
	}
	script, err := f.Script(ctx, rules)
	if err != nil {
		return err
	}
	return f.load(ctx, script)
}

// Reset goes back to the rules that somebody has agreed to.
func (f *Firewall) Reset(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trying, f.known = false, false // If this fails, Hold tries it again.
	saved, err := f.saved()
	if err != nil {
		return err
	}
	if saved == "" {
		saved = remove
	}
	if err := f.load(ctx, saved); err != nil {
		return err
	}
	f.known = true
	return nil
}

// Apply loads rules, now and whenever the node starts, and ends a trial. Without rules, there
// is no firewall.
func (f *Firewall) Apply(ctx context.Context, rules []Rule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trying = false
	if len(rules) == 0 {
		return f.off(ctx)
	}
	script, err := f.Script(ctx, rules)
	if err != nil {
		return err
	}
	return f.apply(ctx, script)
}

func (f *Firewall) apply(ctx context.Context, script string) error {
	f.known = false
	if err := f.load(ctx, script); err != nil {
		return err
	}
	if err := errors.Join(atomicfile.Write(f.File, script, 0o600), f.enable(ctx)); err != nil {
		return err
	}
	f.known = true
	return nil
}

// enable makes the node load the file when it starts.
func (f *Firewall) enable(ctx context.Context) error {
	path, content := filepath.Join(f.Root, unitPath), strings.ReplaceAll(unitFile, "FILE", f.File)
	now, _ := os.ReadFile(path)
	if _, err := os.Lstat(filepath.Join(f.Root, wantedPath)); err == nil && string(now) == content {
		return nil
	}
	if err := atomicfile.Write(path, content, 0o644); err != nil {
		return err
	}
	if err := f.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	return f.systemctl(ctx, "enable", unit)
}

// off lets everyone in again.
func (f *Firewall) off(ctx context.Context) error {
	f.known = false
	// Before the setup, the node may not even have nftables.
	if err := f.load(ctx, remove); err != nil && !errors.Is(err, command.ErrNotInstalled) {
		return err
	}
	path := filepath.Join(f.Root, unitPath)
	if _, err := os.Stat(path); err == nil {
		if err := f.systemctl(ctx, "disable", unit); err != nil {
			return err
		}
		if err := errors.Join(os.Remove(path), f.systemctl(ctx, "daemon-reload")); err != nil {
			return err
		}
	}
	if err := os.Remove(f.File); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f.known = true
	return nil
}

// Hold brings the kernel in line with the rules if it is not, such as after the end of a
// rule, or after another program has removed them. A trial goes on.
func (f *Firewall) Hold(ctx context.Context, rules []Rule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trying {
		return nil
	}
	saved, err := f.saved()
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		if f.known && saved == "" {
			return nil
		}
		return f.off(ctx)
	}
	script, err := f.Script(ctx, rules)
	if err != nil {
		return err
	}
	if f.known && saved == script {
		if _, err := f.nft(ctx, "", "list", "chain", "inet", "nodekeep", "input"); err == nil {
			return nil
		}
	}
	return f.apply(ctx, script)
}

func (f *Firewall) saved() (string, error) {
	data, err := os.ReadFile(f.File)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// load replaces the rules in the kernel at once, or not at all. What was counted stays.
func (f *Firewall) load(ctx context.Context, script string) error {
	if script != remove {
		counters, err := f.list(ctx, "counters", "table")
		if err != nil {
			return err
		}
		for _, object := range counters {
			if name := object.Counter.Name; name != "" && !strings.Contains(script, "counter "+name+" ") {
				script += "delete counter inet nodekeep " + name + "\n"
			}
		}
	}
	_, err := f.nft(ctx, script, "--file", "-")
	return err
}

func (f *Firewall) nft(ctx context.Context, input string, args ...string) ([]byte, error) {
	return f.Runner.Output(ctx, command.Command{Args: append([]string{"nft"}, args...), Stdin: input})
}

func (f *Firewall) systemctl(ctx context.Context, args ...string) error {
	_, err := f.Runner.Output(ctx, command.Command{Args: append([]string{"systemctl", "--quiet"}, args...)})
	return err
}

// object is one part of the table as nft describes it.
type object struct {
	Counter struct {
		Name    string
		Packets uint64
	}
	Set struct {
		Name string
		Elem []json.RawMessage
	}
}

// list returns what the table of Nodekeep in the kernel has, such as its counters. There is
// nothing without a firewall.
func (f *Firewall) list(ctx context.Context, what ...string) ([]object, error) {
	data, err := f.nft(ctx, "", slices.Concat([]string{"--json", "list"}, what, []string{"inet", "nodekeep"})...)
	if err != nil {
		tables, err2 := f.nft(ctx, "", "list", "tables")
		if err2 == nil && !strings.Contains(string(tables), "table inet nodekeep\n") {
			return nil, nil
		}
		return nil, err
	}
	var answer struct {
		Objects []object `json:"nftables"`
	}
	return answer.Objects, json.Unmarshal(data, &answer)
}

// Refused is somebody whom no rule lets in.
type Refused struct {
	Address  string
	Protocol string
	Port     uint16
	Attempts uint64
	// Last is when they tried it last.
	Last time.Time
}

// Seen is what the firewall has counted.
type Seen struct {
	// Connections are those that a rule has let in, by its ID.
	Connections map[string]uint64
	// Refused are those of the last day, with the latest first.
	Refused []Refused
	// Attackers are those that Block keeps out, with the latest first.
	Attackers []Attacker
}

// Attacker is an address that reaches no port of the node for a while. Docker publishes the
// ports of Traefik only for IPv4, so it has no other addresses.
type Attacker struct {
	Address netip.Addr
	// Reason says why, in letters, digits, dots, hyphens, and spaces.
	Reason string
	// Attempts are the packets since then.
	Attempts uint64
	Until    time.Time
}

// Block keeps an address out for BlockTime. The kernel remembers it until the node restarts.
func (f *Firewall) Block(ctx context.Context, address netip.Addr, reason string) error {
	reason = reason[:min(len(reason), maxReason)]
	if !address.Is4() || !plainReason.MatchString(reason) {
		return fmt.Errorf("cannot block %s because of %q", address, reason)
	}
	_, err := f.nft(ctx, fmt.Sprintf("add element inet nodekeep attackers { %s comment \"%s\" }\n", address, reason), "--file", "-")
	return err
}

// maxReason is less than what nftables takes as a comment. The name of a host can be longer.
const maxReason = 120

// plainReason is a comment that nftables takes as it is.
var plainReason = regexp.MustCompile(`^[\w. -]+$`)

// Unblock lets an address in again. It is no mistake if its time has ended already.
func (f *Firewall) Unblock(ctx context.Context, address netip.Addr) error {
	_, err := f.nft(ctx, fmt.Sprintf("add element inet nodekeep attackers { %[1]s }\ndelete element inet nodekeep attackers { %[1]s }\n", address), "--file", "-")
	return err
}

// UnblockAll lets all attackers in again.
func (f *Firewall) UnblockAll(ctx context.Context) error {
	_, err := f.nft(ctx, "flush set inet nodekeep attackers\n", "--file", "-")
	return err
}

// Seen returns what the firewall has counted.
func (f *Firewall) Seen(ctx context.Context) (Seen, error) {
	objects, err := f.list(ctx, "table")
	if err != nil {
		return Seen{}, err
	}
	seen := Seen{Connections: map[string]uint64{}}
	for _, object := range objects {
		if id, ok := strings.CutPrefix(object.Counter.Name, "rule_"); ok {
			seen.Connections[id] = object.Counter.Packets
		}
		for _, data := range object.Set.Elem {
			if object.Set.Name == "attackers" {
				if attacker, ok := parseAttacker(data); ok {
					seen.Attackers = append(seen.Attackers, attacker)
				}
			} else if !strings.HasPrefix(object.Set.Name, "refused") {
				break
			} else if refused, ok := parseRefused(data); ok {
				seen.Refused = append(seen.Refused, refused)
			}
		}
	}
	slices.SortFunc(seen.Refused, func(a, b Refused) int { return b.Last.Compare(a.Last) })
	slices.SortFunc(seen.Attackers, func(a, b Attacker) int { return b.Until.Compare(a.Until) })
	return seen, nil
}

func parseAttacker(data []byte) (Attacker, bool) {
	var element struct {
		Elem struct {
			Val     netip.Addr
			Comment string
			Expires int64
			Counter struct{ Packets uint64 }
		}
	}
	err := json.Unmarshal(data, &element)
	elem := element.Elem
	return Attacker{Address: elem.Val, Reason: elem.Comment, Attempts: elem.Counter.Packets, Until: time.Now().Add(time.Duration(elem.Expires) * time.Second)}, err == nil
}

func parseRefused(data []byte) (Refused, bool) {
	var element struct {
		Elem struct {
			Val     struct{ Concat []any }
			Expires int64
			Counter struct{ Packets uint64 }
		}
	}
	if json.Unmarshal(data, &element) != nil || len(element.Elem.Val.Concat) != 3 {
		return Refused{}, false
	}
	address, _ := element.Elem.Val.Concat[0].(string)
	protocol, _ := element.Elem.Val.Concat[1].(string)
	port, _ := element.Elem.Val.Concat[2].(float64)
	left := time.Duration(element.Elem.Expires) * time.Second
	return Refused{Address: address, Protocol: protocol, Port: uint16(port), Attempts: element.Elem.Counter.Packets, Last: time.Now().Add(left - refusedLifetime)}, address != ""
}

// Listener is a program of the node that waits for connections.
type Listener struct {
	Program  string
	Port     uint16
	Protocol string
}

var program = regexp.MustCompile(`"([^"]+)"`)

// silent are the ports of UDP that need no rule, see base: names such as node.local, and
// the address of the node.
var silent = []uint16{68, 546, 5353}

// Listeners returns the programs that other devices could reach. The ports of containers
// are those of Docker, so they are missing here.
func (f *Firewall) Listeners(ctx context.Context) ([]Listener, error) {
	data, err := f.Runner.Output(ctx, command.Command{Args: []string{"ss", "--no-header", "--listening", "--numeric", "--processes", "--tcp", "--udp"}})
	if err != nil {
		return nil, err
	}
	var listeners []Listener
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		host, number, err := net.SplitHostPort(fields[4])
		port, err2 := strconv.ParseUint(number, 10, 16)
		host, _, _ = strings.Cut(host, "%")
		if err != nil || err2 != nil || net.ParseIP(host).IsLoopback() {
			continue
		}
		listener := Listener{Port: uint16(port), Protocol: fields[0]}
		if name := program.FindStringSubmatch(line); name != nil {
			listener.Program = name[1]
		}
		if (listener.Protocol != "udp" || !slices.Contains(silent, listener.Port)) && listener.Program != "docker-proxy" {
			listeners = append(listeners, listener)
		}
	}
	return listeners, nil
}

// others are firewalls that Debian has packages for. Two of them at once would confuse
// everyone.
var others = []string{"ufw", "firewalld"}

// Others returns the other firewalls that run.
func (f *Firewall) Others(ctx context.Context) ([]string, error) {
	args := []string{"systemctl", "show", "--property", "ActiveState", "--value"}
	for _, other := range others {
		args = append(args, other+".service")
	}
	data, err := f.Runner.Output(ctx, command.Command{Args: args})
	if err != nil {
		return nil, err
	}
	states := strings.Fields(string(data))
	var found []string
	for i, other := range others {
		if i >= len(states) || states[i] != "active" {
			continue
		}
		if other == "ufw" { // Its service runs even if the firewall is off.
			config, _ := os.ReadFile(filepath.Join(f.Root, "/etc/ufw/ufw.conf"))
			if !slices.Contains(strings.Split(string(config), "\n"), "ENABLED=yes") {
				continue
			}
		}
		found = append(found, other)
	}
	return found, nil
}

// Turn starts or stops another firewall.
func (f *Firewall) Turn(ctx context.Context, name string, on bool) error {
	verb := "disable"
	if on {
		verb = "enable"
	}
	if name != "ufw" {
		return f.systemctl(ctx, verb, "--now", name+".service")
	}
	_, err := f.Runner.Output(ctx, command.Command{Args: []string{"ufw", "--force", verb}})
	return err
}
