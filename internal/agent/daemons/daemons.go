// Package daemons finds out who needs the programs of Debian that start with the node. It removes
// those that nobody needs, and brings them back.
package daemons

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Verdict is whether the node needs a service. What can go comes first.
type Verdict int

// The verdicts. NotNeeded is only for what Nodekeep has checked. Unchecked is for what it could not
// check this time, and may be able to the next time. Everything else is Unknown.
const (
	NotNeeded Verdict = iota + 1
	Unchecked
	Unknown
	InUse
	Needed
)

// Answer is a verdict with its reason.
type Answer struct {
	Verdict Verdict
	// Reason is a few words without a period.
	Reason string
	// Users are who needs the service, such as "The app Films".
	Users []string
}

// Container is one that could use a service of the node.
type Container struct {
	// Title names it in a text, such as "The app Films".
	Title string
	// Folders are those of the node that it sees.
	Folders []string
}

// Script is a text that tells the node what to do.
type Script struct{ Title, Text string }

// Around is what Nodekeep knows about the node besides its services.
type Around struct {
	Containers []Container
	// RemoteVolumes are the titles of volumes whose files another computer offers with NFS.
	RemoteVolumes []string
	// VPN tells that the node is in a VPN of Tailscale.
	VPN bool
	// Tools are the packages that Nodekeep uses itself.
	Tools []string
	// Scripts are what Nodekeep does on the node when somebody wants it, such as playbooks.
	Scripts []Script
	// Problem is why the rest may be incomplete, or nil.
	Problem error
}

// Daemon is a service with all that is known about it.
type Daemon struct {
	system.Service
	Answer
	// Purpose says in a few words what it does, and About in sentences. Both are empty for a program
	// that Nodekeep does not know.
	Purpose, About string
	// Package is empty if the service comes from none, or if PackageUnknown.
	Package debian.Package
	// PackageUnknown tells that Debian did not say what belongs to which package.
	PackageUnknown bool
	// Installed is when this version of the package has come. It is zero if nobody knows.
	Installed time.Time
	// Ports are those that others could reach. If PortsUnknown, there can be more.
	Ports        []system.Socket
	PortsUnknown bool
	// Removal is what goes away with the service if nobody needs it, or nil.
	Removal *Removal
}

// Removal is what goes away together with a service.
type Removal struct {
	// Packages has that of the service first.
	Packages []debian.Package
	// Services are the names of all that go away.
	Services []string
	// Blocked says why Nodekeep does not remove it. It is empty if it can.
	Blocked string
}

// Size is the space that the packages take.
func (r Removal) Size() uint64 {
	var size uint64
	for _, item := range r.Packages {
		size += item.Size
	}
	return size
}

// Names returns the names of the packages.
func (r Removal) Names() []string {
	names := make([]string, 0, len(r.Packages))
	for _, item := range r.Packages {
		names = append(names, item.Name)
	}
	return names
}

// Daemons are those of a node. It is safe for concurrent use.
type Daemons struct {
	System   *system.System
	Packages debian.Packages

	memory memory
}

// look is the node at one moment.
type look struct {
	*Daemons
	Around
	ctx      context.Context
	services []system.Service
	packages map[string]debian.Package
	owners   map[string]string
	sockets  []system.Socket
	// problem is why nobody can say who needs what, or nil.
	problem error
}

// List returns all services with their verdicts. Those without an answer are unchecked, so an error is
// only about the list itself.
func (d *Daemons) List(ctx context.Context, around Around) ([]Daemon, error) {
	services, err := d.System.Services(ctx)
	if err != nil {
		return nil, err
	}
	l := &look{Daemons: d, Around: around, ctx: ctx, services: services}
	files := make([]string, 0, len(services))
	for _, service := range services {
		if service.File != "" {
			files = append(files, service.File)
		}
	}
	var packagesErr, socketsErr error
	if l.packages, packagesErr = d.known(ctx); packagesErr == nil {
		l.owners, packagesErr = d.Packages.Owners(ctx, files)
	}
	l.sockets, socketsErr = d.System.Sockets(ctx, services)
	if l.problem = errors.Join(packagesErr, socketsErr, around.Problem); l.problem != nil {
		slog.Warn("cannot find out who needs the services of the node", "error", l.problem)
	}
	list := make([]Daemon, 0, len(services))
	for _, service := range services {
		daemon := Daemon{Service: service, Package: l.packages[l.owners[service.File]], PackageUnknown: packagesErr != nil, Ports: l.ports(service.Name), PortsUnknown: socketsErr != nil}
		if known := find(service.Name); known != nil {
			daemon.Purpose, daemon.About = known.purpose, known.about
		}
		if daemon.Package.Name != "" {
			daemon.Installed = l.installed(daemon.Package.Name)
		}
		daemon.Answer = l.judge(daemon)
		list = append(list, daemon)
	}
	l.addAllDependents(list)
	for i := range list {
		if list[i].Verdict == NotNeeded {
			l.plan(list, &list[i])
		}
		if list[i].Removal != nil {
			l.addOutsiders(list, &list[i])
		}
	}
	l.addAllDependents(list) // The packages have told more about who needs what.
	for i := range list {
		l.keepShared(list, &list[i])
	}
	return list, ctx.Err()
}

