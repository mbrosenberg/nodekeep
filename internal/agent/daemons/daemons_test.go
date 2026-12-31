package daemons

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
	ran     []string
}

func (n *node) Output(_ context.Context, c command.Command) ([]byte, error) {
	line := strings.Join(c.Args, " ")
	n.ran = append(n.ran, line)
	if n.fails[c.Args[0]] {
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
		for name, more := range n.units {
			fmt.Fprintf(&text, "Id=%s.service\nType=notify\nLoadState=loaded\nUnitFileState=enabled\nActiveState=active\nFragmentPath=/usr/lib/systemd/system/%s.service\n%s\n\n", name, name, more)
		}
	case strings.HasPrefix(line, "dpkg-query --search"):
		for name, owner := range n.owners {
			fmt.Fprintf(&text, "%s: /usr/lib/systemd/system/%s.service\n", owner, name)
		}
	case strings.HasPrefix(line, "dpkg-query --show"):
		for name, fields := range n.packages {
			if fields == "" {
				fields = "installed install 100 no optional"
			}
			f := strings.Fields(fields)
			fmt.Fprintf(&text, "%s\t%s\t%s\t1.0-1\t%s\t%s\t%s\tno\t%s\n", f[0], f[1], name, name, f[2], f[3], f[4])
		}
	case line == "apt-mark showmanual":
		return []byte(n.manual), nil
	case strings.HasPrefix(line, "apt-get --simulate "):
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
		{title: "a domain", service: "winbind", pkg: "winbind", answers: map[string]string{"testparm": "[global]\n\tsecurity = ADS\n"}, want: InUse},
		{title: "settings in the registry", service: "smbd", pkg: "samba", answers: map[string]string{"testparm": "[global]\n\tinclude = registry\n"}, want: Unknown},
		{title: "broken settings", service: "smbd", pkg: "samba", fails: "testparm", want: Unknown, reason: notChecked},
		{title: "no NFS", service: "rpcbind", pkg: "rpcbind", answers: map[string]string{"rpcinfo": "   program vers proto   port  service\n    100000    4   tcp    111  portmapper\n    100024    1   udp  55555  status\n"}, want: NotNeeded, reason: "Without NFS, nothing asks it"},
		{title: "a program that rpcbind knows", service: "rpcbind", pkg: "rpcbind", answers: map[string]string{"rpcinfo": "    100005    1   udp  20048  mountd\n"}, want: InUse, user: "The program mountd on port 20048"},
		{title: "a folder of another computer", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/fstab": "nas:/films /mnt/films nfs defaults,noauto 0 0\n"}, want: InUse, user: "The folder /mnt/films of another computer"},
		{title: "a mounted folder of another computer", service: "nfs-blkmap", pkg: "nfs-common", files: map[string]string{"/proc/self/mounts": "nas:/films /mnt/films nfs4 rw 0 0\n"}, want: InUse},
		{title: "a mount unit", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/systemd/system/mnt-films.mount": "[Mount]\nWhat=nas:/films\nWhere=/mnt/films\nType=nfs\n"}, want: InUse},
		{title: "a volume on another computer", service: "rpcbind", pkg: "rpcbind", around: Around{RemoteVolumes: []string{"films"}}, want: InUse, user: "The volume films"},
		{title: "a folder for others", service: "rpcbind", pkg: "rpcbind", files: map[string]string{"/etc/exports": "# Nothing\n/srv/films *(ro)\n"}, want: InUse, user: "The shared folder /srv/films"},
		{title: "no printer", service: "cups", pkg: "cups-daemon", want: NotNeeded, reason: "No printer is set up"},
		{title: "a printer", service: "cups", pkg: "cups-daemon", files: map[string]string{"/etc/cups/printers.conf": "<DefaultPrinter Office>\nInfo x\n</DefaultPrinter>\n"}, want: InUse, user: "The printer Office"},
		{title: "a print from long ago", service: "cups", pkg: "cups-daemon", files: map[string]string{"/var/spool/cups/c00001": ""}, want: Unknown},
		{title: "an app that prints", service: "cups", pkg: "cups-daemon", around: Around{Containers: []Container{{"The app Notes", []string{"/var/run/cups/cups.sock"}}}}, want: InUse, reason: "The app Notes uses it", user: "The app Notes"},
		{title: "no Bluetooth", service: "bluetooth", pkg: "bluez", want: NotNeeded, reason: "This node has no Bluetooth"},
		{title: "Bluetooth that nobody seems to use", service: "bluetooth", pkg: "bluez", files: map[string]string{"/sys/class/bluetooth/hci0": ""}, want: Unknown},
		{title: "a paired device", service: "bluetooth", pkg: "bluez", files: map[string]string{"/sys/class/bluetooth/hci0": "", "/var/lib/bluetooth/00:00:5E:00:53:01/00:00:5E:00:53:02/info": ""}, want: InUse, user: "1 paired device"},
		{title: "an app with D-Bus", service: "bluetooth", pkg: "bluez", files: map[string]string{"/sys/class/bluetooth/hci0": ""}, around: Around{Containers: []Container{{"The app Home", []string{"/run/dbus"}}}}, want: Unknown, reason: "The app Home may use it"},
		{title: "no modem", service: "ModemManager", pkg: "modemmanager", want: NotNeeded},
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
		{title: "a node of which Docker says nothing", service: "cups", pkg: "cups-daemon", around: Around{Problem: errors.New("no answer")}, want: Unknown, reason: notChecked},
		{title: "dpkg does not answer", service: "cups", pkg: "cups-daemon", fails: "dpkg-query", want: Unknown, reason: notChecked},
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
	if got := one(t, d, Around{}, "cups"); got.Verdict != NotNeeded {
		t.Errorf("a stopped service needs it, but the verdict is %v", got.Verdict)
	}
	n.units["example"] = ""
	if got := one(t, d, Around{}, "cups"); got.Verdict != InUse || got.Reason != "example needs it" || got.Removal != nil {
		t.Errorf("verdict = %v, %q", got.Verdict, got.Reason)
	}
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

// TestAskOnce asks apt only again after the packages have changed.
func TestAskOnce(t *testing.T) {
	n, d := newNode(t, "smbd", "samba")
	asked := func() int {
		n.ran = nil
		one(t, d, Around{}, "smbd")
		return len(slices.DeleteFunc(n.ran, func(line string) bool { return !strings.HasPrefix(line, "apt-get ") }))
	}
	if asked() == 0 || asked() == 0 {
		t.Error("without a sign of when the packages have changed, apt has to be asked each time")
	}
	n.write(d, "/var/lib/dpkg/status", "1")
	n.write(d, "/var/lib/apt/extended_states", "1")
	if asked() == 0 || asked() != 0 {
		t.Error("apt is not asked once")
	}
	if err := os.Chtimes(filepath.Join(d.System.Root, "/var/lib/dpkg/status"), d.System.Started(), d.System.Started().AddDate(2000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if asked() == 0 {
		t.Error("apt is not asked again")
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
