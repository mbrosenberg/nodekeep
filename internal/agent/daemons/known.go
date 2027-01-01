package daemons

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// program is a program of Debian that Nodekeep knows.
type program struct {
	services *regexp.Regexp
	purpose  string
	about    string
	// kin matches packages that are of no use without this program, also if somebody has asked for
	// them.
	kin *regexp.Regexp
	// settings are the folders with what the program and its users have stored. What dpkg knows of is
	// in the package.
	settings []string
	// fixed is the answer for a program that does its work without anybody who asks it. It holds
	// whatever else there is on the node.
	fixed Answer
	// judge finds out who needs it. It is nil if fixed or system.NeededBySystem says that.
	judge func(*look) (Answer, error)
}

// find returns the program that a service belongs to, or nil.
func find(service string) *program {
	i := slices.IndexFunc(programs, func(p program) bool { return p.services.MatchString(service) })
	if i < 0 {
		return nil
	}
	return &programs[i]
}

// nothing matches no package.
var nothing = regexp.MustCompile(`^$`)

// programs are filled by init, because their checks look for the services of others.
var programs []program

func init() {
	is := func(names string) *regexp.Regexp { return regexp.MustCompile(`^(` + names + `)$`) }
	simple := func(names, purpose, about string, judge func(*look) (Answer, error)) program {
		return program{services: is(names), purpose: purpose, about: about, kin: nothing, judge: judge}
	}
	steady := func(names, purpose, about, reason, user string) program {
		return program{services: is(names), purpose: purpose, about: about, kin: nothing, fixed: Answer{InUse, reason, []string{user}}}
	}
	basic := func(names, purpose, about string) program { return simple(names, purpose, about, nil) }
	sambaSettings := []string{"/etc/samba", "/var/lib/samba"}
	nfsPackages, nfsSettings := is(`rpcbind|nfs-common|nfs-kernel-server`), []string{"/etc/exports.d", "/etc/nfs.conf.d"}
	programs = []program{
		basic(`ssh|sshd`, "Lets you sign in from another computer", "OpenSSH. If Nodekeep does not work, you still get into the node with it."),
		basic(`docker`, "Runs the apps", "Docker. Each app, and most of Nodekeep, runs in its containers."),
		basic(`containerd`, "Runs the containers for Docker", "containerd. Docker starts the containers with it."),
		basic(`nodekeep-agent`, "Does the work of Nodekeep", "The part of Nodekeep that changes the node."),
		basic(`systemd-timesyncd|chrony|ntpsec`, "Keeps the clock right", "With a wrong clock, certificates and sign-ins fail."),
		basic(`dbus|dbus-broker`, "Lets programs talk to each other", "D-Bus. Many parts of Debian ask each other for something with it."),
		basic(`NetworkManager|networking|systemd-networkd|dhcpcd`, "Connects the node to the network", "Without it, nobody reaches the node."),
		{
			services: is(`smbd|nmbd|samba-ad-dc`), purpose: "Shares folders with other devices",
			about: "Samba. It shares folders of this node with other devices at home.",
			kin:   is(`samba.*|winbind|wsdd.*`), settings: sambaSettings, judge: (*look).samba,
		},
		{
			services: is(`winbind`), purpose: "Knows the names and users of Windows networks",
			about: "winbind, a part of Samba. With it, this node finds computers by their Windows names, and lets the users of a domain sign in.",
			kin:   is(`samba.*|wsdd.*`), settings: sambaSettings, judge: (*look).windows,
		},
		{
			services: is(`rpcbind`), purpose: "Tells others where NFS waits",
			about: "rpcbind. NFS lets computers share folders, and asks this program on which ports its parts wait.",
			kin:   nfsPackages, settings: nfsSettings, judge: (*look).nfs,
		},
		{
			services: is(`nfs-blkmap|nfs-idmapd|nfs-mountd|rpc-statd|rpc-gssd|rpc-svcgssd`), purpose: "A part of NFS",
			about: "A part of NFS, with which computers share folders.",
			kin:   nfsPackages, settings: nfsSettings, judge: (*look).nfs,
		},
		{
			services: is(`cups|cups-browsed`), purpose: "Prints for this node and others",
			about: "CUPS. It passes what somebody prints to the printers.",
			kin:   is(`cups.*|printer-driver-.*|task-print-server|libcups.*`), settings: []string{"/etc/cups"},
			judge: (*look).printing,
		},
		{
			services: is(`bluetooth|hciuart|bthelper@.*`), purpose: "Talks to Bluetooth devices",
			about: "BlueZ. It connects the node with devices over Bluetooth, such as sensors and speakers.",
			kin:   is(`bluez.*|bluetooth|pi-bluetooth`), settings: []string{"/etc/bluetooth", "/var/lib/bluetooth"},
			judge: (*look).bluetooth,
		},
		{
			services: is(`ModemManager`), purpose: "Connects over mobile networks",
			about: "ModemManager. It connects the node with the internet over a modem for mobile networks.",
			kin:   nothing, judge: (*look).modem,
		},
		{
			services: is(`triggerhappy`), purpose: "Starts something when a key is pressed",
			about: "triggerhappy. It starts commands when somebody presses a key of the node, such as the one for its power.",
			kin:   nothing, settings: []string{"/etc/triggerhappy"}, judge: (*look).keys,
		},
		simple(`avahi-daemon`, "Finds devices by names such as node.local", "Avahi. Devices at home find the node and its services by names that end in .local, and the node finds them.", (*look).names),
		simple(`cron|crond|anacron`, "Starts tasks at fixed times", "cron. It starts tasks of Debian and of the users of the node at fixed times. The jobs of Nodekeep do not need it.", (*look).tasks),
		simple(`tailscaled`, "Connects the node to your VPN", "Tailscale. Your devices reach the node through it from everywhere.", func(l *look) (Answer, error) {
			if l.VPN {
				return Answer{InUse, "The VPN needs it", []string{"The VPN"}}, nil
			}
			return unknown("The node is in no VPN, but somebody has installed it"), nil
		}),
		steady(`unattended-upgrades`, "Installs patches of Debian by itself", "It installs patches of Debian without asking anybody.", "Debian gets patches by itself", "The patches of Debian"),
		steady(`rsyslog`, "Writes the log files in /var/log", "rsyslog. It writes what the programs of the node say into files.", "It writes the log files", "The files in /var/log"),
		steady(`auditd`, "Records who changes important files", "The audit of Linux. It records who changes important files, and which commands run with the rights of root.", "It keeps records for the hardening", "The hardening"),
		steady(`fail2ban|crowdsec.*`, "Keeps attackers out", "It blocks addresses that try many passwords.", "It keeps attackers out", "The security of the node"),
		steady(`clamav-.*|clamd|clamonacc`, "Looks for malware", "ClamAV. It compares files with the patterns of known malware.", "It looks for malware", "The security of the node"),
		steady(`usbguard`, "Lets only known USB devices in", "USBGuard. It decides which USB devices may connect to the node.", "It keeps unknown USB devices out", "The security of the node"),
		steady(`smartd|smartmontools`, "Watches the disks", "It asks the disks how they are. Nodekeep does that too, but needs the package.", "It watches the disks", "The disks"),
		steady(`qemu-guest-agent|open-vm-tools|vboxadd.*|hv-.*`, "Talks to the computer that runs this machine", "This node is a virtual machine. The computer that runs it asks this program, for example before it shuts the machine down.", "The computer that runs this machine asks it", "The computer that runs this machine"),
	}
}

