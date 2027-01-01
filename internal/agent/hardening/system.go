package hardening

import (
	"cmp"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// off returns the check that services do not run.
func off(units ...string) func(*Node, *Draft) error {
	return func(_ *Node, d *Draft) error { return d.off(units...) }
}

// timeServers are those of Debian.
const timeServers = "0.debian.pool.ntp.org 1.debian.pool.ntp.org 2.debian.pool.ntp.org 3.debian.pool.ntp.org"

var serviceRules = []Rule{
	{ID: "discovery", Group: Services, Title: "The node does not announce itself", Why: "Strangers in your Wi-Fi do not learn what runs here", Warning: "Names that end in .local do not work any more.", check: off("avahi-daemon.socket", "avahi-daemon.service")},
	{ID: "printing", Group: Services, Title: "No print server", Why: "It had serious holes, and a server does not print", check: off("cups.socket", "cups.path", "cups.service", "cups-browsed.service")},
	{ID: "sharing", Group: Services, Title: "No file sharing without an app", Why: "Everybody in your network could see the files", Warning: "Computers that use these files over the network lose them.", check: off("smbd.service", "nmbd.service", "nfs-server.service", "rpcbind.socket", "rpcbind.service", "vsftpd.service", "tftpd-hpa.service", "rsync.service")},
	{ID: "old-access", Group: Services, Title: "No old remote access", Why: "Telnet and its kind send passwords without protection", check: off("inetutils-inetd.service", "openbsd-inetd.service", "xinetd.service", "ypserv.service", "nis.service")},
	{ID: "extra-servers", Group: Services, Title: "No servers beside the containers", Why: "Apps run in containers, where they are limited", Warning: "Programs that need these servers stop working.", check: off(
		"apache2.service", "apache2.socket", "nginx.service", "named.service", "dnsmasq.service", "isc-dhcp-server.service", "isc-dhcp-server6.service", "kea-dhcp4-server.service",
		"dovecot.service", "dovecot.socket", "slapd.service", "snmpd.service", "squid.service",
	)},
	{ID: "mail", Group: Services, Title: "Mail stays on the node", Why: "Nobody can send spam through it", check: func(n *Node, d *Draft) error {
		for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
			content, _, err := n.read(table)
			if err != nil {
				return err
			}
			for line := range strings.Lines(content) {
				fields := strings.Fields(line)
				if len(fields) < 4 || fields[3] != "0A" { // It listens.
					continue
				}
				address, port, _ := strings.Cut(fields[1], ":")
				if port == "0019" && !strings.HasSuffix(address, "7F") && address != "00000000000000000000000001000000" {
					d.found("A mail server is open to the network. Let it listen on 127.0.0.1 only.")
					return nil
				}
			}
		}
		return nil
	}},
	{ID: "clients", Group: Services, Title: "No programs for old protocols", Why: "They send passwords without protection", check: func(n *Node, d *Draft) error {
		return d.without("telnet", "inetutils-telnet", "ftp", "tnftp", "rsh-client", "rsh-redone-client", "talk", "inetutils-talk", "nis", "ldap-utils")
	}},
	{ID: "time", Group: Services, Title: "The time comes from Debian", Why: "Certificates and one-time codes need the right time", check: func(n *Node, d *Draft) error {
		for _, other := range []string{"chrony", "ntpsec", "ntp", "openntpd"} {
			if n.hasPackage(other) { // Two of them would work against each other.
				return nil
			}
		}
		return cmp.Or(
			d.installed("systemd-timesyncd"),
			d.own("/etc/systemd/timesyncd.conf.d/nodekeep.conf", "[Time]", "NTP="+timeServers, "FallbackNTP="+timeServers),
			d.on("systemd-timesyncd.service"),
		)
	}},
	{ID: "cron", Group: Services, Title: "Only root plans jobs", Why: "Bad software likes to come back with a job", check: func(n *Node, d *Draft) error {
		if n.hasPackage("cron") {
			names := []string{"root"}
			for _, file := range n.glob("/var/spool/cron/crontabs/*") { // They go on.
				if name := filepath.Base(file); name != "root" {
					names = append(names, name)
				}
			}
			if !n.exists("/etc/cron.allow") {
				if err := d.write("/etc/cron.allow", strings.Join(names, "\n")+"\n", 0o600); err != nil {
					return err
				}
			}
			if err := cmp.Or(d.atMost("/etc/cron.allow", 0o640, root), d.atMost("/etc/cron.deny", 0o640, root), d.atMost("/etc/crontab", 0o600, root)); err != nil {
				return err
			}
		}
		// Other packages put jobs there, even without cron.
		for _, name := range []string{"d", "hourly", "daily", "weekly", "monthly", "yearly"} {
			if err := d.atMost("/etc/cron."+name, 0o700, root); err != nil {
				return err
			}
		}
		if n.hasPackage("at") {
			if !n.exists("/etc/at.allow") {
				if err := d.write("/etc/at.allow", "root\n", 0o640); err != nil {
					return err
				}
			}
			return cmp.Or(d.atMost("/etc/at.allow", 0o640, root, Owner{0, Any}), d.atMost("/etc/at.deny", 0o640, root))
		}
		return nil
	}},
	{ID: "file-watch", Group: Services, Title: "Find changed system files", Why: "You see it if somebody has replaced a program", Except: "It would read the whole disk each day, which wears out an SD card.", check: func(n *Node, d *Draft) error {
		if !n.hasPackage("aide") {
			d.byHand("Nodekeep does not do that yet. If you install AIDE yourself, this rule is fulfilled.")
		}
		return nil
	}},
}

