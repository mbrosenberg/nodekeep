package daemons

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
)

// node answers the programs that the analysis runs.
type node struct {
	command.Runner
	t *testing.T
	// units are the lines of "systemctl show" about the services, by name.
	units map[string]string
	// owners are the packages of the services, and packages the fields of dpkg-query about them.
	owners, packages map[string]string
	manual           string
	// removed is what apt would remove, by its arguments.
	removed map[string]string
	answers map[string]string
	fails   map[string]bool
	// unitOwners are the packages of units that are no services.
	unitOwners map[string]string
	// brings are the units of a package next to its services, and needing what systemd says about
	// units that are no services.
	brings, needing map[string]string
	// wait keeps apt from answering until it is closed.
	wait chan struct{}
	mu   sync.Mutex
	ran  []string
}

func (n *node) Output(_ context.Context, c command.Command) ([]byte, error) {
	line := strings.TrimPrefix(strings.Join(c.Args, " "), "nice ionice --class idle ")
	n.mu.Lock() // apt also works for somebody who does not wait any more.
	defer n.mu.Unlock()
	n.ran = append(n.ran, line)
	if n.fails[strings.Fields(line)[0]] || n.fails[strings.Join(c.Args[:min(2, len(c.Args))], " ")] {
		return nil, errors.New(c.Args[0] + " has failed")
	}
	var text strings.Builder
	switch {
	case strings.HasPrefix(line, "systemctl list-unit-files"):
		var files []string
		for name := range n.units {
			files = append(files, `{"unit_file":"`+name+`.service"}`)
		}
		return []byte("[" + strings.Join(files, ",") + "]"), nil
	case strings.HasPrefix(line, "systemctl show"):
		for name, more := range n.needing {
			if slices.Contains(c.Args, name) {
				fmt.Fprintf(&text, "Id=%s\n%s\n\n", name, more)
			}
		}
		for name, more := range n.units {
			if !slices.Contains(c.Args, "*.service") && !slices.Contains(c.Args, name+".service") {
				continue
			}
			fmt.Fprintf(&text, "Id=%s.service\nType=notify\nLoadState=loaded\nUnitFileState=enabled\nActiveState=active\nFragmentPath=/usr/lib/systemd/system/%s.service\n%s\n\n", name, name, more)
		}
	case strings.HasPrefix(line, "dpkg-query --search"):
		for name, owner := range n.owners {
			fmt.Fprintf(&text, "%s: /usr/lib/systemd/system/%s.service\n", owner, name)
		}
		for name, owner := range n.unitOwners {
			fmt.Fprintf(&text, "%s: /usr/lib/systemd/system/%s\n", owner, name)
		}
	case strings.HasPrefix(line, "dpkg-query --listfiles"):
		for _, name := range c.Args[2:] {
			for service, owner := range n.owners {
				if owner == name {
					fmt.Fprintf(&text, "/usr/lib/systemd/system/%s.service\n", service)
				}
			}
			for unit := range strings.FieldsSeq(n.brings[name]) {
				fmt.Fprintf(&text, "/usr/lib/systemd/system/%s\n", unit)
			}
		}
	case strings.HasPrefix(line, "dpkg-query --show"):
		for name, fields := range n.packages {
			if fields == "" {
				fields = "installed install 100 no optional"
			}
			f := append(strings.Fields(fields), name) // The last one is the source, if there are six.
			fmt.Fprintf(&text, "%s\t%s\t%s\t1.0-1\t%s\t%s\t%s\tno\t%s\n", f[0], f[1], name, f[5], f[2], f[3], f[4])
		}
	case line == "apt-mark showmanual":
		return []byte(n.manual), nil
	case strings.HasPrefix(line, "apt-get --simulate "):
		if n.wait != nil {
			n.mu.Unlock()
			<-n.wait
			n.mu.Lock()
		}
		for name := range strings.FieldsSeq(n.removed[strings.TrimPrefix(line, "apt-get --simulate ")]) {
			fmt.Fprintf(&text, "Remv %s [1.0-1]\n", name)
		}
	default:
		return []byte(n.answers[c.Args[0]]), nil
	}
	return []byte(text.String()), nil
}

// newNode returns a node with one service of a package that needs nothing else.
func newNode(t *testing.T, service, name string) (*node, *Daemons) {
	n := &node{
		t: t, units: map[string]string{service: ""}, owners: map[string]string{service: name}, packages: map[string]string{name: ""}, manual: name,
		removed: map[string]string{"remove " + name: name, "--auto-remove remove " + name: name}, answers: map[string]string{}, fails: map[string]bool{},
	}
	root := t.TempDir()
	d := &Daemons{System: &system.System{Runner: n, Root: root, Statfs: func(string) (host.Filesystem, error) { return host.Filesystem{Total: 1 << 40, Available: 1 << 39}, nil }}, Packages: debian.Packages{Runner: n}}
	n.write(d, "/proc/self/mounts", "/dev/sda1 / ext4 rw 0 0\n")
	return n, d
}