// samba finds shares and people. testparm knows what holds in the end, also from other files. It
// leaves out what is as usual.
func (l *look) samba() (Answer, error) {
	config, err := l.run("testparm", "--suppress-prompt")
	if err != nil {
		return Answer{}, err
	}
	var users []string
	homes, usual, shares := false, true, "/var/lib/samba/usershares"
	for line := range strings.Lines(config) {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "["); ok {
			switch name = strings.ToLower(strings.TrimSuffix(name, "]")); name {
			case "global", "printers", "print$":
			case "homes":
				homes = true
			default:
				users = append(users, "The shared folder "+text.Clean(name))
			}
			continue
		}
		key, setting, _ := strings.Cut(line, "=")
		key, setting = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(setting)
		value := strings.ToLower(setting)
		switch {
		case (key == "include" || key == "config backend") && strings.Contains(value, "registry"):
			return unknown("Its settings are not in its file"), nil
		case key == "include" && strings.Contains(value, "%"):
			return unknown("It has other settings for each visitor"), nil
		case key == "server role" && value != "standalone server" && value != "auto", key == "security" && (value == "ads" || value == "domain"):
			users = append(users, "The domain that the node is in")
		case key == "wins support" && value == "yes":
			users = append(users, "The names of Windows computers")
		case slices.Contains([]string{"passdb backend", "private dir", "smb passwd file", "state directory"}, key):
			usual = false
			if key == "state directory" {
				shares = path.Join(setting, "usershares")
			}
		}
		if key == "usershare path" {
			shares = setting
		}
	}
	for _, share := range l.System.Files(shares + "/*") {
		users = append(users, "The shared folder "+text.Clean(path.Base(share)))
	}
	// Without accounts in the usual place, pdbedit would create an empty file for them.
	if homes && (!usual || len(l.System.Files("/var/lib/samba/private/passdb.tdb")) > 0) {
		accounts, err := l.run("pdbedit", "--list")
		if err != nil {
			return Answer{}, err
		}
		for line := range strings.Lines(accounts) {
			if name, _, ok := strings.Cut(line, ":"); ok {
				users = append(users, "The files of "+text.Clean(name))
			}
		}
	}
	printers, _, err := l.printers()
	if err != nil {
		return Answer{}, err
	}
	if len(printers) > 0 && strings.Contains(config, "[printers]") {
		users = append(users, printers...)
	}
	return used(users, "It shares "+text.Count(len(users), "thing", "things"), "Nothing is shared"), nil
}

