package system

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

const example = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8g"

// answers is a runner that gives answers by the beginning of the command.
type answers struct {
	command.Runner
	outputs map[string]string
	calls   []string
}

func (a *answers) Output(_ context.Context, c command.Command) ([]byte, error) {
	line := strings.Join(c.Args, " ")
	a.calls = append(a.calls, line)
	for start, output := range a.outputs {
		if strings.HasPrefix(line, start) {
			if output == "fail" {
				return nil, errors.New("failed")
			}
			return []byte(output), nil
		}
	}
	return nil, nil
}

func (a *answers) Stream(_ context.Context, c command.Command, yield func(string)) error {
	output, err := a.Output(context.Background(), c)
	for line := range strings.Lines(string(output)) {
		yield(strings.TrimSpace(line))
	}
	return err
}

func newSystem(t *testing.T, files, outputs map[string]string) (*System, *answers) {
	t.Helper()
	runner := &answers{outputs: outputs}
	s := &System{Root: t.TempDir(), Runner: runner}
	for name, content := range files {
		if err := s.write(name, content); err != nil {
			t.Fatal(err)
		}
	}
	return s, runner
}

func (s *System) content(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(s.path(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSetName(t *testing.T) {
	s, _ := newSystem(t, map[string]string{
		"/etc/hostname": "old\n", "/etc/hosts": "127.0.0.1 localhost\n127.0.1.1 old.example.org old nas\n192.168.1.9 printer\n", "/etc/cloud/cloud.cfg": "x",
	}, nil)
	if err := s.SetName(t.Context(), "new"); err != nil {
		t.Fatal(err)
	}
	if got, want := s.content(t, "/etc/hosts"), "127.0.0.1 localhost\n127.0.1.1 new nas\n192.168.1.9 printer\n"; got != want {
		t.Errorf("hosts = %q, want %q", got, want)
	}
	if err := errors.Join(s.write("/etc/hosts", "192.168.1.9 printer"), s.SetName(t.Context(), "new")); err != nil || s.content(t, "/etc/hosts") != "192.168.1.9 printer\n127.0.1.1 new\n" {
		t.Errorf("hosts = %q, %v", s.content(t, "/etc/hosts"), err)
	}
	if !strings.Contains(s.content(t, "/etc/cloud/cloud.cfg.d/99-nodekeep.cfg"), "preserve_hostname: true") {
		t.Error("cloud-init would set the old name again")
	}
	for name, ok := range map[string]bool{"node-1": true, "a": true, "": false, "-a": false, "a.b": false, "Node": false, "a b": false, strings.Repeat("a", 64): false} {
		if err := CheckName(name); (err == nil) != ok {
			t.Errorf("CheckName(%q) = %v", name, err)
		}
	}
}

func TestFindTimeZone(t *testing.T) {
	s, _ := newSystem(t, map[string]string{"/usr/share/zoneinfo/tzdata.zi": "# version 2026f\nL Europe/Zurich Europe/Example\nL Europe/Nowhere Europe/Lost\n"}, nil)
	for zone, want := range map[string]string{"Europe/Lisbon": "Europe/Lisbon", "Europe/Example": "Europe/Zurich", "Europe/Lost": "", "": "", "Local": "", "../../etc/passwd": ""} {
		if got, err := s.FindTimeZone(zone); got != want || (err == nil) != (want != "") {
			t.Errorf("FindTimeZone(%q) = %q, %v", zone, got, err)
		}
	}
}

func TestBoot(t *testing.T) {
	stat := "1 (my (odd) init) S 0 1 1 0 -1 4194560 1 1 1 1 1 1 1 1 20 0 1 0 "
	s, _ := newSystem(t, map[string]string{"/proc/1/stat": stat + "77 1 2\n", "/proc/sys/kernel/random/boot_id": "abc\n"}, nil)
	if got := s.Boot(); got != "abc/77" {
		t.Errorf("Boot() = %q", got)
	}
}

func TestParseKey(t *testing.T) {
	key, err := ParseKey(example + " alex@my laptop\n")
	if err != nil || key.Comment != "alex@my laptop" || key.Type != "ssh-ed25519" || !strings.HasPrefix(key.Fingerprint, "SHA256:") || len(key.Fingerprint) != 50 {
		t.Errorf("key = %+v, %v", key, err)
	}
	for _, text := range []string{
		"", "ssh-ed25519", "ssh-rsa " + strings.Fields(example)[1], "# " + example, example + "\n" + example, `command="x" ` + example,
		"-----BEGIN OPENSSH PRIVATE KEY-----", "ssh-ed25519 AAAA", "ssh-ed25519 /////w==",
	} {
		if _, err := ParseKey(text); err == nil {
			t.Errorf("ParseKey(%q) accepts it", text)
		}
	}
}

func TestKeys(t *testing.T) {
	s, _ := newSystem(t, map[string]string{
		"/etc/passwd": "root:x:0:0:root:/root:/bin/bash\ndaemon:x:1:1::/usr/sbin:/usr/sbin/nologin\nalex:x:1000:1000::/home/alex:/bin/bash\nnobody:x:65534:65534::/nonexistent:/usr/sbin/nologin\n" +
			"sync:x:4:65534:sync:/bin:/bin/sync\npostgres:x:105:105::/var/lib/postgresql:/bin/bash\n",
		"/etc/group": "sudo:x:27:sam,alex\n", "/home/alex/own": "",
	}, nil)
	users, err := s.Users()
	if err != nil || len(users) != 2 || users[1].Name != "alex" || !users[1].Admin {
		t.Fatalf("users = %+v, %v", users, err)
	}
	alex := users[1]
	if err := s.AddKey(alex, example+" laptop"); err != nil {
		t.Fatal(err)
	}
	const file = "/home/alex/.ssh/authorized_keys"
	if info, err := os.Stat(s.path(file)); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file = %v, %v", info, err)
	}
	alex, err = s.User("alex")
	if err != nil || len(alex.Keys) != 1 {
		t.Fatalf("alex = %+v, %v", alex, err)
	}
	if line, err := s.RemoveKey(alex, alex.Keys[0].Fingerprint); err != nil || line != example+" laptop" || s.content(t, file) != "" {
		t.Errorf("line = %q, %v", line, err)
	}
	if _, err := s.RemoveKey(alex, alex.Keys[0].Fingerprint); err == nil {
		t.Error("a key was removed twice")
	}

	// The SSH server also takes keys from an older file, and short ones.
	short := make([]byte, 0, 200)
	for _, item := range []string{"ssh-rsa", "\x01\x00\x01", "\x00" + strings.Repeat("\xff", 128)} {
		short = append(binary.BigEndian.AppendUint32(short, uint32(len(item))), item...)
	}
	weak := "ssh-rsa " + base64.StdEncoding.EncodeToString(short) + " old"
	if _, err := ParseKey(weak); err == nil {
		t.Error("a short key can be added")
	}
	if err := s.write(file+"2", weak+"\n"+example+"\n"); err != nil {
		t.Fatal(err)
	}
	if alex, err = s.User("alex"); err != nil || len(alex.Keys) != 2 || alex.Keys[0].Comment != "old" {
		t.Fatalf("alex = %+v, %v", alex, err)
	}
	if line, err := s.RemoveKey(alex, alex.Keys[0].Fingerprint); err != nil || line != weak || s.content(t, file+"2") != example+"\n" {
		t.Errorf("line = %q, %v", line, err)
	}

	// A user must not get at files outside of the home with a link.
	outside := s.path("/etc/secret")
	if err := errors.Join(os.WriteFile(outside, []byte("secret"), 0o600), os.Remove(s.path(file)), os.Symlink(outside, s.path(file))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.keysOf(alex, keysFile); err == nil {
		t.Error("a link leads out of the home")
	}
	if users, err := s.Users(); err != nil || len(users) != 2 || users[0].Unreadable || !users[1].Unreadable {
		t.Errorf("users = %+v, %v", users, err)
	}
	if err := errors.Join(os.RemoveAll(s.path("/home/alex/.ssh")), os.Symlink("/etc", s.path("/home/alex/.ssh"))); err != nil {
		t.Fatal(err)
	}
	if err := s.AddKey(alex, example); err == nil {
		t.Error("a key was written outside of the home")
	}
}

// Programs have accounts too, and some of them can sign in.
func TestUsersOfPrograms(t *testing.T) {
	s, _ := newSystem(t, map[string]string{
		"/etc/passwd": "sync:x:4:65534:sync:/bin:/bin/sync\npostgres:x:105:105::/var/lib/postgresql:/bin/bash\nwww-data:x:33:33::/var/www:/usr/sbin/nologin\nalex:x:1000:1000::/home/alex:\n",
		"/etc/group":  "docker:x:990:alex\n", "/var/lib/postgresql/.ssh/authorized_keys": example + "\n", "/var/www/.ssh/authorized_keys": example + "\n",
	}, nil)
	users, err := s.Users()
	if err != nil || len(users) != 2 || users[0].Name != "postgres" || users[0].Admin || len(users[0].Keys) != 1 || users[1].Name != "alex" || !users[1].Admin {
		t.Errorf("users = %+v, %v", users, err)
	}
}

func TestServices(t *testing.T) {
	const listed = `[{"unit_file":"ssh.service"},{"unit_file":"getty@.service"}]`
	const shown = "Id=ssh.service\nType=notify\nLoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMemoryCurrent=100\nStateChangeTimestamp=@1789000000\nTriggeredBy=ssh.socket\n\n" +
		"Id=ssh.service\nType=notify\nLoadState=loaded\nActiveState=active\nUnitFileState=enabled\n\n" +
		"Type=oneshot\nId=apt-daily.service\nLoadState=loaded\nActiveState=inactive\nUnitFileState=static\n\n" +
		"Type=oneshot\nId=logrotate.service\nLoadState=loaded\nActiveState=failed\nUnitFileState=static\n\n" +
		"Id=bluetooth.service\nType=dbus\nLoadState=loaded\nActiveState=inactive\nUnitFileState=disabled\nMemoryCurrent=[not set]\nStateChangeTimestamp=\n\n" +
		"Id=gone.service\nType=simple\nLoadState=not-found\nActiveState=inactive\nUnitFileState=\n"
	s, runner := newSystem(t, nil, map[string]string{"systemctl list-unit-files": listed, "systemctl show": shown})
	services, err := s.Services(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, service := range services {
		got = append(got, fmt.Sprint(service.Name, " ", service.State))
	}
	if want := []string{"logrotate 0", "ssh 2", "bluetooth 3"}; !slices.Equal(got, want) {
		t.Errorf("services = %q", got)
	}
	if strings.Contains(runner.calls[1], "getty@") {
		t.Error("a template has no state")
	}
	if err := s.StopService(t.Context(), services[1]); err != nil || runner.calls[2] != "systemctl disable --now ssh.service ssh.socket" {
		t.Errorf("calls = %q, %v", runner.calls, err)
	}
	for name, can := range map[string][2]bool{
		"ssh": {true, true}, "docker": {true, false}, "nodekeep-agent": {false, false}, "nodekeep-firewall": {false, false},
		"systemd-timesyncd": {true, false}, "systemd-journald": {false, false}, "getty@tty1": {false, false}, "dhcpcd": {true, false}, "chrony": {true, false}, "mdmonitor": {true, false}, "tailscaled": {true, false}, "netplan-wpa-wlan0": {true, false},
	} {
		if service := (Service{Name: name}); service.CanRestart() != can[0] || service.CanStop() != can[1] {
			t.Errorf("%s: %t, %t", name, service.CanRestart(), service.CanStop())
		}
	}
	// Nobody could start this one again, and something else may start it.
	if own, ok := readService(map[string]string{"Id": "own.service", "LoadState": "loaded", "ActiveState": "active", "UnitFileState": "static"}); !ok || own.CanStop() || !own.CanRestart() {
		t.Errorf("service = %+v", own)
	}
	// One that has failed would stay so, and one that does something once has ended afterwards.
	runner.calls = nil
	if err := s.StopService(t.Context(), services[0]); err != nil || runner.calls[len(runner.calls)-1] != "systemctl reset-failed logrotate.service" || services[0].CanStop() {
		t.Errorf("calls = %q, %v", runner.calls, err)
	}
	runner.outputs["systemctl show"] = "Id=logrotate.service\nType=oneshot\nLoadState=loaded\nActiveState=inactive\nUnitFileState=static\n"
	if err := s.RestartService(t.Context(), services[0]); err != nil {
		t.Errorf("RestartService() = %v", err)
	}
	for _, name := range []string{"", "--all", "*", "a b"} {
		if _, err := s.Service(t.Context(), name); err == nil {
			t.Errorf("there is a service %q", name)
		}
	}
}

func TestLog(t *testing.T) {
	s, runner := newSystem(t, nil, map[string]string{"journalctl": `{"__REALTIME_TIMESTAMP":"1789000000000000","__CURSOR":"s=1;i=9","PRIORITY":"3","SYSLOG_IDENTIFIER":"sshd","MESSAGE":"text"}
{"MESSAGE":[104,105],"PRIORITY":"6"}
{"MESSAGE":null}
{"MESSAGE":"cut
`})
	const always = "journalctl --all --no-pager --output=json --output-fields=MESSAGE,PRIORITY,SYSLOG_IDENTIFIER "
	since := time.Unix(1788000000, 5)
	var got []Entry
	if err := s.OldLog(t.Context(), LogQuery{Service: "ssh", Problems: true, Since: since}, func(e Entry) bool { got = append(got, e); return true }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Text != "text" || !got[0].Problem || got[0].Time.Unix() != 1789000000 || got[0].Cursor != "s=1;i=9" || got[1].Text != "hi" || got[1].Problem {
		t.Errorf("entries = %+v", got)
	}
	got = nil
	if err := s.OldLog(t.Context(), LogQuery{}, func(e Entry) bool { got = append(got, e); return false }); err != nil || len(got) != 1 {
		t.Errorf("it does not end after the first of %d entries, %v", len(got), err)
	}
	for _, cursor := range []string{"s=1;i=9", ""} {
		if err := s.NewLog(t.Context(), LogQuery{Since: since}, cursor, func(Entry) {}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.NewLog(t.Context(), LogQuery{Service: "--file=/etc/shadow"}, "", func(Entry) {}); err == nil {
		t.Error("an option is no service")
	}
	if want := []string{
		always + "--reverse --unit=ssh.service --priority=4 --since=@1788000000", always + "--reverse",
		always + "--follow --no-tail --after-cursor=s=1;i=9", always + "--follow --no-tail --since=@1788000000",
	}; !slices.Equal(runner.calls, want) {
		t.Errorf("calls = %q", runner.calls)
	}
}

const (
	routes    = `[{"dst":"default","gateway":"192.168.1.1","dev":"eth0","metric":600},{"dst":"default","gateway":"10.0.0.1","dev":"wlan0","metric":700}]`
	addresses = `[{"addr_info":[{"local":"169.254.1.1","prefixlen":16,"scope":"link"},{"local":"192.168.1.20","prefixlen":24,"scope":"global","dynamic":true}]}]`
)

func addressing(address, router string) Addressing {
	return Addressing{Address: netip.MustParsePrefix(address), Router: netip.MustParseAddr(router)}
}

func TestCheckAddressing(t *testing.T) {
	for address, ok := range map[string]bool{"192.168.1.21/24": true, "192.168.1.1/24": false, "192.168.1.0/24": false, "192.168.1.255/24": false, "192.168.2.5/24": false, "192.168.1.5/31": false, "fd00::1/64": false} {
		if err := addressing(address, "192.168.1.1").Check(); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestNetworkOfDebian(t *testing.T) {
	const before = "auto lo\niface lo inet loopback\n\n# The home\nallow-hotplug eth0\niface eth0 inet dhcp\n\tdns-search home\niface eth0 inet6 auto\n"
	s, runner := newSystem(t, map[string]string{"/etc/network/interfaces": before, "/etc/resolv.conf": "search home\nnameserver 192.168.1.20\nnameserver 192.168.1.1\n"},
		map[string]string{"nmcli": "fail", "ip -json -4 route": routes, "ip -json -4 address": addresses})
	network, err := s.Network(t.Context())
	if err != nil || !network.Changeable() || network.Interface != "eth0" || !network.Automatic || network.Address.String() != "192.168.1.20/24" || network.Router.String() != "192.168.1.1" {
		t.Fatalf("network = %+v, %v", network, err)
	}
	kept, err := s.Configure(t.Context(), network, addressing("192.168.1.21/24", "192.168.1.1"))
	if err != nil {
		t.Fatal(err)
	}
	fixed := strings.Replace(before, "iface eth0 inet dhcp\n", "iface eth0 inet static\n\taddress 192.168.1.21/24\n\tgateway 192.168.1.1\n\tdns-nameservers 192.168.1.1\n\tup [ -L /etc/resolv.conf ] || printf 'nameserver %s\\n' 192.168.1.1 >/etc/resolv.conf # From Nodekeep\n", 1)
	if got := s.content(t, "/etc/network/interfaces"); got != fixed {
		t.Errorf("interfaces = %q", got)
	}
	if _, err := s.Configure(t.Context(), network, Addressing{Automatic: true}); err != nil || s.content(t, "/etc/network/interfaces") != before {
		t.Errorf("interfaces = %q, %v", s.content(t, "/etc/network/interfaces"), err)
	}
	if err := s.Restore(t.Context(), "eth0", kept, true); err != nil || s.content(t, "/etc/network/interfaces") != before || !slices.Contains(runner.calls, "ifup --force eth0") {
		t.Errorf("calls = %q, %v", runner.calls, err)
	}
}

func TestNetworkOfSystemd(t *testing.T) {
	s, _ := newSystem(t, map[string]string{"/sys/class/net/eth0/ifindex": "2\n", "/run/systemd/netif/links/2": "# comment\nADMIN_STATE=configured\nOPER_STATE=routable\n",
		"/etc/resolv.conf": "nameserver 127.0.0.53\n", "/run/systemd/resolve/resolv.conf": "nameserver 9.9.9.9\n"},
		map[string]string{"nmcli": "fail", "ip -json -4 route": routes, "ip -json -4 address": addresses})
	network, err := s.Network(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	kept, err := s.Configure(t.Context(), network, addressing("192.168.1.21/24", "192.168.1.1"))
	if err != nil || !strings.Contains(s.content(t, networkdFile), "[Match]\nName=eth0\n\n[Network]\nAddress=192.168.1.21/24\nGateway=192.168.1.1\nIPv6AcceptRA=yes\nDNS=9.9.9.9\n") {
		t.Errorf("file = %q, %v", s.content(t, networkdFile), err)
	}
	if err := s.Restore(t.Context(), "eth0", kept, false); err != nil {
		t.Fatal(err)
	}
	if files, _ := filepath.Glob(s.path("/etc/systemd/network/*")); len(files) > 0 {
		t.Errorf("files = %q", files)
	}
}

func TestNetworkManager(t *testing.T) {
	s, runner := newSystem(t, nil, map[string]string{
		"nmcli --get-values GENERAL.CON-UUID": "0a1b\n", "nmcli --escape no": "auto\n\n\n\n", "ip -json -4 route": routes, "ip -json -4 address": addresses,
	})
	network, err := s.Network(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	kept, err := s.Configure(t.Context(), network, addressing("192.168.1.21/24", "192.168.1.1"))
	if err != nil {
		t.Fatal(err)
	}
	const modify = "nmcli connection modify 0a1b ipv4.method "
	if want := modify + "manual ipv4.addresses 192.168.1.21/24 ipv4.gateway 192.168.1.1 ipv4.dns 192.168.1.1"; !slices.Contains(runner.calls, want) {
		t.Errorf("calls = %q", runner.calls)
	}
	if err := s.Restore(t.Context(), "eth0", kept, false); err != nil || runner.calls[len(runner.calls)-1] != modify+"auto ipv4.addresses  ipv4.gateway  ipv4.dns " {
		t.Errorf("calls = %q, %v", runner.calls, err)
	}
}

func TestDisks(t *testing.T) {
	const listed = `{"blockdevices":[
		{"name":"sda","path":"/dev/sda","type":"disk","size":1000,"model":" Example ","tran":"sata","rota":true,"mountpoints":[null],"children":[{"name":"sda1","path":"/dev/sda1","type":"part","size":900,"mountpoints":["/data/deep","/"]}]},
		{"name":"mmcblk0","type":"disk","size":500,"mountpoints":[null]},{"name":"mmcblk0boot0","type":"disk","size":5},{"name":"loop0","type":"loop","size":5},{"name":"zram0","type":"disk","size":5}]}`
	s, _ := newSystem(t, map[string]string{"/sys/block/mmcblk0/device/life_time": "0x02 0x03\n"},
		map[string]string{"lsblk": listed, "smartctl": `{"smart_status":{"passed":false},"endurance_used":{"current_percent":7}}`, "journalctl --disk-usage": "Archived and active journals take up 1.5G in the file system.\n"})
	disks, err := s.Disks(t.Context(), everyDisk)
	if err != nil || len(disks) != 2 {
		t.Fatalf("disks = %+v, %v", disks, err)
	}
	if hard := disks[0]; hard.Title != "Hard disk" || hard.Model != "Example" || len(hard.Mounts) != 1 || hard.Mounts[0].Path != "/" || *hard.Healthy || *hard.Worn != 7 || hard.Temperature != nil {
		t.Errorf("disk = %+v", hard)
	}
	if chip := disks[1]; chip.Title != "eMMC" || *chip.Worn != 20 || !*chip.Healthy {
		t.Errorf("disk = %+v", chip)
	}
	if size, err := s.LogSize(t.Context()); err != nil || size != 3<<29 {
		t.Errorf("LogSize() = %d, %v", size, err)
	}
}

// TestVolumesFolder has a folder for moved volumes that others can look into, and one that leads
// away.
func TestVolumesFolder(t *testing.T) {
	s := &System{Root: t.TempDir()}
	kept := s.Path("/srv/films/nodekeep-volumes")
	if err := errors.Join(os.MkdirAll(kept+"/.old", 0o755), s.MakeFolder("/srv/films/nodekeep-volumes/photos_data"), s.MakeVolumesFolder("/srv/films", ".old")); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{kept, kept + "/.old"} {
		if info, err := os.Stat(folder); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s has %v (%v)", folder, info.Mode(), err)
		}
	}
	others := t.TempDir()
	if err := errors.Join(os.RemoveAll(kept), os.Symlink(others, kept)); err != nil {
		t.Fatal(err)
	}
	if err := s.MakeFolder("/srv/films/nodekeep-volumes/photos_data"); err == nil {
		t.Error("made a folder where a link leads")
	}
	if left, err := os.ReadDir(others); err != nil || len(left) > 0 {
		t.Errorf("the others have %v (%v)", left, err)
	}
}
