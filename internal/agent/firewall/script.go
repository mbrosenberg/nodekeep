package firewall

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
)

// base is what holds for every node. The conntrack fields name the port that the visitor
// has asked for, which is the one of the node also if Docker leads it to a container.
const base = `add table inet nodekeep
flush table inet nodekeep
table inet nodekeep {
	set home4 { type ipv4_addr; flags interval; elements = { %[7]s }; }
	set home6 { type ipv6_addr; flags interval; elements = { %[8]s }; }
	set refused4 { type ipv4_addr . inet_proto . inet_service; flags dynamic, timeout; timeout %[9]s; size 4096; }
	set refused6 { type ipv6_addr . inet_proto . inet_service; flags dynamic, timeout; timeout %[9]s; size 4096; }
	set attackers { type ipv4_addr; flags timeout; timeout %[12]s; size 65536; counter; }
	set recent4 { type ipv4_addr . inet_proto . inet_service; flags dynamic, timeout; timeout 1m; size 4096; }
	set recent6 { type ipv6_addr . inet_proto . inet_service; flags dynamic, timeout; timeout 1m; size 4096; }
	set busy { type ifname; flags dynamic, timeout; timeout 1h; size 1024; }
	counter attempts { }
%[1]s	chain blocked {
		ct direction original ip saddr @attackers drop
%[2]s	}
	chain allowed {
%[3]s	}
	chain refused {
		fib daddr type { broadcast, multicast } drop
		update @refused4 { ip saddr . meta l4proto . ct original proto-dst counter }
		update @refused6 { ip6 saddr . meta l4proto . ct original proto-dst counter }
		counter name attempts drop
	}
%[13]s	chain noticed {
		%[14]saccept
		ct state { new, established } jump note_open
		accept
	}
%[15]s	chain outgoing {
		ct direction reply accept
%[16]s		ct state related meta l4proto { icmp, ipv6-icmp } accept
		fib daddr . iif oif exists accept
		goto noticed
	}
	chain containers {
%[10]s		ct direction reply accept
		meta l4proto { icmp, ipv6-icmp } accept
%[17]s		ct state established goto noticed
		ct state related accept
%[4]s		jump refused
	}
	chain senders {
		type filter hook prerouting priority raw; policy accept;
		%[5]s jump sender
	}
	chain sender {
		fib saddr . iif oif exists return
		icmpv6 type nd-neighbor-solicit return
%[20]s		drop
	}
	chain input {
		type filter hook input priority filter; policy drop;
		%[18]s
		iif lo accept
		%[5]s goto containers
		jump blocked
		ct state established,related accept
		ct state invalid drop
		meta l4proto { icmp, igmp, ipv6-icmp } accept
		udp sport 67 udp dport 68 accept
		udp sport 547 udp dport 546 accept
		udp dport 5353 fib daddr type multicast accept
		jump allowed
		jump refused
	}
	chain forward {
		type filter hook forward priority filter; policy accept;
		%[11]s %[18]s
		%[5]s goto outgoing
		ct status dnat goto published
		%[11]s goto published
	}
	chain published {
%[6]s		jump blocked
		ct state established,related accept
		ct status dnat jump allowed
		jump refused
	}
}
%[19]s`

// answers tells the agent which addresses the names have that somebody has asked for. It gets
// a copy of nothing else.
const answers = "udp sport 53 ct direction reply limit rate 100/second burst 200 packets log group %d snaplen 1024"

// note remembers in two sets where containers connect to, and counts in two others how often
// they begin. Looking for something in a set that counts would count too. Each network gets
// only some new places in a while, so that one with thousands of connections leaves room for
// the others.
const note = `	set %[1]s4 { type ifname . ipv4_addr . ipv4_addr . inet_proto . inet_service; flags dynamic, timeout; timeout %[3]s; size 16384; }
	set %[1]s6 { type ifname . ipv6_addr . ipv6_addr . inet_proto . inet_service; flags dynamic, timeout; timeout %[3]s; size 16384; }
	set %[2]s4 { type ifname . ipv4_addr . ipv4_addr . inet_proto . inet_service; flags dynamic, timeout; timeout %[3]s; size 16384; }
	set %[2]s6 { type ifname . ipv6_addr . ipv6_addr . inet_proto . inet_service; flags dynamic, timeout; timeout %[3]s; size 16384; }
	chain place_%[1]s {
		%[4]s @%[1]s4 update @%[1]s4 { %[4]s } return
		%[5]s @%[1]s6 update @%[1]s6 { %[5]s } return
		update @busy { iifname limit rate over 200/minute burst 1000 packets } return
		update @%[1]s4 { %[4]s }
		update @%[1]s6 { %[5]s }
	}
	chain note_%[1]s {
		jump place_%[1]s
		ct state new %[4]s @%[1]s4 update @%[2]s4 { %[4]s counter }
		ct state new %[5]s @%[1]s6 update @%[2]s6 { %[5]s counter }
	}
`

// notes returns the sets and the chains that note places in one kind of sets, and count in the
// other.
func notes(places, counts string) string {
	const place = "iifname . %[1]s saddr . ct original %[1]s daddr . meta l4proto . ct original proto-dst"
	return fmt.Sprintf(note, places, counts, noticeTime, fmt.Sprintf(place, "ip"), fmt.Sprintf(place, "ip6"))
}

// cut ends the connections to Traefik, so that the browser has to connect anew. It is the
// only way to find out whether that still works.
const cut = "\t\tct status dnat meta l4proto tcp ct original proto-dst { 80, 443 } reject with tcp reset\n"

// Limit describes limit.
const Limit = "6 new connections in 30 seconds"

