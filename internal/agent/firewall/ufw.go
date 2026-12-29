package firewall

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// maxLiveRules bounds the rules of the host that are read.
	maxLiveRules = 1000
	// maxSpecBytes is where the text of a rule of the host is cut, and
	// maxCommentBytes where its comment is.
	maxSpecBytes    = 256
	maxCommentBytes = 128
	// maxPortParts is how many ports a rule can name, where a range counts as
	// two. More do not fit a rule of the kernel.
	maxPortParts = 15
)

var (
	// statusLine and defaultLine match what "ufw status verbose" prints:
	//
	//	Status: active
	//	Default: deny (incoming), allow (outgoing), disabled (routed)
	statusLine  = regexp.MustCompile(`^Status: (active|inactive)$`)
	defaultLine = regexp.MustCompile(`^Default: ([a-z]+) \(incoming\), ([a-z]+) \(outgoing\)`)
	// sshdPort matches a port in the output of "sshd -T", and sshdListen an address
	// that the server listens on. A ListenAddress with a port of its own does not
	// use the ports of Port, which the server prints all the same:
	//
	//	port 22
	//	listenaddress 0.0.0.0:2222
	//	listenaddress [::]:2222 rdomain mgmt
	sshdPort   = regexp.MustCompile(`^port ([0-9]{1,5})$`)
	sshdListen = regexp.MustCompile(`^listenaddress \S+:([0-9]{1,5})( rdomain \S+)?$`)

	portList = regexp.MustCompile(`^[0-9]{1,5}(:[0-9]{1,5})?(,[0-9]{1,5}(:[0-9]{1,5})?)*$`)
	// validInterface matches the name of a network interface. Linux permits more,
	// but nothing that is common.
	validInterface = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)
	// validComment matches a comment that UFW can store and print again as it
	// is. It has no quotes, and cannot pass for an option.
	validComment = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9 ._:/()+-]{0,62}[A-Za-z0-9._:/()+-])?$`)

	errPort    = errors.New("the port must be a number from 1 to 65535, a range such as 8000:8100, or a list such as 80,443")
	errPorts   = fmt.Errorf("a rule can name up to %d ports, where a range counts as two", maxPortParts)
	errSource  = errors.New("the source must be an address or a network, such as 192.0.2.0/24, or any")
	errAnyBits = errors.New("the source must not be a network of every address: write any, or leave it out")
	// errUnsafe means that a part of a rule does not have the form that this
	// package produces. It tells nothing about the part, which may be anything.
	errUnsafe = errors.New("a rule has a part that Nodekeep does not pass to ufw")
)

// ufwWords are the words of a rule on the command line of UFW. UFW looks for
// some of them at any position, so a comment or an interface that is one of them
// would be read as a part of the rule, and the command would fail.
var ufwWords = []string{"in", "out", "on", "from", "to", "port", "proto", "app", "log", "log-all", "comment", "any"}

// reserved reports whether text is a word of the command line of UFW.
func reserved(text string) bool { return slices.Contains(ufwWords, strings.ToLower(text)) }

// portRange is a range of ports. A single port is a range of one.
type portRange struct{ first, last uint16 }

// parsePorts reads ports in the notation of UFW, and returns them sorted.
func parsePorts(text string) ([]portRange, error) {
	if !portList.MatchString(text) {
		return nil, errPort
	}
	var ranges []portRange
	parts := 0
	for item := range strings.SplitSeq(text, ",") {
		from, to, isRange := strings.Cut(item, ":")
		first, err := strconv.ParseUint(from, 10, 16)
		if err != nil || first == 0 {
			return nil, errPort
		}
		last := first
		parts++
		if isRange {
			// UFW does not accept a range of one port.
			if last, err = strconv.ParseUint(to, 10, 16); err != nil || last <= first {
				return nil, errPort
			}
			parts++
		}
		ranges = append(ranges, portRange{uint16(first), uint16(last)})
	}
	if parts > maxPortParts {
		return nil, errPorts
	}
	slices.SortFunc(ranges, func(a, b portRange) int {
		return cmp.Or(cmp.Compare(a.first, b.first), cmp.Compare(a.last, b.last))
	})
	return slices.Compact(ranges), nil
}

// canonicalPorts returns ports in the one spelling that rules are compared in:
// sorted, and without leading zeros.
func canonicalPorts(text string) (string, error) {
	ranges, err := parsePorts(text)
	if err != nil {
		return "", err
	}
	items := make([]string, len(ranges))
	for i, ports := range ranges {
		items[i] = strconv.Itoa(int(ports.first))
		if ports.last != ports.first {
			items[i] += ":" + strconv.Itoa(int(ports.last))
		}
	}
	return strings.Join(items, ","), nil
}

// single reports whether canonical ports are one port, for which UFW needs no
// protocol.
func single(ports string) bool { return !strings.ContainsAny(ports, ",:") }

// canonicalSource returns an address or a network in the one spelling that rules
// are compared in, which is also that of UFW: a network without the bits of its
// hosts, and a network of one address as that address.
func canonicalSource(text string) (string, error) {
	if prefix, err := netip.ParsePrefix(text); err == nil {
		if prefix.Bits() == 0 {
			return "", errAnyBits
		}
		if prefix = prefix.Masked(); prefix.IsSingleIP() {
			return prefix.Addr().String(), nil
		}
		return prefix.String(), nil
	}
	address, err := netip.ParseAddr(text)
	if err != nil || address.Zone() != "" {
		return "", errSource
	}
	return address.String(), nil
}

func validDefault(action Action) bool {
	return action == Allow || action == Deny || action == Reject
}

// words returns the rule in the full notation of UFW, without its comment. It
// returns errUnsafe unless every part of the rule is in the spelling that this
// package gives it. So nothing that a file or a program has chosen freely can
// become an option or another word of the command.
func (r Rule) words() ([]string, error) {
	switch r.Action {
	case Allow, Deny, Reject, Limit:
	default:
		return nil, errUnsafe
	}
	if r.Direction != In && r.Direction != Out {
		return nil, errUnsafe
	}
	words := []string{string(r.Action), string(r.Direction)}
	if r.Interface != "" {
		if !validInterface.MatchString(r.Interface) || reserved(r.Interface) {
			return nil, errUnsafe
		}
		words = append(words, "on", r.Interface)
	}
	source := "any"
	if r.Source != "" {
		if canonical, err := canonicalSource(r.Source); err != nil || canonical != r.Source {
			return nil, errUnsafe
		}
		source = r.Source
	}
	words = append(words, "from", source, "to", "any")
	if r.Port != "" {
		if canonical, err := canonicalPorts(r.Port); err != nil || canonical != r.Port {
			return nil, errUnsafe
		}
		words = append(words, "port", r.Port)
	}
	switch r.Protocol {
	case "":
	case "tcp", "udp":
		words = append(words, "proto", r.Protocol)
	default:
		return nil, errUnsafe
	}
	return words, nil
}

// addWords returns the arguments of UFW that add the rule.
func (r Rule) addWords() ([]string, error) {
	words, err := r.words()
	if err != nil {
		return nil, err
	}
	if r.Comment == "" {
		return words, nil
	}
	if !validComment.MatchString(r.Comment) || reserved(r.Comment) {
		return nil, errUnsafe
	}
	return append(words, "comment", r.Comment), nil
}

// parseStatus reads the output of "ufw status verbose".
func parseStatus(output string) (enabled bool, incoming, outgoing Action, err error) {
	known := false
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		if match := statusLine.FindStringSubmatch(line); match != nil {
			known, enabled = true, match[1] == "active"
		} else if match := defaultLine.FindStringSubmatch(line); match != nil {
			if incoming, outgoing = Action(match[1]), Action(match[2]); !validDefault(incoming) || !validDefault(outgoing) {
				incoming, outgoing = "", ""
			}
		}
	}
	if !known {
		return false, "", "", errors.New("ufw did not tell whether the firewall is on")
	}
	if !enabled {
		incoming, outgoing = "", ""
	}
	return enabled, incoming, outgoing, nil
}

// parseSSHPorts reads the ports in the output of "sshd -T": those of Port, and
// those of the addresses that the server listens on. Losing one of them would
// leave the rule that lets the administrator in without protection.
func parseSSHPorts(output string) []uint16 {
	var ports []uint16
	for line := range strings.Lines(output) {
		line = strings.ToLower(strings.TrimSpace(line))
		match := sshdPort.FindStringSubmatch(line)
		if match == nil {
			match = sshdListen.FindStringSubmatch(line)
		}
		if match == nil {
			continue
		}
		if port, err := strconv.ParseUint(match[1], 10, 16); err == nil && port > 0 {
			ports = append(ports, uint16(port))
		}
	}
	return ports
}

// parseAdded reads the output of "ufw show added", which has one line for each
// rule in the notation of the command that adds it:
//
//	Added user rules (see 'ufw status' for running firewall):
//	ufw allow 22/tcp comment 'SSH'
//	ufw allow from 192.0.2.0/24 to any port 5432 proto tcp
func parseAdded(output string) ([]Rule, error) {
	var rules []Rule
	for line := range strings.Lines(output) {
		text, ok := strings.CutPrefix(strings.TrimSpace(line), "ufw ")
		if !ok {
			continue // the heading, or "(None)"
		}
		if len(rules) == maxLiveRules {
			return nil, fmt.Errorf("the firewall has more than %d rules, which Nodekeep does not manage", maxLiveRules)
		}
		rules = append(rules, parseRule(text))
	}
	return rules, nil
}

// parseRule reads one rule of the host. A rule that it does not understand
// completely is not managed: half an understanding could take a rule that is
// limited to an address of the host for one that is not.
//
// UFW prints a rule for a port alone in its short notation, and every other rule
// in the full one:
//
//	allow 80,443/tcp
//	deny out 25/tcp
//	allow in on eth0 to any port 53 proto udp
//	limit from 192.0.2.0/24 to any port 22 proto tcp
func parseRule(text string) Rule {
	unmanaged := Rule{Spec: runs.Truncate(runs.CleanText(text), maxSpecBytes)}
	rule := Rule{Managed: true, Direction: In, Spec: unmanaged.Spec}
	const quote = " comment '"
	if i := strings.Index(text, quote); i >= 0 && strings.HasSuffix(text, "'") && len(text) > i+len(quote) {
		rule.Comment = runs.Truncate(runs.CleanText(text[i+len(quote):len(text)-1]), maxCommentBytes)
		text = text[:i]
	}
	words := strings.Fields(text)
	next := func() string {
		if len(words) == 0 {
			return ""
		}
		word := words[0]
		words = words[1:]
		return word
	}
	follows := func(word string) bool { return len(words) > 0 && words[0] == word }

	switch rule.Action = Action(next()); rule.Action {
	case Allow, Deny, Reject, Limit:
	default:
		return unmanaged // "route", for forwarded packets
	}
	if follows("in") || follows("out") {
		rule.Direction = Direction(next())
		if follows("on") {
			next()
			if rule.Interface = next(); !validInterface.MatchString(rule.Interface) {
				return unmanaged
			}
		}
	}

	if len(words) == 1 && rule.Interface == "" {
		// The short notation: a port, or the name of an application profile.
		port, protocol, hasProtocol := strings.Cut(words[0], "/")
		var err error
		if rule.Port, err = canonicalPorts(port); err != nil || (hasProtocol && protocol != "tcp" && protocol != "udp") {
			return unmanaged
		}
		rule.Protocol = protocol
		return rule
	}
	seen := map[string]bool{}
	for len(words) > 0 {
		word := next()
		if seen[word] {
			return unmanaged
		}
		seen[word] = true
		switch word {
		case "from":
			// A port or an application of the other side follows as another word.
			if address := next(); address != "any" {
				var err error
				if rule.Source, err = canonicalSource(address); err != nil {
					return unmanaged
				}
			}
		case "to":
			if next() != "any" {
				return unmanaged // an address of the host
			}
			if follows("port") {
				next()
				var err error
				if rule.Port, err = canonicalPorts(next()); err != nil {
					return unmanaged
				}
			}
		case "proto":
			if rule.Protocol = next(); rule.Protocol != "tcp" && rule.Protocol != "udp" {
				return unmanaged
			}
		default:
			return unmanaged // "log", "app", or a port of the other side
		}
	}
	// A rule about everything is not one that this package adds, so it does not
	// read one either.
	if rule.Port == "" && rule.Source == "" && rule.Interface == "" {
		return unmanaged
	}
	return rule
}
