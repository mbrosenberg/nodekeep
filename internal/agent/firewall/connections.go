package firewall

import (
	"context"
	"encoding/json"
	"net/netip"
	"time"
)

// noticeTime is how long nftables remembers a connection that a container has begun.
const noticeTime = 10 * time.Minute

// Connection is something that a container has connected to outside of its networks. nftables
// has one for all that are the same.
type Connection struct {
	// Interface is that of the network, and Source the container in it.
	Interface string
	Source    netip.Addr
	Address   netip.Addr
	Protocol  string
	// Port is zero for a protocol without any.
	Port    uint16
	Refused bool
}

// Noticed says how often there was a connection since nftables remembers it, and when it was
// used last. Times is zero for one that was open before.
type Noticed struct {
	Times uint64
	Last  time.Time
}

// noticedIn tells which sets have connections, and whether the limit of an app has refused them.
var noticedIn = map[string]bool{"seen4": false, "seen6": false, "open4": false, "open6": false, "closed4": true, "closed6": true}

// Connections returns what containers have connected to within noticeTime. There is nothing
// without a firewall.
func (f *Firewall) Connections(ctx context.Context) (map[Connection]Noticed, error) {
	objects, err := f.list(ctx, "sets table")
	if err != nil {
		return nil, err
	}
	now, connections := time.Now(), map[Connection]Noticed{}
	for _, object := range objects {
		refused, ok := noticedIn[object.Set.Name]
		if !ok {
			continue
		}
		for _, data := range object.Set.Elem {
			if connection, noticed, ok := parseConnection(data, now); ok {
				connection.Refused = refused
				if before := connections[connection]; before.Last.After(noticed.Last) {
					noticed.Last = before.Last
				}
				noticed.Times += connections[connection].Times
				connections[connection] = noticed
			}
		}
	}
	return connections, nil
}

func parseConnection(data []byte, now time.Time) (Connection, Noticed, bool) {
	var element struct {
		Elem struct {
			Val     struct{ Concat [5]any }
			Expires int64
			Counter struct{ Packets uint64 }
		}
	}
	if json.Unmarshal(data, &element) != nil {
		return Connection{}, Noticed{}, false
	}
	parts := element.Elem.Val.Concat
	words := [4]string{}
	for i := range words {
		words[i], _ = parts[i].(string)
	}
	port, _ := parts[4].(float64)
	source, err := netip.ParseAddr(words[1])
	address, err2 := netip.ParseAddr(words[2])
	connection := Connection{Interface: words[0], Source: source, Address: address, Protocol: words[3]}
	if connection.Protocol == "tcp" || connection.Protocol == "udp" {
		connection.Port = uint16(port)
	}
	left := time.Duration(element.Elem.Expires) * time.Second
	return connection, Noticed{element.Elem.Counter.Packets, now.Add(left - noticeTime)}, err == nil && err2 == nil
}