// ports returns where other devices could reach a service.
func (l *look) ports(service string) []system.Socket {
	var ports []system.Socket
	for _, socket := range l.sockets {
		if socket.Service == service && !socket.Local && !socket.Connected {
			ports = append(ports, socket)
		}
	}
	slices.SortFunc(ports, func(a, b system.Socket) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), strings.Compare(a.Protocol, b.Protocol))
	})
	return slices.Compact(ports)
}

// connected reports whether somebody uses a service over the network right now.
func (l *look) connected(service string) bool {
	return slices.ContainsFunc(l.sockets, func(used system.Socket) bool {
		// Another port is one that the service has chosen to ask somebody else.
		return used.Service == service && used.Connected && slices.ContainsFunc(l.sockets, func(open system.Socket) bool {
			return open.Service == service && !open.Connected && open.Port == used.Port && open.Protocol == used.Protocol
		})
	})
}

func (l *look) installed(name string) time.Time {
	for _, file := range []string{name + ".list", name + ":*.list"} {
		for _, path := range l.System.Files("/var/lib/dpkg/info/" + file) {
			if info, err := os.Stat(filepath.Join(l.System.Root, path)); err == nil {
				return info.ModTime()
			}
		}
	}
	return time.Time{}
}

// unknown is the answer if Nodekeep cannot be sure.
func unknown(reason string) Answer { return Answer{Verdict: Unknown, Reason: reason} }

const nobodyKnows = "Nodekeep does not know who uses it"

// unchecked is the answer if a check has failed.
var unchecked = Answer{Verdict: Unchecked, Reason: "Nodekeep could not check who uses it"}

// judge decides about one service, without those that need it.
func (l *look) judge(daemon Daemon) Answer {
	if why := system.NeededBySystem(daemon.Name); why != "" {
		return Answer{Verdict: Needed, Reason: why}
	}
	known := find(daemon.Name)
	if known != nil && known.fixed.Verdict != 0 {
		return known.fixed
	}
	if l.problem != nil {
		return unchecked
	}
	if l.connected(daemon.Name) {
		return Answer{Verdict: InUse, Reason: "Somebody is connected", Users: []string{"Somebody who is connected right now"}}
	}
	if known == nil || known.judge == nil {
		if daemon.Package.Name == "" {
			return unknown("Somebody has added it by hand")
		}
		return unknown(nobodyKnows)
	}
	answer, err := known.judge(l)
	if err != nil {
		slog.Warn("cannot find out who needs a service of the node", "service", daemon.Name, "error", err)
		return unchecked
	}
	if answer.Verdict == NotNeeded && daemon.Package.Name == "" { // Whoever has added it had a reason.
		return unknown("Somebody has added it by hand")
	}
	return answer
}

// addAllDependents makes all services needed that others do not run without.
func (l *look) addAllDependents(list []Daemon) {
	for changed := true; changed; { // What another service needs can need others itself.
		changed = false
		for i := range list {
			changed = l.addDependents(list, &list[i]) || changed
		}
	}
}

// addDependents does so for one service, and reports whether that is new.
func (l *look) addDependents(list []Daemon, daemon *Daemon) bool {
	if daemon.Verdict == InUse || daemon.Verdict == Needed {
		return false
	}
	var needing []string
	for _, other := range list {
		if slices.Contains(daemon.Needing, other.Name) && other.Verdict != NotNeeded {
			needing = append(needing, other.Name)
		}
	}
	if len(needing) == 0 {
		return false
	}
	users := make([]string, 0, len(needing))
	for _, name := range needing {
		users = append(users, "The service "+name)
	}
	daemon.neededBy(needing[0], users)
	return true
}

// neededBy makes a service needed by some others.
func (d *Daemon) neededBy(first string, users []string) {
	d.Answer, d.Removal = Answer{InUse, first + " needs it", append(d.Users, users...)}, nil
}