var fileRules = []Rule{
	{ID: "user-files", Group: Files, Title: "Only root changes the list of users", Why: "Whoever can write it is root", check: func(n *Node, d *Draft) error {
		shadow := root
		if g, ok := n.group("shadow"); ok {
			shadow.Group = g.ID
		}
		for _, name := range []string{"/etc/passwd", "/etc/passwd-", "/etc/group", "/etc/group-", "/etc/shells"} {
			if err := d.atMost(name, 0o644, root); err != nil {
				return err
			}
		}
		for _, name := range []string{"/etc/shadow", "/etc/shadow-", "/etc/gshadow", "/etc/gshadow-"} {
			if err := d.atMost(name, 0o640, shadow, root); err != nil {
				return err
			}
		}
		return cmp.Or(d.atMost("/etc/security/opasswd", 0o600, root), d.atMost("/etc/security/opasswd.old", 0o600, root))
	}},
	{ID: "ssh-files", Group: Files, Title: "Only root reads the settings of SSH", Why: "The keys of the node stay secret", check: func(n *Node, d *Draft) error {
		for pattern, mode := range map[string]uint32{"/etc/ssh/sshd_config": 0o600, "/etc/ssh/sshd_config.d/*.conf": 0o600, "/etc/ssh/ssh_host_*_key": 0o600, "/etc/ssh/ssh_host_*_key.pub": 0o644} {
			for _, name := range n.glob(pattern) {
				if err := d.atMost(name, mode, root); err != nil {
					return err
				}
			}
		}
		slices.SortFunc(d.Changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
		return nil
	}},
	{ID: "homes", Group: Files, Title: "Home directories are private", Why: "Other accounts cannot read your files", check: func(n *Node, d *Draft) error {
		users, err := n.users()
		if err != nil {
			return err
		}
		for _, user := range users {
			if !user.Person() {
				continue
			}
			if !n.exists(user.Home) {
				d.found("%s has no home directory. Run \"mkhomedir_helper %s\", or remove the account.", user.Name, user.Name)
				continue
			}
			own := Owner{user.UID, Any}
			if err := d.atMost(user.Home, 0o750, own); err != nil {
				return err
			}
			for _, file := range n.glob(user.Home + "/.[A-Za-z0-9]*") {
				mode := uint32(0o750)
				switch name := filepath.Base(file); name {
				case ".rhosts", ".forward":
					d.found("%s lets others in or sends mail away. Remove it if you do not need it.", file)
					continue
				case ".netrc", ".bash_history":
					mode = 0o600
				case ".ssh":
					mode = 0o700
				}
				if err := d.atMost(file, mode); err != nil {
					return err
				}
			}
		}
		return nil
	}},
	{ID: "logs", Group: Files, Title: "Logs are not for everybody", Why: "They tell a lot about you and your apps", check: func(n *Node, d *Draft) error {
		return filepath.WalkDir(n.path("/var/log"), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return nil //nolint:nilerr // Something that has just gone needs no rights.
			}
			name := strings.TrimPrefix(path, n.Root)
			mode := uint32(0o640)
			switch base := filepath.Base(name); {
			case strings.HasPrefix(name, "/var/log/journal/"), base == "eipp.log.xz":
				return nil // The journal looks after its own, and apt writes the other one anew each time.
			case strings.HasPrefix(base, "wtmp"), strings.HasPrefix(base, "btmp"), strings.HasPrefix(base, "lastlog"):
				mode = 0o664
			}
			return d.atMost(name, mode)
		})
	}},
	{ID: "everyone", Group: Files, Title: "No file that everybody can change", Why: "Anybody could give root something to run", Slow: true, check: func(n *Node, d *Draft) error {
		found, err := n.look()
		if err != nil {
			return err
		}
		for _, item := range found.open {
			want := item.Rights
			if item.dir {
				want.Mode |= 0o1000 // Everybody can add files there, and remove only their own.
			} else {
				want.Mode &^= 0o002
			}
			d.add(Change{Kind: kindRights, Path: item.path, Rights: &item.Rights, Wanted: &want})
		}
		if found.moreOpen > 0 {
			d.found("%d more are like that. Fix these first, and check again.", found.moreOpen)
		}
		return nil
	}},
	{ID: "unowned", Group: Files, Title: "Each file belongs to somebody", Why: "The next new account would get those of a removed one", Slow: true, check: func(n *Node, d *Draft) error {
		found, err := n.look()
		if err != nil {
			return err
		}
		for _, item := range found.unowned {
			d.found("%s belongs to the user %d and the group %d, and one of them does not exist.", item.path, item.User, item.Group)
		}
		if found.moreUnowned > 0 {
			d.found("%d more files are like that.", found.moreUnowned)
		}
		if len(found.unowned) > 0 {
			d.found("Give them to somebody with chown, or remove them.")
		}
		return nil
	}},
}