// windows also finds the programs of the node that look up names and users with winbind.
func (l *look) windows() (Answer, error) {
	names, err := l.lines("/etc/nsswitch.conf")
	if err != nil {
		return Answer{}, err
	}
	for _, line := range names {
		if slices.ContainsFunc(strings.Fields(line), func(field string) bool { return field == "wins" || field == "winbind" }) {
			return Answer{InUse, "The node looks up names with it", []string{"The names that this node looks up"}}, nil
		}
	}
	for _, file := range l.System.Files("/etc/pam.d/*") {
		lines, err := l.lines(file)
		if err != nil {
			return Answer{}, err
		}
		if slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, "pam_winbind") }) {
			return Answer{InUse, "Users sign in with it", []string{"The sign-in of the node"}}, nil
		}
	}
	return l.samba()
}

// used is the answer for a program that is only there for some users.
func used(users []string, some, none string) Answer {
	if len(users) == 0 {
		return Answer{Verdict: NotNeeded, Reason: none}
	}
	return Answer{InUse, some, users}
}

// rpcPrograms are the numbers of programs that rpcbind always knows: itself, and the one that comes
// with the client of NFS.
var rpcPrograms = []string{"100000", "100024"}

// aboutNFS matches what somebody writes to mount or share a folder with NFS.
var aboutNFS = regexp.MustCompile(`(?i)\bnfs|\brpc(bind|info)\b|\bshowmount\b|\bexportfs\b|\bmount\b.*\s(\[[^]]+]|[\w.-]+):/`)