func (n *node) write(d *Daemons, name, content string) {
	n.t.Helper()
	path := filepath.Join(d.System.Root, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		n.t.Fatal(err)
	}
}

func one(t *testing.T, d *Daemons, around Around, name string) Daemon {
	t.Helper()
	list, err := d.List(t.Context(), around)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(d Daemon) bool { return d.Name == name })
	if i < 0 {
		t.Fatalf("there is no %s in %v", name, list)
	}
	return list[i]
}

func TestVerdicts(t *testing.T) {
	const samba = "[global]\n\tserver role = standalone server\n\n[homes]\n\n[printers]\n\n[print$]\n"
	for _, test := range []struct {
		title, service, pkg string
		unit                string // what else systemd says
		files               map[string]string
		answers             map[string]string
		fails               string
		around              Around
		want                Verdict
		reason, user        string
	}{
		{title: "Samba without a share", service: "smbd", pkg: "samba", answers: map[string]string{"testparm": samba}, want: NotNeeded, reason: "Nothing is shared"},
		{title: "a share", service: "smbd", pkg: "samba", answers: map[string]string{"testparm": samba + "\n[Films]\n\tpath = /srv/films\n"}, want: InUse, user: "The shared folder films"},
		{title: "a share of a user", service: "nmbd", pkg: "samba", files: map[string]string{"/var/lib/samba/usershares/music": ""}, answers: map[string]string{"testparm": samba}, want: InUse, user: "The shared folder music"},
		{title: "a user of Samba", service: "smbd", pkg: "samba", files: map[string]string{"/var/lib/samba/private/passdb.tdb": ""}, answers: map[string]string{"testparm": samba, "pdbedit": "alex:1000:\n"}, want: InUse, user: "The files of alex"},
		{title: "accounts of Samba in another place", service: "smbd", pkg: "samba", answers: map[string]string{"testparm": "[global]\n\tpassdb backend = smbpasswd:/etc/samba/smbpasswd\n\n[homes]\n", "pdbedit": "alex:1000:\n"}, want: InUse, user: "The files of alex"},
		{title: "accounts of Samba that do not answer", service: "smbd", pkg: "samba", answers: map[string]string{"testparm": "[global]\n\tprivate dir = /srv/Samba\n\n[homes]\n"}, fails: "pdbedit", want: Unchecked},
		{title: "shares of users in another folder", service: "smbd", pkg: "samba", files: map[string]string{"/srv/Shares/music": ""}, answers: map[string]string{"testparm": "[global]\n\tusershare path = /srv/Shares\n"}, want: InUse, user: "The shared folder music"},
		{title: "settings for each visitor", service: "smbd", pkg: "samba", answers: map[string]string{"testparm": "[global]\n\tinclude = /etc/samba/%U.conf\n"}, want: Unknown},
		{title: "winbind that finds names", service: "winbind", pkg: "winbind", files: map[string]string{"/etc/nsswitch.conf": "hosts: files wins dns\n"}, answers: map[string]string{"testparm": samba}, want: InUse},
		{title: "winbind that lets users sign in", service: "winbind", pkg: "winbind", files: map[string]string{"/etc/pam.d/common-auth": "auth sufficient pam_winbind.so\n"}, answers: map[string]string{"testparm": samba}, want: InUse},
		{title: "winbind that nobody asks", service: "winbind", pkg: "winbind", files: map[string]string{"/etc/nsswitch.conf": "# wins\nhosts: files dns\n"}, answers: map[string]string{"testparm": samba}, want: NotNeeded},
		{title: "a domain", service: "winbind", pkg: "winbind", answers: map[string]string{"testparm": "[global]\n\tsecurity = ADS\n"}, want: InUse},
		{title: "settings in the registry", service: "smbd", pkg: "samba", answers: map[string]string{"testparm": "[global]\n\tinclude = registry\n"}, want: Unknown},
		{title: "broken settings", service: "smbd", pkg: "samba", fails: "testparm", want: Unchecked},
		{title: "no NFS", service: "rpcbind", pkg: "rpcbind", answers: map[string]string{"rpcinfo": "   program vers proto   port  service\n    100000    4   tcp    111  portmapper\n    100024    1   udp  55555  status\n"}, want: NotNeeded, reason: "Without NFS, nothing asks it"},
		{title: "a program that rpcbind knows", service: "rpcbind", pkg: "rpcbind", answers: map[string]string{"rpcinfo": "    100005    1   udp  20048  mountd\n"}, want: InUse, user: "The program mountd on port 20048"},
		{title: "a folder of another computer", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/fstab": "nas:/films /mnt/films nfs defaults,noauto 0 0\n"}, want: InUse, user: "The folder /mnt/films of another computer"},
		{title: "a mounted folder of another computer", service: "nfs-blkmap", pkg: "nfs-common", files: map[string]string{"/proc/self/mounts": "nas:/films /mnt/films nfs4 rw 0 0\n"}, want: InUse},
		{title: "a mount unit", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/systemd/system/mnt-films.mount": "[Mount]\nWhat=nas:/films\nWhere=/mnt/films\nType=nfs\n"}, want: InUse},
		{title: "a folder without a type", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/fstab": "nas:/films /mnt/films auto noauto 0 0\n"}, want: InUse, user: "The folder /mnt/films of another computer"},
		{title: "a mount unit without a type", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/systemd/system/mnt-films.mount": "[Mount]\nWhat=[2001:db8::1]:/films\nWhere=/mnt/films\n"}, want: InUse, user: "The folder /mnt/films of another computer"},
		{title: "a folder of Windows", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/fstab": "//nas/films /mnt/films cifs noauto 0 0\n"}, want: NotNeeded},
		{title: "a task that mounts a folder", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/cron.d/copy": "0 3 * * * root mount -t nfs nas:/backup /mnt/nas\n"}, want: Unknown, reason: "The file /etc/cron.d/copy may use NFS"},
		{title: "a task whose script starts one that mounts a folder", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/var/spool/cron/crontabs/root": "0 3 * * * ~/copy.sh >/dev/null\n", "/root/copy.sh": "#!/bin/sh\n. /srv/mount.sh\n", "/srv/mount.sh": "mount nas:/backup /mnt/nas\n"}, want: Unknown, reason: "The file /srv/mount.sh may use NFS"},
		{title: "a unit that mounts a folder", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/systemd/system/copy.service": "[Service]\nType=oneshot\nExecStart=/srv/copy\n", "/srv/copy": "exec mount.nfs4 nas:/backup /mnt/nas\n"}, want: Unknown},
		{title: "a playbook that mounts a folder", service: "rpcbind", pkg: "rpcbind", around: Around{Scripts: []Script{{"The playbook Copy", "    fstype: nfs\n"}}}, want: Unknown, reason: "The playbook Copy may use NFS"},
		{title: "tasks without NFS", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/cron.d/copy": "# not with nfs\n0 3 * * * root /usr/bin/rsync /srv/films /mnt/disk && mount -t cifs //nas/x /mnt/x\n", "/usr/bin/rsync": "nfs"}, want: NotNeeded},
		{title: "a volume on another computer", service: "rpcbind", pkg: "rpcbind", around: Around{RemoteVolumes: []string{"films"}}, want: InUse, user: "The volume films"},
		{title: "a folder for others", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/exports": "# Nothing\n/srv/films *(ro)\n"}, want: InUse, user: "The shared folder /srv/films"},
		{title: "no printer", service: "cups", pkg: "cups-daemon", want: NotNeeded, reason: "No printer is set up"},
		{title: "a printer", service: "cups", pkg: "cups-daemon", files: map[string]string{"/etc/cups/printers.conf": "<DefaultPrinter Office>\nInfo x\n</DefaultPrinter>\n"}, want: InUse, user: "The printer Office"},
		{title: "a print from long ago", service: "cups", pkg: "cups-daemon", files: map[string]string{"/var/spool/cups/c00001": ""}, want: Unknown},
		{title: "an app that prints", service: "cups", pkg: "cups-daemon", around: Around{Containers: []Container{{"The app Notes", []string{"/var/run/cups/cups.sock"}}}}, want: InUse, reason: "The app Notes uses it", user: "The app Notes"},
		{title: "no Bluetooth", service: "bluetooth", pkg: "bluez", want: NotNeeded, reason: "This node has no Bluetooth"},
		{title: "Bluetooth that nobody seems to use", service: "bluetooth", pkg: "bluez", files: map[string]string{"/sys/class/bluetooth/hci0": ""}, want: Unknown},
		{title: "Bluetooth that somebody has stopped", service: "bluetooth", pkg: "bluez", unit: "ActiveState=inactive\nUnitFileState=disabled", files: map[string]string{"/sys/class/bluetooth/hci0": ""}, want: NotNeeded, reason: "Nothing uses it"},
		{title: "a paired device without an adapter", service: "bluetooth", pkg: "bluez", unit: "ActiveState=inactive\nUnitFileState=disabled", files: map[string]string{"/var/lib/bluetooth/00:00:5E:00:53:01/00:00:5E:00:53:02/info": ""}, want: InUse, user: "1 paired device"},
		{title: "an app with D-Bus without an adapter", service: "bluetooth", pkg: "bluez", around: Around{Containers: []Container{{"The app Home", []string{"/run/dbus"}}}}, want: Unknown, reason: "The app Home may use it"},
		{title: "an adapter that did not start", service: "hciuart", pkg: "pi-bluetooth", unit: "ActiveState=failed", want: Unknown, reason: "The adapter of the node did not start"},
		{title: "a paired device", service: "bluetooth", pkg: "bluez", files: map[string]string{"/sys/class/bluetooth/hci0": "", "/var/lib/bluetooth/00:00:5E:00:53:01/00:00:5E:00:53:02/info": ""}, want: InUse, user: "1 paired device"},
		{title: "an app with D-Bus", service: "bluetooth", pkg: "bluez", files: map[string]string{"/sys/class/bluetooth/hci0": ""}, around: Around{Containers: []Container{{"The app Home", []string{"/run/dbus"}}}}, want: Unknown, reason: "The app Home may use it"},
		{title: "no modem", service: "ModemManager", pkg: "modemmanager", want: NotNeeded},
		{title: "a modem in a drawer", service: "ModemManager", pkg: "modemmanager", files: map[string]string{"/etc/NetworkManager/system-connections/spare.nmconnection": "[connection]\nid=spare\ntype=gsm\n"}, want: InUse, reason: "A mobile connection is set up"},
		{title: "a connection without a modem", service: "ModemManager", pkg: "modemmanager", files: map[string]string{"/etc/NetworkManager/system-connections/home.nmconnection": "[connection]\ntype=wifi\n"}, want: NotNeeded},
		{title: "perhaps a modem", service: "ModemManager", pkg: "modemmanager", files: map[string]string{"/sys/class/tty/ttyUSB0": ""}, want: Unknown},
		{title: "a key", service: "triggerhappy", pkg: "triggerhappy", files: map[string]string{"/etc/triggerhappy/triggers.d/power.conf": "KEY_POWER 1 /sbin/poweroff\n"}, want: InUse, user: "The key KEY_POWER"},
		{title: "Avahi", service: "avahi-daemon", pkg: "avahi-daemon", want: Unknown, reason: nobodyKnows},
		{title: "tasks", service: "cron", pkg: "cron", files: map[string]string{"/etc/cron.daily/dpkg": "", "/etc/cron.daily/.placeholder": "", "/var/spool/cron/crontabs/alex": "0 4 * * * true\n"}, want: InUse, reason: "1 task of Debian"},
		{title: "no tasks", service: "cron", pkg: "cron", want: Unknown},
		{title: "the VPN", service: "tailscaled", pkg: "tailscale", around: Around{VPN: true}, want: InUse},
		{title: "no VPN", service: "tailscaled", pkg: "tailscale", want: Unknown},
		{title: "a program that nobody knows", service: "example", pkg: "example", want: Unknown, reason: nobodyKnows},
		{title: "a service without a package", service: "smbd", answers: map[string]string{"testparm": samba}, want: Unknown, reason: "Somebody has added it by hand"},
		{title: "SSH", service: "ssh", pkg: "openssh-server", want: Needed, reason: "For emergencies"},
		{title: "Docker", service: "docker", pkg: "docker-ce", want: Needed, reason: "Every app"},
		{title: "a node of which Docker says nothing", service: "cups", pkg: "cups-daemon", around: Around{Problem: errors.New("no answer")}, want: Unchecked},
		{title: "dpkg does not answer", service: "cups", pkg: "cups-daemon", fails: "dpkg-query", want: Unchecked},
		{title: "ss does not answer", service: "cups", pkg: "cups-daemon", fails: "ss", want: Unchecked},
		{title: "a guard against attackers without Docker", service: "fail2ban", pkg: "fail2ban", around: Around{Problem: errors.New("no answer")}, want: InUse, reason: "It keeps attackers out"},
		{title: "a guard against attackers without dpkg", service: "crowdsec-firewall-bouncer", pkg: "crowdsec-firewall-bouncer", fails: "dpkg-query", want: InUse},
		{title: "the audit without Docker", service: "auditd", pkg: "auditd", around: Around{Problem: errors.New("no answer")}, want: InUse},
		{title: "a guard against malware", service: "clamav-daemon", pkg: "clamav-daemon", want: InUse},
		{title: "dpkg does not answer about SSH", service: "ssh", pkg: "openssh-server", fails: "dpkg-query", want: Needed},
	} {
		t.Run(test.title, func(t *testing.T) {
			n, d := newNode(t, test.service, test.pkg)
			if test.pkg == "" {
				n.owners = nil
			}
			if test.answers != nil {
				n.answers = test.answers
			}
			n.units[test.service] = test.unit
			n.fails[test.fails] = true
			for name, content := range test.files {
				n.write(d, name, content)
			}
			got := one(t, d, test.around, test.service)
			if got.Verdict != test.want || test.reason != "" && got.Reason != test.reason || got.Reason == "" {
				t.Errorf("verdict = %v, %q", got.Verdict, got.Reason)
			}
			if test.user != "" && !slices.Contains(got.Users, test.user) {
				t.Errorf("users = %q", got.Users)
			}
			if (got.Removal != nil) != (test.want == NotNeeded) {
				t.Errorf("removal = %v", got.Removal)
			}
		})
	}
}

// TestMissingFacts checks that nobody takes what Nodekeep could not find out for an answer.
func TestMissingFacts(t *testing.T) {
	const open = `tcp LISTEN 0 64 0.0.0.0:631 0.0.0.0:* users:(("cupsd",pid=702,fd=7))` + "\n"
	for fails, want := range map[string]struct {
		ports                        int
		portsUnknown, packageUnknown bool
	}{"": {1, false, false}, "ss": {0, true, false}, "dpkg-query": {1, false, true}} {
		n, d := newNode(t, "cups", "cups-daemon")
		n.write(d, "/proc/702/cgroup", "0::/system.slice/cups.service\n")
		n.answers["ss"], n.fails[fails] = open, true
		if got := one(t, d, Around{}, "cups"); len(got.Ports) != want.ports || got.PortsUnknown != want.portsUnknown || got.PackageUnknown != want.packageUnknown {
			t.Errorf("without %q: ports = %v, unknown = %v, package unknown = %v", fails, got.Ports, got.PortsUnknown, got.PackageUnknown)
		}
	}
}

// TestSockets finds out who listens, and who is connected.
func TestSockets(t *testing.T) {
	n, d := newNode(t, "cups", "cups-daemon")
	n.write(d, "/proc/702/cgroup", "0::/system.slice/cups.service\n")
	n.write(d, "/proc/703/cgroup", "0::/system.slice/docker-0a1b.scope\n")
	n.answers["ss"] = `tcp LISTEN 0 64 0.0.0.0:631 0.0.0.0:* users:(("cupsd",pid=702,fd=7))
tcp LISTEN 0 64 [::]:631 [::]:* users:(("cupsd",pid=702,fd=8))
tcp LISTEN 0 64 127.0.0.1:632 0.0.0.0:* users:(("cupsd",pid=702,fd=9))
tcp LISTEN 0 64 0.0.0.0:80 0.0.0.0:* users:(("web",pid=703,fd=7))
tcp ESTAB 0 0 192.168.1.20:40100 192.168.1.30:631 users:(("cupsd",pid=702,fd=10))
`
	got := one(t, d, Around{}, "cups")
	if want := []system.Socket{{Service: "cups", Port: 631, Protocol: "tcp"}}; !slices.Equal(got.Ports, want) || got.Verdict != NotNeeded {
		t.Errorf("ports = %v, verdict = %v", got.Ports, got.Verdict)
	}
	n.answers["ss"] += "tcp ESTAB 0 0 192.168.1.20:631 192.168.1.40:50100 users:((\"cupsd\",pid=702,fd=11))\n"
	if got := one(t, d, Around{}, "cups"); got.Verdict != InUse {
		t.Errorf("somebody is connected, but the verdict is %v", got.Verdict)
	}
}

func TestDependents(t *testing.T) {
	n, d := newNode(t, "cups", "cups-daemon")
	n.units = map[string]string{"cups": "RequiredBy=cups-browsed.service multi-user.target", "cups-browsed": "", "example": "ActiveState=inactive"}
	n.owners["cups-browsed"], n.owners["example"] = "cups-browsed", "example"
	n.packages["cups-browsed"], n.packages["example"] = "", ""
	if got := one(t, d, Around{}, "cups"); got.Verdict != NotNeeded {
		t.Errorf("only what is not needed itself needs it, but the verdict is %v: %s", got.Verdict, got.Reason)
	}
	n.units["cups"] = "BoundBy=example.service"
	// Something may start it at night, such as a timer.
	if got := one(t, d, Around{}, "cups"); got.Verdict != InUse || got.Reason != "example needs it" || got.Removal != nil {
		t.Errorf("verdict = %v, %q", got.Verdict, got.Reason)
	}
}

// TestOutsiders has units that are no services of their own, and that need what would go away.
func TestOutsiders(t *testing.T) {
	for _, test := range []struct {
		title, unit, needing, name, owner, want string
	}{
		{"a task that somebody has added", "RequiredBy=print-report.service", "Type=oneshot\nFragmentPath=/etc/systemd/system/print-report.service", "print-report.service", "", "The unit print-report.service needs it"},
		{"a folder", "BoundBy=srv-prints.mount", "FragmentPath=", "srv-prints.mount", "", "The unit srv-prints.mount needs it"},
		{"a part of the same package", "RequiredBy=cups-task.service", "Type=oneshot\nFragmentPath=/usr/lib/systemd/system/cups-task.service", "cups-task.service", "cups-daemon", ""},
		{"a target of Debian", "RequiredBy=multi-user.target", "FragmentPath=/usr/lib/systemd/system/multi-user.target", "multi-user.target", "systemd", ""},
		{"a target that somebody has added", "RequiredBy=office.target", "FragmentPath=/etc/systemd/system/office.target", "office.target", "", "The unit office.target needs it"},
	} {
		for _, socket := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, over a socket: %t", test.title, socket), func(t *testing.T) {
				n, d := newNode(t, "cups", "cups-daemon")
				n.needing = map[string]string{test.name: test.needing}
				if n.units["cups"] = test.unit; socket {
					n.units["cups"], n.brings, n.needing["cups.socket"] = "TriggeredBy=cups.socket", map[string]string{"cups-daemon": "cups.socket"}, test.unit
				}
				if name, ok := strings.CutSuffix(test.name, ".service"); ok && test.owner != "" {
					n.owners[name] = test.owner
				} else if test.owner != "" {
					n.unitOwners = map[string]string{test.name: test.owner}
				}
				got := one(t, d, Around{}, "cups")
				if test.want == "" && got.Verdict != NotNeeded || test.want != "" && (got.Verdict != InUse || got.Reason != test.want || got.Removal != nil) {
					t.Errorf("verdict = %v, %q", got.Verdict, got.Reason)
				}
			})
		}
	}
	t.Run("a service that needs the socket", func(t *testing.T) {
		n, d := newNode(t, "cups", "cups-daemon")
		n.units["example"], n.owners["example"], n.packages["example"] = "", "example", ""
		n.brings, n.needing = map[string]string{"cups-daemon": "cups.socket"}, map[string]string{"cups.socket": "RequiredBy=example.service"}
		if got := one(t, d, Around{}, "cups"); got.Verdict != InUse || got.Reason != "example needs it" {
			t.Errorf("verdict = %v, %q", got.Verdict, got.Reason)
		}
	})
	t.Run("systemd does not say who needs it", func(t *testing.T) {
		n, d := newNode(t, "cups", "cups-daemon")
		n.fails["dpkg-query --listfiles"] = true
		if got := one(t, d, Around{}, "cups"); got.Verdict != Unchecked || got.Removal != nil {
			t.Errorf("verdict = %v, %q", got.Verdict, got.Reason)
		}
	})
}

// TestRemoval finds out what goes away with a service, and what keeps it here.
func TestRemoval(t *testing.T) {
	for _, test := range []struct {
		title    string
		packages map[string]string
		manual   string
		removed  map[string]string
		services map[string]string
		want     []string
		blocked  string
		reason   string
	}{
		{
			title: "what nothing else needs goes along", packages: map[string]string{"samba-libs": "", "libldb2": "", "libold": ""},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba samba-libs libold libldb2", "autoremove": "libold"},
			want:    []string{"samba", "libldb2", "samba-libs"},
		},
		{
			title: "what the node needs stays, with what that needs", packages: map[string]string{"samba-libs": "", "polkitd": "", "libduktape": "", "basic": "installed install 100 yes optional"},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba samba-libs polkitd libduktape basic", "--auto-remove remove samba polkitd+ basic+": "samba samba-libs"},
			want:    []string{"samba", "samba-libs"},
		},
		{
			title: "what belongs to another service stays", packages: map[string]string{"example": ""}, services: map[string]string{"example": "example"},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba example", "--auto-remove remove samba example+": "samba"},
			want:    []string{"samba"},
		},
		{
			title: "somebody wants a package that needs it", packages: map[string]string{"example": ""}, manual: "samba example",
			removed: map[string]string{"remove samba": "example samba"}, reason: "The package example needs it",
		},
		{
			title: "a package of the same program goes along", packages: map[string]string{"samba-ad-dc": ""}, manual: "samba samba-ad-dc",
			removed: map[string]string{"remove samba": "samba-ad-dc samba", "--auto-remove remove samba": "samba-ad-dc samba"}, want: []string{"samba", "samba-ad-dc"},
		},
		{
			title: "a package of the node needs it", packages: map[string]string{"network-manager": ""},
			removed: map[string]string{"remove samba": "network-manager samba", "--auto-remove remove samba": "network-manager samba"},
			want:    []string{"samba", "network-manager"}, blocked: "network-manager goes away with it, and the node needs that",
		},
		{
			title: "what mounts a folder of another computer stays", packages: map[string]string{"cifs-utils": ""},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba cifs-utils", "--auto-remove remove samba cifs-utils+": "samba"},
			want:    []string{"samba"},
		},
		{
			title: "what a stick for the network needs stays", packages: map[string]string{"usb-modeswitch": "", "libmbim-utils": ""},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba usb-modeswitch libmbim-utils", "--auto-remove remove samba usb-modeswitch+": "samba libmbim-utils"},
			want:    []string{"samba", "libmbim-utils"},
		},
		{
			title: "a library for two kinds of processors stays", packages: map[string]string{"libldb2": "", "libldb2:armhf": ""},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba libldb2", "--auto-remove remove samba libldb2+": "samba"},
			want:    []string{"samba"},
		},
		{
			title: "it is there for two kinds of processors", packages: map[string]string{"samba:armhf": ""},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba"}, want: []string{"samba"}, blocked: "two kinds of processors",
		},
		{
			title: "only the settings are left for other processors", packages: map[string]string{"samba:armhf": "config-files deinstall 100 no optional"},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba"}, want: []string{"samba"},
		},
		{
			title: "somebody wants a part of the same source that needs it", packages: map[string]string{"libnss-example": "installed install 100 no optional samba"}, manual: "samba libnss-example",
			removed: map[string]string{"remove samba": "libnss-example samba"}, reason: "The package libnss-example needs it",
		},
		{
			title: "somebody holds it", packages: map[string]string{"samba": "installed hold 100 no optional"},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba"}, want: []string{"samba"}, blocked: "hold the package samba",
		},
		{
			title: "a run of dpkg was interrupted", packages: map[string]string{"samba": "half-configured install 100 no optional"},
			removed: map[string]string{"remove samba": "samba", "--auto-remove remove samba": "samba"}, want: []string{"samba"}, blocked: "not installed completely",
		},
	} {
		t.Run(test.title, func(t *testing.T) {
			n, d := newNode(t, "smbd", "samba")
			for name, fields := range test.packages {
				n.packages[name] = fields
			}
			for name, owner := range test.services {
				n.units[name], n.owners[name] = "", owner
			}
			if test.manual != "" {
				n.manual = strings.ReplaceAll(test.manual, " ", "\n")
			}
			n.removed = test.removed
			got := one(t, d, Around{}, "smbd")
			if test.reason != "" {
				if got.Verdict != InUse || got.Reason != test.reason || got.Removal != nil {
					t.Errorf("verdict = %v, %q", got.Verdict, got.Reason)
				}
				return
			}
			if got.Verdict != NotNeeded || !slices.Equal(got.Removal.Names(), test.want) || !strings.Contains(got.Removal.Blocked, test.blocked) || (got.Removal.Blocked == "") != (test.blocked == "") {
				t.Errorf("verdict = %v, removal = %+v", got.Verdict, got.Removal)
			}
		})
	}
}

// TestTooManyFiles has a task that names more files than Nodekeep reads.
func TestTooManyFiles(t *testing.T) {
	n, d := newNode(t, "rpcbind", "rpcbind")
	var text strings.Builder
	for i := range maxScripts + 1 {
		fmt.Fprintf(&text, "/srv/%d\n", i)
	}
	n.write(d, "/etc/cron.daily/copy", text.String())
	if got := one(t, d, Around{}, "rpcbind"); got.Verdict != Unchecked {
		t.Errorf("verdict = %v, %q", got.Verdict, got.Reason)
	}
}

// asked returns what somebody has asked apt since the last time.
func (n *node) asked() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	ran := slices.DeleteFunc(n.ran, func(line string) bool { return !strings.HasPrefix(line, "apt-get ") && line != "apt-mark showmanual" })
	n.ran = nil
	return ran
}

// TestAskOnce asks apt only again after the packages have changed.
func TestAskOnce(t *testing.T) {
	n, d := newNode(t, "smbd", "samba")
	asked := func() int {
		one(t, d, Around{}, "smbd")
		return len(n.asked())
	}
	if asked() == 0 || asked() == 0 {
		t.Error("without a sign of when the packages have changed, apt has to be asked each time")
	}
	// Until the first package has come along with another one, apt has not written its own file.
	n.write(d, "/var/lib/dpkg/status", "1")
	n.write(d, "/var/lib/dpkg/updates/0001", "")
	if asked() == 0 || asked() != 0 {
		t.Error("apt is not asked once")
	}
	for _, name := range []string{"status", "updates"} { // dpkg only writes the second one if the power fails.
		if err := os.Chtimes(filepath.Join(d.System.Root, "/var/lib/dpkg", name), d.System.Started(), d.System.Started().AddDate(2000, 0, 0)); err != nil {
			t.Fatal(err)
		}
		if asked() == 0 || asked() != 0 {
			t.Errorf("apt is not asked again after a change of %s", name)
		}
	}
	n.write(d, "/var/lib/apt/extended_states", "1")
	if asked() == 0 {
		t.Error("apt is not asked again after it has written its own file")
	}
}

// TestAskTogether has somebody who leaves before apt has answered, and two others who wait.
func TestAskTogether(t *testing.T) {
	n, d := newNode(t, "smbd", "samba")
	n.write(d, "/var/lib/dpkg/status", "1")
	n.wait = make(chan struct{})
	ctx, leave := context.WithCancel(t.Context())
	var list sync.WaitGroup
	list.Go(func() {
		if _, err := d.List(ctx, Around{}); !errors.Is(err, context.Canceled) {
			t.Errorf("List() = %v", err)
		}
	})
	for begun := false; !begun; time.Sleep(time.Millisecond) {
		n.mu.Lock()
		begun = slices.ContainsFunc(n.ran, func(line string) bool { return strings.HasPrefix(line, "apt-get ") })
		n.mu.Unlock()
	}
	leave()
	list.Wait()
	for range 2 {
		list.Go(func() {
			if got := one(t, d, Around{}, "smbd"); got.Verdict != NotNeeded || got.Removal.Blocked != "" {
				t.Errorf("smbd = %+v", got)
			}
		})
	}
	close(n.wait)
	list.Wait()
	questions := slices.DeleteFunc(n.asked(), func(line string) bool { return !strings.HasPrefix(line, "apt-get ") })
	all := len(questions)
	slices.Sort(questions)
	if questions = slices.Compact(questions); len(questions) != all || all != 3 {
		t.Errorf("apt has answered %d questions: %q", all, questions)
	}
}

// TestPrograms looks for programs that nobody would judge.
func TestPrograms(t *testing.T) {
	for _, item := range programs {
		names := strings.Trim(item.services.String(), "^()$")
		for name := range strings.SplitSeq(names, "|") {
			if item.judge == nil && item.fixed.Verdict == 0 && system.NeededBySystem(name) == "" {
				t.Errorf("nobody knows who needs %s", name)
			}
		}
	}
}

// TestRemoved lists what can come back, among copies of other things.
func TestRemoved(t *testing.T) {
	n, d := newNode(t, "smbd", "samba")
	n.packages["cups-daemon"] = "config-files deinstall 100 no optional"
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Removed(t.Context(), parent); err != nil || len(got) != 0 || len(n.ran) != 0 {
		t.Errorf("Removed() = %v, %v, after %q", got, err, n.ran)
	}
	for id, kept := range map[string]Kept{
		"gone": {Packages: []debian.KeptPackage{{Name: "cups-daemon"}}, Begun: true}, "again": {Packages: []debian.KeptPackage{{Name: "samba"}}, Begun: true},
		"back": {Packages: []debian.KeptPackage{{Name: "cups-daemon"}}, Begun: true, Back: true}, "kept": {Packages: []debian.KeptPackage{{Name: "cups-daemon"}}},
	} {
		if err := kept.save(filepath.Join(parent, id)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := d.Removed(t.Context(), parent); err != nil || len(got) != 1 || got[0].ID != "gone" {
		t.Errorf("Removed() = %v, %v", got, err)
	}
}

// TestSettings brings back what is missing, and leaves alone what is there.
func TestSettings(t *testing.T) {
	root, archive := t.TempDir(), filepath.Join(t.TempDir(), settingsFile)
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o600), os.Chmod(path, mode)); err != nil {
			t.Fatal(err)
		}
	}
	write("etc/samba/smb.conf", "before", 0o644)
	write("etc/samba/tls/key", "secret", 0o600)
	write("etc/samba/open/left", "x", 0o644)
	if err := errors.Join(os.Chmod(filepath.Join(root, "etc/samba/open"), 0o777), os.Symlink("/etc/passwd", filepath.Join(root, "etc/samba/link"))); err != nil { //nolint:gosec // Everybody can change it, which is the point.
		t.Fatal(err)
	}
	checksum, err := pack(archive, root, []string{"/etc/samba", "/etc/missing"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "etc/samba")); err != nil {
		t.Fatal(err)
	}
	write("etc/samba/smb.conf", "after", 0o644)
	added, err := unpack(archive, checksum, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := added.give(root); err != nil {
		t.Fatal(err)
	}
	conf, _ := os.ReadFile(filepath.Join(root, "etc/samba/smb.conf"))
	key, _ := os.ReadFile(filepath.Join(root, "etc/samba/tls/key"))
	if string(conf) != "after" || string(key) != "secret" {
		t.Errorf("smb.conf = %q, key = %q", conf, key)
	}
	if info, err := os.Stat(filepath.Join(root, "etc/samba/tls/key")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("info = %v, %v", info, err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "etc/samba"))
	if len(entries) != 2 {
		t.Errorf("a link, or what others can change, came back: %v", entries)
	}
	if again, err := unpack(archive, checksum, root); err != nil || len(again) != 0 {
		t.Errorf("a second time adds %v, %v", again, err)
	}
	if err := os.WriteFile(archive, []byte("else"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := unpack(archive, checksum, root); err == nil {
		t.Error("a damaged archive is used")
	}
}
