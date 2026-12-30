package fake

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

var counterLine = regexp.MustCompile(`(?m)^\tcounter (\w+) `)

// nft keeps the last script, and answers as if it had counted something.
func (h *Host) nft(args []string, script string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case slices.Contains(args, "--file"):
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
	for _, counter := range counterLine.FindAllStringSubmatch(h.rules, -1) {
		objects = append(objects, object{"counter": object{"name": counter[1], "packets": 12}})
	}
	if !slices.Contains(args, "counters") {
		refused := func(address, protocol string, port, attempts, left int) object {
			return object{"elem": object{"val": object{"concat": []any{address, protocol, port}}, "expires": left, "counter": object{"packets": attempts}}}
		}
		objects = append(objects, object{"set": object{"name": "refused4", "elem": []object{refused("192.168.1.44", "tcp", 8088, 3, 86100), refused("203.0.113.7", "tcp", 23, 57, 79200)}}})
	}
	return json.Marshal(object{"nftables": objects})
}

// Rules returns the script that nftables has loaded. It is empty without a firewall.
func (h *Host) Rules() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rules
}

// listeners answers like "ss" about programs of the node.
const listeners = `udp UNCONN 0 0 0.0.0.0:5353 0.0.0.0:* users:(("avahi-daemon",pid=412,fd=12))
tcp LISTEN 0 50 0.0.0.0:445 0.0.0.0:* users:(("smbd",pid=530,fd=28))
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=611,fd=3))
tcp LISTEN 0 128 [::]:22 [::]:* users:(("sshd",pid=611,fd=4))
tcp LISTEN 0 4096 0.0.0.0:8088 0.0.0.0:* users:(("docker-proxy",pid=901,fd=7))
tcp LISTEN 0 64 127.0.0.1:631 0.0.0.0:* users:(("cupsd",pid=702,fd=7))
`