func (l *look) nfs() (Answer, error) {
	folders, err := l.System.NetworkFolders()
	if err != nil {
		return Answer{}, err
	}
	var users []string
	for _, folder := range folders {
		users = append(users, "The folder "+folder+" of another computer")
	}
	for _, volume := range l.RemoteVolumes {
		users = append(users, "The volume "+volume)
	}
	exports := append([]string{"/etc/exports"}, l.System.Files("/etc/exports.d/*.exports")...)
	for _, file := range exports {
		lines, err := l.lines(file)
		if err != nil {
			return Answer{}, err
		}
		for _, line := range lines {
			users = append(users, "The shared folder "+text.Clean(strings.Fields(line)[0]))
		}
	}
	for _, name := range []string{"autofs", "nis", "ypbind-mt", "ypserv", "quota", "glusterfs-server"} {
		if _, ok := l.packages[name]; ok {
			users = append(users, "The package "+name)
		}
	}
	i := slices.IndexFunc(l.services, func(s system.Service) bool { return s.Name == "rpcbind" && s.State == system.Running })
	if i >= 0 && len(users) == 0 { // Without rpcbind, nobody has told it anything.
		programs, err := l.run("rpcinfo", "-p", "127.0.0.1")
		if err != nil {
			return Answer{}, err
		}
		for line := range strings.Lines(programs) {
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[0] == "program" || slices.Contains(rpcPrograms, fields[0]) {
				continue
			}
			users = append(users, "The program "+text.Clean(fields[len(fields)-1])+" on port "+text.Clean(fields[3]))
		}
		slices.Sort(users)
		users = slices.Compact(users)
	}
	if len(users) == 0 {
		place, err := l.mentioned(aboutNFS)
		if err != nil {
			return Answer{}, err
		}
		if place != "" {
			return Answer{Unknown, place + " may use NFS", []string{place}}, nil
		}
	}
	return used(users, "NFS needs it", "Without NFS, nothing asks it"), nil
}

// printers returns the printers of the node, and whether somebody has printed.
func (l *look) printers() (printers []string, printed bool, err error) {
	for _, file := range []string{"/etc/cups/printers.conf", "/etc/cups/classes.conf"} {
		lines, err := l.lines(file)
		if err != nil {
			return nil, false, err
		}
		for _, line := range lines {
			kind, name, ok := strings.Cut(strings.Trim(line, "<>"), " ")
			if ok && strings.HasPrefix(line, "<") && slices.Contains([]string{"Printer", "DefaultPrinter", "Class", "DefaultClass"}, kind) {
				printers = append(printers, "The printer "+text.Clean(name))
			}
		}
	}
	return printers, len(l.System.Files("/var/spool/cups/c*")) > 0, nil
}

func (l *look) printing() (Answer, error) {
	printers, printed, err := l.printers()
	if err != nil {
		return Answer{}, err
	}
	apps := l.sees("/run/cups")
	switch {
	case len(printers) == 0 && len(apps) > 0:
		return Answer{InUse, apps[0] + " uses it", apps}, nil
	case len(printers) > 0:
	case printed: // A program can find printers in the network by itself.
		return unknown("Somebody has printed with it"), nil
	case slices.ContainsFunc(l.services, func(s system.Service) bool { return s.Name == "display-manager" || desktop.MatchString(s.Name) }):
		return unknown("The desktop of the node may print with it"), nil
	}
	return used(append(printers, apps...), "It prints on "+text.Count(len(printers), "printer", "printers"), "No printer is set up"), nil
}

// desktop matches the services that show the sign-in of a desktop.
var desktop = regexp.MustCompile(`^(gdm3?|lightdm|sddm|lxdm|xdm|greetd)$`)

