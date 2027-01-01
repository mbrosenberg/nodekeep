package fake

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

var (
	definitionLine = regexp.MustCompile(`(?m)^\t(counter|set|map|chain) (\w+) `)
	openLine       = regexp.MustCompile(`^add element inet nodekeep name[46]_`)
	blockLine      = regexp.MustCompile(`^add element inet nodekeep attackers \{ (\S+) timeout \d+s comment "(.*)" \}\n$`)
	unblockLine    = regexp.MustCompile(`\ndelete element inet nodekeep attackers \{ (\S+) \}\n$`)
)

// Connection is something that a container has connected to.
type Connection struct {
	Interface, Source, Address, Protocol string
	Port, Times                          int
	// Refused tells that the limit of its app did not allow it.
	Refused bool
}

// Connect lets nftables notice connections, for as long as the firewall is on.
func (h *Host) Connect(connections ...Connection) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.connections = append(h.connections, connections...)
}

// Count lets each counter of nftables rise, for as long as the firewall is on.
func (h *Host) Count(packets int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.packets += packets
}

// noticed returns the elements of the sets with the connections.
func (h *Host) noticed(refused bool) []map[string]any {
	elements := []map[string]any{}
	for _, c := range h.connections {
		if c.Refused == refused {
			elements = append(elements, map[string]any{"elem": map[string]any{"val": map[string]any{"concat": []any{c.Interface, c.Source, c.Address, c.Protocol, c.Port}}, "expires": 590, "counter": map[string]any{"packets": c.Times}}})
		}
	}
	return elements
}

// nft keeps the last script, and answers as if it had counted something.
func (h *Host) nft(args []string, script string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	block, unblock := blockLine.FindStringSubmatch(script), unblockLine.FindStringSubmatch(script)
	switch {
	case block != nil && h.rules != "":
		h.attackers[block[1]] = block[2]
		return nil, nil
	case unblock != nil && h.rules != "":
		delete(h.attackers, unblock[1])
		return nil, nil
	case script == "flush set inet nodekeep attackers\n" && h.rules != "":
		clear(h.attackers)
		return nil, nil
	case block != nil || unblock != nil || strings.HasPrefix(script, "flush set"):
		return nil, errors.New("no such file or directory")
	case openLine.MatchString(script) && h.rules != "":
		return nil, nil
	case slices.Contains(args, "--file"):
		if h.rules == "" {
			h.packets = 0
			h.attackers = map[string]string{"203.0.113.50": "probe photos.home.example.dev"}
		}
		if h.rules = script; !strings.Contains(script, "chain input") {
			h.rules = ""
		}
		return nil, nil
	case slices.Contains(args, "tables") && h.rules == "":
		return nil, nil
	case h.rules == "":
		return nil, errors.New("no such file or directory")
	}
	type object = map[string]any
	var objects []object
	for _, definition := range definitionLine.FindAllStringSubmatch(h.rules, -1) {
		objects = append(objects, object{definition[1]: object{"name": definition[2], "packets": h.packets}})
	}
	if !slices.Contains(args, "--terse") {
		refused := func(address, protocol string, port, attempts, left int) object {
			return object{"elem": object{"val": object{"concat": []any{address, protocol, port}}, "expires": left, "counter": object{"packets": attempts}}}
		}
		attackers := []object{}
		for address, reason := range h.attackers {
			attackers = append(attackers, object{"elem": object{"val": address, "comment": reason, "expires": 80000, "counter": object{"packets": 31}}})
		}
		objects = append(objects, object{"set": object{"name": "attackers", "elem": attackers}}, object{"set": object{"name": "refused4", "elem": []object{refused("192.168.1.44", "tcp", 8088, 3, 86100), refused("203.0.113.7", "tcp", 23, 57, 79200)}}},
			object{"set": object{"name": "seen4", "elem": h.noticed(false)}}, object{"set": object{"name": "closed4", "elem": h.noticed(true)}})
	}
	return json.Marshal(object{"nftables": objects})
}

// Rules returns the script that nftables has loaded. It is empty without a firewall.
func (h *Host) Rules() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rules
}

// listeners answers like "ss" about programs of the node that are still installed.
func (h *Host) listeners() []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	var lines strings.Builder
	for line := range strings.Lines(sockets) {
		if h.installed()["samba"] != "" || !strings.Contains(line, "smbd") {
			lines.WriteString(line)
		}
	}
	return []byte(lines.String())
}

const sockets = `udp UNCONN 0 0 0.0.0.0:5353 0.0.0.0:* users:(("avahi-daemon",pid=412,fd=12))
tcp LISTEN 0 50 0.0.0.0:445 0.0.0.0:* users:(("smbd",pid=530,fd=28))
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=611,fd=3))
tcp LISTEN 0 128 [::]:22 [::]:* users:(("sshd",pid=611,fd=4))
tcp LISTEN 0 4096 0.0.0.0:8088 0.0.0.0:* users:(("docker-proxy",pid=901,fd=7))
tcp LISTEN 0 64 127.0.0.1:631 0.0.0.0:* users:(("cupsd",pid=702,fd=7))
`
