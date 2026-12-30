package system

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

// Addressing is how the node gets its address at home.
type Addressing struct {
	// Automatic leaves the address to the router.
	Automatic bool         `json:"automatic"`
	Address   netip.Prefix `json:"address"`
	Router    netip.Addr   `json:"router"`
}

// ErrNoNetwork tells that the node has no way to other networks.
var ErrNoNetwork = fault.New("The node has no network.")

// ErrNoKeeper tells that nobody can change the address.
var ErrNoKeeper = fault.New("Nodekeep does not know the program that sets up the network of this node.")

// Network is the way of the node to its router.
type Network struct {
	Interface string
	Addressing
	// keeper is the program that sets up the interface, or nil if it is not known.
	keeper keeper
}

// Changeable reports whether Nodekeep can change the address.
func (n Network) Changeable() bool { return n.keeper != nil }

// keeper is one of the programs that set up an interface when the node starts.
type keeper interface {
	// configure sets what holds after the next start of the node. Nothing changes until then.
	configure(ctx context.Context, addressing Addressing, dns []string) error
	// kept returns what restore needs to go back.
	kept(ctx context.Context) (Kept, error)
	restore(ctx context.Context, kept Kept) error
	// reload brings the configuration into effect.
	reload(ctx context.Context) error
}

// Kept is the configuration of an interface from before a change.
type Kept struct {
	// File is that with the configuration, and Content what it had. An empty one was not
	// there.
	File    string `json:"file,omitempty"`
	Content string `json:"content,omitempty"`
	// Values are those of a connection of NetworkManager.
	Values []string `json:"values,omitempty"`
}

// ipv4 is what "ip address" says about an address.
type ipv4 struct {
	Local   netip.Addr
	Length  int  `json:"prefixlen"`
	Dynamic bool `json:"dynamic"`
	Scope   string
}

func (s *System) addresses(ctx context.Context, device string) ([]ipv4, error) {
	var links []struct {
		Addresses []ipv4 `json:"addr_info"`
	}
	err := s.ip(ctx, &links, "-4", "address", "show", "dev", device)
	var all []ipv4
	for _, link := range links {
		all = append(all, link.Addresses...)
	}
	return slices.DeleteFunc(all, func(a ipv4) bool { return a.Scope != "global" }), err
}

func (s *System) ip(ctx context.Context, target any, args ...string) error {
	output, err := s.output(ctx, append([]string{"ip", "-json"}, args...)...)
	if err != nil || output == "" {
		return err
	}
	if err := json.Unmarshal([]byte(output), target); err != nil {
		return fmt.Errorf("read the answer of ip: %w", err)
	}
	return nil
}

// Network returns how the node reaches its router, or ErrNoNetwork.
func (s *System) Network(ctx context.Context) (Network, error) {
	network, err := s.route(ctx)
	if err == nil {
		network.keeper = s.keeperOf(ctx, network.Interface)
	}
	return network, err
}

// route returns the network without the program that sets it up.
func (s *System) route(ctx context.Context) (Network, error) {
	var routes []struct {
		Gateway netip.Addr `json:"gateway"`
		Device  string     `json:"dev"`
		Source  netip.Addr `json:"prefsrc"`
		Metric  int        `json:"metric"`
	}
	if err := s.ip(ctx, &routes, "-4", "route", "show", "default"); err != nil {
		return Network{}, err
	}
	if len(routes) == 0 {
		return Network{}, ErrNoNetwork
	}
	route := routes[0]
	for _, other := range routes[1:] {
		if other.Metric < route.Metric {
			route = other
		}
	}
	addresses, err := s.addresses(ctx, route.Device)
	if err != nil {
		return Network{}, err
	}
	if len(addresses) == 0 {
		return Network{}, ErrNoNetwork
	}
	// The first one is that with which the node speaks, unless the route says something else.
	used := addresses[0]
	if i := slices.IndexFunc(addresses, func(a ipv4) bool { return a.Local == route.Source }); i >= 0 {
		used = addresses[i]
	}
	return Network{Interface: route.Device, Addressing: Addressing{Automatic: used.Dynamic, Address: netip.PrefixFrom(used.Local, used.Length), Router: route.Gateway}}, nil
}