// limit refuses an address after six new connections, and then all but one in five seconds.
const limit = "\t\t%supdate @recent%s { %s saddr . meta l4proto . ct original proto-dst limit rate over 12/minute burst 6 packets } jump refused\n"

// bridges are interfaces whose names do not say whether they belong to Docker.
type bridges struct {
	// docker are those of Docker that do not begin with "br-".
	docker []string
	// others begin with "br-", but do not belong to Docker.
	others []string
}

// senders returns the commands for what a container sends with an address that is not in its
// network. It can be right between two networks of Docker, but whoever sends with an address
// from elsewhere could turn a connection around, or answer in the name of a DNS server.
func (b bridges) senders() string {
	var rules strings.Builder
	for _, name := range b.others {
		fmt.Fprintf(&rules, "\t\tfib saddr oifname \"%s\" drop\n", name)
	}
	for _, name := range slices.Concat([]string{"docker0", "br-*"}, b.docker) {
		fmt.Fprintf(&rules, "\t\tfib saddr oifname \"%s\" return\n", name)
	}
	return rules.String()
}

// match returns the condition for whatever comes from a container, or goes to one. key is
// iifname or oifname.
func (b bridges) match(key string) string {
	names := slices.Concat([]string{"docker0", "br-*"}, b.docker)
	match := key + ` { "` + strings.Join(names, `", "`) + `" }`
	if len(b.others) > 0 {
		match += " " + key + ` != { "` + strings.Join(b.others, `", "`) + `" }`
	}
	return match
}

// script returns what nft has to load. The titles of rules are not in it, because anybody
// could write commands there. own are the networks of the node that count as home too.
func script(rules []Rule, bridges bridges, own []string, limits Limits, extra string) string {
	var counters, blocked, allowed, blockedContainers, containers strings.Builder
	// A limit refuses somebody at once, even if a later rule would let them in without one.
	rules = slices.Clone(rules)
	slices.SortStableFunc(rules, func(a, b Rule) int {
		switch {
		case a.Limited == b.Limited:
			return 0
		case b.Limited:
			return -1
		}
		return 1
	})
	for _, rule := range rules {
		fmt.Fprintf(&counters, "\tcounter rule_%s { }\n", rule.ID)
		count := fmt.Sprintf("counter name rule_%s ", rule.ID)
		// The addresses of containers are private too, but only devices are at home.
		inside := rule.Source != Home || rule.Inside
		if rule.Block {
			for _, match := range rule.matches() {
				drop := "\t\tct direction original " + match + count + "drop\n"
				blocked.WriteString(drop)
				if inside {
					blockedContainers.WriteString(drop)
				}
			}
			continue
		}
		if rule.Source != Containers {
			rule.accept(&allowed, count+"accept\n")
		}
		if inside {
			rule.accept(&containers, count+"goto noticed\n")
		}
	}
	var limited, limitedInput, end string
	if len(limits.Apps) > 0 {
		limited, end = "\t\tjump limits\n", forget
		limitedInput = fmt.Sprintf("\t\tct original proto-dst 53 meta l4proto { tcp, udp } th dport %d accept\n", limits.port()) + limited
	}
	return fmt.Sprintf(base, counters.String(), blocked.String(), allowed.String(), containers.String(), bridges.match("iifname"), extra, home(own, false), home(own, true), refusedLifetime, blockedContainers.String(), bridges.match("oifname"), BlockTime,
		notes("open", "seen"), limits.own(), limits.script(), limited, limits.relay()+limitedInput, fmt.Sprintf(answers, NamesGroup), end, bridges.senders())
}

// home returns the networks that count as home, with addresses of one kind.
func home(own []string, six bool) string {
	// A device that asks a DHCP server for an address comes from 0.0.0.0.
	networks := slices.Concat([]string{"0.0.0.0"}, homenet.Networks, own)
	return strings.Join(slices.DeleteFunc(networks, func(network string) bool { return strings.Contains(network, ":") != six }), ", ")
}

// accept writes the commands of a rule that lets somebody in.
func (r Rule) accept(chain *strings.Builder, accept string) {
	for _, match := range r.matches() {
		if r.Limited {
			// A set has addresses of one kind, and so may the rule.
			if !strings.HasPrefix(match, "ip6 ") {
				fmt.Fprintf(chain, limit, match, "4", "ip")
			}
			if !strings.HasPrefix(match, "ip ") {
				fmt.Fprintf(chain, limit, match, "6", "ip6")
			}
		}
		chain.WriteString("\t\t" + match + accept)
	}
}

// matches returns the conditions of a rule. nftables needs two for addresses of both kinds.
func (r Rule) matches() []string {
	var sources []string
	switch r.Source {
	case Home:
		sources = []string{"ip saddr @home4 ", "ip6 saddr @home6 "}
	case Containers:
		sources = []string{""}
		if len(r.From) > 0 {
			addresses := make([]string, len(r.From))
			for i, address := range r.From {
				addresses[i] = address.String()
			}
			sources[0] = "ip saddr { " + strings.Join(addresses, ", ") + " } "
		}
	case Everyone:
		sources = []string{""}
	default:
		family := "ip"
		if strings.Contains(r.Source, ":") {
			family = "ip6"
		}
		sources = []string{family + " saddr " + r.Source + " "}
	}
	for i := range sources {
		sources[i] += r.ports()
	}
	return sources
}

// ports returns the condition for the ports and the protocol of a rule.
func (r Rule) ports() string {
	ports := ""
	switch {
	case r.Protocol != "":
		ports = "meta l4proto " + r.Protocol + " "
	case len(r.Ports) > 0:
		ports = "meta l4proto { tcp, udp } "
	}
	if len(r.Ports) > 0 {
		ports += "ct original proto-dst { " + PortsText(r.Ports) + " } "
	}
	return ports
}
