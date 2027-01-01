package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/atomicfile"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/sockets"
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
	// Limits returns what apps may connect to.
	Limits func(context.Context) (Limits, error)
	// Addresses returns those that a name has had lately, or the names below "*.".
	Addresses func(name string) []netip.Addr

	mu sync.Mutex
	// trying is set while the kernel has rules that nobody has agreed to yet.
	trying bool
	// trial are these rules, once the kernel has them.
	trial []Rule
	// known is set once the kernel is sure to have the rules of the file.
	known bool
	// current is the script that the kernel has, and members are those of shared networks.
	current, members string

	// names is locked for what follows. DNS questions do not wait for a trial.
	names sync.Mutex
	// limiting tells that an app has a limit, and allowed are the names in all of them.
	limiting bool
	allowed  []string
	// opened tells when an address was opened, so that not each answer needs nft. A new
	// generation of rules begins without any.
	opened     map[opened]time.Time
	generation int
}

// loadable is what nftables has to load.
type loadable struct {
	// script is what the node also loads when it starts, and members what the agent alone
	// knows.
	script, members string
	limits          Limits
}

// Check returns why rules cannot be loaded.
func (f *Firewall) Check(ctx context.Context, rules []Rule) error {
	_, err := f.script(ctx, rules, "")
	return err
}

func (f *Firewall) script(ctx context.Context, rules []Rule, extra string) (loadable, error) {
	bridges, err := f.bridges(ctx)
	if err != nil {
		return loadable{}, err
	}
	var own []string
	if f.Networks != nil {
		own = f.Networks()
	}
	var limits Limits
	if f.Limits != nil {
		if limits, err = f.Limits(ctx); err != nil {
			return loadable{}, err
		}
	}
	return loadable{script(rules, bridges, own, limits, extra), limits.members(), limits}, nil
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
	f.trying, f.trial, f.known = true, nil, false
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
	script, err := f.script(ctx, rules, "")
	if err != nil {
		return err
	}
	if err := f.load(ctx, script); err != nil {
		return err
	}
	f.trial = rules
	return nil
}

// Reset goes back to the rules that somebody has agreed to. The file does not have all that
// apps with a limit need, so Hold has to follow.
func (f *Firewall) Reset(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trying, f.known = false, false // If this fails, Hold tries it again.
	saved, err := f.saved()
	if err != nil {
		return err
	}
	if saved == "" {
		err = f.unload(ctx)
	} else {
		err = f.load(ctx, loadable{script: saved})
	}
	f.known = err == nil && !strings.Contains(saved, forget)
	return err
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
	script, err := f.script(ctx, rules, "")
	if err != nil {
		return err
	}
	return f.apply(ctx, script)
}

