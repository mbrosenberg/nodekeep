// Package names knows which addresses the names have that programs of the node ask for. It
// also answers the questions of apps with a limit itself, so that an address of an allowed
// name is open before the app hears of it.
package names

import (
	"cmp"
	"context"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// maxKnown bounds the addresses in memory, and maxNames the names of each.
	maxKnown = 8192
	maxNames = 8
	// lifetime is how long an address keeps a name after the last answer with it.
	lifetime = 48 * time.Hour
)

// Names remembers the answers of DNS servers.
type Names struct {
	// Open is called with the addresses of a name before an app gets them.
	Open func(ctx context.Context, name string, addresses []netip.Addr) error
	// Config is the file with the DNS servers of the node.
	Config string
	// Local returns the address and the port of the server that knows a name of the node
	// itself, or nothing for all other names. It may be nil.
	Local func(ctx context.Context, name string) string
	// Host is the address at which questions arrive. It is empty for all of them.
	Host string
	// port is that of the DNS servers. Only tests have another one than 53.
	port string

	mu    sync.Mutex
	known map[place][]answer
	// asked are the questions of the agent itself, for a moment, and swept is when the old
	// ones went.
	asked map[ownQuestion]time.Time
	swept time.Time
	// serving is locked while the answers begin or end.
	serving sync.Mutex
	server  *server
}

// Source is where an answer comes from.
type Source struct {
	// Network is the interface of the network in which a container has asked. It is empty if a
	// program of the node has, such as Docker for an app.
	Network string
	// Trusted tells that a DNS server of the node has answered. A container can also ask a
	// server of its own.
	Trusted bool
}

// place is an address as those in a network of Docker know it. What a container has asked for
// counts only in its network, so that it cannot give the addresses of other apps a name.
type place struct {
	network string
	address netip.Addr
}

type answer struct {
	name    string
	trusted bool
	at      time.Time
}

// ownQuestion is a question that the agent has passed on.
type ownQuestion struct {
	id   uint16
	name string
}

// Learn remembers that the addresses have a name.
func (n *Names) Learn(from Source, name string, addresses []netip.Addr) {
	now := time.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.known == nil {
		n.known = map[place][]answer{}
	}
	for _, address := range addresses {
		place := place{from.Network, address}
		answers, trusted := n.known[place], from.Trusted
		i := slices.IndexFunc(answers, func(a answer) bool { return a.name == name })
		if i >= 0 {
			trusted = trusted || answers[i].trusted
			answers = slices.Delete(answers, i, i+1)
		} else if len(answers) >= maxNames {
			answers = slices.Delete(answers, 0, 1)
		}
		n.known[place] = append(answers, answer{name, trusted, now}) // The latest is the last one.
	}
	if len(n.known) <= maxKnown {
		return
	}
	// Those that nobody has asked for the longest go, and make room for a while.
	last := func(answers []answer) time.Time { return answers[len(answers)-1].at }
	var times []time.Time
	for _, answers := range n.known {
		times = append(times, last(answers))
	}
	slices.SortFunc(times, time.Time.Compare)
	oldest := times[len(times)/4]
	for place, answers := range n.known {
		if !last(answers).After(oldest) {
			delete(n.known, place)
		}
	}
}

// Of returns the names of an address that somebody in a network of Docker has connected to.
// There can be several, because large services share addresses, and none if nobody has asked.
func (n *Names) Of(network string, address netip.Addr) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, network := range []string{network, ""} {
		var names []string
		for _, answer := range n.known[place{network, address}] {
			if time.Since(answer.at) < lifetime {
				names = append(names, answer.name)
			}
		}
		if len(names) > 0 {
			slices.Sort(names)
			return names
		}
	}
	return nil
}

// Addresses returns those that the DNS servers of the node have for a name, or for the names
// below "*.".
func (n *Names) Addresses(name string) []netip.Addr {
	parent, below := strings.CutPrefix(name, "*")
	fits := func(a answer) bool {
		return a.trusted && time.Since(a.at) < lifetime && (a.name == name || below && strings.HasSuffix(a.name, parent))
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var addresses []netip.Addr
	for place, answers := range n.known {
		if slices.ContainsFunc(answers, fits) {
			addresses = append(addresses, place.address)
		}
	}
	slices.SortFunc(addresses, netip.Addr.Compare)
	return slices.Compact(addresses)
}

// asks remembers a question of the agent, so that its answer does not count as one for a
// program of the node.
func (n *Names) asks(id uint16, name string) {
	const moment = 4 * serverTimeout
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.asked == nil {
		n.asked = map[ownQuestion]time.Time{}
	}
	now := time.Now()
	if now.Sub(n.swept) > moment { // Not at each question, because an app can ask thousands.
		maps.DeleteFunc(n.asked, func(_ ownQuestion, at time.Time) bool { return now.Sub(at) > moment })
		n.swept = now
	}
	n.asked[ownQuestion{id, name}] = now
}

func (n *Names) hasAsked(id uint16, name string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	_, ok := n.asked[ownQuestion{id, name}]
	return ok
}

// read returns the question of a DNS message and the addresses in its answer, or those before
// a mistake.
func read(message []byte) (dnsmessage.Header, dnsmessage.Question, []netip.Addr, error) {
	var parser dnsmessage.Parser
	header, err := parser.Start(message)
	if err != nil {
		return header, dnsmessage.Question{}, nil, err
	}
	question, err := parser.Question()
	if err != nil {
		return header, question, nil, err
	}
	if err := parser.SkipAllQuestions(); err != nil || !header.Response {
		return header, question, nil, err
	}
	var addresses []netip.Addr
	for {
		record, err := parser.AnswerHeader()
		if err != nil {
			if err == dnsmessage.ErrSectionDone {
				err = nil
			}
			return header, question, addresses, err
		}
		var address netip.Addr
		switch record.Type {
		case dnsmessage.TypeA:
			body, err := parser.AResource()
			if err != nil {
				return header, question, addresses, err
			}
			address = netip.AddrFrom4(body.A)
		case dnsmessage.TypeAAAA:
			body, err := parser.AAAAResource()
			if err != nil {
				return header, question, addresses, err
			}
			address = netip.AddrFrom16(body.AAAA)
		default:
			if err := parser.SkipAnswer(); err != nil {
				return header, question, addresses, err
			}
			continue
		}
		// The others lead to the node itself, or to nobody.
		if address.IsGlobalUnicast() && !address.Is4In6() && !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
}

// nameOf returns the name of a question as people write it.
func nameOf(question dnsmessage.Question) string {
	return strings.TrimSuffix(strings.ToLower(question.Name.String()), ".")
}

// same reports whether an answer belongs to a question.
func same(a, b dnsmessage.Question) bool {
	return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Class, b.Class), strings.Compare(nameOf(a), nameOf(b))) == 0
}