func (s *System) keeperOf(ctx context.Context, device string) keeper {
	if id, err := s.output(ctx, "nmcli", "--get-values", "GENERAL.CON-UUID", "device", "show", device); err == nil && id != "" {
		return networkManager{s, id}
	}
	if index := s.line("/sys/class/net/" + device + "/ifindex"); index != "" {
		if state := s.line("/run/systemd/netif/links/" + index); strings.Contains("\n"+state, "\nADMIN_STATE=configured") {
			return networkd{file{s, networkdFile}, device}
		}
	}
	files, _ := filepath.Glob(s.path("/etc/network/interfaces.d/*"))
	for _, path := range append([]string{s.path("/etc/network/interfaces")}, files...) {
		if data, err := os.ReadFile(path); err == nil {
			if _, ok := replaceStanza(string(data), device, nil); ok {
				return ifupdown{file{s, strings.TrimPrefix(path, s.Root)}, device}
			}
		}
	}
	return nil
}

// Check says what is wrong with an addressing.
func (a Addressing) Check() error {
	switch network := a.Address.Masked(); {
	case a.Automatic:
		return nil
	case !a.Address.IsValid() || !a.Address.Addr().Is4():
		return fault.New("The address needs the length of the network, such as 192.168.1.20/24.")
	case a.Address.Bits() < 8 || a.Address.Bits() > 30:
		return fault.New("The length of the network is wrong. At home, it is nearly always /24.")
	case !a.Router.Is4() || !network.Contains(a.Router):
		return fault.Newf("The router must have an address in %s, like the node.", network)
	case a.Router == a.Address.Addr():
		return fault.New("The node cannot have the address of the router.")
	case a.Address.Addr() == network.Addr() || a.Address.Addr() == lastOf(network):
		return fault.Newf("No device can have the address %s.", a.Address.Addr())
	}
	return nil
}

// lastOf returns the address with which one reaches all devices of a network.
func lastOf(network netip.Prefix) netip.Addr {
	bytes := network.Addr().As4()
	for bit := network.Bits(); bit < 32; bit++ {
		bytes[bit/8] |= 0x80 >> (bit % 8)
	}
	return netip.AddrFrom4(bytes)
}

// CheckFree reports an error if another device has an address already.
func (s *System) CheckFree(ctx context.Context, network Network, address netip.Addr) error {
	own, err := s.addresses(ctx, network.Interface)
	if err != nil || slices.ContainsFunc(own, func(a ipv4) bool { return a.Local == address }) {
		return err
	}
	if s.answers(ctx, network.Interface, address, netip.Addr{}) {
		return fault.Newf("Another device has the address %s already.", address)
	}
	return nil
}

// answers reports whether a device at home has an address. Not every device answers a ping,
// but all of them say where to send it.
func (s *System) answers(ctx context.Context, device string, address, from netip.Addr) bool {
	// What the node remembers of a device that is gone by now must not count.
	_, _ = s.output(ctx, "ip", "neighbour", "flush", "to", address.String(), "dev", device)
	args := []string{"ping", "-c", "1", "-W", "2"}
	if from.IsValid() {
		args = append(args, "-I", from.String())
	}
	if _, err := s.output(ctx, append(args, address.String())...); err == nil {
		return true
	}
	var neighbors []struct {
		Hardware string `json:"lladdr"`
		State    []string
	}
	if err := s.ip(ctx, &neighbors, "neighbour", "show", "to", address.String(), "dev", device); err != nil {
		return false
	}
	return len(neighbors) > 0 && neighbors[0].Hardware != "" && !slices.Contains(neighbors[0].State, "FAILED")
}

// AddAddress gives the node another address next to those that it has, until its next
// restart. It must reach the router with it. added tells whether the node did not have it yet.
func (s *System) AddAddress(ctx context.Context, network Network, wanted Addressing) (added bool, err error) {
	own, err := s.addresses(ctx, network.Interface)
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(own, func(a ipv4) bool { return a.Local == wanted.Address.Addr() }) {
		if _, err := s.output(ctx, "ip", "address", "add", wanted.Address.String(), "dev", network.Interface); err != nil {
			return false, err
		}
		added = true
	}
	if !s.answers(ctx, network.Interface, wanted.Router, wanted.Address.Addr()) {
		return added, fault.Newf("The router %s does not answer to the address %s.", wanted.Router, wanted.Address.Addr())
	}
	return added, nil
}

