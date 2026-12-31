// Package firewall decides with nftables who reaches the node and its containers. It has a
// table of its own next to those of Docker, and leaves everything else alone.
package firewall

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
)

// Who a rule is about. Anything else is an address, or a network such as 10.8.0.0/24.
const (
	// Home is everyone with a private address.
	Home = "home"
	// Everyone is also the internet, if the router lets it through.
	Everyone = "everyone"
	// Containers are those of this node. Without a rule, they reach nothing on the node itself.
	Containers = "containers"
)

// maxRanges bounds the ports of a rule.
const maxRanges = 32

// Range is one or more ports next to each other.
type Range struct {
	From uint16 `json:"from"`
	To   uint16 `json:"to"`
}

func (r Range) String() string {
	if r.From == r.To {
		return strconv.Itoa(int(r.From))
	}
	return fmt.Sprintf("%d-%d", r.From, r.To)
}

// Rule lets connections in, or keeps them out. What no rule lets in stays out.
type Rule struct {
	// ID is a part of names in nftables, so it has only letters and digits.
	ID    string `json:"id"`
	Title string `json:"title"`
	Block bool   `json:"block,omitempty"`
	// Ports are those of the node. Without any, the rule is about all of them.
	Ports []Range `json:"ports,omitempty"`
	// Protocol is tcp or udp, or empty for both.
	Protocol string `json:"protocol,omitempty"`
	Source   string `json:"source"`
	// Limited keeps out an address that tries it again and again.
	Limited bool `json:"limited,omitempty"`
	// Until is when the rule ends. It is zero for one that stays.
	Until time.Time `json:"until,omitzero"`
	// Inside extends a rule for devices at home to the containers of this node. Only
	// Nodekeep has such rules.
	Inside bool `json:"-"`
	// From are the only containers that a rule for containers is about, by their address. Only
	// Nodekeep has such rules.
	From []netip.Addr `json:"-"`
}

// ParsePorts reads ports such as "80, 443, 8000-8010".
func ParsePorts(ports string) ([]Range, error) {
	var ranges []Range
	for part := range strings.SplitSeq(ports, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		first, last, isRange := strings.Cut(part, "-")
		if !isRange {
			last = first
		}
		from, err := strconv.ParseUint(strings.TrimSpace(first), 10, 16)
		to, err2 := strconv.ParseUint(strings.TrimSpace(last), 10, 16)
		if err != nil || err2 != nil || from == 0 || from > to {
			return nil, fault.Newf("%q is not a port, or a range such as 8000-8010.", part)
		}
		ranges = append(ranges, Range{uint16(from), uint16(to)})
	}
	slices.SortFunc(ranges, func(a, b Range) int { return int(a.From) - int(b.From) })
	// nftables refuses ports that are there more than once.
	var merged []Range
	for _, next := range ranges {
		if last := len(merged) - 1; last >= 0 && int(next.From) <= int(merged[last].To)+1 {
			merged[last].To = max(merged[last].To, next.To)
			continue
		}
		merged = append(merged, next)
	}
	if len(merged) > maxRanges {
		return nil, fault.Newf("A rule can have %d ports or ranges.", maxRanges)
	}
	return merged, nil
}

// PortsText writes ports like ParsePorts reads them.
func PortsText(ranges []Range) string {
	parts := make([]string, len(ranges))
	for i, ports := range ranges {
		parts[i] = ports.String()
	}
	return strings.Join(parts, ", ")
}

// ParseSource reads the address of a device or of a network.
func ParseSource(source string) (string, error) {
	source = strings.TrimSpace(source)
	if prefix, err := netip.ParsePrefix(source); err == nil && prefix.Bits() > 0 && !prefix.Addr().Is4In6() {
		return prefix.Masked().String(), nil
	}
	if address, err := netip.ParseAddr(source); err == nil && address.Zone() == "" && !address.IsUnspecified() {
		return address.Unmap().String(), nil
	}
	return "", fault.Newf("%q is not an address, or a network such as 10.8.0.0/24.", source)
}

// Trusts reports whether the rule lets in this address, or its network, by name.
func (r Rule) Trusts(address netip.Addr) bool {
	if r.Block || r.Ended() {
		return false
	}
	if single, err := netip.ParseAddr(r.Source); err == nil {
		return single == address
	}
	network, err := netip.ParsePrefix(r.Source)
	return err == nil && network.Contains(address)
}

// Ended reports whether the time of a rule is over.
func (r Rule) Ended() bool { return !r.Until.IsZero() && !r.Until.After(time.Now()) }

// covers reports whether a rule is about a port.
func (r Rule) covers(port uint16, protocol string) bool {
	return (r.Protocol == "" || r.Protocol == protocol) && (len(r.Ports) == 0 || slices.ContainsFunc(r.Ports, func(ports Range) bool { return ports.From <= port && port <= ports.To }))
}

// Internet reports whether a rule is about somebody who is not at home.
func (r Rule) Internet() bool {
	switch r.Source {
	case Everyone:
		return true
	case Home, Containers:
		return false
	}
	source := r.Source
	if address, err := netip.ParseAddr(source); err == nil {
		source = netip.PrefixFrom(address, address.BitLen()).String()
	}
	network, err := netip.ParsePrefix(source)
	return err != nil || !homenet.ContainsAll(network)
}

// Admitting returns the rules that let somebody reach a port of the node.
func Admitting(rules []Rule, port uint16, protocol string) []Rule {
	blocked := func(source string) bool {
		return slices.ContainsFunc(rules, func(rule Rule) bool {
			return rule.Block && (rule.Source == Everyone || rule.Source == source) && rule.covers(port, protocol)
		})
	}
	return slices.DeleteFunc(slices.Clone(rules), func(rule Rule) bool {
		return rule.Block || rule.Source == Containers || !rule.covers(port, protocol) || blocked(rule.Source)
	})
}

// Closes reports whether a rule keeps everyone, also the containers, out of a port.
func (r Rule) Closes(port uint16, protocol string) bool {
	return r.Block && r.Source == Everyone && !r.Ended() && r.covers(port, protocol)
}

// overlaps reports whether two rules are about the same port.
func (r Rule) overlaps(other Rule) bool {
	if r.Protocol != "" && other.Protocol != "" && r.Protocol != other.Protocol {
		return false
	}
	return len(r.Ports) == 0 || len(other.Ports) == 0 || slices.ContainsFunc(r.Ports, func(a Range) bool {
		return slices.ContainsFunc(other.Ports, func(b Range) bool { return a.From <= b.To && b.From <= a.To })
	})
}

// Check returns why a rule cannot be, in words that fit for users. own are the rules that
// Nodekeep needs.
func (r Rule) Check(own []Rule) error {
	wide := r.Source == Home || r.Source == Everyone
	switch {
	case r.Block && r.Source == Containers:
		return fault.New("Containers reach nothing on the node without a rule that allows it.")
	case wide && len(r.Ports) == 0:
		return fault.New("Say which ports the rule is about, or choose a single address.")
	case r.Block && r.Limited:
		return fault.New("Only a rule that allows something can have a limit.")
	case r.Ended():
		return fault.New("The rule would have ended already.")
	}
	for _, needed := range own {
		// Devices at home do not use the ports that are for Traefik alone.
		if r.Block && wide && r.overlaps(needed) && (r.Source == Everyone || needed.Source != Containers) {
			return fault.Newf("Nobody would reach %q any more. Block a single address instead.", needed.Title)
		}
	}
	return nil
}
