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
	set recent4 { type ipv4_addr . inet_proto . inet_service; flags dynamic, timeout; timeout 1m; size 4096; }
	set recent6 { type ipv6_addr . inet_proto . inet_service; flags dynamic, timeout; timeout 1m; size 4096; }
%[1]s	chain blocked {
%[2]s	}
	chain allowed {
%[3]s	}
	chain refused {
		fib daddr type { broadcast, multicast } drop
		update @refused4 { ip saddr . meta l4proto . ct original proto-dst counter }
		update @refused6 { ip6 saddr . meta l4proto . ct original proto-dst counter }
		drop
	}
	chain containers {
		ct state established,related accept
		meta l4proto { icmp, ipv6-icmp } accept
%[4]s		jump refused
	}
	chain input {
		type filter hook input priority filter; policy drop;
		iif lo accept
		iifname { "docker0", "br-*" }%[5]s goto containers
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
		type filter hook forward priority filter; policy drop;
		iifname { "docker0", "br-*" }%[5]s accept
%[6]s		jump blocked
		ct state established,related accept
		ct status dnat jump allowed
		jump refused
	}
}
`

// cut ends the connections to Traefik, so that the browser has to connect anew. It is the
// only way to find out whether that still works.
const cut = "\t\tct status dnat meta l4proto tcp ct original proto-dst { 80, 443 } reject with tcp reset\n"

// Limit describes limit.
const Limit = "6 new connections in 30 seconds"

// limit refuses an address after six new connections, and then all but one in five seconds.
const limit = "\t\t%supdate @recent%s { %s saddr . meta l4proto . ct original proto-dst limit rate over 12/minute burst 6 packets } jump refused\n"

// script returns what nft has to load. The titles of rules are not in it, because anybody
// could write commands there. bridges are networks of the node that only sound like those
// of Docker.
func script(rules []Rule, bridges []string, extra string) string {
	var counters, blocked, allowed, containers strings.Builder
	for _, rule := range rules {
		if rule.Block {
			for _, match := range rule.matches() {
				fmt.Fprintf(&blocked, "\t\tct direction original %sdrop\n", match)
			}
			continue
		}
		fmt.Fprintf(&counters, "\tcounter rule_%s { }\n", rule.ID)
		accept := fmt.Sprintf("counter name rule_%s accept\n", rule.ID)
		if rule.Source != Containers {
			rule.accept(&allowed, accept)
		}
		if rule.Source == Containers || rule.Source == Everyone {
			rule.accept(&containers, accept)
		}
	}
	except := ""
	if len(bridges) > 0 {
		except = fmt.Sprintf(` iifname != { "%s" }`, strings.Join(bridges, `", "`))
	}
	return fmt.Sprintf(base, counters.String(), blocked.String(), allowed.String(), containers.String(), except, extra, home(false), home(true), refusedLifetime)
}

// home returns the networks that count as home, with addresses of one kind.
func home(six bool) string {
	return strings.Join(slices.DeleteFunc(slices.Clone(homenet.Networks), func(network string) bool { return strings.Contains(network, ":") != six }), ", ")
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
	case Everyone, Containers:
		sources = []string{""}
	default:
		family := "ip"
		if strings.Contains(r.Source, ":") {
			family = "ip6"
		}
		sources = []string{family + " saddr " + r.Source + " "}
	}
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
	for i := range sources {
		sources[i] += ports
	}
	return sources
}