// RemoveAddress takes an address that AddAddress has added away again, if it is still there.
func (s *System) RemoveAddress(ctx context.Context, network Network, address netip.Prefix) error {
	own, err := s.addresses(ctx, network.Interface)
	if err != nil || !slices.ContainsFunc(own, func(a ipv4) bool { return a.Local == address.Addr() }) {
		return err
	}
	_, err = s.output(ctx, "ip", "address", "del", address.String(), "dev", network.Interface)
	return err
}

// Configure sets what holds after the next restart of the node, and returns what was there.
func (s *System) Configure(ctx context.Context, network Network, addressing Addressing) (Kept, error) {
	kept, err := network.keeper.kept(ctx)
	if err != nil {
		return Kept{}, err
	}
	if err := s.keepFromCloudInit(); err != nil {
		return Kept{}, err
	}
	if err := network.keeper.configure(ctx, addressing, s.dnsServers(network.Address.Addr(), addressing.Router)); err != nil {
		return Kept{}, errors.Join(err, network.keeper.restore(ctx, kept))
	}
	return kept, nil
}

// Restore goes back to a configuration from before. With now, it takes effect at once.
func (s *System) Restore(ctx context.Context, device string, kept Kept, now bool) error {
	keeper := s.keeperOf(ctx, device)
	if keeper == nil {
		return errors.New("nobody sets up " + device)
	}
	if err := keeper.restore(ctx, kept); err != nil || !now {
		return err
	}
	return keeper.reload(ctx)
}

// Works reports whether the node has its address, and reaches the router.
func (s *System) Works(ctx context.Context, wanted Addressing) bool {
	network, err := s.route(ctx)
	if err != nil || !wanted.Automatic && network.Address != wanted.Address {
		return false
	}
	return s.answers(ctx, network.Interface, network.Router, netip.Addr{})
}

// dnsServers returns those that the node asks today. They stay, because a fixed address
// comes without any. The own address, which may change, does not count.
func (s *System) dnsServers(own, router netip.Addr) []string {
	var servers []string
	// With systemd-resolved, the usual file only names that program.
	for line := range strings.Lines(cmp.Or(s.line("/run/systemd/resolve/resolv.conf"), s.line("/etc/resolv.conf"))) {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "nameserver" {
			if address, err := netip.ParseAddr(fields[1]); err == nil && address.Is4() && !address.IsLoopback() && address != own {
				servers = append(servers, address.String())
			}
		}
	}
	if len(servers) == 0 && router.IsValid() {
		servers = []string{router.String()}
	}
	return servers
}

// networkManager sets up the network of Raspberry Pi OS and of desktops.
type networkManager struct {
	system *System
	id     string
}

var connectionFields = []string{"ipv4.method", "ipv4.addresses", "ipv4.gateway", "ipv4.dns"}

func (n networkManager) kept(ctx context.Context) (Kept, error) {
	output, err := n.system.Runner.Output(ctx, commandOf("nmcli", "--escape", "no", "--get-values", strings.Join(connectionFields, ","), "connection", "show", n.id))
	if err != nil {
		return Kept{}, err
	}
	values := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
	if len(values) != len(connectionFields) {
		return Kept{}, errors.New("nmcli has given an unexpected answer")
	}
	return Kept{Values: values}, nil
}

func (n networkManager) configure(ctx context.Context, addressing Addressing, dns []string) error {
	if addressing.Automatic {
		return n.modify(ctx, []string{"auto", "", "", ""})
	}
	return n.modify(ctx, []string{"manual", addressing.Address.String(), addressing.Router.String(), strings.Join(dns, ",")})
}

func (n networkManager) restore(ctx context.Context, kept Kept) error {
	return n.modify(ctx, kept.Values)
}

func (n networkManager) modify(ctx context.Context, values []string) error {
	if len(values) != len(connectionFields) {
		return errors.New("the settings from before are not complete")
	}
	args := []string{"nmcli", "connection", "modify", n.id}
	for i, field := range connectionFields {
		args = append(args, field, values[i])
	}
	_, err := n.system.output(ctx, args...)
	return err
}

func (n networkManager) reload(ctx context.Context) error {
	_, err := n.system.output(ctx, "nmcli", "connection", "up", n.id)
	return err
}

// file is the configuration of a program that keeps it in one.
type file struct {
	system *System
	name   string
}