// bluetooth looks at the adapter last, because one that somebody plugs in is not always there.
func (l *look) bluetooth() (Answer, error) {
	if paired := len(l.System.Files("/var/lib/bluetooth/*:*/*:*")); paired > 0 {
		devices := text.Count(paired, "paired device", "paired devices")
		return Answer{InUse, "It has " + devices, []string{text.Capitalize(devices)}}, nil
	}
	if apps := l.sees("/run/dbus"); len(apps) > 0 {
		return unknown(apps[0] + " may use it"), nil
	}
	off := false
	for _, service := range l.services {
		switch {
		case service.Name == "bluetooth":
			off = service.State == system.Stopped && !service.StartsWithNode
		case service.State == system.Failed && (service.Name == "hciuart" || strings.HasPrefix(service.Name, "bthelper@")):
			return unknown("The adapter of the node did not start"), nil
		}
	}
	switch {
	case len(l.System.Files("/sys/class/bluetooth/*")) == 0:
		return Answer{Verdict: NotNeeded, Reason: "This node has no Bluetooth"}, nil
	case off:
		return Answer{Verdict: NotNeeded, Reason: "Nothing uses it"}, nil
	}
	return unknown("Nothing is paired, but a program may use it"), nil
}

// mobile matches the type of a connection over a mobile network in the files of NetworkManager.
var mobile = regexp.MustCompile(`^(type\s*=\s*(gsm|cdma)|\[(gsm|cdma)\])$`)

// modem also looks for connections, because a modem for emergencies may be in a drawer.
func (l *look) modem() (Answer, error) {
	for _, folder := range []string{"/etc", "/run", "/usr/lib"} {
		for _, file := range l.System.Files(folder + "/NetworkManager/system-connections/*") {
			lines, err := l.lines(file)
			if err != nil {
				return Answer{}, err
			}
			if slices.ContainsFunc(lines, mobile.MatchString) {
				return Answer{InUse, "A mobile connection is set up", []string{"The mobile connection of the node"}}, nil
			}
		}
	}
	for _, devices := range []string{"/sys/class/net/ww*", "/sys/class/wwan/*", "/sys/class/tty/ttyUSB*", "/sys/class/tty/ttyACM*", "/sys/class/usbmisc/cdc-wdm*"} {
		if len(l.System.Files(devices)) > 0 {
			return unknown("A device of the node may be a modem"), nil
		}
	}
	return Answer{Verdict: NotNeeded, Reason: "This node has no modem"}, nil
}

func (l *look) keys() (Answer, error) {
	var users []string
	for _, file := range l.System.Files("/etc/triggerhappy/triggers.d/*.conf") {
		lines, err := l.lines(file)
		if err != nil {
			return Answer{}, err
		}
		for _, line := range lines {
			users = append(users, "The key "+text.Clean(strings.Fields(line)[0]))
		}
	}
	return used(users, "A key starts something", "No key starts anything"), nil
}

func (l *look) names() (Answer, error) {
	if apps := l.sees("/run/avahi-daemon"); len(apps) > 0 {
		return Answer{InUse, apps[0] + " uses it", apps}, nil
	}
	return unknown(nobodyKnows), nil
}

func (l *look) tasks() (Answer, error) {
	debian, own := 0, 0
	for _, pattern := range []string{"/etc/cron.d/*", "/etc/cron.hourly/*", "/etc/cron.daily/*", "/etc/cron.weekly/*", "/etc/cron.monthly/*"} {
		debian += len(slices.DeleteFunc(l.System.Files(pattern), func(name string) bool { return strings.HasPrefix(path.Base(name), ".") }))
	}
	for _, file := range l.System.Files("/var/spool/cron/crontabs/*") {
		lines, err := l.lines(file)
		if err != nil {
			return Answer{}, err
		}
		if len(lines) > 0 {
			own++
		}
	}
	var users []string
	if debian > 0 {
		users = append(users, text.Count(debian, "task", "tasks")+" of Debian")
	}
	if own > 0 {
		users = append(users, "The tasks of "+text.Count(own, "user", "users"))
	}
	if len(users) == 0 {
		return unknown("It has no task now, but a package can bring one"), nil
	}
	return Answer{InUse, users[0], users}, nil
}
