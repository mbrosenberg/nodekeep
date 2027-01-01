// Package sockets reads what ss says about the network connections of the node.
package sockets

import (
	"net"
	"regexp"
	"strconv"
	"strings"
)

// Socket is one end of a connection, or a place where a program waits for some.
type Socket struct {
	// State is that of ss, such as "LISTEN", "UNCONN" or "ESTAB".
	State    string
	Protocol string // "tcp" or "udp"
	Port     uint16
	// Local tells that only programs of the node itself reach it.
	Local    bool
	Programs []Program
}

// Program is one that has a socket.
type Program struct{ Name, PID string }

var program = regexp.MustCompile(`\("([^"]*)",pid=(\d+)`)

// Read reads the output of ss with the options --no-header, --numeric, --processes, --tcp and
// --udp. It leaves out what it does not understand.
func Read(output string) []Socket {
	var sockets []Socket
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		port, local, ok := Address(fields[4])
		if !ok {
			continue
		}
		socket := Socket{State: fields[1], Protocol: fields[0], Port: port, Local: local}
		for _, match := range program.FindAllStringSubmatch(line, -1) {
			socket.Programs = append(socket.Programs, Program{match[1], match[2]})
		}
		sockets = append(sockets, socket)
	}
	return sockets
}

// Address returns the port of an address such as "[fe80::1%eth0]:445", and whether only the node
// itself reaches it. ok is false for anything else, such as a file.
func Address(address string) (port uint16, local, ok bool) {
	host, number, err := net.SplitHostPort(address)
	if err != nil {
		return 0, false, false
	}
	value, err := strconv.ParseUint(number, 10, 16)
	host, _, _ = strings.Cut(host, "%")
	return uint16(value), net.ParseIP(host).IsLoopback(), err == nil
}