// addOutsiders makes a service needed if something that stays does not run without what goes away
// with the service, such as a task or a folder that somebody has added to systemd.
func (l *look) addOutsiders(list []Daemon, daemon *Daemon) {
	names := daemon.Removal.Names()
	units, err := l.Packages.Units(l.ctx, names)
	var needing []system.Unit
	if err == nil {
		needing, err = l.System.Needing(l.ctx, units)
	}
	files := make([]string, 0, len(needing))
	for _, unit := range needing {
		if unit.File != "" {
			files = append(files, unit.File)
		}
	}
	var owners map[string]string
	if err == nil {
		owners, err = l.Packages.Owners(l.ctx, files)
	}
	if err != nil {
		slog.Warn("cannot find out what runs only with a service of the node", "service", daemon.Name, "error", err)
		daemon.Answer, daemon.Removal = unchecked, nil
		return
	}
	var users []string
	for _, unit := range needing {
		owner := owners[unit.File]
		name, service := strings.CutSuffix(unit.Name, ".service")
		switch {
		case slices.Contains(names, owner), owner != "" && strings.HasSuffix(unit.Name, ".target"): // A target of Debian only starts what there is.
		case service && slices.ContainsFunc(list, func(other Daemon) bool { return other.Name == name }):
			daemon.Needing = append(daemon.Needing, name) // It counts if somebody needs that one.
		default:
			users = append(users, "The unit "+unit.Name)
		}
	}
	if len(users) > 0 {
		daemon.neededBy(users[0], users)
	}
}

// keepShared blocks the removal of a service if another one that somebody may need goes along.
func (l *look) keepShared(list []Daemon, daemon *Daemon) {
	if daemon.Removal == nil || daemon.Removal.Blocked != "" {
		return
	}
	for _, other := range list {
		if other.Verdict != NotNeeded && slices.ContainsFunc(daemon.Removal.Packages, func(item debian.Package) bool { return item.Name == other.Package.Name }) {
			daemon.Removal.Blocked = other.Name + " goes away with it, and somebody may need that."
			return
		}
	}
}

// guarded are packages that stay in any case, because the node, its network, its disks, or the way
// into it do not work without them.
var guarded = regexp.MustCompile(`^(linux-.*|grub.*|raspi-.*|raspberrypi-.*|rpi-.*|firmware-.*|u-boot.*|shim.*|efibootmgr|initramfs-tools.*|dracut.*|systemd.*|udev|dbus.*|polkit.*|libpam0g|libpam-(modules.*|runtime|systemd|cap)|libnss-(systemd|resolve|myhostname)|login.*|passwd|sudo.*` +
	`|openssh.*|network-manager.*|ifupdown.*|isc-dhcp.*|dhcpcd.*|wpasupplicant|iwd|connman|netplan.*|resolvconf|openresolv|iproute2|nftables|iptables.*|ufw|firewalld|bridge-utils|vlan|ethtool|usb-modeswitch.*|mobile-broadband-provider-info|ppp.*|dnsmasq.*|hostapd|wireless-.*|crda|iw|rfkill` +
	`|docker.*|containerd.*|runc|nodekeep.*|tailscale.*|apt|apt-.*|dpkg.*|debian-.*|needrestart|gnupg.*|gpg.*|ca-certificates|curl|openssl|tar|gzip|xz-utils|python3|python3\.\d+(-minimal)?|python3-minimal|perl-base|libc6` +
	`|lvm2|mdadm|cryptsetup.*|multipath-tools|open-iscsi|udisks2.*|e2fsprogs|cifs-utils|sshfs|btrfs-progs|xfsprogs|dosfstools|exfatprogs|ntfs-3g|zfs.*|parted|fdisk|util-linux.*|smartmontools|restic|git|ansible.*` +
	`|cron.*|rsync|rsyslog|logrotate|unattended-upgrades|chrony|ntpsec|auditd|apparmor.*)$`)

// stays reports whether a package must not go.
func (l *look) stays(item debian.Package) bool {
	return item.Basic || guarded.MatchString(item.Name) || slices.Contains(l.Tools, item.Name)
}

