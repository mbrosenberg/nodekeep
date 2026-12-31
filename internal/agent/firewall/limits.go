package firewall

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

const (
	// NamesGroup is the group of nflog in which the agent gets the answers of DNS servers.
	NamesGroup = 5380
	// openTime is how long an address of an allowed name stays open after its last use.
	openTime = 7 * 24 * time.Hour
	// unusedTime is how long an address stays open that nobody uses. A large service has other
	// ones in each answer.
	unusedTime = 2 * 24 * time.Hour
	// openAgain is when an address is opened again that somebody still asks for.
	openAgain = unusedTime / 2
	// maxAddresses is how many addresses a name can have open. The oldest make room for more.
	maxAddresses = 8192
)

// Destination is something that an app may connect to.
type Destination struct {
	// To is a name, a name below "*.", an address, or a network.
	To string `json:"to"`
	// Ports and Protocol are like those of a rule.
	Ports    []Range `json:"ports,omitempty"`
	Protocol string  `json:"protocol,omitempty"`
}

var validHost = regexp.MustCompile(`^(\*\.)?([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ParseDestination reads what an app may connect to.
func ParseDestination(to, ports, protocol string) (Destination, error) {
	destination := Destination{To: strings.TrimSuffix(strings.ToLower(strings.TrimSpace(to)), "."), Protocol: protocol}
	if address, err := ParseSource(destination.To); err == nil {
		destination.To = address
	} else if len(destination.To) > 253 || !validHost.MatchString(destination.To) {
		return destination, fault.Newf("%q is not a name such as api.example.com or *.example.com, an address, or a network such as 192.168.1.0/24.", strings.TrimSpace(to))
	}
	var err error
	destination.Ports, err = ParsePorts(ports)
	return destination, err
}

// network returns the addresses of a destination, or false if it is a name.
func (d Destination) network() (netip.Prefix, bool) {
	if address, err := netip.ParseAddr(d.To); err == nil {
		return netip.PrefixFrom(address, address.BitLen()), true
	}
	network, err := netip.ParsePrefix(d.To)
	return network, err == nil
}

// Named reports whether a destination is a name.
func (d Destination) Named() bool {
	_, ok := d.network()
	return !ok
}

// Covers reports whether a destination is about a connection to an address with these names.
func (d Destination) Covers(names []string, address netip.Addr, port uint16, protocol string) bool {
	if !(Rule{Ports: d.Ports, Protocol: d.Protocol}).covers(port, protocol) {
		return false
	}
	if network, ok := d.network(); ok {
		return network.Contains(address.Unmap())
	}
	return slices.ContainsFunc(names, func(name string) bool { return matches(d.To, name) })
}

// matches reports whether a name is the one of a destination, or below it.
func matches(pattern, name string) bool {
	if parent, ok := strings.CutPrefix(pattern, "*"); ok {
		return strings.HasSuffix(name, parent) && len(name) > len(parent)
	}
	return name == pattern
}

// Limits say what containers may connect to outside of their networks.
type Limits struct {
	// Node is the address at which Traefik answers. Every app may use it.
	Node string
	// Port is where the agent answers the DNS questions of apps with a limit. It is zero while
	// it does not.
	Port uint16
	// Relay is where the agent takes emails from apps, also from those with a limit. It is not valid
	// while the agent takes none.
	Relay netip.AddrPort
	// Apps are what each app with a limit may connect to, by name. All others may connect to
	// everything.
	Apps map[string][]Destination
	// Networks are those of Docker. One that is not here is closed until it is.
	Networks []Network
}

// Network is a network of Docker, with an interface of the node for it alone. A container
// cannot send through another one.
type Network struct {
	Interface string
	// App is the app with a limit that uses the network. It is empty if there is none.
	App string
	// Shared tells that others use it too. Only the members can use it then.
	Shared  bool
	Members []Member
}

// Member is a container in a network that several apps share.
type Member struct {
	MAC     string
	Address netip.Addr
	// App is empty if the container has no limit.
	App string
}

// chainOf returns the name of the chain of an app. An app has no underscore in its name,
// and nftables allows no hyphen there.
func chainOf(app string) string { return "out_" + strings.ReplaceAll(app, "-", "_") }

// setOf returns the name of the set with the addresses of a name.
func setOf(pattern string, six bool) string {
	sum := sha256.Sum256([]byte(pattern))
	family := "4"
	if six {
		family = "6"
	}
	return "name" + family + "_" + hex.EncodeToString(sum[:10])
}

// names returns the names among the destinations of all apps.
func (l Limits) names() []string {
	var names []string
	for _, destinations := range l.Apps {
		for _, destination := range destinations {
			if destination.Named() {
				names = append(names, destination.To)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// own is the condition for whatever goes to Traefik on the node.
func (l Limits) own() string {
	return "ct original ip daddr " + cmp.Or(l.Node, "127.0.0.1") + " meta l4proto tcp ct original proto-dst { 80, 443 } "
}

// relay lets every container reach the relay for emails, which finds out itself who it is.
func (l Limits) relay() string {
	if !l.Relay.IsValid() {
		return ""
	}
	return fmt.Sprintf("\t\tip daddr %s tcp dport %d accept\n", l.Relay.Addr(), l.Relay.Port())
}

// limitSets has the addresses of a name. Whatever uses one keeps it open.
const limitSets = `	set %[1]s { type ipv4_addr; flags dynamic, timeout; timeout %[3]s; size %[4]d; }
	set %[2]s { type ipv6_addr; flags dynamic, timeout; timeout %[3]s; size %[4]d; }
`

// limitChains is what holds as soon as one app has a limit. A network that the agent does not
// know yet can be one of that app, so it is closed. So is a container that the agent does not
// know yet in a shared network. Neither gets an answer, so that it tries again a moment later.
const limitChains = `%[1]s	map members4 { type ifname . ether_addr . ipv4_addr : verdict; }
	map members6 { type ifname . ether_addr . ipv6_addr : verdict; }
	set asking4 { type ifname . ether_addr . ipv4_addr; }
	set asking6 { type ifname . ether_addr . ipv6_addr; }
	chain closed {
		ct state invalid drop
		jump note_shut
		meta l4proto tcp reject with tcp reset
		reject with icmpx type admin-prohibited
	}
%[2]s	chain shared {
		iifname . ether saddr . ip saddr vmap @members4
		iifname . ether saddr . ip6 saddr vmap @members6
		drop
	}
	chain limits {
%[3]s		fib daddr . iif oif exists return
		ct state related meta l4proto { icmp, ipv6-icmp } return
%[4]s		drop
	}
	chain names {
		type nat hook prerouting priority dstnat - 1; policy accept;
		fib daddr . iif oif exists accept
		iifname { %[5]s } meta l4proto { tcp, udp } th dport 53 redirect to :%[6]d
		iifname . ether saddr . ip saddr @asking4 meta l4proto { tcp, udp } th dport 53 redirect to :%[6]d
		iifname . ether saddr . ip6 saddr @asking6 meta l4proto { tcp, udp } th dport 53 redirect to :%[6]d
	}
`

// port returns that of the agent. While it does not answer, the one of DNS stands for none.
func (l Limits) port() uint16 { return cmp.Or(l.Port, 53) }

// script returns the sets and chains for the limits. It is empty if no app has one.
func (l Limits) script() string {
	if len(l.Apps) == 0 {
		return ""
	}
	var script, chains strings.Builder
	for _, name := range l.names() {
		fmt.Fprintf(&script, limitSets, setOf(name, false), setOf(name, true), openTime, maxAddresses)
	}
	for _, app := range slices.Sorted(maps.Keys(l.Apps)) {
		fmt.Fprintf(&chains, "\tchain %s {\n\t\t%sreturn\n", chainOf(app), l.own())
		for _, destination := range l.Apps[app] {
			destination.accept(&chains)
		}
		chains.WriteString("\t\tgoto closed\n\t}\n")
	}
	var free, limited []string
	var alone []string // The networks that no other app uses.
	ways := map[string]string{}
	for _, network := range l.Networks {
		name := `"` + network.Interface + `"`
		switch {
		case !plainName.MatchString(network.Interface):
			// nftables could not read it. Without a rule, no limit holds there, so an app cannot
			// give its networks such a name.
			continue
		case network.App == "":
			free = append(free, name)
			continue
		case network.Shared:
			ways[name] = "goto shared"
		default:
			ways[name] = "goto " + chainOf(network.App)
			alone = append(alone, name)
		}
		limited = append(limited, name)
	}
	var open, limits string
	if len(free) > 0 {
		slices.Sort(free)
		open = "\t\tiifname { " + strings.Join(free, ", ") + " } return\n"
	}
	if len(limited) > 0 {
		slices.Sort(limited)
		var verdicts []string
		for _, name := range limited {
			verdicts = append(verdicts, name+" : "+ways[name])
		}
		limits = "\t\tiifname vmap { " + strings.Join(verdicts, ", ") + " }\n"
	}
	if slices.Sort(alone); len(alone) == 0 {
		alone = []string{`"none"`} // nftables knows no empty list.
	}
	fmt.Fprintf(&script, limitChains, notes("shut", "closed"), chains.String(), open, limits, strings.Join(alone, ", "), l.port())
	return script.String()
}

// accept writes the commands that let connections to a destination pass.
func (d Destination) accept(chain *strings.Builder) {
	ports := (Rule{Ports: d.Ports, Protocol: d.Protocol}).ports()
	if network, ok := d.network(); ok {
		family := "ip"
		if network.Addr().Is6() {
			family = "ip6"
		}
		fmt.Fprintf(chain, "\t\tct original %s daddr %s %sreturn\n", family, d.To, ports)
		return
	}
	const opened = "\t\tct original %[1]s daddr @%[2]s %[3]supdate @%[2]s { ct original %[1]s daddr } return\n"
	fmt.Fprintf(chain, opened, "ip", setOf(d.To, false), ports)
	fmt.Fprintf(chain, opened, "ip6", setOf(d.To, true), ports)
}

// members returns the commands that say who is who in the networks that several apps share.
// Docker gives other addresses after a restart, so they are not in the file for the start of
// the node, and nobody there can send anything until the agent runs.
func (l Limits) members() string {
	var lines []string
	for _, network := range l.Networks {
		if !network.Shared || !plainName.MatchString(network.Interface) {
			continue
		}
		for _, member := range network.Members {
			family, verdict := "4", "return"
			if member.Address.Is6() {
				family = "6"
			}
			if member.App != "" {
				verdict = "goto " + chainOf(member.App)
			}
			place := fmt.Sprintf("\"%s\" . %s . %s", network.Interface, member.MAC, member.Address)
			lines = append(lines, fmt.Sprintf("add element inet nodekeep members%s { %s : %s }\n", family, place, verdict))
			if member.App != "" {
				lines = append(lines, fmt.Sprintf("add element inet nodekeep asking%s { %s }\n", family, place))
			}
		}
	}
	slices.Sort(lines)
	return strings.Join(slices.Compact(lines), "")
}

// forget is behind the table, so that no chain stays there for a member of before.
const forget = "flush map inet nodekeep members4\nflush map inet nodekeep members6\nflush set inet nodekeep asking4\nflush set inet nodekeep asking6\n"

// opened is an address of a name for which nftables has a place.
type opened struct {
	set     string
	address netip.Addr
}

// Limiting reports whether an app has a limit now.
func (f *Firewall) Limiting() bool {
	f.names.Lock()
	defer f.names.Unlock()
	return f.limiting
}

// Open lets the apps that may connect to a name reach these addresses. It returns when they
// do, so that nobody hears of an address that is closed.
func (f *Firewall) Open(ctx context.Context, name string, addresses []netip.Addr) error {
	f.names.Lock()
	generation, now := f.generation, time.Now()
	var missing []opened
	for _, pattern := range f.allowed {
		if !matches(pattern, name) {
			continue
		}
		for _, address := range addresses {
			place := opened{setOf(pattern, address.Is6()), address}
			if now.Sub(f.opened[place]) > openAgain && !slices.Contains(missing, place) {
				missing = append(missing, place)
			}
		}
	}
	f.names.Unlock()
	if len(missing) == 0 {
		return nil
	}
	if _, err := f.nft(ctx, openScript(missing), "--file", "-"); err != nil {
		if made, err2 := f.makeRoom(ctx, missing); !made {
			return errors.Join(err, err2)
		}
		if _, err := f.nft(ctx, openScript(missing), "--file", "-"); err != nil {
			return err
		}
	}
	f.names.Lock()
	defer f.names.Unlock()
	if f.generation != generation { // The rules are new, and may have forgotten it.
		return nil
	}
	if len(f.opened)+len(missing) > maxAddresses {
		clear(f.opened) // It only saves work.
	}
	for _, place := range missing {
		f.opened[place] = now
	}
	return nil
}

// makeRoom closes the addresses that nobody has used for the longest, if a name has too many.
func (f *Firewall) makeRoom(ctx context.Context, places []opened) (bool, error) {
	objects, err := f.list(ctx, "sets table")
	if err != nil {
		return false, err
	}
	type address struct {
		Elem struct {
			Val     netip.Addr
			Expires int64
		}
	}
	var script strings.Builder
	for _, object := range objects {
		if !slices.ContainsFunc(places, func(p opened) bool { return p.set == object.Set.Name }) {
			continue
		}
		var open []address
		for _, data := range object.Set.Elem {
			var item address
			if json.Unmarshal(data, &item) == nil {
				open = append(open, item)
			}
		}
		if len(open)+len(places) < maxAddresses {
			continue
		}
		slices.SortFunc(open, func(a, b address) int { return cmp.Compare(a.Elem.Expires, b.Elem.Expires) })
		for _, item := range open[:len(open)/4] {
			fmt.Fprintf(&script, "delete element inet nodekeep %s { %s }\n", object.Set.Name, item.Elem.Val)
		}
	}
	if script.Len() == 0 {
		return false, nil
	}
	f.names.Lock()
	clear(f.opened) // Some of them are closed now.
	f.names.Unlock()
	_, err = f.nft(ctx, script.String(), "--file", "-")
	return err == nil, err
}

// openScript opens addresses for the whole unusedTime, also those that are open already.
func openScript(places []opened) string {
	var script strings.Builder
	for _, place := range places {
		fmt.Fprintf(&script, "add element inet nodekeep %[1]s { %[2]s }\ndelete element inet nodekeep %[1]s { %[2]s }\nadd element inet nodekeep %[1]s { %[2]s timeout %[3]s }\n", place.set, place.address, unusedTime)
	}
	return script.String()
}