const (
	// maxOpen and maxUnowned bound what one check finds on a disk.
	maxOpen    = 1000
	maxUnowned = 20
)

// place is a file or a directory with its rights.
type place struct {
	Rights
	path string
	dir  bool
}

// disk is what is wrong with the files of the node.
type disk struct {
	// open can be changed by everybody, and unowned belong to nobody.
	open, unowned         []place
	moreOpen, moreUnowned int
}

// look reads all disks once, for all rules about them.
func (n *Node) look() (*disk, error) {
	if n.disk != nil {
		return n.disk, nil
	}
	users, err := n.users()
	if err != nil {
		return nil, err
	}
	groups, err := n.groups()
	if err != nil {
		return nil, err
	}
	known, knownGroups := map[int]bool{}, map[int]bool{}
	for _, user := range users {
		known[user.UID] = true
	}
	for _, group := range groups {
		knownGroups[group.ID] = true
	}
	found := &disk{}
	err = n.walk(func(path string, info fs.FileInfo) {
		item := place{Rights: rightsOf(info), path: path, dir: info.IsDir()}
		if !known[item.User] || !knownGroups[item.Group] {
			if len(found.unowned) < maxUnowned {
				found.unowned = append(found.unowned, item)
			} else {
				found.moreUnowned++
			}
		}
		if item.Mode&0o002 != 0 && (item.dir && item.Mode&0o1000 == 0 || info.Mode().IsRegular()) {
			if len(found.open) < maxOpen {
				found.open = append(found.open, item)
			} else {
				found.moreOpen++
			}
		}
	})
	if err != nil {
		return nil, err
	}
	n.disk = found
	return found, nil
}

// containerData are the directories whose files belong to users inside containers.
var containerData = []string{"/var/lib/docker", "/var/lib/containerd", "/var/lib/nodekeep", "/var/lib/containers"}

// ofSystem reports whether a folder has files of the node itself, also if a container can write
// there, such as one that watches the node or backs it up.
func ofSystem(folder string) bool {
	return path.Dir(folder) == "/home" ||
		slices.ContainsFunc([]string{"/boot", "/etc", "/root", "/usr"}, func(system string) bool { return host.Within(folder, system) }) ||
		slices.ContainsFunc([]string{"/boot", "/etc", "/home", "/opt", "/root", "/srv", "/usr", "/var/lib", "/var/log"}, func(system string) bool { return host.Within(system, folder) })
}

// containerFolders returns the folders whose files belong to containers.
func (n *Node) containerFolders() ([]string, error) {
	containers, err := n.containers()
	theirs := slices.Clone(containerData)
	for _, container := range containers {
		for _, folder := range container.Folders {
			if !ofSystem(folder) {
				theirs = append(theirs, folder)
			}
		}
	}
	return theirs, err
}

