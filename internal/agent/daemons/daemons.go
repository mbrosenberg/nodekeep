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
	"sync"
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

// The verdicts. NotNeeded is only for what Nodekeep has checked. Everything else is Unknown.
const (
	NotNeeded Verdict = iota + 1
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

// Around is what Nodekeep knows about the node besides its services.
type Around struct {
	Containers []Container
	// RemoteVolumes are the titles of volumes whose files another computer offers with NFS.
	RemoteVolumes []string
	// VPN tells that the node is in a VPN of Tailscale.
	VPN bool
	// Tools are the packages that Nodekeep uses itself.
	Tools []string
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
	// Package is empty if the service comes from none.
	Package debian.Package
	// Installed is when this version of the package has come. It is zero if nobody knows.
	Installed time.Time
	// Ports are those that others could reach.
	Ports []system.Socket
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

	mu sync.Mutex
	// asked has what apt would do, for as long as the packages are the same. It takes apt a while to
	// find out.
	asked   map[string][]string
	askedAt string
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

// List returns all services with their verdicts. Those without an answer are unknown, so an error is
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
	if l.packages, l.problem = d.Packages.Known(ctx); l.problem == nil {
		l.owners, l.problem = d.Packages.Owners(ctx, files)
	}
	if l.problem == nil {
		l.sockets, l.problem = d.System.Sockets(ctx, services)
	}
	if l.problem = cmp.Or(l.problem, around.Problem); l.problem != nil {
		slog.Warn("cannot find out who needs the services of the node", "error", l.problem)
	}
	list := make([]Daemon, 0, len(services))
	for _, service := range services {
		daemon := Daemon{Service: service, Package: l.packages[l.owners[service.File]], Ports: l.ports(service.Name)}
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
	l.askAhead(list)
	for i := range list {
		if list[i].Verdict == NotNeeded {
			l.plan(list, &list[i])
		}
	}
	l.addAllDependents(list) // The packages have told more about who needs what.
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

const (
	nobodyKnows = "Nodekeep does not know who uses it"
	notChecked  = "Nodekeep could not check who uses it"
)

// judge decides about one service, without those that need it.
func (l *look) judge(daemon Daemon) Answer {
	if why := system.NeededBySystem(daemon.Name); why != "" {
		return Answer{Verdict: Needed, Reason: why}
	}
	if l.problem != nil {
		return unknown(notChecked)
	}
	if l.connected(daemon.Name) {
		return Answer{Verdict: InUse, Reason: "Somebody is connected", Users: []string{"Somebody who is connected right now"}}
	}
	known := find(daemon.Name)
	if known == nil {
		if daemon.Package.Name == "" {
			return unknown("Somebody has added it by hand")
		}
		return unknown(nobodyKnows)
	}
	answer, err := known.judge(l)
	if err != nil {
		slog.Warn("cannot find out who needs a service of the node", "service", daemon.Name, "error", err)
		return unknown(notChecked)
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
	if daemon.Verdict != NotNeeded && daemon.Verdict != Unknown {
		return false
	}
	var needing []string
	for _, other := range list {
		if slices.Contains(daemon.Needing, other.Name) && other.State != system.Stopped && other.Verdict != NotNeeded {
			needing = append(needing, other.Name)
		}
	}
	if len(needing) == 0 {
		return false
	}
	daemon.Verdict, daemon.Reason, daemon.Removal = InUse, needing[0]+" needs it", nil
	for _, name := range needing {
		daemon.Users = append(daemon.Users, "The service "+name)
	}
	return true
}

// guarded are packages that stay in any case, because the node, its network, its disks, or the way
// into it do not work without them.
var guarded = regexp.MustCompile(`^(linux-.*|grub.*|raspi-.*|raspberrypi-.*|rpi-.*|firmware-.*|u-boot.*|shim.*|efibootmgr|initramfs-tools.*|dracut.*|systemd.*|udev|dbus.*|polkit.*|libpam0g|libpam-(modules.*|runtime|systemd|cap)|libnss-(systemd|resolve|myhostname)|login.*|passwd|sudo.*` +
	`|openssh.*|network-manager.*|ifupdown.*|isc-dhcp.*|dhcpcd.*|wpasupplicant|iwd|connman|netplan.*|resolvconf|openresolv|iproute2|nftables|iptables.*|ufw|firewalld|bridge-utils|vlan|ethtool` +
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
	needing, err := l.ask(name, false)
	if err != nil {
		block("Debian cannot say what goes away with it: %s", text.Sentence(err.Error()))
		return
	}
	var users []string
	for _, other := range needing {
		item := l.packages[other]
		if other != name && item.Manual && item.Source != daemon.Package.Source && !known.kin.MatchString(other) {
			users = append(users, "The package "+other)
		}
	}
	if len(users) > 0 {
		daemon.Answer, daemon.Removal = Answer{Verdict: InUse, Reason: users[0] + " needs it", Users: users}, nil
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
		switch i := slices.IndexFunc(list, func(other Daemon) bool { return other.Package.Name == item.Name && other.Verdict != NotNeeded }); {
		case !item.Whole:
			block("The package %s is not installed completely.", item.Name)
		case item.Held:
			block("Somebody has told Debian to hold the package %s, so Nodekeep leaves it alone.", item.Name)
		case l.stays(item):
			block("The package %s goes away with it, and the node needs that.", item.Name)
		case i >= 0:
			block("%s goes away with it, and somebody may need that.", list[i].Name)
		}
	}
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
	idle, err := l.ask("", false)
	if err != nil {
		return nil, err
	}
	var stay []string
	for range 5 { // What stays can need others, which then stay too.
		with, err := l.ask(name, true, stay...)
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
		if item := l.packages[name]; !item.Whole || item.Held || l.stays(item) || slices.ContainsFunc(list, func(d Daemon) bool { return d.Package.Name == name && d.Verdict != NotNeeded }) {
			keep = append(keep, name)
		}
	}
	return keep
}

// ask returns the packages that apt would remove with one, or without a name those of no use.
func (l *look) ask(name string, unused bool, stay ...string) ([]string, error) {
	at := l.stamp()
	key := strings.Join(append([]string{name, map[bool]string{true: "unused"}[unused]}, stay...), " ")
	if names, ok := l.remembered(at, key); ok {
		return names, nil
	}
	var names []string
	var err error
	switch {
	case name == "":
		names, err = l.Packages.Unneeded(l.ctx)
	case unused:
		names, err = l.Packages.LeftWithout(l.ctx, name, stay)
	default:
		var gone []debian.Upgrade
		gone, err = l.Packages.RemovedWith(l.ctx, []string{name})
		for _, item := range gone {
			names = append(names, item.Package)
		}
	}
	if err != nil {
		return nil, err
	}
	for _, other := range names {
		if _, ok := l.packages[other]; !ok {
			return nil, errors.New("the packages have changed in the meantime")
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if at != "" && at == l.askedAt && at == l.stamp() {
		l.asked[key] = names
	}
	return names, nil
}

// remembered returns an answer of apt, if the packages are the same since.
func (l *look) remembered(at, key string) ([]string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if at == "" || at != l.askedAt {
		l.asked, l.askedAt = map[string][]string{}, at
	}
	names, ok := l.asked[key]
	return names, ok
}

// askAhead asks apt about several services at the same time, because each answer takes a small
// computer seconds. What it finds out is remembered.
func (l *look) askAhead(list []Daemon) {
	if l.stamp() == "" {
		return
	}
	var names []string
	for _, daemon := range list {
		if daemon.Verdict == NotNeeded && !slices.Contains(names, daemon.Package.Name) {
			names = append(names, daemon.Package.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	_, _ = l.ask("", false) // Each of them asks for this. Whoever needs an answer gets the error again.
	var wait sync.WaitGroup
	free := make(chan struct{}, 3)
	for _, name := range names {
		free <- struct{}{}
		wait.Go(func() {
			defer func() { <-free }()
			if needing, err := l.ask(name, false); err == nil {
				_, _ = l.companions(list, name, needing)
			}
		})
	}
	wait.Wait()
}

// stamp is another one as soon as a package has come, or gone. It is empty if nobody knows.
func (d *Daemons) stamp() string {
	var stamp string
	for _, name := range []string{"/var/lib/dpkg/status", "/var/lib/apt/extended_states"} {
		info, err := os.Stat(filepath.Join(d.System.Root, name))
		if err != nil {
			return ""
		}
		stamp += info.ModTime().String()
	}
	return stamp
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