func (f *Firewall) apply(ctx context.Context, rules loadable) error {
	f.known = false
	if err := f.load(ctx, rules); err != nil {
		return err
	}
	if saved, err := f.saved(); err != nil || saved != rules.script { // Members change more often.
		if err := atomicfile.Write(f.File, rules.script, 0o600); err != nil {
			return err
		}
	}
	if err := f.enable(ctx); err != nil {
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
	if err := f.unload(ctx); err != nil && !errors.Is(err, command.ErrNotInstalled) {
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
// rule, or after another program has removed them. A trial goes on with its own rules, but
// hears of new networks and containers. The file stays as it is.
func (f *Firewall) Hold(ctx context.Context, rules []Rule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trying {
		if f.trial == nil {
			return nil
		}
		script, err := f.script(ctx, f.trial, "")
		if err != nil || f.current == script.script && f.members == script.members {
			return err
		}
		return f.load(ctx, script)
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
	script, err := f.script(ctx, rules, "")
	if err != nil {
		return err
	}
	if f.known && saved == script.script && f.members == script.members {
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

// unload removes the rules from the kernel.
func (f *Firewall) unload(ctx context.Context) error {
	if _, err := f.nft(ctx, remove, "--file", "-"); err != nil {
		return err
	}
	f.loaded(loadable{})
	return nil
}

// load replaces the rules in the kernel at once, or not at all. What was counted stays, and
// so do the addresses of names.
func (f *Firewall) load(ctx context.Context, rules loadable) error {
	objects, err := f.list(ctx, "table", "--terse")
	if err != nil {
		return err
	}
	// An app can hear of an address for a new name before nftables has the rules. Opening it
	// fails then, so the app asks again.
	f.names.Lock()
	before := f.allowed
	f.allowed = slices.Concat(before, rules.limits.names())
	f.names.Unlock()
	script := rules.script + rules.members + f.reopen(rules, objects) + leftovers(rules.script, objects)
	if _, err := f.nft(ctx, script, "--file", "-"); err != nil {
		f.names.Lock()
		f.allowed = before
		f.names.Unlock()
		return err
	}
	f.loaded(rules)
	return nil
}

func (f *Firewall) loaded(rules loadable) {
	f.current, f.members = rules.script, rules.members
	f.names.Lock()
	defer f.names.Unlock()
	f.limiting, f.allowed = len(rules.limits.Apps) > 0, rules.limits.names()
	f.opened, f.generation = map[opened]time.Time{}, f.generation+1
}

// reopen returns the commands that open the addresses which apps may have got already for a
// name that is new in the rules.
func (f *Firewall) reopen(rules loadable, objects []object) string {
	if f.Addresses == nil {
		return ""
	}
	var places []opened
	for _, name := range rules.limits.names() {
		if slices.ContainsFunc(objects, func(o object) bool { return o.Set.Name == setOf(name, false) }) {
			continue
		}
		for _, address := range f.Addresses(name) {
			places = append(places, opened{setOf(name, address.Is6()), address})
		}
	}
	return openScript(places)
}

var definition = regexp.MustCompile(`(?m)^\t(counter|set|map|chain) (\w+) \{`)

// leftovers returns the commands that delete what the kernel still has, but the script does
// not. All rules are gone at that point, but the elements of a map also lead to a chain.
func leftovers(script string, objects []object) string {
	var there []string
	for _, match := range definition.FindAllStringSubmatch(script, -1) {
		there = append(there, match[1]+" "+match[2])
	}
	var commands strings.Builder
	for _, kind := range []string{"map", "chain", "set", "counter"} {
		for _, object := range objects {
			name := map[string]string{"map": object.Map.Name, "chain": object.Chain.Name, "set": object.Set.Name, "counter": object.Counter.Name}[kind]
			if name != "" && !slices.Contains(there, kind+" "+name) {
				fmt.Fprintf(&commands, "delete %s inet nodekeep %s\n", kind, name)
			}
		}
	}
	return commands.String()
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
	Map, Chain struct{ Name string }
}

// list returns what the table of Nodekeep in the kernel has: "table" for everything, or
// "sets table" for a part of it. There is nothing without a firewall.
func (f *Firewall) list(ctx context.Context, what string, options ...string) ([]object, error) {
	data, err := f.nft(ctx, "", slices.Concat([]string{"--json"}, options, []string{"list"}, strings.Fields(what), []string{"inet", "nodekeep"})...)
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

// Counts are the counters of the kernel.
type Counts struct {
	// Connections are those that a rule has let in or kept out, by its ID.
	Connections map[string]uint64
	// Attempts are all that no rule allows.
	Attempts uint64
}

// Seen is what the firewall has counted, and about whom.
type Seen struct {
	Counts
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

// Block keeps an address out for some time. The kernel remembers it until the node restarts.
func (f *Firewall) Block(ctx context.Context, address netip.Addr, reason string, lifetime time.Duration) error {
	reason = reason[:min(len(reason), maxReason)]
	if !address.Is4() || !plainReason.MatchString(reason) {
		return fmt.Errorf("cannot block %s because of %q", address, reason)
	}
	_, err := f.nft(ctx, fmt.Sprintf("add element inet nodekeep attackers { %s timeout %ds comment \"%s\" }\n", address, int(lifetime.Seconds()), reason), "--file", "-")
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

// Counts returns the counters alone. The sets can have thousands of addresses, which would be much to
// read each minute.
func (f *Firewall) Counts(ctx context.Context) (Counts, error) {
	objects, err := f.list(ctx, "table", "--terse")
	return countsOf(objects), err
}

func countsOf(objects []object) Counts {
	counts := Counts{Connections: map[string]uint64{}}
	for _, object := range objects {
		if id, ok := strings.CutPrefix(object.Counter.Name, "rule_"); ok {
			counts.Connections[id] = object.Counter.Packets
		} else if object.Counter.Name == "attempts" {
			counts.Attempts = object.Counter.Packets
		}
	}
	return counts
}

// Seen returns what the firewall has counted.
func (f *Firewall) Seen(ctx context.Context) (Seen, error) {
	objects, err := f.list(ctx, "table")
	if err != nil {
		return Seen{}, err
	}
	seen := Seen{Counts: countsOf(objects)}
	for _, object := range objects {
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
	for _, socket := range sockets.Read(string(data)) {
		if socket.Local {
			continue
		}
		listener := Listener{Port: socket.Port, Protocol: socket.Protocol}
		if len(socket.Programs) > 0 {
			listener.Program = socket.Programs[0].Name
		}
		// The agent answers only apps with a limit.
		if (listener.Protocol != "udp" || !slices.Contains(silent, listener.Port)) && !slices.Contains([]string{"docker-proxy", "nodekeep-agent"}, listener.Program) {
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