// walk calls visit for each file on the disks of the node, without those of containers.
func (n *Node) walk(visit func(path string, info fs.FileInfo)) error {
	theirs, err := n.containerFolders()
	if err != nil {
		return err
	}
	content, _, err := n.read("/proc/self/mounts")
	if err != nil {
		return err
	}
	places := []string{"/"}
	for line := range strings.Lines(content) {
		if fields := strings.Fields(line); len(fields) > 2 && slices.Contains([]string{"ext4", "ext3", "xfs", "btrfs", "f2fs"}, fields[2]) && fields[1] != "/" {
			places = append(places, fields[1])
		}
	}
	for _, place := range places {
		if slices.ContainsFunc(theirs, func(folder string) bool { return host.Within(place, folder) }) {
			continue
		}
		var disk uint64
		err := filepath.WalkDir(n.path(place), func(path string, entry fs.DirEntry, err error) error {
			if n.ctx.Err() != nil {
				return n.ctx.Err()
			}
			if err != nil {
				return nil //nolint:nilerr // Files come and go meanwhile.
			}
			name := "/" + strings.TrimPrefix(strings.TrimPrefix(path, n.Root), "/")
			if slices.Contains(theirs, name) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return nil //nolint:nilerr // The same.
			}
			if stat, ok := info.Sys().(*syscall.Stat_t); ok && entry.IsDir() {
				if disk == 0 {
					disk = uint64(stat.Dev)
				} else if disk != uint64(stat.Dev) {
					return filepath.SkipDir // Another disk, or none, such as /proc.
				}
			}
			visit(name, info)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// mounted returns the check for options of a file system, if it is one of its own.
func mounted(path string, wanted ...string) func(*Node, *Draft) error {
	return func(_ *Node, d *Draft) error { return d.mounted(path, wanted...) }
}

func (d *Draft) mounted(path string, wanted ...string) error {
	kind, options, err := d.node.mount(path)
	if err != nil || kind == "" {
		return err
	}
	missing := slices.DeleteFunc(slices.Clone(wanted), func(option string) bool { return slices.Contains(options, option) })
	fstab, _, err := d.node.read("/etc/fstab")
	if err != nil {
		return err
	}
	entry := ""
	for line := range strings.Lines(fstab) {
		if fields := strings.Fields(line); len(fields) >= 4 && !strings.HasPrefix(fields[0], "#") && fields[1] == path {
			entry = strings.TrimRight(line, "\n")
		}
	}
	switch {
	case entry != "":
		fields := strings.Fields(entry)
		now := strings.Split(fields[3], ",")
		for _, option := range wanted {
			if !slices.Contains(now, option) {
				now = append(now, option)
			}
		}
		if after := strings.Join(now, ","); after != fields[3] {
			fields[3] = after
			d.add(Change{Kind: kindLine, Path: "/etc/fstab", Before: entry, After: strings.Join(fields, " ")})
		}
	case path == "/dev/shm":
		line := "tmpfs /dev/shm tmpfs defaults," + strings.Join(wanted, ",") + " 0 0"
		d.add(Change{Kind: kindLine, Path: "/etc/fstab", After: line, New: true})
	case path == "/tmp" && kind == "tmpfs":
		if err := d.own("/etc/systemd/system/tmp.mount.d/50-nodekeep.conf", "[Mount]", "Options=mode=1777,strictatime,"+strings.Join(wanted, ",")+",size=50%%,nr_inodes=1m"); err != nil {
			return err
		}
	case len(missing) > 0:
		d.byHand("/etc/fstab does not say how " + path + " is mounted. Add a line for it there, and check again.")
		return nil
	}
	if len(missing) > 0 {
		var back []string
		for _, option := range missing {
			back = append(back, strings.TrimPrefix(option, "no"))
		}
		d.do("limit what can be done in "+path, []string{"mount", "-o", "remount," + strings.Join(missing, ","), path}, []string{"mount", "-o", "remount," + strings.Join(back, ","), path})
	}
	return nil
}

// The files with the options that the kernel gets at the start of the node.
const (
	piOptions   = "/boot/firmware/cmdline.txt"
	grubOptions = "/etc/default/grub"
)

// startOptions says where the user can change the options of the kernel.
func (n *Node) startOptions() string {
	switch {
	case n.exists(piOptions):
		return piOptions
	case n.exists(grubOptions):
		return grubOptions + ", run update-grub"
	}
	return "the options of the kernel"
}

var bootRules = []Rule{
	{ID: "tmp", Group: Boot, Title: "Nothing runs from /tmp", Why: "Everybody can write there, so bad software starts there", Warning: "Installers that you start from /tmp do not run there any more.", check: func(n *Node, d *Draft) error {
		kind, _, err := n.mount("/tmp")
		if err == nil && kind == "" {
			d.found("/tmp is on the same disk as the system. Remove its entry in /etc/fstab, or unmask tmp.mount, and restart the node.")
			return nil
		}
		return cmp.Or(err, d.mounted("/tmp", "nosuid", "nodev", "noexec"))
	}},
	{ID: "shared-memory", Group: Boot, Title: "Nothing runs from the shared memory", Why: "Bad software hides there, because no file stays behind", check: mounted("/dev/shm", "nodev", "nosuid", "noexec")},
	{ID: "partitions", Group: Boot, Title: "Data disks run no programs as root", Why: "A file on them cannot become root", check: func(_ *Node, d *Draft) error {
		return cmp.Or(
			d.mounted("/home", "nodev", "nosuid"), d.mounted("/var", "nodev", "nosuid"), d.mounted("/var/tmp", "nodev", "nosuid", "noexec"),
			d.mounted("/var/log", "nodev", "nosuid", "noexec"), d.mounted("/var/log/audit", "nodev", "nosuid", "noexec"),
		)
	}},
	{ID: "file-systems", Group: Boot, Title: "No rare file systems", Why: "A bad stick cannot attack them", check: modules("cramfs", "freevxfs", "hfs", "hfsplus", "jffs2")},
	{ID: "firewire", Group: Boot, Title: "No FireWire", Why: "Such a device can read the whole memory", check: modules("firewire-core")},
	{
		ID: "usb-disks", Group: Boot, Title: "No USB disks", Why: "Nobody can carry data away on a stick",
		Except: "Apps or backups use a USB disk, and the node itself may start from one.", Warning: "A node that starts from a USB disk does not start any more.",
		check: func(n *Node, d *Draft) error {
			err := modules("usb-storage")(n, d)
			if d.Restart && len(d.Changes) > 0 {
				d.Blocked, d.Restart = "The node uses a USB disk right now.", false
			}
			return err
		},
	},
	{ID: "automount", Group: Boot, Title: "Nothing opens a disk by itself", Why: "Nobody can start something with a stick", check: off("autofs.service", "udisks2.service")},
	{ID: "apparmor", Group: Boot, Title: "AppArmor limits programs", Why: "A program that was broken into does not get further", check: func(n *Node, d *Draft) error {
		if n.isContainer() {
			d.impossible("This node is a container. AppArmor belongs to its host.")
			return nil
		}
		if err := d.installed("apparmor", "apparmor-utils"); err != nil {
			return err
		}
		enabled, known, err := n.read("/sys/module/apparmor/parameters/enabled")
		if err != nil {
			return err
		}
		if strings.TrimSpace(enabled) == "Y" {
			return d.on("apparmor.service")
		}
		const options = "apparmor=1 security=apparmor"
		switch content, isPi, err := n.read(piOptions); {
		case err != nil:
			return err
		case !known:
			d.impossible("The kernel of this node has no AppArmor.")
		case isPi:
			d.Restart = true
			if !strings.Contains(content, options) {
				before, _, _ := strings.Cut(content, "\n")
				d.add(Change{Kind: kindLine, Path: piOptions, Before: before, After: strings.TrimSpace(before) + " " + options})
			}
		case n.exists(grubOptions):
			d.Restart = true
			return d.own("/etc/default/grub.d/nodekeep-apparmor.cfg", fmt.Sprintf(`GRUB_CMDLINE_LINUX="$GRUB_CMDLINE_LINUX %s"`, options))
		default:
			d.byHand(fmt.Sprintf("Nodekeep does not know how this node starts. Add %q to the options of the kernel, and restart the node.", options))
		}
		return nil
	}},
	{ID: "boot-files", Group: Boot, Title: "Only root reads how the node starts", Why: "Nobody learns a password from there", check: func(_ *Node, d *Draft) error {
		return cmp.Or(d.atMost("/boot/grub/grub.cfg", 0o600, root), d.atMost("/boot/grub/user.cfg", 0o600, root))
	}},
	{ID: "boot-password", Group: Boot, Title: "A password for the start of the node", Why: "Nobody can start another system at the device itself", Except: "A Raspberry Pi has no such password, and whoever holds the device can take its disk anyway.", check: func(n *Node, d *Draft) error {
		content, hasGrub, err := n.read("/boot/grub/grub.cfg")
		switch {
		case err != nil:
			return err
		case !hasGrub:
			d.impossible("This node starts without GRUB, which would ask for the password.")
		case !strings.Contains(content, "password_pbkdf2"):
			d.Blocked = "Nodekeep does not set it, because the node would then not restart by itself."
		}
		return nil
	}},
}

// ContainerRule is the rule that depends on the containers alone. They change more often than the
// rest of the node.
const ContainerRule = "docker-power"

// AboutContainers returns what the rule for containers finds in some.
func AboutContainers(containers []Container) Finding {
	rule, _ := Find(ContainerRule)
	return Finding{Rule: rule, Details: powersOf(containers)}
}

func powersOf(containers []Container) []string {
	var details []string
	for _, container := range containers {
		for _, problem := range container.Problems {
			details = append(details, fmt.Sprintf("%s: %s. Change its compose.yaml.", container.Name, problem))
		}
	}
	return details
}

var dockerRules = []Rule{
	{ID: "docker-restart", Group: Docker, Title: "Containers go on while Docker restarts", Why: "A patch of Docker does not stop your apps", check: func(_ *Node, d *Draft) error { return d.docker(liveRestore, true) }},
	{ID: "docker-rights", Group: Docker, Title: "Programs in containers get no more rights", Why: "Someone who breaks into an app does not become root in it", Warning: "It holds for each container once it is made again. A few images that use sudo do not start with it.", check: func(_ *Node, d *Draft) error { return d.docker("no-new-privileges", true) }},
	{ID: "docker-logs", Group: Docker, Title: "Logs of containers have a limit", Why: "An app cannot fill the disk with messages", Warning: "It holds for each container once it is made again.", check: func(n *Node, d *Draft) error {
		keys, err := n.dockerKeys()
		if err != nil || keys["log-driver"] != nil || keys["log-opts"] != nil {
			return err // Somebody has chosen something else.
		}
		return d.docker("log-driver", "local")
	}},
	{ID: "docker-network", Group: Docker, Title: "Docker is not in the network", Why: "Docker access is root access", check: func(n *Node, d *Draft) error {
		keys, err := n.dockerKeys()
		if err != nil {
			return err
		}
		if strings.Contains(string(keys["hosts"]), "tcp://") {
			d.found("%s opens Docker to the network. Remove \"tcp://\" from its hosts.", dockerConfig)
		}
		for _, file := range append(n.glob("/etc/systemd/system/docker.service"), n.glob("/etc/systemd/system/docker.service.d/*.conf")...) {
			content, _, err := n.read(file)
			if err != nil {
				return err
			}
			if strings.Contains(content, "tcp://") {
				d.found("%s opens Docker to the network. Remove \"tcp://\" from it.", file)
			}
		}
		return nil
	}},
	{ID: "docker-group", Group: Docker, Title: "Nobody uses Docker without sudo", Why: "Whoever can start a container can become root without a password", Warning: "Who works with Docker on the console has to use sudo.", check: func(n *Node, d *Draft) error {
		if g, ok := n.group("docker"); ok {
			for _, name := range g.Members {
				d.do("take "+name+" out of the group docker", []string{"gpasswd", "--delete", name, "docker"}, []string{"gpasswd", "--add", name, "docker"})
			}
		}
		return nil
	}},
	{ID: "docker-files", Group: Docker, Title: "Only root changes the settings of Docker", Why: "Whoever can write them is root", check: func(n *Node, d *Draft) error {
		engine := root
		if g, ok := n.group("docker"); ok {
			engine.Group = g.ID
		}
		return cmp.Or(
			d.atMost("/etc/docker", 0o755, root), d.atMost(dockerConfig, 0o644, root), d.atMost("/run/docker.sock", 0o660, engine, root), d.atMost("/run/containerd/containerd.sock", 0o660, root),
			d.atMost("/usr/lib/systemd/system/docker.service", 0o644, root), d.atMost("/usr/lib/systemd/system/docker.socket", 0o644, root), d.atMost("/etc/docker/certs.d", 0o755, root),
		)
	}},
	{ID: ContainerRule, Group: Docker, Title: "No container can harm the node or the others", Why: "Someone who breaks into an app does not get further", check: func(n *Node, d *Draft) error {
		containers, err := n.containers()
		d.Details = powersOf(containers)
		return err
	}},
}