func (f file) kept(context.Context) (Kept, error) {
	data, err := os.ReadFile(f.system.path(f.name))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return Kept{File: f.name, Content: string(data)}, err
}

func (f file) restore(_ context.Context, kept Kept) error {
	if kept.Content != "" {
		return f.system.write(kept.File, kept.Content)
	}
	if err := os.Remove(f.system.path(kept.File)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// networkd is a part of systemd. Netplan uses it on servers.
type networkd struct {
	file
	device string
}

// networkdFile comes before all others. Only the first file for an interface counts.
const networkdFile = "/etc/systemd/network/00-nodekeep.network"

func (n networkd) configure(_ context.Context, addressing Addressing, dns []string) error {
	text := "# From Nodekeep\n[Match]\nName=" + n.device + "\n\n[Network]\n"
	if addressing.Automatic {
		text += "DHCP=yes\n"
	} else {
		text += "Address=" + addressing.Address.String() + "\nGateway=" + addressing.Router.String() + "\nIPv6AcceptRA=yes\n"
		for _, server := range dns {
			text += "DNS=" + server + "\n"
		}
	}
	return n.system.write(n.name, text)
}

func (n networkd) reload(ctx context.Context) error {
	if _, err := n.system.output(ctx, "networkctl", "reload"); err != nil {
		return err
	}
	_, err := n.system.output(ctx, "networkctl", "reconfigure", n.device)
	return err
}

// ifupdown sets up the network of a Debian that its installer has set up.
type ifupdown struct {
	file
	device string
}

// ownLine marks a line that goes away together with the address.
const ownLine = "# From Nodekeep"

func (n ifupdown) configure(_ context.Context, addressing Addressing, dns []string) error {
	stanza := []string{"iface " + n.device + " inet dhcp"}
	if !addressing.Automatic {
		stanza = []string{
			"iface " + n.device + " inet static", "\taddress " + addressing.Address.String(), "\tgateway " + addressing.Router.String(),
			"\tdns-nameservers " + strings.Join(dns, " "),
			// Debian comes without a program for the line above, and the DHCP client empties the
			// file when it ends. A link leads to the file of a program that looks after it.
			"\tup [ -L /etc/resolv.conf ] || printf 'nameserver %s\\n' " + strings.Join(dns, " ") + " >/etc/resolv.conf " + ownLine,
		}
	}
	text, ok := replaceStanza(n.system.line(n.name)+"\n", n.device, stanza)
	if !ok {
		return fault.New("The file with the network of the node has changed in the meantime.")
	}
	return n.system.write(n.name, text)
}

func (n ifupdown) reload(ctx context.Context) error {
	_, down := n.system.output(ctx, "ifdown", "--force", n.device)
	_, up := n.system.output(ctx, "ifup", "--force", n.device)
	if up != nil {
		return errors.Join(down, up)
	}
	return nil
}

// replaceStanza replaces the lines about the IPv4 address of an interface in a file of
// ifupdown. Other options of the interface stay. It reports whether there are such lines.
func replaceStanza(file, device string, stanza []string) (string, bool) {
	var text strings.Builder
	inside, found := false, false
	for line := range strings.Lines(file) {
		fields := strings.Fields(line)
		word := ""
		if len(fields) > 0 {
			word = fields[0]
		}
		if word == "iface" || word == "auto" || word == "mapping" || word == "source" || word == "source-directory" || strings.HasPrefix(word, "allow-") {
			inside = false
		}
		switch {
		case !found && len(fields) == 4 && word == "iface" && fields[1] == device && fields[2] == "inet" && (fields[3] == "dhcp" || fields[3] == "static"):
			inside, found = true, true
			text.WriteString(strings.Join(stanza, "\n") + "\n")
		case inside && slices.Contains([]string{"address", "netmask", "network", "broadcast", "gateway", "dns-nameservers"}, word):
		case inside && strings.HasSuffix(strings.TrimSpace(line), ownLine):
		default:
			text.WriteString(line)
		}
	}
	return text.String(), found
}

// WaitForNetwork waits after a start of the node until it reaches its router, and reports
// whether it does.
func (s *System) WaitForNetwork(ctx context.Context, wanted Addressing) bool {
	for end := time.Now().Add(s.StartTime); ; {
		if s.Works(ctx, wanted) {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		if wait.For(ctx, 3*time.Second) != nil {
			return false
		}
	}
}