// plan finds out what goes away with a service that nobody needs. If something needs its package, the
// service is in use.
func (l *look) plan(list []Daemon, daemon *Daemon) {
	known, name := find(daemon.Name), daemon.Package.Name
	daemon.Removal = &Removal{Packages: []debian.Package{daemon.Package}, Services: []string{daemon.Name}}
	block := func(format string, args ...any) { daemon.Removal.Blocked = fault.Newf(format, args...).Error() }
	needing, err := l.needing(name)
	if err != nil {
		block("Debian cannot say what goes away with it: %s", text.Sentence(err.Error()))
		return
	}
	var users []string
	for _, other := range needing {
		item := l.packages[other]
		if other != name && item.Manual && !known.kin.MatchString(other) {
			users = append(users, "The package "+other)
		}
	}
	if len(users) > 0 {
		daemon.neededBy(users[0], users)
		return
	}
	names, err := l.companions(list, name, needing)
	if err != nil {
		block("Debian cannot say what goes away with it: %s", text.Sentence(err.Error()))
		return
	}
	daemon.Removal.Packages = daemon.Removal.Packages[:0]
	for _, other := range names {
		daemon.Removal.Packages = append(daemon.Removal.Packages, l.packages[other])
	}
	daemon.Removal.Services = l.servicesOf(list, names)
	for _, item := range daemon.Removal.Packages {
		switch {
		case !item.Whole:
			block("The package %s is not installed completely.", item.Name)
		case item.Held:
			block("Somebody has told Debian to hold the package %s, so Nodekeep leaves it alone.", item.Name)
		case l.stays(item):
			block("The package %s goes away with it, and the node needs that.", item.Name)
		case l.twice(item.Name):
			block("The package %s is installed for two kinds of processors, and Nodekeep cannot keep that.", item.Name)
		}
	}
}

// twice reports whether a package is installed for several architectures. Their files have the same
// name when they are kept.
func (l *look) twice(name string) bool { return twice(l.packages, name) }

func twice(packages map[string]debian.Package, name string) bool {
	short, _, _ := strings.Cut(name, ":")
	count := 0
	for other, item := range packages {
		if other, _, _ = strings.Cut(other, ":"); other == short && item.Whole {
			count++
		}
	}
	return count > 1
}

func (l *look) servicesOf(list []Daemon, packages []string) []string {
	var services []string
	for _, daemon := range list {
		if slices.Contains(packages, daemon.Package.Name) {
			services = append(services, daemon.Name)
		}
	}
	slices.Sort(services)
	return services
}

// companions returns the packages that go with one: those that need it, and those that have only come
// along with them. What was of no use before stays, and so does what may be of use to somebody.
func (l *look) companions(list []Daemon, name string, needing []string) ([]string, error) {
	order := func(names []string) []string {
		names = slices.DeleteFunc(slices.Clone(names), func(other string) bool { return other == name })
		slices.Sort(names)
		return append([]string{name}, slices.Compact(names)...)
	}
	idle, err := l.unneeded()
	if err != nil {
		return nil, err
	}
	var stay []string
	for range 5 { // What stays can need others, which then stay too.
		with, err := l.leftWithout(name, stay)
		if err != nil {
			return nil, err
		}
		extra := slices.DeleteFunc(slices.Clone(with), func(other string) bool { return slices.Contains(needing, other) || slices.Contains(idle, other) })
		keep := l.useful(list, extra)
		if len(keep) == 0 {
			return order(append(extra, needing...)), nil
		}
		stay = append(stay, keep...)
	}
	return order(needing), nil
}

// useful returns those of some packages that are more than a part of something that goes away.
func (l *look) useful(list []Daemon, names []string) []string {
	var keep []string
	for _, name := range names {
		if item := l.packages[name]; !item.Whole || item.Held || l.stays(item) || l.twice(name) || slices.ContainsFunc(list, func(d Daemon) bool { return d.Package.Name == name && d.Verdict != NotNeeded }) {
			keep = append(keep, name)
		}
	}
	return keep
}

// sees returns the titles of the containers that see one of some paths of the node, all of which are in /run.
func (l *look) sees(paths ...string) []string {
	var titles []string
	for _, container := range l.Containers {
		if slices.ContainsFunc(container.Folders, func(folder string) bool {
			if rest, ok := strings.CutPrefix(folder, "/var/run"); ok { // It is another name of /run.
				folder = "/run" + rest
			}
			return slices.ContainsFunc(paths, func(path string) bool {
				return host.Within(path, folder) || host.Within(folder, path)
			})
		}) {
			titles = append(titles, container.Title)
		}
	}
	slices.Sort(titles)
	return slices.Compact(titles)
}

// run returns what a program of the node says.
func (l *look) run(args ...string) (string, error) {
	output, err := l.System.Runner.Output(l.ctx, command.Command{Args: args, Timeout: 20 * time.Second})
	return string(output), err
}

// lines returns those of a file of the node that are no comments.
func (l *look) lines(name string) ([]string, error) {
	content, err := l.System.Text(name)
	var lines []string
	for line := range strings.Lines(content) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return lines, err
}
